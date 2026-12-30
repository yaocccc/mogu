#!/usr/bin/env python3
"""Check Mogu's Markdown conventions without running example commands.

This covers ATX headings, fenced examples, pipe tables, inline links/images
and the HTML anchors and media elements used in this repository. It is not a
full Markdown renderer and never fetches external URLs.
"""

import html
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import unicodedata
from urllib.parse import unquote, urlsplit

ROOT = Path(__file__).resolve().parents[1]
PROTOCOL_GUIDES = {
    Path("docs/protocol.md"): "Protocol index",
    Path("docs/protocol.zh-CN.md"): "协议索引",
}
FENCE = re.compile(r"^ {0,3}(`{3,}|~{3,})(.*)$")
HEADING = re.compile(r"^ {0,3}(#{1,6})\s+(.+?)(?:\s+#+)?\s*$")
INLINE_CODE = re.compile(r"(?<!`)(`+)(?!`)(.+?)(?<!`)\1(?!`)")
DESTINATION = re.compile(r"(?<!\\)\]\(\s*(?:<([^>]+)>|([^\s()]*(?:\([^()]*\)[^\s()]*)*))(?=[\s)])")
TAG = re.compile(r"<(a|img|video|source)\b[^>]*>", re.IGNORECASE)
ATTRIBUTE = re.compile(r"\s(id|name|href|src|poster)\s*=\s*(['\"])(.*?)\2", re.IGNORECASE)
WIRE = re.compile(r'^\s*((?:Method|Event|Code)\w+)\s+(?:\w+\s+)?=\s*("[^"\n]+")')
FLAG = re.compile(r"(?<![\w-])--[a-zA-Z][a-zA-Z0-9-]*")
DOTTED = re.compile(r"[a-zA-Z][a-zA-Z0-9_]*(?:\.[a-zA-Z][a-zA-Z0-9_]*)+")
LUA_API = re.compile(r"^mogu(?:\.[a-zA-Z][a-zA-Z0-9_]*)+")
GENERATED_DIRS = {"node_modules", "dist", "build", "coverage", "bin", ".cache", "__pycache__", "tmp", "temp"}


def slug(heading):
    text = re.sub(r"\[([^\]]*)\]\([^)]*\)", r"\1", heading)
    text = html.unescape(re.sub(r"<[^>]+>", "", text)).strip().lower()
    return "".join(c for c in text if c in " _-" or unicodedata.category(c)[0] in "LMN").replace(" ", "-")


def tracked_and_new(root):
    # Git's ignore rules exclude generated files while letting a newly written
    # guide (not yet staged) participate in link checks.
    result = subprocess.check_output(
        ["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", "*.md"], cwd=root
    )
    paths = {Path(os.fsdecode(p)) for p in result.split(b"\0") if p}
    return sorted(p for p in paths if not GENERATED_DIRS.intersection(p.parts[:-1])
                  and (root / p).is_file() and (root / p).resolve().is_relative_to(root))


def json_example(language, code, line, error):
    def reject_constant(value):
        raise ValueError(f"{value} is not a JSON value")

    values = [(line, code)] if language == "json" else [
        (line + i, value) for i, value in enumerate(code.splitlines()) if value.strip()
    ]
    for number, value in values:
        try:
            json.loads(value, parse_constant=reject_constant)
        except json.JSONDecodeError as exc:
            error(number + exc.lineno - 1, f"invalid {language} example: {exc.msg}")
        except ValueError as exc:
            error(number, f"invalid {language} example: {exc}")


def syntax_example(language, code, line, error):
    # With an empty environment even BASH_ENV cannot make a shell read a
    # startup script. -n and -p check syntax only; neither executes the code.
    name = "luac" if language == "lua" else language
    executable = shutil.which(name)
    if not executable:
        error(line, f"{name} is required to check {language} examples")
        return
    flags = ["-p", "-"] if language == "lua" else ["-n"]
    try:
        result = subprocess.run([executable, *flags], input=code, text=True,
                                capture_output=True, env={}, timeout=10)
    except (OSError, subprocess.TimeoutExpired) as exc:
        error(line, f"unable to check {language} example: {exc}")
        return
    if result.returncode:
        error(line, f"invalid {language} example: {result.stderr.strip()}")


