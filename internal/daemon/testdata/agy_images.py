"""Seed native image history for the deferred-image wire test and cold-open benchmark."""
import json
from pathlib import Path
import sqlite3
import sys
import urllib.parse


PNG = b"\x89PNG\r\n\x1a\n"


def wire_turns(count, size):
    # Only the first and last images use the wire test's selected size.
    for i in range(count):
        n = size if i in (0, count - 1) else 4 << 20
        image = PNG + bytes([i % 251]) * (n - len(PNG))
        yield f"turn-{i}", f"reply-{i}", (f"img_{i:02d}.png", image)


def bench_turns(count, size):
    # Same repeating byte pattern as i % 251, without a Python loop per byte.
    n = max(size - len(PNG), 8)
    pattern = bytes(range(251))
    image = PNG + (pattern * (n // len(pattern) + 1))[:n]
    for i in range(count):
        reply = f"assistant reply for turn {i} " + "detail " * 40
        yield f"turn {i} user prompt", reply, (f"img_{i:03d}.png", image) if i % 2 else None


def varint(v):
    out = bytearray()
    while v >= 128:
        out.append((v & 0x7f) | 0x80)
        v >>= 7
    out.append(v)
    return bytes(out)


def pb_bytes(field, data):
    return varint((field << 3) | 2) + varint(len(data)) + data


def pb_str(field, text):
    return pb_bytes(field, text.encode("utf-8"))


profile, root, cwd, turns, img_bytes = sys.argv[1:]
conv_id, title, rows = {
    "wire": ("conv-wire-images", "Large Images", wire_turns),
    "bench": ("conv-bench-images", "Bench Images", bench_turns),
}[profile]
conversations = Path(root, "conversations")
uploads = Path(root, "brain", conv_id, ".user_uploaded")
conversations.mkdir(parents=True, exist_ok=True)
uploads.mkdir(parents=True, exist_ok=True)
uri = "file://" + urllib.parse.quote(cwd)

conn = sqlite3.connect(conversations / (conv_id + ".db"))
conn.executescript("""
    CREATE TABLE trajectory_meta (trajectory_id text PRIMARY KEY, cascade_id text, trajectory_type integer, source integer);
    CREATE TABLE trajectory_metadata_blob (id text PRIMARY KEY, data blob);
    CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer, status integer, step_payload blob, error_details blob);
""")
conn.execute("INSERT INTO trajectory_meta VALUES ('t1', ?, 4, 17)", (conv_id,))
conn.execute("INSERT INTO trajectory_metadata_blob VALUES ('main', ?)", (pb_bytes(1, pb_str(1, uri)),))
idx = 0
for prompt, reply, image in rows(int(turns), int(img_bytes)):
    body = pb_str(2, prompt)
    if image:
        name, data = image
        path = uploads / name
        path.write_bytes(data)
        body += pb_bytes(9, pb_str(1, "image/png") + pb_str(5, str(path)) + pb_str(25, str(path)))
    conn.execute("INSERT INTO steps VALUES (?, 14, 3, ?, NULL)", (idx, pb_bytes(19, body)))
    conn.execute("INSERT INTO steps VALUES (?, 15, 3, ?, NULL)", (idx + 1, pb_bytes(20, pb_str(1, reply))))
    idx += 2
conn.commit()
conn.close()

conn = sqlite3.connect(Path(root, "conversation_summaries.db"))
conn.executescript("""
    CREATE TABLE conversation_summaries (
        conversation_id text PRIMARY KEY, title text, preview text, step_count integer,
        last_modified_time integer, workspace_uris text, source text,
        parent_conversation_id text, not_fully_idle integer, app_data_dir text, raw_summary blob
    );
""")
conn.execute(
    "INSERT INTO conversation_summaries VALUES (?, ?, '', ?, 1700000000000, ?, '17', '', 0, 'antigravity-cli', NULL)",
    (conv_id, title, idx, json.dumps([uri])),
)
conn.commit()
conn.close()
