// node --experimental-strip-types --test examples/pi/context.test.mjs
import assert from "node:assert/strict";
import test from "node:test";
import context from "./context.ts";

const prefix = "pi-ui:rpc:v1:";
const request = { id: "goui-ext-42", method: "snapshot", params: null };
const estimate = text => Math.ceil([...text].length / 4);
const catalog = body => `<available_skills>\n${body}\n</available_skills>`;
const skill = (name, description) => `<skill>
  <name>${name}</name>
  <description>${description}</description>
  <location>/private/fixture/SKILL.md</location>
</skill>`;

function fixture({ prompt = "", tools = [], active, model, usage } = {}) {
	let command;
	context({
		registerCommand(name, spec) {
			assert.equal(name, "mogu-data-context");
			assert.equal(command, undefined);
			command = spec;
		},
		getActiveTools: () => active ?? tools.map(t => t.name),
		getAllTools: () => tools,
	});
	return async (args = request) => {
		const replies = [];
		await command.handler(typeof args === "string" ? args : JSON.stringify(args), {
			model,
			getSystemPrompt: typeof prompt === "function" ? prompt : () => prompt,
			getContextUsage: () => usage,
			get sessionManager() { assert.fail("session access"); },
			ui: { notify(message, level) {
				assert.equal(level, "info");
				assert.ok(message.startsWith(prefix));
				replies.push(JSON.parse(message.slice(prefix.length)));
			} },
		});
		assert.ok(replies.length <= 1);
		return replies[0];
	};
}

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

test("malformed XML, unsafe fields and recursive schemas never echo private values", async () => {
	const cyclic = { properties: { unsafe: { type: "/private/type" } } };
	cyclic.loop = cyclic;
	const { result } = await fixture({
		prompt: catalog(skill("safe", "token=private") + skill("/private/name", "open /private/doc") + skill("ok", "a\u0000b\n中文")),
		tools: [{ name: "tool", description: "Bearer private", parameters: cyclic }], model: { id: "C:\\private" },
	})();
	assert.doesNotMatch(JSON.stringify(result), /private|SKILL|Bearer/);
	assert.equal(result.skills[1].description, "open […]");
	assert.equal(result.skills[2].description, "a b 中文");
	assert.equal(result.toolTokens, undefined);
	for (const prompt of [catalog(skill("ok", "private") + "<unexpected>"), "<available_skills>", catalog("") + catalog("")]) {
		const { result } = await fixture({ prompt })();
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
			prompt: catalog(names.map(name => skill(name, description.replaceAll("&", "&amp;"))).join("\n")),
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
