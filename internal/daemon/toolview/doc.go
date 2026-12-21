// Package toolview compiles one JSON declaration at a time. driver is a
// nonempty array of registered tool drivers. Tool matches after the last dot,
// except for qualified server/tool names on drivers that support them.
// Card, usage and transcript declarations have independent winners.
// Compile takes a card {title,badge,blocks}, optional expanded, when and views.
// Unknown fields, duplicate keys, nulls and empty containers are invalid.
//
// Values: strings, arrays (concatenation), {text}, {path,format}, {path,map,
// default}, {first:[values]}, {count:path,where:condition}, {elapsed:{from,to}}.
// Map entries are strings or literal spans. Styles: tone, bold, italic, strike,
// underline, code. Formats: text, preview, tokens, duration (ms), time (ms to UTC), json.
// The first valid elapsed supplies the containing card or row timer. Paths
// start with arguments or details; .key and . refer to the current element.
// Conditions: {path,eq|ne|in|exists}, {all:[conditions]}, {any:[conditions]}.
//
// Block kinds: line(spans), field(label,value), heading(text), text/markdown/
// code(value,max_lines), output(max_lines), section(title,collapsed,blocks),
// list(each,max_rows or tail,row). Rows take spans, meta, blocks and a relative
// key. Blocks and rows accept when. Limits count omitted rows and lines.
//
// Only card buttons (literal key) and top-level list rows can have
// on.click {view,label}. The named view {title,blocks} must have matching
// each and key for a row; a button opens a view without either. DisplayFor
// signs visible actions for a parent ID and Scope. Named resolves the same
// target on the current card and renders a read-only Inspector on demand.
// Cards fit 8 KiB; the Inspector with optional transcript entry fits 64 KiB.
// Each native JSON input is capped at 2 MiB/65536 nodes.
//
// CompileTranscript (opt-in) takes each, index, ref, rpc and optional model,
// active, header, intro, collapseTools and messages. The method is a lowercase
// identifier followed by .transcript. CompileUsage takes each, index, batch,
// live {input,output,turns}, final {when,usage,model,at}; batch, usage, model
// and at accept a path or ordered fallback paths. Children and Usage only
// receive details, so their guards and paths cannot rely on arguments.
package toolview
