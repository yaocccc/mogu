// node --experimental-strip-types --test examples/pi/context.test.mjs
import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import test from "node:test";

// Pi supplies this module to standalone extensions. Never load a real agent in tests.
async function loadExtension(legacy = false) {
	const source = legacy ? "export {}" : "export const estimateTokens = message => message.estimate";
	const hook = registerHooks({ resolve(name, context, next) {
		if (name !== "@earendil-works/pi-coding-agent") return next(name, context);
		return { shortCircuit: true, url: `data:text/javascript,${encodeURIComponent(source)}` };
	} });
	try { return (await import(`./context.ts?legacy=${legacy}`)).default; }
	finally { hook.deregister(); }
}
const context = await loadExtension();

const prefix = "pi-ui:rpc:v1:";
const request = { id: "goui-ext-42", method: "snapshot", params: null };
const estimate = text => Math.ceil([...text].length / 4);
const catalog = body => `<available_skills>\n${body}\n</available_skills>`;
const skill = (name, description) => `<skill>
  <name>${name}</name>
  <description>${description}</description>
  <location>/private/fixture/SKILL.md</location>
</skill>`;

const command = (name, description) => ({
	source: "skill", name: `skill:${name}`, description, sourceInfo: { path: "/private/fixture/SKILL.md" },
});
const tick = () => new Promise(resolve => setImmediate(resolve));

test.beforeEach(t => {
	const previous = process.env.MOGU_PLUGIN_SNAPSHOT_PARENT;
	process.env.MOGU_PLUGIN_SNAPSHOT_PARENT = String(process.ppid);
	t.after(() => {
		if (previous === undefined) delete process.env.MOGU_PLUGIN_SNAPSHOT_PARENT;
		else process.env.MOGU_PLUGIN_SNAPSHOT_PARENT = previous;
	});
});

function rpc({ prompt = "", commands = [], tools = [], active, model, usage, sessionManager, extension = context } = {}) {
	const events = {}, inputs = [], notices = [];
	extension({
		on(name, handler) {
			assert.equal(events[name], undefined);
			events[name] = handler;
		},
		getCommands: typeof commands === "function" ? commands : () => commands,
		getActiveTools: () => active ?? tools.map(t => t.name),
		getAllTools: () => tools,
	});
	const ui = {
		input(title, placeholder, { signal }) {
			const read = Promise.withResolvers();
			inputs.push({ title, placeholder, signal, ...read });
			return read.promise;
		},
		notify(message, level) { notices.push({ message, level, armed: inputs.length }); },
	};
	function start(mode = "rpc") {
		assert.equal(events.session_start({}, {
			mode, ui, model, sessionManager,
			getSystemPrompt: typeof prompt === "function" ? prompt : () => prompt,
			getContextUsage: typeof usage === "function" ? usage : () => usage,
		}), undefined);
	}
	return { inputs, notices, start, shutdown: () => events.session_shutdown({}) };
}

function fixture(options) {
	const { inputs, notices, start } = rpc(options);
	start();
	assert.equal(inputs.length, 1);
	return async (args = request) => {
		const before = inputs.length;
		inputs.at(-1).resolve(typeof args === "string" ? args : JSON.stringify(args));
		await tick();
		assert.equal(inputs.length, before + 1);
		assert.ok(notices.length <= 1);
		const notice = notices.shift();
		if (!notice) return;
		assert.equal(notice.armed, inputs.length);
		assert.equal(notice.level, "info");
		assert.ok(notice.message.startsWith(prefix));
		return JSON.parse(notice.message.slice(prefix.length));
	};
}

test("only RPC under the exact Mogu parent may reserve an input", async () => {
	const { inputs, notices, start } = rpc();
	start("interactive");
	start("print");
	delete process.env.MOGU_PLUGIN_SNAPSHOT_PARENT;
	start();
	process.env.MOGU_PLUGIN_SNAPSHOT_PARENT = String(process.ppid + 1);
	start();
	await tick();
	assert.deepEqual(inputs, []);
	assert.deepEqual(notices, []);
});

test("start is non-blocking; restart and shutdown cancel even already resolved reads", async () => {
	let reads = 0;
	const { inputs, notices, start, shutdown } = rpc({ prompt() { reads++; return ""; } });
	start();
	assert.equal(inputs.length, 1);
	assert.equal(inputs[0].title, "mogu:plugin-snapshot:v1:context");
	assert.equal(inputs[0].placeholder, undefined);
	assert.equal(inputs[0].signal.aborted, false);
	inputs[0].resolve(JSON.stringify(request));
	start();
	assert.equal(inputs[0].signal.aborted, true);
	assert.equal(inputs[1].signal.aborted, false);
	shutdown();
	assert.equal(inputs[1].signal.aborted, true);
	inputs[1].resolve(JSON.stringify(request));
	await tick();
	assert.equal(inputs.length, 2);
	assert.equal(reads, 0);
	assert.deepEqual(notices, []);
});

