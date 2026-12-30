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
PROTOCOL_GUIDE = Path("docs/protocol.md")
READMES = {Path("README.md"): "简体中文", Path("README.en.md"): "English"}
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
        self.bilingual = path.is_relative_to("docs") or path in {Path("CONTRIBUTING.md"), Path("web/README.md")}
        self.anchors = {}
        self.headings = []
        self.links = []
        self.terms = []
        self.code_spans = []
        self.examples = 0
        self.error = lambda line, message: errors.append(f"{path}:{line}: {message}")
        self.scan((root / path).read_text(encoding="utf-8"))

    def language(self, line):
        if self.bilingual:
            return "English" if line >= self.anchors.get("english", sys.maxsize) else "简体中文"
        return READMES.get(self.path)

    def add_anchor(self, name, line):
        if name in self.anchors:
            self.error(line, f"duplicate Markdown anchor: {name}")
        else:
            self.anchors[name] = line

    def scan(self, text):
        collect_spans = self.path == PROTOCOL_GUIDE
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
                # In bilingual guides a suffix would silently redirect old links
                # to the first language. Require distinct heading slugs instead.
                while not self.bilingual and anchor in generated_anchors:
                    anchor = f"{base}-{suffix}"
                    suffix += 1
                generated_anchors.add(anchor)
                self.add_anchor(anchor, number)

            for span in INLINE_CODE.finditer(line):
                token = span[2].strip()
                if collect_spans:
                    self.code_spans.append((number, token))
                terms = FLAG.findall(token)
                if api := LUA_API.match(token):
                    terms.append(api[0])
                if DOTTED.fullmatch(token) or token in {"/ws", "/pair"}:
                    terms.append(token)
                self.terms.extend((number, term) for term in terms)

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
                        self.add_anchor(html.unescape(value), number)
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
            elif dest.suffix.lower() == ".md":
                linked = documents.get(relative)
                anchor = unquote(url.fragment)
                if anchor and (linked is None or anchor not in linked.anchors):
                    doc.error(line, f"missing Markdown anchor: {target}")
                elif linked:
                    # Allow the switches between READMEs and within a guide.
                    if path in READMES and relative in READMES:
                        continue
                    if linked is doc and anchor in {"简体中文", "english"}:
                        continue
                    source = doc.language(line)
                    destination = linked.language(linked.anchors.get(anchor, 1))
                    if source and destination and source != destination:
                        doc.error(line, f"link opens the other language: {target}")
    return count


def check_pair(cn, en):
    # The two translations share a file except for the root README.
    def content(doc, language):
        depths = [d for n, d, _ in doc.headings if d > 1 and doc.language(n) == language]
        terms = {term: n for n, term in doc.terms if doc.language(n) == language}
        return depths, terms

    cn_depths, cn_terms = content(cn, "简体中文")
    en_depths, en_terms = content(en, "English")
    if cn_depths != en_depths:
        cn.error(1, f"heading outline differs from English in {en.path}: {cn_depths} vs {en_depths}")
    for term in sorted(cn_terms.keys() - en_terms.keys()):
        cn.error(cn_terms[term], f"`{term}` missing from English in {en.path}")
    for term in sorted(en_terms.keys() - cn_terms.keys()):
        en.error(en_terms[term], f"`{term}` missing from 简体中文 in {cn.path}")


def check_mirrors(documents):
    cn = documents.get(Path("README.md"))
    en = documents.get(Path("README.en.md"))
    if cn and en:
        check_pair(cn, en)
    elif cn:
        cn.error(1, "missing English mirror README.en.md")
    elif en:
        en.error(1, "missing Chinese README.md")

    for path, doc in documents.items():
        if path not in READMES and path.name.endswith((".zh-CN.md", ".en.md")):
            doc.error(1, "keep both languages in one Markdown file")
        elif doc.bilingual:
            if [title for _, depth, title in doc.headings if depth == 2] != ["简体中文", "English"]:
                doc.error(1, "expected ## 简体中文 followed by ## English")
                continue
            for language, target in (("简体中文", "#english"), ("English", "#简体中文")):
                if not any(link == target and doc.language(n) == language for n, link in doc.links):
                    doc.error(doc.anchors[language.lower()], f"missing language switch to {target}")
            check_pair(doc, doc)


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
    doc = documents.get(PROTOCOL_GUIDE)
    if doc is None:
        errors.append(f"{PROTOCOL_GUIDE}: missing protocol guide")
        return len(sources)
    for language, title in (("简体中文", "协议索引"), ("English", "Protocol index")):
        first = next((n for n, depth, text in doc.headings
                      if depth == 3 and text == title and doc.language(n) == language), None)
        if first is None:
            doc.error(1, f"missing ### {title}")
            continue
        last = next((n for n, depth, _ in doc.headings if n > first and depth <= 3), None)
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
