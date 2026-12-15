// Optional companion to examples/plugins/context.lua. Load with Pi's -e flag.
// No session reads, events, persistence or model calls. Only the snapshot below
// crosses the RPC boundary; never spread Pi objects into the result.
import type { ExtensionAPI, ExtensionCommandContext } from "@earendil-works/pi-coding-agent";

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

function promptInfo(prompt: string) {
	const skills: { name: string; description?: string; tokens: number }[] = [];
	const unknown = { skills: [] };
	if (typeof prompt !== "string" || prompt.length > 4 * 1024 * 1024) return unknown;
	const open = "<available_skills>", close = "</available_skills>";
	const start = prompt.indexOf(open);
	if (start < 0) return { skills, skillCount: 0, promptTokens: tokens(prompt), skillTokens: 0 };
	const end = prompt.indexOf(close, start);
	if (end < 0 || prompt.lastIndexOf(open) !== start) return unknown;

	// Accept only Pi's flat XML records. Never return arbitrary prompt fragments,
	// locations, XML examples outside the catalog, or partially parsed records.
	const record = /\s*<skill>\s*<name>([^<]+)<\/name>\s*<description>([^<]*)<\/description>\s*(?:<location>[^<]*<\/location>\s*)?<\/skill>/y;
	const body = prompt.slice(start + open.length, end).trimEnd();
	let pos = 0, skillCount = 0, remaining = 60 * 1024;
	while (pos < body.length) {
		record.lastIndex = pos;
		const match = record.exec(body);
		if (!match) return unknown;
		pos = record.lastIndex;
		skillCount++;
		if (skillCount > maxItems || remaining <= 0) continue;
		const item = {
			name: label(unescapeXML(match[1].trim())) ?? "Unnamed skill",
			description: description(unescapeXML(match[2])),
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

function snapshot(pi: ExtensionAPI, ctx: ExtensionCommandContext) {
	const usage = ctx.getContextUsage();
	const prompt = promptInfo(ctx.getSystemPrompt());
	return {
		model: label(ctx.model?.id),
		usedTokens: count(usage?.tokens),
		contextWindow: count(usage?.contextWindow) || count(ctx.model?.contextWindow) || undefined,
		...prompt,
		...toolInfo(pi, 124 * 1024 - bytes(prompt.skills)),
	};
}

export default function context(pi: ExtensionAPI) {
	pi.registerCommand("mogu-data-context", {
		description: "Read-only context snapshot for Mogu",
		async handler(args, ctx) {
			if (args.length > 512) return;
			let request;
			try { request = JSON.parse(args); } catch { return; }
			const id = request?.id;
			if (typeof id !== "string" || !/^goui-ext-[a-zA-Z0-9_-]{1,64}$/.test(id) || sensitive.test(id)) return;
			let reply;
			try {
				if (request.method !== "snapshot" || request.params !== null || Object.keys(request).length !== 3) {
					throw new Error();
				}
				reply = { id, result: snapshot(pi, ctx) };
			} catch {
				reply = { id, error: unavailable };
			}
			ctx.ui.notify(replyPrefix + JSON.stringify(reply), "info");
		},
	});
}