class Document:
    def __init__(self, root, path, errors):
        self.path = path
        self.anchors = set()
        self.headings = []
        self.links = []
        self.terms = {}
        self.code_spans = []
        self.examples = 0
        self.error = lambda line, message: errors.append(f"{path}:{line}: {message}")
        self.scan((root / path).read_text(encoding="utf-8"))

    def scan(self, text):
        collect_spans = self.path in PROTOCOL_GUIDES
        fence = None
        generated_anchors = set()
        table_width = None
        for number, line in enumerate(text.splitlines(), 1):
            marker = FENCE.match(line)
            if fence:
                delimiter, language, start, code = fence
                if marker and marker[1][0] == delimiter[0] and len(marker[1]) >= len(delimiter) and not marker[2].strip():
                    self.check_example(language, "\n".join(code) + "\n", start + 1)
                    fence = None
                else:
                    code.append(line)
                continue
            if marker:
                language = (marker[2].strip().split() or [""])[0]
                fence = (marker[1], language, number, [])
                table_width = None
                continue

            if heading := HEADING.match(line):
                self.headings.append((number, len(heading[1]), heading[2]))
                base = anchor = slug(heading[2])
                suffix = 1
                while anchor in generated_anchors:
                    anchor = f"{base}-{suffix}"
                    suffix += 1
                generated_anchors.add(anchor)
                self.anchors.add(anchor)

            for span in INLINE_CODE.finditer(line):
                token = span[2].strip()
                if collect_spans:
                    self.code_spans.append((number, token))
                terms = FLAG.findall(token)
                if api := LUA_API.match(token):
                    terms.append(api[0])
                if DOTTED.fullmatch(token) or token in {"/ws", "/pair"}:
                    terms.append(token)
                for term in terms:
                    self.terms.setdefault(term, number)

            # GFM tables require escaping a literal pipe (even in inline code).
            row = line.strip()
            if row.startswith("|"):
                cells = re.split(r"(?<!\\)\|", row[1:])
                width = len(cells) - int(not cells[-1] and len(cells) > 1)
                if table_width is None:
                    table_width = width
                elif width != table_width:
                    self.error(number, f"table row has {width} columns, expected {table_width}")
            else:
                table_width = None

            body = INLINE_CODE.sub(lambda span: " " * len(span[0]), line)
            self.links.extend((number, match[1] or match[2]) for match in DESTINATION.finditer(body))
            for tag in TAG.finditer(body):
                for attr, _, value in ATTRIBUTE.findall(tag[0]):
                    if attr.lower() in {"id", "name"}:
                        self.anchors.add(html.unescape(value))
                    else:
                        self.links.append((number, value))
        if fence:
            self.error(fence[2], "unclosed fenced example")

    def check_example(self, language, code, line):
        if language in {"json", "jsonl"}:
            json_example(language, code, line, self.error)
        elif language in {"sh", "bash", "lua"}:
            syntax_example(language, code, line, self.error)
        else:
            return
        self.examples += 1


def check_links(root, documents):
    count = 0
    for path, doc in documents.items():
        for line, target in doc.links:
            try:
                url = urlsplit(html.unescape(target))
                if url.scheme or url.netloc or target.startswith("//"):
                    continue
                count += 1
                location = unquote(url.path)
                if location.startswith("/"):
                    dest = root / location.lstrip("/")
                elif location:
                    dest = root / path.parent / location
                else:
                    dest = root / path
                relative = dest.resolve().relative_to(root)
            except (ValueError, OSError, RuntimeError):
                doc.error(line, f"invalid repository link: {target}")
                continue
            if not dest.exists():
                doc.error(line, f"missing local target: {target}")
            elif url.fragment and dest.suffix.lower() == ".md":
                linked = documents.get(relative)
                if linked is None or unquote(url.fragment) not in linked.anchors:
                    doc.error(line, f"missing Markdown anchor: {target}")
    return count


def check_mirrors(documents):
    for path, cn in documents.items():
        if path == Path("README.md"):
            mirror = Path("README.en.md")
        elif path.name.endswith(".zh-CN.md"):
            mirror = path.with_name(path.name.removesuffix(".zh-CN.md") + ".md")
        else:
            continue
        en = documents.get(mirror)
        if not en:
            cn.error(1, f"missing English mirror {mirror}")
            continue
        # The titles are translated; compare the outline below each title.
        cn_depths = [depth for _, depth, _ in cn.headings if depth > 1]
        en_depths = [depth for _, depth, _ in en.headings if depth > 1]
        if cn_depths != en_depths:
            cn.error(1, f"heading outline differs from {en.path}: {cn_depths} vs {en_depths}")
        for doc, other in ((cn, en), (en, cn)):
            for term in sorted(doc.terms.keys() - other.terms.keys()):
                doc.error(doc.terms[term], f"`{term}` missing from mirror {other.path}")


def check_protocol(root, documents, errors):
    sources = {}
    for path in sorted((root / "internal/proto").glob("*.go")):
        if path.name.endswith("_test.go"):
            continue
        for number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
            if match := WIRE.match(line):
                sources.setdefault(json.loads(match[2]), f"{path.relative_to(root)}:{number} ({match[1]})")
    if not sources:
        errors.append("internal/proto: no method, event or error-code declarations found")
    for path, title in PROTOCOL_GUIDES.items():
        doc = documents.get(path)
        if doc is None:
            errors.append(f"{path}: missing protocol guide")
            continue
        first = next((n for n, depth, text in doc.headings if depth == 2 and text == title), None)
        if first is None:
            doc.error(1, f"missing ## {title}")
            continue
        last = next((n for n, depth, _ in doc.headings if n > first and depth <= 2), None)
        terms = {span for n, span in doc.code_spans if n > first and (last is None or n < last)}
        for value in sorted(sources.keys() - terms):
            doc.error(first, f"protocol index missing `{value}` from {sources[value]}")
    return len(sources)


def main():
    errors = []
    documents = {path: Document(ROOT, path, errors) for path in tracked_and_new(ROOT)}
    links = check_links(ROOT, documents)
    check_mirrors(documents)
    wires = check_protocol(ROOT, documents, errors)
    if errors:
        print("\n".join(errors), file=sys.stderr)
        return 1
    print(f"Checked {len(documents)} documents, {links} local links, "
          f"{sum(doc.examples for doc in documents.values())} example blocks and {wires} protocol values.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
