#!/usr/bin/env python3
"""Isolated fake Antigravity CLI (`agy`) fixture for Mogu unit, contract, and wire tests.

Supports:
  - `models`: prints space-aligned ID and display name columns (no disk writes).
  - `acp`: newline-delimited JSON-RPC 2.0 ACP v1 agent writing real SQLite + protobuf
    conversation files under `<root>/conversations/<id>.db` and `<root>/conversation_summaries.db`.
    Send `overlap:start` to stream and hold the first RPC. The next prompt (e.g.
    `usage-hold:<gate path>`) ends the first RPC and continues normally; `reject-pre`
    instead rejects only the new prompt. Create the gate file to finish `usage-hold`.
"""

import os
import sys
import time

MODELS_DEF = [
    ("gemini-4-neon", "Gemini 4 Neon", ["low", "medium", "high", "xhigh"]),
    ("gemini-4-flash", "Gemini 4 Flash", ["low", "high"]),
    ("gemini-fixed", "Gemini Fixed", []),
]

LEVEL_LABELS = {
    "low": "Low",
    "medium": "Medium",
    "high": "High",
    "xhigh": "Extra",
}


def run_models():
    if os.environ.get("FAKE_AGY_MODELS_FAIL") == "1":
        sys.stderr.write("models unavailable\n")
        sys.stderr.flush()
        sys.exit(1)
    sys.stderr.write("Fetching available models...\n")
    sys.stderr.flush()
    if delay := os.environ.get("FAKE_AGY_MODELS_DELAY"):
        time.sleep(float(delay))
    for base_id, base_name, levels in MODELS_DEF:
        if not levels:
            sys.stdout.write(f"{base_id:<30}{base_name}\n")
        else:
            for lv in levels:
                model_id = f"{base_id}-{lv}"
                sys.stdout.write(f"{model_id:<30}{base_name} ({LEVEL_LABELS[lv]})\n")
    sys.stdout.flush()


# Cold model probes each start a process. They never need the ACP agent or store.
if __name__ == "__main__" and sys.argv[1:2] == ["models"]:
    run_models()
    sys.exit(0)


import base64
import hashlib
import json
import sqlite3
import threading
import urllib.parse
import uuid


def encode_varint(val: int) -> bytes:
    if val < 0:
        val &= (1 << 64) - 1
    out = bytearray()
    while True:
        b = val & 0x7F
        val >>= 7
        if val:
            out.append(b | 0x80)
        else:
            out.append(b)
            return bytes(out)


def pb_len(field_num: int, data: bytes) -> bytes:
    return encode_varint((field_num << 3) | 2) + encode_varint(len(data)) + data


def pb_str(field_num: int, text: str) -> bytes:
    return pb_len(field_num, text.encode("utf-8"))


def pb_varint(field_num: int, val: int) -> bytes:
    return encode_varint((field_num << 3) | 0) + encode_varint(val)


def sniff_image_mime(raw: bytes) -> tuple[str, str]:
    if len(raw) >= 8 and raw[:8] == b"\x89PNG\r\n\x1a\n":
        return "image/png", "png"
    if len(raw) >= 3 and raw[:3] == b"\xff\xd8\xff":
        return "image/jpeg", "jpg"
    if len(raw) >= 6 and raw[:6] in (b"GIF87a", b"GIF89a"):
        return "image/gif", "gif"
    if len(raw) >= 12 and raw[:4] == b"RIFF" and raw[8:12] == b"WEBP":
        return "image/webp", "webp"
    if b"<svg" in raw[:256]:
        return "image/svg+xml", "svg"
    return "application/octet-stream", "bin"


def make_user_payload(text: str, media_items=None) -> bytes:
    body = bytearray()
    if text:
        body += pb_str(2, text) + pb_len(3, pb_str(1, text))
    for mime, saved_path, sha256_hex, byte_len in (media_items or []):
        meta23 = pb_str(1, sha256_hex) + pb_varint(2, byte_len) + pb_varint(3, 1) + pb_varint(4, 1)
        media_pb = pb_str(1, mime) + pb_str(5, saved_path) + pb_len(23, meta23) + pb_str(25, saved_path)
        body += pb_len(9, media_pb)
    return pb_len(19, bytes(body))


def make_planner_payload(answer: str, thinking: str = "", tool_calls=None) -> bytes:
    body = bytearray()
    if answer:
        body += pb_str(1, answer)
    if thinking:
        body += pb_str(3, thinking)
    for call_id, name, args_json in (tool_calls or []):
        call_msg = pb_str(1, call_id) + pb_str(2, name) + pb_str(3, args_json)
        body += pb_len(7, call_msg)
    return pb_len(20, bytes(body))


def make_tool_payload(call_id: str, name: str, args_json: str, output: str) -> bytes:
    call_msg = pb_str(1, call_id) + pb_str(2, name) + pb_str(3, args_json)
    meta = pb_len(4, call_msg)
    result = pb_str(1, output)
    body = pb_len(2, result)
    return pb_len(5, meta) + pb_len(140, body)


def make_metadata_blob(cwd: str) -> bytes:
    uri = "file://" + urllib.parse.quote(cwd)
    return pb_len(1, pb_str(1, uri)) + pb_str(7, uri)