test("cancellation and transport failure do not retry; subsequent starts work", async () => {
	const { inputs, notices, start } = rpc();
	start();
	inputs[0].resolve(undefined);
	await tick();
	assert.equal(inputs.length, 1);
	start();
	inputs[1].reject(new Error("private"));
	await tick();
	assert.equal(inputs.length, 2);
	assert.deepEqual(notices, []);
	start();
	inputs[2].resolve(JSON.stringify(request));
	await tick();
	assert.equal(notices[0].armed, 4);
	start("interactive");
	assert.equal(inputs[3].signal.aborted, true);
	assert.equal(inputs.length, 4);
});

test("snapshot projects only active declarations and injected XML skills; prompt excludes catalog", async () => {
	const xml = skill("review", "Use &lt;tags&gt; &amp; &quot;quotes&quot; &apos;once&#39; &amp;lt; 🚀");
	const outside = "private prompt " + skill("example", "not injected");
	const declaration = {
		name: "lookup", description: "Find a record.",
		parameters: { type: "object", required: ["query"], properties: {
			query: { type: "string", default: "private default", description: "hidden hint" },
			limit: { type: "integer", examples: [100] },
		} },
	};
	const run = fixture({
		prompt: outside + catalog(xml) + "tail",
		commands: [command("review", `Use <tags> & "quotes" 'once' &lt; 🚀`), command("hidden", "not injected")],
		tools: [{ name: "disabled" }, { ...declaration, sourceInfo: { path: "/private/tool" } }],
		active: ["lookup"], model: { id: "test-model", contextWindow: 5000, apiKey: "private" },
		usage: { tokens: 120, contextWindow: 4000, percent: 3 },
	});
	const toolTokens = estimate(JSON.stringify(declaration));
	assert.deepEqual(await run(), { id: request.id, result: {
		model: "test-model", usedTokens: 120, contextWindow: 4000,
		promptTokens: estimate(outside + "tail"), skillCount: 1, skillTokens: estimate(catalog(xml)),
		skills: [{ name: "review", description: `Use <tags> & "quotes" 'once' &lt; 🚀`, tokens: estimate(xml) }],
		toolCount: 1, toolTokens, tools: [{
			name: "lookup", description: "Find a record.", tokens: toolTokens, paramCount: 2,
			params: [{ name: "query", type: "string", required: true }, { name: "limit", type: "integer", required: false }],
		}],
	} });
});

test("prompt XML cannot supply private skills, descriptions or paths, even alongside valid entries", async () => {
	const xml = skill("review", "public");
	const entry = command("review", "public");
	const unknown = { skills: [], tools: [], toolCount: 0, toolTokens: 0 };
	for (const body of [skill("private", "internal notes"), skill("review", "internal notes"),
		xml.replace("/fixture/", "/other/"), xml.replace(/<location>.*<\/location>/, ""),
		xml + skill("private", "internal notes"), xml + xml]) {
		const { result } = await fixture({ prompt: catalog(body), commands: [entry] })();
		assert.deepEqual(result, unknown);
	}
	for (const commands of [[], [command("different", "public")], [{ ...entry, source: "extension" }],
		[{ ...entry, name: "review" }], [{ ...entry, sourceInfo: undefined }], null,
		() => { throw new Error("private"); }]) {
		const { result } = await fixture({ prompt: catalog(xml), commands })();
		assert.deepEqual(result, unknown);
	}
});

test("successive requests correlate with the current injected catalog, not all commands", async () => {
	let prompt = catalog(skill("review", "public"));
	const run = fixture({ prompt: () => prompt, commands: [command("review", "public")] });
	assert.equal((await run()).result.skillCount, 1);
	prompt = skill("review", "public");
	const { id, result } = await run({ ...request, id: "goui-ext-43" });
	assert.equal(id, "goui-ext-43");
	assert.equal(result.skillCount, 0);
	assert.deepEqual(result.skills, []);
});

test("unknowns are omitted (Lua rejects null); known zero remains zero", async () => {
	const run = fixture({ usage: { tokens: null, percent: null }, model: { contextWindow: 8192 }, active: ["missing"] });
	assert.deepEqual((await run()).result, {
		contextWindow: 8192, skills: [], skillCount: 0, skillTokens: 0, promptTokens: 0,
		tools: [{ name: "missing", params: [] }], toolCount: 1,
	});
	const { result } = await fixture({ usage: { tokens: 0, contextWindow: 0 } })();
	assert.equal(result.usedTokens, 0);
	assert.equal(result.toolTokens, 0);
	assert.equal(result.contextWindow, undefined);
});

