// Optional Pi context snapshot provider for Lua commands registered with { snapshot = true },
// such as examples/plugins/context.lua 0.2.0 or your own plugins. context.lua
// 0.4.0 uses { snapshot = "context" } and does not need it. Load with Pi's -e flag.
// Only aggregate the current in-memory context. Never spread Pi objects into
// the reply, traverse session history, read files or call a model.
import * as Pi from "@earendil-works/pi-coding-agent";
import type { ExtensionAPI, ExtensionContext, SessionContext } from "@earendil-works/pi-coding-agent";

const maxItems = 200;
const maxParams = 16;
const replyPrefix = "pi-ui:rpc:v1:";
const unavailable = { code: "unavailable", message: "Context snapshot unavailable." };

function tokens(text: string) {
	let chars = 0;
	for (const _ of text) chars++;
	return Math.ceil(chars / 4);
}

// Omit unknown fields: the Lua bridge rejects JSON null (including in objects).
function count(value: unknown) {
	return typeof value === "number" && Number.isSafeInteger(value) && value >= 0 ? value : undefined;
}

// Only public labels and descriptions are displayable. Reject path-like names,
// and withhold suspect descriptions rather than clipping through a credential.
const sensitive = /(?:bearer\s+|(?:password|passwd|secret|token|key|authorization)\s*["']?\s*[:=]|-----BEGIN |(?:sk-|gh[pousr]_|github_pat_|AKIA)[\w-]{8,}|[\w-]{48,})/i;

function label(value: unknown) {
	if (typeof value !== "string" || Buffer.byteLength(value) > 128 || sensitive.test(value)) return;
	if (!/^[\p{L}\p{N}_$][\p{L}\p{N}\p{M}_.:$-]*$/u.test(value)) return;
	return value;
}

function description(value: unknown) {
	if (typeof value !== "string" || value.length > 16384) return;
	const plain = value.replace(/[\p{C}\s]+/gu, " ").trim();
	if (!plain || sensitive.test(plain)) return;
	// A single path or slash-separated option should not hide the whole tool.
	const text = plain.split(" ").map(word => /[\\/]/.test(word) ? "[…]" : word).join(" ");
	if (Buffer.byteLength(text) <= 1024) return text;
	let short = "", remaining = 1021;
	for (const char of text) {
		remaining -= Buffer.byteLength(char);
		if (remaining < 0) break;
		short += char;
	}
	return short + "…";
}

// Account for Go's JSON HTML escaping as well. Reserve 4 KiB for the envelope,
// counts and model. Each detail field is rendered at most once by the plugin.
function bytes(value: unknown) {
	return Buffer.byteLength(JSON.stringify(value).replace(/[<>&]/g, "......"));
}

function unescapeXML(text: string) {
	const entities: Record<string, string> = { amp: "&", lt: "<", gt: ">", quot: '"', apos: "'", "#39": "'", "#x27": "'" };
	return text.replace(/&(amp|lt|gt|quot|apos|#39|#x27);/g, (_, key) => entities[key]);
}

function skillCommands(pi: ExtensionAPI) {
	try {
		return new Map(pi.getCommands().filter(cmd => cmd.source === "skill").map(cmd => [cmd.name, cmd]));
	} catch {
		return undefined;
	}
}

function promptInfo(pi: ExtensionAPI, prompt: string) {
	const skills: { name: string; description?: string; tokens: number }[] = [];
	const unknown = { skills: [] };
	if (typeof prompt !== "string" || prompt.length > 4 * 1024 * 1024) return unknown;
	const open = "<available_skills>", close = "</available_skills>";
	const start = prompt.indexOf(open);
	if (start < 0) return { skills, skillCount: 0, promptTokens: tokens(prompt), skillTokens: 0 };
	const end = prompt.indexOf(close, start);
	if (end < 0 || prompt.lastIndexOf(open) !== start || prompt.lastIndexOf(close) !== end) return unknown;

	// XML alone may be a private prompt example. Verify every record, even past
	// the display limit, and display only public command metadata, never paths.
	const commands = skillCommands(pi);
	const record = /\s*<skill>\s*<name>([^<]+)<\/name>\s*<description>([^<]+)<\/description>\s*<location>([^<]+)<\/location>\s*<\/skill>/y;
	const body = prompt.slice(start + open.length, end).trimEnd();
	if (!commands || !body) return unknown;
	let pos = 0, skillCount = 0, remaining = 60 * 1024;
	while (pos < body.length) {
		record.lastIndex = pos;
		const match = record.exec(body);
		if (!match) return unknown;
		pos = record.lastIndex;
		const cmd = commands.get(`skill:${unescapeXML(match[1])}`);
		if (!cmd || cmd.description !== unescapeXML(match[2]) || cmd.sourceInfo?.path !== unescapeXML(match[3])) return unknown;
		commands.delete(cmd.name);
		skillCount++;
		if (skillCount > maxItems || remaining <= 0) continue;
		const item = {
			name: label(cmd.name.slice("skill:".length)) ?? "Unnamed skill",
			description: description(cmd.description),
			tokens: tokens(match[0].trim()),
		};
		remaining -= bytes(item) + 1;
		if (remaining >= 0) skills.push(item);
	}
	const after = end + close.length;
	return {
		skills, skillCount,
		promptTokens: tokens(prompt.slice(0, start) + prompt.slice(after)),
		skillTokens: tokens(prompt.slice(start, after)),
	};
}

function object(value: unknown): value is Record<string, unknown> {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

function parameters(schema: unknown) {
	const params: { name: string; type: string; required: boolean }[] = [];
	if (!object(schema) || !object(schema.properties)) return { params };
	const names = Object.keys(schema.properties);
	const required = new Set(Array.isArray(schema.required) ? schema.required : []);
	for (const key of names.slice(0, maxParams)) {
		const prop = schema.properties[key];
		const type = object(prop) && typeof prop.type === "string" ? prop.type : "";
		params.push({
			name: label(key) ?? "Unnamed parameter",
			type: ["string", "number", "integer", "boolean", "object", "array", "null"].includes(type) ? type : "—",
			required: required.has(key),
		});
	}
	return { params, paramCount: names.length };
}

// Estimate the declaration, not the sanitized, possibly shortened UI version.
// A missing or unserializable definition must not turn into a zero-cost tool.
function declarationTokens(name: string, description: string, parameters: unknown) {
	if (typeof description !== "string" || !object(parameters)) return;
	try {
		let budget = 256 * 1024;
		const json = JSON.stringify({ name, description, parameters }, (key, value) => {
			budget -= key.length + (typeof value === "string" ? value.length : 8);
			if (budget < 0) throw new Error();
			return value;
		});
		return tokens(json);
	} catch {
		return undefined;
	}
}

function toolInfo(pi: ExtensionAPI, remaining: number) {
	const active = pi.getActiveTools();
	const definitions = new Map(pi.getAllTools().map(tool => [tool.name, tool]));
	const tools = [];
	let toolTokens: number | undefined = active.length > maxItems ? undefined : 0;
	for (const name of active.slice(0, maxItems)) {
		const tool = definitions.get(name);
		const estimate = tool && declarationTokens(name, tool.description, tool.parameters);
		toolTokens = toolTokens === undefined || estimate === undefined ? undefined : toolTokens + estimate;
		if (remaining <= 0) continue;
		const item = {
			name: label(name) ?? "Unnamed tool",
			description: description(tool?.description),
			tokens: estimate,
			...parameters(tool?.parameters),
		};
		remaining -= bytes(item) + 1;
		if (remaining >= 0) tools.push(item);
	}
	return { tools, toolCount: active.length, toolTokens };
}

type Message = SessionContext["messages"][number];
type Assistant = Extract<Message, { role: "assistant" }>;

function messageTokens(message: Message) {
	try {
		return count(Pi.estimateTokens?.(message));
	} catch {
		return undefined;
	}
}

// A compaction summary precedes *retained* messages in the projection. The
// last assistant can still predate it. Never search back past a failed turn.
function latestCache(last: Assistant | undefined, model: ExtensionContext["model"], compactedAt: number | undefined) {
	if (!last || !model?.id || !model.provider || last.model !== model.id || last.provider !== model.provider) return;
	if (last.stopReason !== "stop" && last.stopReason !== "length" && last.stopReason !== "toolUse") return;
	if (compactedAt === undefined || (compactedAt > 0 && (count(last.timestamp) ?? 0) <= compactedAt)) return;
	const usage = last.usage;
	if (!usage) return;
	const totals = [usage.totalTokens, usage.input, usage.output];
	if (totals.some(n => n !== undefined && count(n) === undefined)) return;
	const cacheRead = count(usage.cacheRead), cacheWrite = count(usage.cacheWrite);
	// Pi also uses all-zero usage as a placeholder for missing usage.
	if (cacheRead || cacheWrite || totals.some(n => n > 0)) return { cacheRead, cacheWrite };
}

function messageInfo(ctx: ExtensionContext, usageUnknown: boolean) {
	try {
		// Not all read-only extension managers expose a resolved context.
		const manager = ctx.sessionManager as typeof ctx.sessionManager & { buildSessionContext?(): SessionContext };
		const context = manager?.buildSessionProjection?.() ?? manager?.buildSessionContext?.();
		if (!Array.isArray(context?.messages) || context.messages.length > 50_000) return;
		const group = (): { count: number; tokens?: number } => ({ count: 0, tokens: 0 });
		const messages = { user: group(), assistant: group(), toolResult: group(), summary: group(), other: group() };
		let last: Assistant | undefined;
		let compactedAt: number | undefined = 0;
		for (const message of context.messages) {
			const role = message?.role;
			if (typeof role !== "string" || !role) return;
			// System prompt and catalogs are estimated separately. Pi omits !! commands.
			if (role === "system" || (role === "bashExecution" && message.excludeFromContext)) continue;
			const summary = role === "compactionSummary" || role === "branchSummary";
			if (summary) last = undefined;
			if (role === "compactionSummary") compactedAt = count(message.timestamp) || undefined;
			if (role === "assistant") last = message;
			const bucket = role === "user" || role === "assistant" || role === "toolResult" ? messages[role]
				: summary ? messages.summary : messages.other;
			bucket.count++;
			if (bucket.tokens === undefined) continue;
			// Pi returns zero for unsupported roles, not a usable estimate.
			const estimate = bucket !== messages.other || role === "custom" || role === "bashExecution"
				? messageTokens(message) : undefined;
			bucket.tokens = estimate === undefined ? undefined : count(bucket.tokens + estimate);
		}
		return { messages, ...(!usageUnknown && latestCache(last, ctx.model, compactedAt)) };
	} catch {
		// No fallback to raw entries, branches or session files.
		return undefined;
	}
}

function snapshot(pi: ExtensionAPI, ctx: ExtensionContext) {
	let usage;
	try { usage = ctx.getContextUsage?.(); } catch { /* Pi may fail to estimate malformed messages. */ }
	const prompt = promptInfo(pi, ctx.getSystemPrompt());
	return {
		model: label(ctx.model?.id),
		usedTokens: count(usage?.tokens),
		contextWindow: count(usage?.contextWindow) || count(ctx.model?.contextWindow) || undefined,
		...prompt,
		...toolInfo(pi, 124 * 1024 - bytes(prompt.skills)),
		...messageInfo(ctx, usage?.tokens === null),
	};
}

function response(pi: ExtensionAPI, ctx: ExtensionContext, args: string) {
	if (args.length > 512) return;
	let request;
	try { request = JSON.parse(args); } catch { return; }
	const id = request?.id;
	if (typeof id !== "string" || !/^goui-ext-[a-zA-Z0-9_-]{1,64}$/.test(id) || sensitive.test(id)) return;
	try {
		if (request.method === "snapshot" && request.params === null && Object.keys(request).length === 3) {
			return { id, result: snapshot(pi, ctx) };
		}
	} catch { /* Never forward Pi errors. */ }
	return { id, error: unavailable };
}

function isMogu(ctx: ExtensionContext) {
	return ctx.mode === "rpc" && process.env.MOGU_PLUGIN_SNAPSHOT_PARENT === String(process.ppid);
}

// Mogu reserves this input on the RPC transport. Never await it on Pi's event
// path, or retry a cancelled/failed read. Arm the next read before replying.
async function listen(pi: ExtensionAPI, ctx: ExtensionContext, signal: AbortSignal) {
	try {
		const args = await ctx.ui.input("mogu:plugin-snapshot:v1:context", undefined, { signal });
		if (signal.aborted || typeof args !== "string" || !args || !isMogu(ctx)) return;
		void listen(pi, ctx, signal);
		const reply = response(pi, ctx, args);
		if (reply && !signal.aborted) ctx.ui.notify(replyPrefix + JSON.stringify(reply), "info");
	} catch { /* The RPC session may already be gone. */ }
}

export default function context(pi: ExtensionAPI) {
	let session: AbortController | undefined;
	pi.on("session_start", (_event, ctx) => {
		session?.abort();
		if (!isMogu(ctx)) return;
		session = new AbortController();
		void listen(pi, ctx, session.signal);
	});
	pi.on("session_shutdown", () => session?.abort());
}