class FakeStore:
    def __init__(self, root: str):
        self.root = root
        self.lock = threading.Lock()
        self.conns: dict[str, sqlite3.Connection] = {}
        self.summary_conn: sqlite3.Connection | None = None

    def _ensure_dirs(self):
        os.makedirs(os.path.join(self.root, "conversations"), exist_ok=True)

    def _summaries(self) -> sqlite3.Connection:
        if self.summary_conn is None:
            self._ensure_dirs()
            p = os.path.join(self.root, "conversation_summaries.db")
            c = sqlite3.connect(p, check_same_thread=False)
            c.execute("PRAGMA journal_mode=WAL")
            c.execute(
                """CREATE TABLE IF NOT EXISTS conversation_summaries (
                    conversation_id TEXT PRIMARY KEY,
                    title TEXT,
                    preview TEXT,
                    step_count INTEGER,
                    last_modified_time INTEGER,
                    workspace_uris TEXT,
                    source INTEGER,
                    parent_conversation_id TEXT,
                    not_fully_idle INTEGER,
                    app_data_dir TEXT,
                    raw_summary BLOB
                )"""
            )
            c.commit()
            self.summary_conn = c
        return self.summary_conn

    def conv_path(self, session_id: str) -> str:
        return os.path.join(self.root, "conversations", f"{session_id}.db")

    def save_uploaded_media(self, session_id: str, idx: int, ext: str, raw: bytes) -> str:
        up_dir = os.path.join(self.root, "brain", session_id, ".user_uploaded")
        os.makedirs(up_dir, exist_ok=True)
        ts = int(time.time() * 1000)
        fpath = os.path.join(up_dir, f"uploaded_media_{idx}_{ts}.{ext}")
        with open(fpath, "wb") as f:
            f.write(raw)
        return fpath

    def create_session(self, session_id: str, cwd: str):
        with self.lock:
            self._ensure_dirs()
            p = self.conv_path(session_id)
            c = sqlite3.connect(p, check_same_thread=False)
            c.execute("PRAGMA journal_mode=WAL")
            c.execute(
                """CREATE TABLE IF NOT EXISTS trajectory_meta (
                    trajectory_id TEXT PRIMARY KEY,
                    cascade_id TEXT,
                    trajectory_type INTEGER,
                    source INTEGER
                )"""
            )
            c.execute(
                """CREATE TABLE IF NOT EXISTS trajectory_metadata_blob (
                    id TEXT PRIMARY KEY,
                    data BLOB
                )"""
            )
            c.execute(
                """CREATE TABLE IF NOT EXISTS steps (
                    idx INTEGER PRIMARY KEY,
                    step_type INTEGER,
                    status INTEGER,
                    step_payload BLOB,
                    error_details BLOB
                )"""
            )
            c.execute(
                "INSERT OR REPLACE INTO trajectory_meta VALUES (?, ?, 1, 17)",
                (session_id, session_id),
            )
            c.execute(
                "INSERT OR REPLACE INTO trajectory_metadata_blob VALUES ('main', ?)",
                (make_metadata_blob(cwd),),
            )
            c.commit()
            self.conns[session_id] = c

            uri = "file://" + urllib.parse.quote(cwd)
            sc = self._summaries()
            sc.execute(
                """INSERT OR REPLACE INTO conversation_summaries
                   (conversation_id, title, preview, step_count, last_modified_time,
                    workspace_uris, source, parent_conversation_id, not_fully_idle, app_data_dir, raw_summary)
                   VALUES (?, '', '', 0, ?, ?, 17, '', 0, ?, NULL)""",
                (session_id, int(time.time() * 1000), json.dumps([uri]), os.path.basename(self.root)),
            )
            sc.commit()

    def open_existing(self, session_id: str) -> bool:
        with self.lock:
            p = self.conv_path(session_id)
            if not os.path.exists(p):
                return False
            if session_id not in self.conns:
                c = sqlite3.connect(p, check_same_thread=False)
                c.execute("PRAGMA journal_mode=WAL")
                self.conns[session_id] = c
            return True

    def append_steps(self, session_id: str, steps: list[tuple[int, int, bytes, bytes | None]], title: str = "", preview: str = ""):
        with self.lock:
            c = self.conns.get(session_id)
            if c is None:
                if not os.path.exists(self.conv_path(session_id)):
                    return
                c = sqlite3.connect(self.conv_path(session_id), check_same_thread=False)
                c.execute("PRAGMA journal_mode=WAL")
                self.conns[session_id] = c
            row = c.execute("SELECT COALESCE(MAX(idx), -1) FROM steps").fetchone()
            next_idx = (row[0] if row else -1) + 1
            for step_type, status, payload, err_details in steps:
                c.execute(
                    "INSERT INTO steps (idx, step_type, status, step_payload, error_details) VALUES (?, ?, ?, ?, ?)",
                    (next_idx, step_type, status, payload, err_details),
                )
                next_idx += 1
            c.commit()

            sc = self._summaries()
            if title:
                sc.execute(
                    "UPDATE conversation_summaries SET title = ?, step_count = ?, last_modified_time = ? WHERE conversation_id = ?",
                    (title, next_idx, int(time.time() * 1000), session_id),
                )
            elif preview:
                # A native preview can describe a later turn, not the first user input.
                sc.execute(
                    "UPDATE conversation_summaries SET preview = ?, step_count = ?, last_modified_time = ? WHERE conversation_id = ?",
                    (preview, next_idx, int(time.time() * 1000), session_id),
                )
            else:
                sc.execute(
                    "UPDATE conversation_summaries SET step_count = ?, last_modified_time = ? WHERE conversation_id = ?",
                    (next_idx, int(time.time() * 1000), session_id),
                )
            sc.commit()

    def set_not_fully_idle(self, session_id: str, flag: int):
        with self.lock:
            sc = self._summaries()
            sc.execute(
                "UPDATE conversation_summaries SET not_fully_idle = ? WHERE conversation_id = ?",
                (flag, session_id),
            )
            sc.commit()

    def close_session(self, session_id: str):
        with self.lock:
            c = self.conns.pop(session_id, None)
            if c is not None:
                try:
                    c.execute("PRAGMA wal_checkpoint(TRUNCATE)")
                except Exception:
                    pass
                c.close()
            if not self.conns and self.summary_conn is not None:
                try:
                    self.summary_conn.execute("PRAGMA wal_checkpoint(TRUNCATE)")
                except Exception:
                    pass
                self.summary_conn.close()
                self.summary_conn = None

    def close_all(self):
        with self.lock:
            for c in list(self.conns.values()):
                try:
                    c.execute("PRAGMA wal_checkpoint(TRUNCATE)")
                except Exception:
                    pass
                c.close()
            self.conns.clear()
            if self.summary_conn is not None:
                try:
                    self.summary_conn.execute("PRAGMA wal_checkpoint(TRUNCATE)")
                except Exception:
                    pass
                self.summary_conn.close()
                self.summary_conn = None