const model = { id: "fixture-model", provider: "private-provider" };
const assistant = {
	role: "assistant", model: model.id, provider: model.provider, timestamp: 200, stopReason: "stop",
	content: [{ type: "thinking", thinking: "private reasoning" }], estimate: 27,
	usage: { input: 80, output: 5, cacheRead: 64, cacheWrite: 12, cost: { private: 100 } },
};
const projection = (...messages) => ({ buildSessionProjection: () => ({ messages }) });

test("only resolved messages contribute; no source data or dynamic identifiers cross RPC", async () => {
	const accessed = [];
	const messages = [
		{ role: "system", content: "private prompt", estimate: 400 },
		{ role: "compactionSummary", timestamp: 100, summary: "private old turns", estimate: 13 },
		{ role: "branchSummary", summary: "private branch", estimate: 4 },
		{ role: "user", content: "private request", estimate: 3 },
		assistant,
		{ role: "toolResult", toolCallId: "private-call", content: "/private/file", estimate: 12 },
		{ role: "user", content: "token=private", estimate: 7 },
		{ role: "bashExecution", excludeFromContext: true, estimate: 200 },
		{ role: "bashExecution", command: "private command", estimate: 10 },
		{ role: "custom", customType: "private-event", estimate: 2 },
	];
	const sessionManager = new Proxy(projection(...messages), {
		get(target, name) { accessed.push(name); return target[name]; },
	});
	const { result } = await fixture({ model, usage: { tokens: 123 }, sessionManager })();
	assert.deepEqual(accessed, ["buildSessionProjection"]);
	const base = (await fixture({ model, usage: { tokens: 123 } })()).result;
	assert.deepEqual(result, { ...base, cacheRead: 64, cacheWrite: 12, messages: {
		user: { count: 2, tokens: 10 }, assistant: { count: 1, tokens: 27 },
		toolResult: { count: 1, tokens: 12 }, summary: { count: 2, tokens: 17 }, other: { count: 2, tokens: 12 },
	} });
	assert.doesNotMatch(JSON.stringify(result), /private|token=|callId|timestamp/);
});

test("old managers never fall back to raw history; missing estimator retains counts and cache", async () => {
	let historyReads = 0;
	const history = { getBranch() { historyReads++; }, getTree() { historyReads++; }, getEntries() { historyReads++; } };
	const extension = await loadExtension(true);
	const { result } = await fixture({ extension, model, sessionManager: {
		...history, buildSessionContext: () => ({ messages: [assistant] }),
	} })();
	assert.deepEqual(result.messages.assistant, { count: 1 });
	assert.deepEqual(result.messages.user, { count: 0, tokens: 0 });
	assert.equal(result.cacheRead, 64);
	for (const sessionManager of [history, projection(null), { buildSessionProjection: () => ({ messages: {} }) },
		{ buildSessionProjection() { throw new Error("private"); } }]) {
		const run = fixture({ sessionManager, usage: { tokens: 42 } });
		assert.deepEqual(await run(), await fixture({ usage: { tokens: 42 } })());
	}
	assert.equal(historyReads, 0);
});

test("invalid estimates affect only their role; projection and usage failures are independent", async () => {
	for (const estimate of [-1, 1.5, Infinity, NaN, Number.MAX_SAFE_INTEGER, null, "private"]) {
		const { result } = await fixture({
			usage() { throw new Error("private"); },
			sessionManager: projection({ role: "user", estimate: 1 }, { role: "user", estimate }, assistant,
				{ role: "toolResult", get estimate() { throw new Error("private"); } },
				{ role: "private-role", estimate: 12345 }),
		})();
		assert.deepEqual(result.messages.user, { count: 2 });
		assert.deepEqual(result.messages.toolResult, { count: 1 });
		assert.deepEqual(result.messages.assistant, { count: 1, tokens: 27 });
		assert.deepEqual(result.messages.other, { count: 1 });
		assert.equal(result.usedTokens, undefined);
		assert.doesNotMatch(JSON.stringify(result), /private|null|12345/);
	}
});

