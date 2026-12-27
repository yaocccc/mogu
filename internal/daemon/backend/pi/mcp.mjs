import { readFileSync } from "node:fs";

export default function (pi) {
	const { endpoint, token, tools } = JSON.parse(readFileSync(new URL("./connection.json", import.meta.url), "utf8"));
	pi.registerMcpServer("mogu", {
		url: endpoint,
		headers: { Authorization: `Bearer ${token}` },
		exposure: "hidden",
		toolExposure: Object.fromEntries(tools.map(name => [name, "direct"])),
	});
}