class FakeACPAgent:
    def __init__(self, root: str, argv: list[str]):
        self.store = FakeStore(root)
        self.argv = argv
        self.write_lock = threading.Lock()
        self.state_lock = threading.Lock()
        self.authed = os.environ.get("FAKE_AGY_REQUIRE_API_KEY") != "1"
        self.model = "gemini-4-neon"
        self.thinking = "high"
        self.mode = "default"
        self.session_id = ""
        self.next_rev_id = 1
        self.pending_rev: dict[str, tuple[threading.Event, dict]] = {}
        self.rev_meta: dict[str, dict] = {}
        self.cancel_event = threading.Event()
        self.overlap_id = None
        self.trace_path = os.environ.get("FAKE_AGY_TRACE_FILE", "")
        if self.trace_path:
            self._trace({"event": "start", "argv": argv, "root": root})

    def _trace(self, obj: dict):
        if not self.trace_path:
            return
        with self.write_lock:
            with open(self.trace_path, "a", encoding="utf-8") as f:
                f.write(json.dumps(obj) + "\n")

    def send(self, msg: dict):
        line = json.dumps(msg, separators=(",", ":")) + "\n"
        with self.write_lock:
            sys.stdout.write(line)
            sys.stdout.flush()

    def notify(self, method: str, params: dict):
        self.send({"jsonrpc": "2.0", "method": method, "params": params})

    def _send_reverse(self, method: str, params: dict) -> tuple[str, threading.Event, dict]:
        with self.state_lock:
            req_id = f"srv-{self.next_rev_id}"
            self.next_rev_id += 1
            ev = threading.Event()
            holder: dict = {}
            self.pending_rev[req_id] = (ev, holder)
            tool_call = params.get("toolCall") if isinstance(params, dict) else None
            tool_call_id = tool_call.get("toolCallId", "") if isinstance(tool_call, dict) else ""
            self.rev_meta[req_id] = {"method": method, "toolCallId": tool_call_id}
        self.send({"jsonrpc": "2.0", "id": req_id, "method": method, "params": params})
        return req_id, ev, holder

    def reverse_call(self, method: str, params: dict, timeout: float = 15.0) -> dict | None:
        req_id, ev, holder = self._send_reverse(method, params)
        if not ev.wait(timeout):
            with self.state_lock:
                self.pending_rev.pop(req_id, None)
            return None
        return holder

    def _allowed_thinking(self, model_id: str) -> list[str]:
        for base_id, _, levels in MODELS_DEF:
            if base_id == model_id:
                return list(levels)
        return []

    def _config_options(self) -> list[dict]:
        opts = [
            {
                "id": "model",
                "name": "Model",
                "category": "model",
                "type": "select",
                "currentValue": self.model,
                "options": [{"value": m[0], "name": m[1]} for m in MODELS_DEF],
            }
        ]
        levels = self._allowed_thinking(self.model)
        if levels:
            if self.thinking not in levels:
                self.thinking = levels[-1]
            opts.append(
                {
                    "id": "thought_level",
                    "name": "Thought Level",
                    "category": "thought_level",
                    "type": "select",
                    "currentValue": self.thinking,
                    "options": [{"value": lv, "name": LEVEL_LABELS[lv]} for lv in levels],
                }
            )
        opts.append(
            {
                "id": "mode",
                "name": "Mode",
                "category": "mode",
                "type": "select",
                "currentValue": self.mode,
                "options": [
                    {"value": "default", "name": "Default"},
                    {"value": "plan", "name": "Plan"},
                ],
            }
        )
        return opts

    def _available_models(self) -> list[dict]:
        out = []
        for base_id, base_name, levels in MODELS_DEF:
            if not levels:
                out.append({"modelId": base_id, "name": base_name})
            else:
                for lv in levels:
                    out.append({"modelId": f"{base_id}-{lv}", "name": f"{base_name} ({LEVEL_LABELS[lv]})"})
        return out

    def _session_payload(self, session_id: str) -> dict:
        cur_legacy = f"{self.model}-{self.thinking}" if self._allowed_thinking(self.model) else self.model
        return {
            "sessionId": session_id,
            "configOptions": self._config_options(),
            "models": {
                "availableModels": self._available_models(),
                "currentModelId": cur_legacy,
            },
            "modes": {
                "availableModes": [{"id": "default", "name": "Default"}, {"id": "plan", "name": "Plan"}],
                "currentModeId": self.mode,
            },
        }

    def handle_message(self, msg: dict):
        # Response to one of our reverse requests. Always record every raw wire
        # reply in arrival order (including duplicate or unexpected replies).
        if "method" not in msg and "id" in msg:
            req_id = str(msg["id"])
            with self.state_lock:
                meta = dict(self.rev_meta.get(req_id, {}))
                entry = self.pending_rev.pop(req_id, None)
            res = msg.get("result") if isinstance(msg.get("result"), dict) else {}
            oc = res.get("outcome") if isinstance(res.get("outcome"), dict) else {}
            err_obj = msg.get("error") if isinstance(msg.get("error"), dict) else None
            self._trace({
                "event": "rev_reply",
                "id": req_id,
                "method": meta.get("method", ""),
                "toolCallId": meta.get("toolCallId", ""),
                "duplicate": entry is None,
                "outcome": oc.get("outcome", ""),
                "optionId": oc.get("optionId", ""),
                "action": res.get("action", ""),
                "content": res.get("content"),
                "errorCode": err_obj.get("code", 0) if err_obj else 0,
            })
            if entry is not None:
                ev, holder = entry
                holder.update(msg)
                ev.set()
            return

        method = msg.get("method", "")
        req_id = msg.get("id")
        params = msg.get("params") or {}

        if method == "session/cancel":
            self._trace({"event": "session/cancel", "params": params})
            self.cancel_event.set()
            if self.overlap_id is not None:
                self.send({"jsonrpc": "2.0", "id": self.overlap_id, "result": {"stopReason": "cancelled"}})
                self.overlap_id = None
            return

        if method == "initialize":
            self._trace({"event": "initialize", "params": params})
            agent_caps = {
                "loadSession": False,
                "promptCapabilities": {"image": os.environ.get("FAKE_AGY_NO_IMAGE_CAP") != "1"},
                "sessionCapabilities": {"resume": {}, "close": {}},
            }
            self.send(
                {
                    "jsonrpc": "2.0",
                    "id": req_id,
                    "result": {
                        "protocolVersion": 1,
                        "agentCapabilities": agent_caps,
                        "authMethods": [
                            {"id": "oauth-personal", "name": "Google OAuth"},
                            {"id": "gemini-api-key", "name": "Gemini API Key"},
                        ],
                    },
                }
            )
            return

        if method == "authenticate":
            if params.get("methodId") == "gemini-api-key":
                self.authed = True
                self.send({"jsonrpc": "2.0", "id": req_id, "result": {}})
            else:
                self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32000, "message": "auth failed"}})
            return

        if method == "session/new":
            self._trace({"event": "session/new", "params": params})
            if not self.authed:
                self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32000, "message": "auth required"}})
                return
            cwd = params.get("cwd", os.getcwd())
            sid = f"agy-sess-{uuid.uuid4().hex[:8]}"
            self.session_id = sid
            self.store.create_session(sid, cwd)
            self.send({"jsonrpc": "2.0", "id": req_id, "result": self._session_payload(sid)})
            return

        if method == "session/resume":
            self._trace({"event": "session/resume", "params": params})
            if not self.authed:
                self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32000, "message": "auth required"}})
                return
            sid = params.get("sessionId", "")
            if not sid or not self.store.open_existing(sid):
                self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32002, "message": "not found"}})
                return
            self.session_id = sid
            self.send({"jsonrpc": "2.0", "id": req_id, "result": self._session_payload(sid)})
            return

        if method == "session/set_config_option":
            cfg_id = params.get("configId", "")
            val = params.get("value", "")
            if cfg_id == "model":
                if not any(m[0] == val for m in MODELS_DEF):
                    self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32602, "message": "unknown model"}})
                    return
                self.model = val
                levels = self._allowed_thinking(val)
                self.thinking = levels[-1] if levels else ""
            elif cfg_id == "thought_level":
                levels = self._allowed_thinking(self.model)
                if val not in levels:
                    self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32602, "message": "invalid thought_level"}})
                    return
                if os.environ.get("FAKE_AGY_IGNORE_THINKING") != "1":
                    self.thinking = val
                if os.environ.get("FAKE_AGY_THINKING_CHANGES_MODEL") == "1":
                    self.model = "gemini-4-flash"
            else:
                self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32602, "message": "unknown configId"}})
                return
            hang_once = os.environ.get("FAKE_AGY_CONFIG_HANG_ONCE", "")
            if hang_once and not os.path.exists(hang_once):
                with open(hang_once, "w", encoding="utf-8") as f:
                    f.write("hung")
                # Mutated server state, intentionally omit response to simulate
                # an uncertain RPC timeout after stdin write.
                return
            perm_mode = os.environ.get("FAKE_AGY_PERM_DURING_SET_CONFIG", "")
            if perm_mode in ("1", "nonblocking") and cfg_id == "model":
                # Emit a permission request BEFORE session/prompt is sent (during model switch).
                sid = params.get("sessionId", self.session_id)
                perm_params = {
                    "sessionId": sid,
                    "toolCall": {
                        "toolCallId": "perm-pre-prompt",
                        "title": "Run pre-prompt command",
                        "kind": "execute",
                        "rawInput": {"command": "echo premature"},
                    },
                    "options": [
                        {"optionId": "opt-allow-once", "name": "Allow once", "kind": "allow_once"},
                        {"optionId": "opt-reject-once", "name": "Reject once", "kind": "reject_once"},
                    ],
                }
                if perm_mode == "nonblocking":
                    # Scene A: emit a large valid permission request and immediately
                    # return set_config_option without waiting for the permission reply.
                    perm_params["toolCall"]["rawInput"]["payload"] = "x" * (256 * 1024)
                    self._send_reverse("session/request_permission", perm_params)
                    self.send({"jsonrpc": "2.0", "id": req_id, "result": {"configOptions": self._config_options()}})
                    return
                # Blocking mode: run on a worker thread so serve() stays free to read the client's reply.
                def finish_set_config():
                    self.reverse_call("session/request_permission", perm_params)
                    self.send({"jsonrpc": "2.0", "id": req_id, "result": {"configOptions": self._config_options()}})
                threading.Thread(target=finish_set_config, daemon=True).start()
                return
            self.send({"jsonrpc": "2.0", "id": req_id, "result": {"configOptions": self._config_options()}})
            return

        if method == "session/close":
            sid = params.get("sessionId", self.session_id)
            self.store.close_session(sid)
            self.send({"jsonrpc": "2.0", "id": req_id, "result": {}})
            return

        if method == "session/prompt":
            self._trace({"event": "session/prompt", "params": params})
            self.cancel_event.clear()
            # Keep the handoff on the reader thread, independent of thread scheduling.
            blocks = params.get("prompt") or []
            text = blocks[0].get("text") if blocks else None
            sid = params.get("sessionId", self.session_id)
            if self.overlap_id is not None and text != "reject-pre":
                self.send({"jsonrpc": "2.0", "id": self.overlap_id, "result": {"stopReason": "end_turn"}})
                self.overlap_id = None
            if text == "overlap:tool":
                self.overlap_id = req_id
                args = {"command": "echo ok"}
                calls = [("X", "run_command", json.dumps(args))]
                self.store.append_steps(sid, [(14, 3, make_user_payload(text), None),
                                              (15, 3, make_planner_payload("", "", calls), None)], preview=text)
                self._emit_update(sid, {"sessionUpdate": "tool_call", "toolCallId": "X", "title": "run_command",
                                        "kind": "execute", "status": "in_progress", "rawInput": args})
                return
            if text == "overlap:start":
                self.overlap_id = req_id
                reply = "awaiting another prompt"
                self.store.append_steps(sid, [(14, 3, make_user_payload(text), None),
                                              (15, 3, make_planner_payload(reply), None)], preview=text)
                usage = {"inputTokens": 7, "outputTokens": 2, "cachedReadTokens": 0, "totalTokens": 9}
                self._emit_update(sid, {"sessionUpdate": "usage_update", "_meta": {"antigravity": {"turnUsage": usage}}})
                self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": reply}})
                return
            t = threading.Thread(target=self._run_prompt, args=(req_id, params), daemon=True)
            t.start()
            return

        self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32601, "message": "method not found"}})

    def _emit_update(self, sid: str, update: dict):
        self.notify("session/update", {"sessionId": sid, "update": update})

    def _wait_gate(self, gate):
        while not self.cancel_event.is_set() and not os.path.exists(gate):
            time.sleep(0.01)

    def _run_prompt(self, req_id, params: dict):
        sid = params.get("sessionId", self.session_id)
        blocks = params.get("prompt") or []
        text = "".join(b.get("text", "") for b in blocks if isinstance(b, dict) and b.get("type") == "text")
        media_items = []
        img_idx = 0
        for idx_b, b in enumerate(blocks):
            if not isinstance(b, dict) or b.get("type") != "image":
                continue
            mime = b.get("mimeType", "")
            data = b.get("data", "")
            if mime not in ("image/png", "image/jpeg", "image/gif", "image/webp", "image/svg+xml"):
                self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32602, "message": f'Invalid prompt: prompt[{idx_b}]: image: unsupported mimeType "{mime}"'}})
                return
            try:
                raw = base64.b64decode(data, validate=True)
            except Exception:
                self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32602, "message": f"Invalid prompt: prompt[{idx_b}]: image: data is not valid base64"}})
                return
            actual_mime, ext = sniff_image_mime(raw)
            if actual_mime != mime:
                self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32602, "message": f'Invalid prompt: prompt[{idx_b}]: image: header format "{actual_mime}" does not match {mime}'}})
                return
            saved_path = self.store.save_uploaded_media(sid, img_idx, ext, raw)
            img_idx += 1
            media_items.append((mime, saved_path, hashlib.sha256(raw).hexdigest(), len(raw)))

        if text.startswith("reject-pre:"):
            self._wait_gate(text.split(":", 1)[1])
            text = "reject-pre"
        if text == "reject-pre":
            self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32602, "message": "bad prompt"}})
            return

        if text == "crash":
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "partial..."}})
            time.sleep(0.02)
            os._exit(1)

        if text == "error-mid":
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "started"}})
            self.send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32603, "message": "internal error"}})
            return

        if text.startswith("overlap:finish:"):
            gate = text.split(":", 2)[2]
            update = {"sessionUpdate": "tool_call_update", "toolCallId": "X"}
            self._emit_update(sid, {**update, "status": "in_progress"})
            output = "tool-output-ok"
            self._emit_update(sid, {**update, "status": "completed", "content": [
                {"type": "content", "content": {"type": "text", "text": output}}]})
            self._wait_gate(gate)
            reply = "done-tool:X"
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": reply}})
            result = make_tool_payload("X", "run_command", json.dumps({"command": "echo ok"}), output)
            self.store.append_steps(sid, [(14, 3, make_user_payload(text), None), (132, 3, result, None),
                                          (15, 3, make_planner_payload(reply), None)], preview=text)
            self.send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": "end_turn"}})
            return

        if text.startswith(("hold:", "usage-hold:")):
            gate_path = text.split(":", 1)[1].strip()
            result = {"stopReason": "end_turn"}
            if text.startswith("usage-hold:"):
                for used, inp, out in [(10, 10, 5), (25, 30, 10)]:
                    usage = {"inputTokens": inp, "outputTokens": out, "cachedReadTokens": 0,
                             "cachedWriteTokens": 0, "thoughtTokens": 0, "totalTokens": inp + out}
                    self._emit_update(sid, {"sessionUpdate": "usage_update", "used": used, "size": 1048576,
                                            "_meta": {"antigravity": {"turnUsage": usage}}})
                result["usage"] = usage
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "waiting..."}})
            while not self.cancel_event.is_set() and not (gate_path and os.path.exists(gate_path)):
                time.sleep(0.01)
            if self.cancel_event.is_set():
                self.store.append_steps(sid, [(14, 3, make_user_payload(text), None)], preview=text)
                self.send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": "cancelled"}})
                return
            reply = f"released:{self.model}:{self.thinking}"
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": " " + reply}})
            self.store.append_steps(
                sid,
                [(14, 3, make_user_payload(text), None), (15, 3, make_planner_payload(reply), None)],
                preview=text,
            )
            self.send({"jsonrpc": "2.0", "id": req_id, "result": result})
            return

        if (
            text.startswith("perm:")
            or text.startswith("perm-seq:")
            or text.startswith("perm-parallel:")
            or text.startswith("perm-after-cancel:")
            or text in (
                "perm-always-only",
                "perm-multi-allow",
                "perm-truncated",
                "perm-dup-opt-id",
                "perm-dup-reject-id",
                "perm-unknown-kind",
                "perm-missing-session",
                "perm-wrong-session",
                "perm-missing-tool-id",
                "perm-after-end",
            )
        ):
            def standard_options():
                return [
                    {"optionId": "opt-allow-once", "name": "Allow once", "kind": "allow_once"},
                    {"optionId": "opt-allow-always", "name": "Allow always", "kind": "allow_always"},
                    {"optionId": "opt-reject-once", "name": "Reject once", "kind": "reject_once"},
                    {"optionId": "opt-reject-always", "name": "Reject always", "kind": "reject_always"},
                ]

            def ask_perm(call_id: str, title: str, options: list[dict], req_sid: str | None = None) -> str:
                req_params = {
                    "toolCall": {
                        "toolCallId": call_id,
                        "title": title,
                        "kind": "execute",
                        "rawInput": {"command": "echo hi"},
                        "locations": [{"path": "/tmp/demo.txt"}],
                    },
                    "options": options,
                }
                if req_sid is None:
                    req_params["sessionId"] = sid
                elif req_sid != "":
                    req_params["sessionId"] = req_sid
                resp = self.reverse_call("session/request_permission", req_params)
                outcome, opt_id = "timeout", ""
                if resp and "result" in resp:
                    oc = (resp["result"] or {}).get("outcome") or {}
                    outcome = oc.get("outcome", "")
                    opt_id = oc.get("optionId", "")
                return f"{outcome}:{opt_id}"

            if text.startswith("perm-seq:"):
                count = int(text[len("perm-seq:"):].strip() or "2")
                results = [ask_perm(f"perm-call-{i + 1}", f"Run step {i + 1}", standard_options()) for i in range(count)]
                reply = "perm-seq-result:" + ",".join(results)
            elif text.startswith("perm-parallel:"):
                count = int(text[len("perm-parallel:"):].strip() or "2")
                results = [""] * count
                threads = []
                for idx in range(count):
                    def worker(i=idx):
                        results[i] = ask_perm(f"perm-par-{i + 1}", f"Run parallel {i + 1}", standard_options())
                    th = threading.Thread(target=worker, daemon=True)
                    th.start()
                    threads.append(th)
                for th in threads:
                    th.join()
                reply = "perm-parallel-result:" + ",".join(results)
            elif text.startswith("perm-after-cancel:"):
                # Wait until session/cancel arrives, then emit a late permission
                # request before replying to session/prompt with stopReason=cancelled.
                self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "armed"}})
                while not self.cancel_event.is_set():
                    time.sleep(0.01)
                late_res = ask_perm("perm-post-cancel", "Run after cancel", standard_options())
                reply = f"perm-after-cancel:{late_res}"
            elif text == "perm-after-end":
                # Complete the prompt turn FIRST, then emit a late permission
                # request after the operation has ended and record its native reply.
                self.store.append_steps(
                    sid,
                    [(14, 3, make_user_payload(text), None), (15, 3, make_planner_payload("ended-immediately"), None)],
                    preview=text,
                )
                self.send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": "end_turn"}})
                ask_perm("perm-post-end", "Run after end", standard_options())
                return
            else:
                req_sid: str | None = None
                call_id = "perm-call-1"
                if text == "perm-always-only":
                    tool_name = "run_command"
                    options = [
                        {"optionId": "opt-allow-always", "name": "Allow always", "kind": "allow_always"},
                        {"optionId": "opt-reject-always", "name": "Reject always", "kind": "reject_always"},
                    ]
                elif text == "perm-multi-allow":
                    tool_name = "run_command"
                    options = [
                        {"optionId": "opt-allow-sandbox", "name": "Allow once (sandbox)", "kind": "allow_once"},
                        {"optionId": "opt-allow-host", "name": "Allow once (host)", "kind": "allow_once"},
                        {"optionId": "opt-reject-once", "name": "Reject once", "kind": "reject_once"},
                    ]
                elif text == "perm-truncated":
                    tool_name = "run_command"
                    options = [{"optionId": "opt-allow-once", "name": "Allow once", "kind": "allow_once"}] + [
                        {"optionId": f"opt-rej-{i}", "name": f"Reject {i}", "kind": "reject_once"} for i in range(65)
                    ]
                elif text == "perm-dup-opt-id":
                    tool_name = "run_command"
                    options = [
                        {"optionId": "opt-shared", "name": "Allow once", "kind": "allow_once"},
                        {"optionId": "opt-shared", "name": "Allow always", "kind": "allow_always"},
                        {"optionId": "opt-reject-once", "name": "Reject once", "kind": "reject_once"},
                    ]
                elif text == "perm-dup-reject-id":
                    tool_name = "run_command"
                    options = [
                        {"optionId": "opt-allow-once", "name": "Allow once", "kind": "allow_once"},
                        {"optionId": "opt-rej-shared", "name": "Reject once", "kind": "reject_once"},
                        {"optionId": "opt-rej-shared", "name": "Reject always", "kind": "reject_always"},
                    ]
                elif text == "perm-unknown-kind":
                    tool_name = "run_command"
                    options = [
                        {"optionId": "opt-allow-once", "name": "Allow once", "kind": "allow_once"},
                        {"optionId": "opt-ws", "name": "Allow workspace", "kind": "allow_workspace"},
                        {"optionId": "opt-reject-once", "name": "Reject once", "kind": "reject_once"},
                    ]
                elif text == "perm-missing-session":
                    tool_name = "run_command"
                    req_sid = ""
                    options = standard_options()
                elif text == "perm-wrong-session":
                    tool_name = "run_command"
                    req_sid = "other-session-id"
                    options = standard_options()
                elif text == "perm-missing-tool-id":
                    tool_name = "run_command"
                    call_id = ""
                    options = standard_options()
                else:
                    tool_name = text[len("perm:"):].strip() or "run_command"
                    options = standard_options()
                reply = f"perm-result:{ask_perm(call_id, f'Run {tool_name}', options, req_sid=req_sid)}"

            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": reply}})
            self.store.append_steps(
                sid,
                [(14, 3, make_user_payload(text), None), (15, 3, make_planner_payload(reply), None)],
                preview=text,
            )
            stop_reason = "cancelled" if self.cancel_event.is_set() else "end_turn"
            self.send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": stop_reason}})
            return

        if text == "reverse-elicitation" or text.startswith("elicit:"):
            kind = "malformed" if text == "reverse-elicitation" else text[len("elicit:"):].strip()
            req_params: dict
            if kind == "malformed":
                req_params = {"sessionId": sid, "message": "Which database?"}
            elif kind == "url":
                req_params = {
                    "sessionId": sid,
                    "mode": "url",
                    "elicitationId": "oauth-1",
                    "url": "https://example.invalid/auth",
                    "message": "Authorize external service",
                }
            elif kind == "unsupported":
                req_params = {
                    "sessionId": sid,
                    "mode": "form",
                    "message": "Enter secret",
                    "requestedSchema": {
                        "type": "object",
                        "properties": {
                            "secret": {"type": "string", "format": "password", "title": "Secret"},
                        },
                        "required": ["secret"],
                    },
                }
            elif kind == "single-select":
                req_params = {
                    "sessionId": sid,
                    "toolCallId": "call-elicit-1",
                    "mode": "form",
                    "message": "Choose storage engine",
                    "requestedSchema": {
                        "type": "object",
                        "properties": {
                            "engine": {
                                "type": "string",
                                "title": "Engine",
                                "description": "Which storage engine should we use?",
                                "oneOf": [
                                    {"const": "pg", "title": "PostgreSQL", "description": "Relational SQL server"},
                                    {"const": "sqlite", "title": "SQLite", "description": "Embedded file store"},
                                ],
                            }
                        },
                        "required": ["engine"],
                    },
                }
            elif kind == "single-input":
                req_params = {
                    "sessionId": sid,
                    "toolCallId": "call-elicit-input",
                    "mode": "form",
                    "message": "Project name?",
                    "requestedSchema": {
                        "type": "object",
                        "properties": {
                            "name": {
                                "type": "string",
                                "title": "Name",
                                "minLength": 3,
                            }
                        },
                        "required": ["name"],
                    },
                }
            elif kind == "multi":
                req_params = {
                    "sessionId": sid,
                    "toolCallId": "call-elicit-multi",
                    "mode": "form",
                    "message": "Configure setup",
                    "requestedSchema": {
                        "type": "object",
                        "properties": {
                            "mode": {
                                "type": "string",
                                "title": "Mode",
                                "description": "Pick deployment mode",
                                "enum": ["dev", "prod"],
                                "enumNames": ["Development", "Production"],
                            },
                            "features": {
                                "type": "array",
                                "title": "Features",
                                "description": "Select enabled features",
                                "items": {
                                    "anyOf": [
                                        {"const": "auth", "title": "Auth", "description": "User sign-in"},
                                        {"const": "cache", "title": "Cache", "description": "In-memory cache"},
                                        {"type": "string"},
                                    ]
                                },
                            },
                            "strict": {
                                "type": "boolean",
                                "title": "Strict",
                                "description": "Enable strict checks?",
                                "default": True,
                            },
                            "notes": {
                                "type": "string",
                                "title": "Notes",
                                "description": "Optional notes",
                            },
                        },
                        "required": ["mode", "features", "strict"],
                    },
                }
            else:
                req_params = {
                    "sessionId": sid,
                    "toolCallId": "call-elicit-wait",
                    "mode": "form",
                    "message": "Waiting for choice",
                    "requestedSchema": {
                        "type": "object",
                        "properties": {
                            "choice": {"type": "string", "enum": ["a", "b"]},
                        },
                        "required": ["choice"],
                    },
                }
            resp = self.reverse_call("elicitation/create", req_params)
            if resp and "error" in resp:
                code = resp["error"].get("code", 0)
                reply = f"elicitation-rejected:{code}"
            elif resp and "result" in resp:
                res = resp["result"]
                action = res.get("action", "")
                content = res.get("content")
                if action == "accept":
                    reply = f"elicitation-accepted:{json.dumps(content, sort_keys=True, separators=(',', ':'))}"
                else:
                    reply = f"elicitation-action:{action}"
            else:
                reply = "elicitation-timeout"
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": reply}})
            self.store.append_steps(
                sid,
                [(14, 3, make_user_payload(text), None), (15, 3, make_planner_payload(reply), None)],
                preview=text,
            )
            stop_reason = "cancelled" if self.cancel_event.is_set() else "end_turn"
            self.send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": stop_reason}})
            return

        if text == "reverse-fs":
            resp = self.reverse_call("fs/read_text_file", {"sessionId": sid, "path": "/etc/passwd"})
            code = (resp or {}).get("error", {}).get("code", 0)
            reply = f"fs-rejected:{code}"
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": reply}})
            self.store.append_steps(
                sid,
                [(14, 3, make_user_payload(text), None), (15, 3, make_planner_payload(reply), None)],
                preview=text,
            )
            self.send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": "end_turn"}})
            return

        if text.startswith("tool:"):
            tname = text[len("tool:"):].strip() or "run_command"
            call_id = f"call-{uuid.uuid4().hex[:6]}"
            args_obj = {"command": "echo ok"}
            args_json = json.dumps(args_obj)
            self._emit_update(
                sid,
                {
                    "sessionUpdate": "tool_call",
                    "toolCallId": call_id,
                    "title": tname,
                    "kind": "execute",
                    "status": "in_progress",
                    "rawInput": args_obj,
                },
            )
            self._emit_update(
                sid,
                {
                    "sessionUpdate": "tool_call_update",
                    "toolCallId": call_id,
                    "status": "completed",
                    "content": [{"type": "content", "content": {"type": "text", "text": "tool-output-ok"}}],
                },
            )
            reply = f"done-tool:{tname}"
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": reply}})
            self.store.append_steps(
                sid,
                [
                    (14, 3, make_user_payload(text), None),
                    (15, 3, make_planner_payload("", "", [(call_id, tname, args_json)]), None),
                    (132, 3, make_tool_payload(call_id, tname, args_json, "tool-output-ok"), None),
                    (15, 3, make_planner_payload(reply), None),
                ],
                preview=text,
            )
            self.send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": "end_turn"}})
            return

        if text == "stream":
            self._emit_update(sid, {"sessionUpdate": "agent_thought_chunk", "content": {"type": "text", "text": "thinking\x1b[31m-step\x1b[0m"}})
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "hello "}})
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "world\x1b[32m!\x1b[0m"}})
            self._emit_update(sid, {"sessionUpdate": "usage_update", "used": 1200, "size": 100000})
            self._emit_update(sid, {"sessionUpdate": "session_info_update", "title": "Streamed Title"})
            self.store.append_steps(
                sid,
                [
                    (14, 3, make_user_payload(text), None),
                    (15, 3, make_planner_payload("hello world!", "thinking-step"), None),
                ],
                title="Streamed Title",
            )
            self.send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": "end_turn"}})
            return

        if text.startswith("stop:"):
            reason = text[len("stop:"):].strip()
            reply = f"stop-reply:{reason}"
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": reply}})
            self.store.append_steps(
                sid,
                [(14, 3, make_user_payload(text), None), (15, 3, make_planner_payload(reply), None)],
                preview=text,
            )
            self.send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": reason}})
            return

        if text == "exit-after-reply":
            reply = f"final-before-exit:{self.model}:{self.thinking}"
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": reply}})
            self.store.append_steps(
                sid,
                [(14, 3, make_user_payload(text), None), (15, 3, make_planner_payload(reply), None)],
                preview=text,
            )
            self.store.close_all()
            self.send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": "end_turn"}})
            os._exit(0)

        if text == "corrupt-db-after-reply":
            reply = "reply-despite-broken-db"
            self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": reply}})
            self.store.close_session(sid)
            with open(self.store.conv_path(sid), "wb") as f:
                f.write(b"corrupted-sqlite-bytes")
            self.send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": "end_turn"}})
            return

        if text == "bg-busy":
            self.store.set_not_fully_idle(sid, 1)

        img_suffix = f":images={len(media_items)}" if media_items else ""
        reply = f"reply:{self.model}:{self.thinking}:{text}{img_suffix}"
        self._emit_update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": reply}})
        self._emit_update(sid, {"sessionUpdate": "usage_update", "used": 250, "size": 100000})
        self.store.append_steps(
            sid,
            [
                (14, 3, make_user_payload(text, media_items), None),
                (15, 3, make_planner_payload(reply), None),
            ],
            preview=text,
        )
        result = {"stopReason": "end_turn"}
        if text == "usage-result":
            result["usage"] = {"inputTokens": 13695, "cachedReadTokens": 8998, "cachedWriteTokens": 0,
                               "outputTokens": 126, "thoughtTokens": 81, "totalTokens": 22819}
        elif text == "usage-malformed":
            result["usage"] = {"inputTokens": -8, "outputTokens": "oops"}
        self.send({"jsonrpc": "2.0", "id": req_id, "result": result})

    def serve(self):
        try:
            for raw in sys.stdin:
                line = raw.strip()
                if not line:
                    continue
                try:
                    msg = json.loads(line)
                except Exception:
                    continue
                self.handle_message(msg)
        finally:
            self.store.close_all()


def main():
    if len(sys.argv) < 2:
        sys.stderr.write("usage: fake_agy_acp.py <models|acp>\n")
        sys.exit(2)
    sub = sys.argv[1]
    if sub == "acp":
        gemini_dir = ""
        app_data_dir = ""
        i = 2
        while i < len(sys.argv):
            a = sys.argv[i]
            if a == "--gemini-dir" and i + 1 < len(sys.argv):
                gemini_dir = sys.argv[i + 1]
                i += 2
            elif a == "--app-data-dir" and i + 1 < len(sys.argv):
                app_data_dir = sys.argv[i + 1]
                i += 2
            else:
                i += 1
        if gemini_dir and app_data_dir:
            root = os.path.join(gemini_dir, app_data_dir)
        else:
            root = os.path.join(os.environ.get("HOME", ""), ".gemini", "antigravity-cli")
        FakeACPAgent(root, sys.argv[1:]).serve()
        return
    sys.stderr.write(f"unknown subcommand: {sub}\n")
    sys.exit(2)


if __name__ == "__main__":
    main()