test("cache belongs only to the latest valid response on this model after compaction", async () => {
	for (const change of [{ stopReason: "aborted" }, { stopReason: "error" }, { model: "another" },
		{ provider: "another" }, { usage: undefined }, { usage: { totalTokens: -1, cacheRead: 8 } },
		{ usage: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 } }]) {
		const { result } = await fixture({ model, sessionManager: projection(assistant, { ...assistant, ...change }) })();
		assert.equal(result.messages.assistant.count, 2);
		assert.equal(result.cacheRead, undefined);
		assert.equal(result.cacheWrite, undefined);
	}
	for (const timestamp of [undefined, 200, 300]) {
		const sessionManager = projection({ role: "compactionSummary", timestamp, estimate: 3 }, assistant);
		const { result } = await fixture({ model, sessionManager })();
		assert.equal(result.cacheRead, undefined);
		assert.equal(result.cacheWrite, undefined);
	}
	for (const opts of [
		{ usage: { tokens: null }, sessionManager: projection(assistant) },
		{ sessionManager: projection(assistant, { role: "branchSummary", estimate: 18 }) },
	]) {
		const { result } = await fixture({ model, ...opts })();
		assert.equal(result.cacheRead, undefined);
		assert.equal(result.cacheWrite, undefined);
	}
});

test("cache counters are independent, bounded and never defaulted to zero", async () => {
	for (const invalid of [undefined, null, -1, 1.5, Infinity, NaN, 2 ** 53, "private"]) {
		const usage = { totalTokens: 42, cacheRead: invalid, cacheWrite: 0 };
		const { result } = await fixture({ model, sessionManager: projection({ ...assistant, usage }) })();
		assert.equal(result.cacheRead, undefined);
		assert.equal(result.cacheWrite, 0);
	}
});

test("malformed XML, unsafe fields and recursive schemas never echo private values", async () => {
	const cyclic = { properties: { unsafe: { type: "/private/type" } } };
	cyclic.loop = cyclic;
	const { result } = await fixture({
		prompt: catalog(skill("safe", "token=private") + skill("/private/name", "open /private/doc") + skill("ok", "a\u0000b\n中文")),
		commands: [command("safe", "token=private"), command("/private/name", "open /private/doc"), command("ok", "a\u0000b\n中文")],
		tools: [{ name: "tool", description: "Bearer private", parameters: cyclic }], model: { id: "C:\\private" },
	})();
	assert.doesNotMatch(JSON.stringify(result), /private|SKILL|Bearer/);
	assert.equal(result.skills[1].description, "open […]");
	assert.equal(result.skills[2].description, "a b 中文");
	assert.equal(result.toolTokens, undefined);
	for (const prompt of [catalog(skill("ok", "private") + "<unexpected>"), "<available_skills>", catalog("") + catalog("")]) {
		const { result } = await fixture({ prompt, commands: [command("ok", "private")] })();
		assert.deepEqual(result, { skills: [], tools: [], toolCount: 0, toolTokens: 0 });
	}
});

test("only correlated, exact snapshot requests read data; errors are generic", async () => {
	let reads = 0;
	const run = fixture({ prompt() { reads++; throw new Error("private"); } });
	for (const args of ["{", "null", {}, { id: "wrong" }, { id: "goui-ext-" }, { id: "goui-ext-/private" }, "x".repeat(513)]) {
		assert.equal(await run(args), undefined);
	}
	const failure = { id: request.id, error: { code: "unavailable", message: "Context snapshot unavailable." } };
	for (const change of [{ params: {} }, { params: undefined }, { method: "other" }, { extra: "private" }]) {
		assert.deepEqual(await run({ ...request, ...change }), failure);
	}
	assert.equal(reads, 0);
	assert.deepEqual(await run(), failure);
	assert.equal(reads, 1);
});

test("bounded snapshots retain counts, UTF-8 and complete items under truncation", async () => {
	for (const long of [false, true]) {
		const description = long ? "中文🚀&".repeat(300) : "short";
		const names = Array.from({ length: 220 }, (_, i) => "item" + i);
		const properties = Object.fromEntries(names.slice(0, long ? 25 : 0).map(name => [name, { type: "string" }]));
		const { result } = await fixture({
			model, sessionManager: projection(assistant),
			prompt: catalog(names.map(name => skill(name, description.replaceAll("&", "&amp;"))).join("\n")),
			commands: names.map(name => command(name, description)),
			tools: names.map(name => ({ name, description, parameters: { properties } })),
		})();
		assert.equal(result.toolCount, 220);
		assert.equal(result.skillCount, 220);
		assert.equal(result.toolTokens, undefined);
		for (const entries of [result.tools, result.skills]) {
			assert.ok(entries.length > 0 && entries.length <= 200);
			if (!long) assert.equal(entries.length, 200);
			for (const item of entries) {
				assert.ok(item.description.isWellFormed());
				assert.ok(Buffer.byteLength(item.description) <= 1024);
			}
		}
		assert.equal(result.tools[0].params.length, long ? 16 : 0);
		assert.equal(result.tools[0].paramCount, long ? 25 : 0);
		const encoded = JSON.stringify(result).replace(/[<>&]/g, "......");
		assert.ok(Buffer.byteLength(encoded) <= 128 * 1024);
	}
});
