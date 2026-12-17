// Package toolview compiles one JSON declaration at a time. driver is a
// nonempty array of pi and/or codex; tool matches the exact name after the
// last dot. Other keys: when, expanded, card {title,badge,blocks}, detail
// (blocks), subsession and usage. Specify a card or detail. Unknown fields,
// duplicate keys, nulls and empty containers are invalid.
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
// list(each,max_rows,row). Rows take spans, meta, blocks, open. Blocks and rows
// accept when. Lines and rows omitted by explicit limits are counted. Card and
// detail JSON exceeding 8/64 KiB, malformed data or exhausted work budgets
// discard the display. Each native JSON input is capped at 2 MiB/65536 nodes.
//
// Pi only: subsession {rpc, intro:blocks} uses a lowercase identifier followed
// by .transcript. Row open.subsession {ref,index,model,active:condition} uses
// paths and defaults index to the original position. Usage takes each, index,
// batch, live {input,output,turns}, final {when,usage,model,at}; batch, usage,
// model and at accept a path or ordered fallback paths. Children and Usage
// only receive details, so their guards and paths cannot rely on arguments.
package toolview
