#!/usr/bin/env python3
"""Deterministic offline ACP v1 peer for internal/daemon/backend/agy tests.

Separates verified agy 1.6.2 (E0-E6) behaviors from opt-in simulated capabilities
(enabled only when fixture.json sets simulated* flags). Never accesses personal
credentials, real models, or paths outside /tmp/mogu-e2e.*.
"""

import json
import os
from pathlib import Path
import re
import signal
import sys
import threading
import uuid

ALLOWED_FLAGS = {"--disable-telemetry", "--sandbox", "--process-per-session"}
ALLOWED_VALUE_FLAGS = {"--agent"}


def verify_sandbox() -> Path:
    home = Path.home().resolve(strict=True)
    root = next(
        (
            d
            for d in [home, *home.parents]
            if d.parent == Path("/tmp") and re.fullmatch(r"mogu-e2e\.[\w-]+", d.name)
        ),
        None,
    )
    if root is None:
        sys.exit(2)
    cwd = Path.cwd().resolve(strict=True)
    if not (home.is_relative_to(root) and cwd.is_relative_to(root)):
        sys.exit(2)
    for var in ("MOGU_STATE_DIR", "PI_CODING_AGENT_DIR", "CODEX_HOME"):
        val = os.environ.get(var)
        if val:
            p = Path(val).resolve()
            if not p.is_relative_to(root):
                sys.exit(2)
    args = sys.argv[1:]
    if not args or args[0] != "acp":
        sys.exit(2)
    i = 1
    while i < len(args):
        arg = args[i]
        name, eq, val = arg.partition("=")
        if name in ALLOWED_FLAGS and not eq:
            i += 1
            continue
        if name in ALLOWED_VALUE_FLAGS:
            if not eq:
                i += 1
                if i >= len(args) or not args[i]:
                    sys.exit(2)
            elif not val:
                sys.exit(2)
            i += 1
            continue
        sys.exit(2)
    return home


HOME = verify_sandbox()
os.umask(0o077)
CLI_DIR = HOME / ".gemini" / "antigravity-cli"
CONV_DIR = CLI_DIR / "conversations"
CONV_DIR.mkdir(parents=True, exist_ok=True)
CONFIG_PATH = CLI_DIR / "fixture.json"
JOURNAL_PATH = CLI_DIR / "fixture-counts.jsonl"
AUTH_PATH = CLI_DIR / "auth.json"
SETTINGS_PATH = CLI_DIR / "settings.json"

DEFAULT_MODELS = [
    {
        "id": "gemini-4-neon",
        "name": "Gemini Neon",
        "thinking": ["low", "medium", "high", "xhigh"],
        "defaultThinking": "high",
    },
    {
        "id": "gemini-3.1-pro",
        "name": "Gemini 3.1 Pro",
        "thinking": ["low", "high"],
        "defaultThinking": "high",
    },
    {
        "id": "gemini-pro-orchestrator",
        "name": "Orchestrator",
        "thinking": [],
        "defaultThinking": "",
    },
]

DEFAULT_MODES = [
    {"value": "default", "name": "Default"},
    {"value": "accept-edits", "name": "Accept edits"},
    {"value": "plan", "name": "Plan"},
]

out_lock = threading.Lock()
state_lock = threading.Lock()
cond = threading.Condition(state_lock)

initialized = False
client_caps = {}
active_sessions = {}
pending_prompts = {}
reverse_waiters = {}
cancelled_reverse_keys = set()
held_calls = []
next_reverse_id = 100


def load_cfg() -> dict:
    if CONFIG_PATH.is_symlink():
        raise ValueError("symlinked fixture.json")
    if not CONFIG_PATH.exists():
        return {}
    return json.loads(CONFIG_PATH.read_text(encoding="utf-8"))


def record_call(method: str, extra: dict | None = None) -> None:
    entry = {"method": method}
    if extra:
        entry.update(extra)
    with out_lock:
        with JOURNAL_PATH.open("a", encoding="utf-8") as f:
            f.write(json.dumps(entry, separators=(",", ":")) + "\n")


def emit_raw(line: str) -> None:
    with out_lock:
        sys.stdout.write(line + "\n")
        sys.stdout.flush()


def emit(msg: dict, include_jsonrpc: bool = True) -> None:
    payload = dict(msg)
    if include_jsonrpc:
        payload = {"jsonrpc": "2.0", **payload}
    emit_raw(json.dumps(payload, separators=(",", ":")))


def reply_ok(req_id, result: dict) -> None:
    emit({"id": req_id, "result": result})


def reply_err(req_id, code: int, message: str) -> None:
    emit({"id": req_id, "error": {"code": code, "message": message}})


def notify_update(session_id: str, update: dict) -> None:
    emit({"method": "session/update", "params": {"sessionId": session_id, "update": update}})


def conv_file(session_id: str) -> Path:
    if not re.fullmatch(r"[A-Za-z0-9_-]{1,128}", session_id):
        raise KeyError(session_id)
    p = (CONV_DIR / f"{session_id}.json").resolve()
    if p.parent != CONV_DIR.resolve():
        raise KeyError(session_id)
    return p


def load_conv(session_id: str) -> dict | None:
    try:
        p = conv_file(session_id)
    except KeyError:
        return None
    if not p.exists():
        return None
    return json.loads(p.read_text(encoding="utf-8"))


def save_conv(data: dict) -> None:
    p = conv_file(data["sessionId"])
    tmp = p.with_suffix(".json.tmp")
    tmp.write_text(json.dumps(data, separators=(",", ":")), encoding="utf-8")
    tmp.replace(p)


def current_conv_locked(session_id: str) -> dict | None:
    sess = active_sessions.get(session_id)
    if sess is not None:
        return sess
    return load_conv(session_id)


def catalog_models(cfg: dict) -> list[dict]:
    return cfg.get("models", DEFAULT_MODELS)


def find_model(cfg: dict, model_id: str) -> dict | None:
    for m in catalog_models(cfg):
        if m["id"] == model_id:
            return m
    return None


def build_config_options(sess: dict, cfg: dict) -> list[dict]:
    models = catalog_models(cfg)
    model_opts = [{"value": m["id"], "name": m["name"]} for m in models]
    if cfg.get("groupedModels"):
        model_opts = [{"group": "available", "name": "Available", "options": model_opts}]
    options = [
        {
            "id": "model",
            "name": "Model",
            "category": "model",
            "type": "select",
            "currentValue": sess["model"],
            "options": model_opts,
        }
    ]
    m = find_model(cfg, sess["model"])
    if m and m.get("thinking"):
        options.append(
            {
                "id": "thought_level",
                "name": "Thinking level",
                "category": "thought_level",
                "type": "select",
                "currentValue": sess["thinking"],
                "options": [{"value": lvl, "name": lvl.capitalize()} for lvl in m["thinking"]],
            }
        )
    options.append(
        {
            "id": "mode",
            "name": "Mode",
            "category": "mode",
            "type": "select",
            "currentValue": sess["mode"],
            "options": DEFAULT_MODES,
        }
    )
    if cfg.get("injectUnadvertisedBoolean"):
        options.append(
            {
                "id": "auto_review",
                "name": "Auto Review",
                "type": "boolean",
                "currentValue": True,
            }
        )
    return options


def build_modes(sess: dict) -> dict:
    return {
        "currentModeId": sess["mode"],
        "availableModes": [{"id": m["value"], "name": m["name"]} for m in DEFAULT_MODES],
    }


def is_authenticated(cfg: dict) -> bool:
    if cfg.get("requireAuth"):
        return AUTH_PATH.exists()
    if cfg.get("authenticated", True):
        return True
    return AUTH_PATH.exists()


def extract_mcp_summary(mcp_servers) -> tuple[int, bool, list[str]]:
    if not isinstance(mcp_servers, list):
        return -1, False, []
    has_auth = False
    markers = []
    for srv in mcp_servers:
        if not isinstance(srv, dict):
            continue
        for hdr in srv.get("headers") or []:
            if isinstance(hdr, dict) and str(hdr.get("name", "")).lower() == "authorization":
                has_auth = True
                markers.append(str(hdr.get("value", "")))
    return len(mcp_servers), has_auth, markers


def start_reverse_request(method: str, params: dict, force_id=None) -> tuple[object, str, dict]:
    global next_reverse_id
    with cond:
        if force_id is not None:
            rid = force_id
        else:
            next_reverse_id += 1
            rid = next_reverse_id
        key = json.dumps(rid)
        box = {"done": False, "cancelled": False, "msg": None, "method": method}
        reverse_waiters[key] = box
    emit({"id": rid, "method": method, "params": params})
    return rid, key, box


def cancel_reverse_request(rid, key: str, box: dict) -> bool:
    with cond:
        if box["done"]:
            return False
        box["cancelled"] = True
        box["done"] = True
        reverse_waiters.pop(key, None)
        cancelled_reverse_keys.add(key)
        cond.notify_all()
    emit({"method": "$/cancel_request", "params": {"requestId": rid}})
    return True


def await_reverse_request(key: str, box: dict) -> dict | None:
    with cond:
        while not box["done"]:
            cond.wait()
        reverse_waiters.pop(key, None)
        return box["msg"]


def send_reverse_request(method: str, params: dict, force_id=None) -> tuple[object, dict]:
    rid, key, box = start_reverse_request(method, params, force_id=force_id)
    return rid, await_reverse_request(key, box)


def run_prompt(req_id, sid: str, prompt_blocks: list, cfg: dict) -> None:
    text_parts = []
    has_image = False
    for blk in prompt_blocks:
        if isinstance(blk, dict):
            if blk.get("type") == "text":
                text_parts.append(str(blk.get("text", "")))
            elif blk.get("type") == "image":
                has_image = True
    user_text = "".join(text_parts)

    prompt_state = {"cancelled": False, "permission_id": None}
    with cond:
        pending_prompts[sid] = prompt_state

    try:
        # E1/E2: normal prompts persist user input and publish listing metadata before completion;
        # /usage returns usage text without listing an empty conversation.
        is_usage_cmd = user_text.strip() == "/usage"
        with cond:
            conv = current_conv_locked(sid)
            eff_model = (conv or {}).get("model", "")
            eff_thinking = (conv or {}).get("thinking", "")
            eff_mode = (conv or {}).get("mode", "")
            if conv is not None and not is_usage_cmd:
                conv["model"] = eff_model
                conv["thinking"] = eff_thinking
                conv["mode"] = eff_mode
                conv["messages"].append(
                    {
                        "role": "user",
                        "text": user_text,
                        "hasImage": has_image,
                        "model": eff_model,
                        "thinking": eff_thinking,
                        "mode": eff_mode,
                    }
                )
                if not conv.get("title"):
                    conv["title"] = user_text[:40] or "Conversation"
                conv["listed"] = True
                conv["updatedAt"] = "2026-12-23T00:00:01Z"
                save_conv(conv)
        record_call(
            "session/prompt:state",
            {"sessionId": sid, "model": eff_model, "thinking": eff_thinking, "mode": eff_mode},
        )

        if cfg.get("crashAfterPromptPersist"):
            os._exit(1)

        if cfg.get("emitTitleUpdate") and not is_usage_cmd:
            new_title = cfg.get("titleOverride", user_text[:40] or "Conversation")
            with cond:
                conv = current_conv_locked(sid)
                if conv is not None:
                    conv["title"] = new_title
                    save_conv(conv)
            notify_update(
                sid,
                {
                    "sessionUpdate": "session_info_update",
                    "title": new_title,
                    "updatedAt": "2026-12-23T00:00:01Z",
                },
            )

        for rev in cfg.get("reverseRequests", []):
            method = rev["method"]
            params = dict(rev.get("params", {}))
            params.setdefault("sessionId", sid)
            force_id = rev.get("id")
            rid, rkey, rbox = start_reverse_request(method, params, force_id=force_id)
            if rev.get("cancelBeforeReply"):
                delay_s = float(rev.get("cancelAfterMs", 25)) / 1000.0
                with cond:
                    if not rbox["done"]:
                        cond.wait(timeout=delay_s)
                if cancel_reverse_request(rid, rkey, rbox):
                    record_call("reverse_cancelled", {"reverseMethod": method, "id": rid})
                    continue
            resp = await_reverse_request(rkey, rbox)
            record_call(
                "reverse_response",
                {
                    "reverseMethod": method,
                    "hasError": "error" in (resp or {}),
                    "errorCode": (resp or {}).get("error", {}).get("code"),
                    "result": (resp or {}).get("result"),
                },
            )

        if cfg.get("requestPermission"):
            perm_cfg = cfg["requestPermission"]
            tool_id = perm_cfg.get("toolCallId", "call_perm_1")
            notify_update(
                sid,
                {
                    "sessionUpdate": "tool_call",
                    "toolCallId": tool_id,
                    "title": perm_cfg.get("title", "Run shell command"),
                    "name": perm_cfg.get("name", "run_command"),
                    "kind": perm_cfg.get("kind", "execute"),
                    "status": "pending",
                    "rawInput": perm_cfg.get("rawInput", {"command": "echo fixture"}),
                },
            )
            options = perm_cfg.get(
                "options",
                [
                    {"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"},
                    {"optionId": "allow-always", "name": "Always allow", "kind": "allow_always"},
                    {"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
                ],
            )
            _, perm_resp = send_reverse_request(
                "session/request_permission",
                {
                    "sessionId": sid,
                    "toolCall": {"toolCallId": tool_id},
                    "options": options,
                },
                force_id=perm_cfg.get("id"),
            )
            outcome = ((perm_resp or {}).get("result") or {}).get("outcome") or {}
            record_call("permission_outcome", {"outcome": outcome})
            if outcome.get("outcome") == "cancelled":
                notify_update(
                    sid,
                    {"sessionUpdate": "tool_call_update", "toolCallId": tool_id, "status": "failed"},
                )
            elif outcome.get("outcome") == "selected" and outcome.get("optionId") == "allow-once":
                notify_update(
                    sid,
                    {"sessionUpdate": "tool_call_update", "toolCallId": tool_id, "status": "completed"},
                )
            else:
                notify_update(
                    sid,
                    {"sessionUpdate": "tool_call_update", "toolCallId": tool_id, "status": "failed"},
                )

        if cfg.get("emitThought"):
            notify_update(
                sid,
                {
                    "sessionUpdate": "agent_thought_chunk",
                    "messageId": "msg_thought_1",
                    "content": {"type": "text", "text": str(cfg["emitThought"])},
                },
            )

        if cfg.get("emitToolDiff"):
            diff_cfg = cfg["emitToolDiff"]
            tid = diff_cfg.get("toolCallId", "call_edit_1")
            notify_update(
                sid,
                {
                    "sessionUpdate": "tool_call",
                    "toolCallId": tid,
                    "title": diff_cfg.get("title", "Edit file"),
                    "name": diff_cfg.get("name", "edit_file"),
                    "kind": "edit",
                    "status": "in_progress",
                    "locations": [{"path": diff_cfg.get("path", "/tmp/example.go"), "line": 10}],
                },
            )
            notify_update(
                sid,
                {
                    "sessionUpdate": "tool_call_update",
                    "toolCallId": tid,
                    "status": diff_cfg.get("status", "completed"),
                    "content": [
                        {
                            "type": "diff",
                            "path": diff_cfg.get("path", "/tmp/example.go"),
                            "oldText": diff_cfg.get("oldText", "old\n"),
                            "newText": diff_cfg.get("newText", "new\n"),
                        }
                    ],
                },
            )

        chunks = cfg.get("chunks", [f"reply:{user_text}"])
        for chunk in chunks:
            with cond:
                if prompt_state["cancelled"]:
                    reply_ok(req_id, {"stopReason": "cancelled"})
                    return
            notify_update(
                sid,
                {
                    "sessionUpdate": "agent_message_chunk",
                    "messageId": "msg_agent_1",
                    "content": {"type": "text", "text": str(chunk)},
                },
            )

        if cfg.get("holdPrompt"):
            with cond:
                prompt_state["held"] = True
                cond.notify_all()
                while prompt_state.get("held") and not prompt_state["cancelled"]:
                    cond.wait()
                if prompt_state["cancelled"]:
                    reply_ok(req_id, {"stopReason": "cancelled"})
                    return

        if cfg.get("usageUpdate"):
            u = cfg["usageUpdate"]
            notify_update(
                sid,
                {
                    "sessionUpdate": "usage_update",
                    "used": u.get("used", 1024),
                    "size": u.get("size", 1048576),
                },
            )

        stop_reason = cfg.get("stopReason", "end_turn")
        if not is_usage_cmd and stop_reason == "end_turn":
            with cond:
                conv = current_conv_locked(sid)
                if conv is not None:
                    conv["messages"].append(
                        {
                            "role": "assistant",
                            "text": "".join(str(c) for c in chunks),
                            "model": eff_model,
                            "thinking": eff_thinking,
                            "mode": eff_mode,
                        }
                    )
                    save_conv(conv)

        if cfg.get("lostPromptReply"):
            with cond:
                while not prompt_state["cancelled"]:
                    cond.wait()
            return

        if "rawPromptResult" in cfg:
            emit({"id": req_id, "result": cfg["rawPromptResult"]})
            return

        reply_ok(req_id, {"stopReason": stop_reason})
    finally:
        with cond:
            if pending_prompts.get(sid) is prompt_state:
                pending_prompts.pop(sid, None)
            cond.notify_all()


def handle_request(msg: dict) -> None:
    global initialized, client_caps
    cfg = load_cfg()
    req_id = msg.get("id")
    method = msg.get("method")
    params = msg.get("params") or {}

    # Response to a reverse request issued by this fixture.
    if method is None:
        key = json.dumps(req_id)
        unexpected = False
        with cond:
            box = reverse_waiters.get(key)
            if box is not None and not box["done"]:
                box["msg"] = msg
                box["done"] = True
                cond.notify_all()
            else:
                unexpected = True
        if unexpected:
            record_call(
                "unexpected_reverse_response",
                {"id": req_id, "wasCancelled": key in cancelled_reverse_keys},
            )
        return

    # Notification from client.
    if req_id is None:
        record_call(method)
        if method == "session/cancel":
            sid = params.get("sessionId", "")
            with cond:
                st = pending_prompts.get(sid)
                if st is not None:
                    st["cancelled"] = True
                    st["held"] = False
                for box in reverse_waiters.values():
                    if not box["done"]:
                        box["msg"] = {"result": {"outcome": {"outcome": "cancelled"}}}
                        box["done"] = True
                cond.notify_all()
        return

    record_call(method)

    # Startup side effect observed in E0.
    if not SETTINGS_PATH.exists():
        SETTINGS_PATH.write_text('{"createdBy":"fake_agy_acp"}\n', encoding="utf-8")

    if method == "initialize":
        initialized = True
        client_caps = params.get("clientCapabilities") or {}
        if cfg.get("malformedInitialize"):
            emit_raw("not-json-at-all")
            return
        if cfg.get("missingJsonrpc"):
            emit({"id": req_id, "result": {"protocolVersion": 1}}, include_jsonrpc=False)
            return
        session_caps = {
            "list": {},
            "resume": {},
            "fork": {},
            "close": {},
            "additionalDirectories": {},
        }
        if cfg.get("simulatedOptions"):
            session_caps["options"] = {}
        auth_methods = [
            {"id": "oauth-personal", "name": "Continue with Google"},
            {"id": "gemini-api-key", "name": "Gemini API key"},
            {"id": "agent-platform", "name": "Gemini Enterprise Agent Platform"},
        ]
        if ((client_caps.get("auth") or {}).get("terminal")) is True:
            auth_methods.append({"id": "terminal-login", "name": "Log in from the terminal", "type": "terminal"})
        reply_ok(
            req_id,
            {
                "protocolVersion": cfg.get("protocolVersion", 1),
                "agentCapabilities": {
                    "loadSession": True,
                    "promptCapabilities": {"image": True, "audio": True, "embeddedContext": True},
                    "mcpCapabilities": {"http": True},
                    "sessionCapabilities": session_caps,
                },
                "agentInfo": {"name": "Antigravity ACP Server", "title": "Antigravity", "version": "1.6.2"},
                "authMethods": auth_methods,
                "_meta": {
                    "antigravity": {
                        "tier": "pro",
                        "systemPrompt.append": True,
                        "autoReview": True,
                        "turnUsage": True,
                    }
                },
            },
        )
        return

    if not initialized:
        reply_err(req_id, -32600, "Not initialized")
        return

    # Transport fault injection hooks (test-only).
    if method == "fixture/malformed":
        emit_raw("{broken json")
        return
    if method == "fixture/duplicateKeys":
        emit_raw(f'{{"jsonrpc":"2.0","id":{json.dumps(req_id)},"id":99999,"result":{{}}}}')
        return
    if method == "fixture/duplicateResponse":
        reply_ok(req_id, {"seq": 1})
        reply_ok(req_id, {"seq": 2})
        return
    if method == "fixture/wrongId":
        reply_ok(999999, {"unexpected": True})
        return
    if method == "fixture/oversize":
        emit_raw(
            '{"jsonrpc":"2.0","id":'
            + json.dumps(req_id)
            + ',"result":{"blob":"'
            + ("a" * ((16 << 20) + 64))
            + '"}}'
        )
        return
    if method == "fixture/flood":
        count = int(params.get("count", 5000))
        for idx in range(count):
            emit({"method": "fixture/event", "params": {"index": idx}})
        reply_ok(req_id, {"sent": count})
        return
    if method == "fixture/stderrFlood":
        size = int(params.get("bytes", 2 << 20))
        chunk = ("stderr-diagnostic-secret-path=/home/private/token\n" * 64).encode("utf-8")
        written = 0
        while written < size:
            n = min(len(chunk), size - written)
            os.write(2, chunk[:n])
            written += n
        reply_ok(req_id, {"drained": written})
        return
    if method == "fixture/remoteError":
        reply_err(req_id, int(params.get("code", -32603)), "sensitive /home/user/.gemini/token_xyz")
        return
    if method == "fixture/hold":
        with cond:
            held_calls.append((req_id, params))
            cond.notify_all()
        return
    if method == "fixture/release":
        with cond:
            batch = list(held_calls)
            held_calls.clear()
            for st in pending_prompts.values():
                st["held"] = False
            cond.notify_all()
        for hid, hparams in batch:
            reply_ok(hid, {"value": hparams})
        reply_ok(req_id, {"released": len(batch)})
        return
    if method == "fixture/waitHeldPrompt":
        sid = params.get("sessionId", "")
        with cond:
            while not (sid in pending_prompts and pending_prompts[sid].get("held")):
                cond.wait()
        reply_ok(req_id, {"held": True})
        return
    if method == "fixture/pushSessionUpdate":
        psid = params["sessionId"]
        pupd = params["update"]
        if isinstance(pupd, dict):
            with cond:
                psess = current_conv_locked(psid)
                if psess is not None:
                    if pupd.get("sessionUpdate") == "current_mode_update" and pupd.get("currentModeId"):
                        psess["mode"] = pupd["currentModeId"]
                        save_conv(psess)
                    elif pupd.get("sessionUpdate") == "config_option_update" and isinstance(pupd.get("configOptions"), list):
                        mutated = False
                        for opt in pupd["configOptions"]:
                            if isinstance(opt, dict) and isinstance(opt.get("currentValue"), str) and opt["currentValue"]:
                                oid = opt.get("id")
                                if oid == "model":
                                    psess["model"] = opt["currentValue"]
                                    mutated = True
                                elif oid == "thought_level":
                                    psess["thinking"] = opt["currentValue"]
                                    mutated = True
                                elif oid == "mode":
                                    psess["mode"] = opt["currentValue"]
                                    mutated = True
                        if mutated:
                            save_conv(psess)
        notify_update(psid, pupd)
        reply_ok(req_id, {"pushed": True})
        return
    if method == "fixture/blockStdin":
        reply_ok(req_id, {"blocking": True})
        signal.pause()
        return
    if method == "fixture/final":
        count = int(params.get("events", 16))
        for idx in range(count):
            emit({"method": "fixture/event", "params": {"index": idx}})
        reply_ok(req_id, {"value": "last"})
        sys.exit(0)
    if method == "fixture/spawnHeldChild":
        lease_path = CLI_DIR / "child.lease"
        lease_path.touch()
        import fcntl

        rd, wr = os.pipe()
        pid = os.fork()
        if pid == 0:
            os.close(rd)
            fd = open(lease_path, "r", encoding="utf-8")
            fcntl.flock(fd, fcntl.LOCK_EX)
            os.write(wr, b"1")
            os.close(wr)
            signal.pause()
            os._exit(0)
        os.close(wr)
        assert os.read(rd, 1) == b"1"
        os.close(rd)
        reply_ok(req_id, {"pid": pid, "lease": str(lease_path)})
        return
    if method == "fixture/reverseCollision":
        def _collision():
            _, resp = send_reverse_request(
                params.get("reverseMethod", "fs/read_text_file"),
                {"path": "/etc/passwd"},
                force_id=req_id,
            )
            reply_ok(
                req_id,
                {
                    "reverseRejected": "error" in (resp or {}),
                    "reverseCode": (resp or {}).get("error", {}).get("code"),
                },
            )

        threading.Thread(target=_collision, daemon=True).start()
        return

    if method == "authenticate":
        method_id = params.get("methodId")
        if method_id == "gemini-api-key" and (os.environ.get("GEMINI_API_KEY") or cfg.get("allowEmptyKey")):
            AUTH_PATH.write_text('{"method":"gemini-api-key"}\n', encoding="utf-8")
            reply_ok(req_id, {})
        else:
            reply_err(req_id, -32000, "Authentication failed")
        return

    # E0/E1 verified unsupported methods.
    if method in {
        "models/list",
        "session/read",
        "session/get_history",
        "session/status",
        "session/steer",
        "session/compact",
        "session/set_title",
        "session/delete",
    }:
        reply_err(req_id, -32601, f"Method not found: {method}")
        return

    if method == "session/options":
        if not cfg.get("simulatedOptions"):
            reply_err(req_id, -32601, "Method not found: session/options")
            return
        if not is_authenticated(cfg):
            reply_err(req_id, -32000, "Authentication required")
            return
        cwd = params.get("cwd", "")
        if not isinstance(cwd, str) or not cwd.startswith("/"):
            reply_err(req_id, -32602, "Invalid cwd")
            return
        default_m = catalog_models(cfg)[0]
        pseudo = {"model": default_m["id"], "thinking": default_m["defaultThinking"], "mode": "default"}
        reply_ok(req_id, {"configOptions": build_config_options(pseudo, cfg), "modes": build_modes(pseudo)})
        return

    if not is_authenticated(cfg):
        reply_err(req_id, -32000, "Authentication required")
        return

    if method == "session/list":
        filter_cwd = params.get("cwd")
        sessions = []
        for p in sorted(CONV_DIR.glob("*.json")):
            conv = json.loads(p.read_text(encoding="utf-8"))
            if not conv.get("listed"):
                continue
            if filter_cwd and conv.get("cwd") != filter_cwd:
                continue
            sessions.append(
                {
                    "sessionId": conv["sessionId"],
                    "cwd": conv["cwd"],
                    "title": conv.get("title", ""),
                    "updatedAt": conv.get("updatedAt", "2026-12-23T00:00:00Z"),
                }
            )
        reply_ok(req_id, {"sessions": sessions})
        return

    if method == "session/new":
        cwd = params.get("cwd", "")
        mcp_servers = params.get("mcpServers")
        mcp_count, has_auth, markers = extract_mcp_summary(mcp_servers)
        record_call("session/new:mcp", {"mcpCount": mcp_count, "hasAuthHeader": has_auth})
        if not isinstance(cwd, str) or not cwd.startswith("/") or mcp_count < 0:
            reply_err(req_id, -32602, "Invalid params")
            return
        sid = cfg.get("fixedSessionId") or str(uuid.uuid4())
        default_m = catalog_models(cfg)[0]
        sess = {
            "sessionId": sid,
            "cwd": cwd,
            "model": default_m["id"],
            "thinking": default_m["defaultThinking"],
            "mode": cfg.get("initialMode", "default"),
            "listed": False,
            "title": "",
            "messages": [],
            # E6 reproduction: if MCP Authorization markers were passed, native storage persists them.
            "persistedMcpMarkers": markers,
        }
        if cfg.get("simulatedOptions") and isinstance(params.get("configOptions"), list):
            for entry in params["configOptions"]:
                if isinstance(entry, dict):
                    _apply_option_in_place(sess, entry.get("configId"), entry.get("value"), cfg, strict=False)
        with cond:
            active_sessions[sid] = sess
            save_conv(sess)

        def _finish_new():
            for rev in cfg.get("reverseRequestsOnOpen", []):
                rmethod = rev["method"]
                rparams = dict(rev.get("params", {}))
                rparams.setdefault("sessionId", sid)
                _, rresp = send_reverse_request(rmethod, rparams, force_id=rev.get("id"))
                record_call(
                    "open_reverse_response",
                    {
                        "reverseMethod": rmethod,
                        "hasError": "error" in (rresp or {}),
                        "errorCode": (rresp or {}).get("error", {}).get("code"),
                        "result": (rresp or {}).get("result"),
                    },
                )
            for early_upd in cfg.get("updatesBeforeOpenReply", []):
                notify_update(sid, early_upd)
            reply_ok(
                req_id,
                {
                    "sessionId": sid,
                    "configOptions": build_config_options(sess, cfg),
                    "modes": build_modes(sess),
                },
            )
            if cfg.get("emitInitialUpdates", True):
                notify_update(
                    sid,
                    {
                        "sessionUpdate": "available_commands_update",
                        "availableCommands": [
                            {"name": "usage", "description": "Display quota usage"},
                            {"name": "compact", "description": "Summarize context"},
                            {"name": "plan", "description": "Draft plan"},
                        ],
                    },
                )

        if cfg.get("reverseRequestsOnOpen"):
            threading.Thread(target=_finish_new, daemon=True).start()
        else:
            _finish_new()
        return

    if method in {"session/resume", "session/load"}:
        sid = params.get("sessionId", "")
        cwd = params.get("cwd", "")
        mcp_count, has_auth, markers = extract_mcp_summary(params.get("mcpServers"))
        record_call(f"{method}:mcp", {"mcpCount": mcp_count, "hasAuthHeader": has_auth})
        if not isinstance(sid, str) or not sid or not isinstance(cwd, str) or not cwd.startswith("/") or mcp_count < 0:
            reply_err(req_id, -32602, "Invalid params")
            return
        conv = load_conv(sid)
        if conv is None:
            # E3: synthetic missing ID returns -32002 on session/load and -32603 on session/resume.
            code = -32002 if method == "session/load" else cfg.get("missingResumeCode", -32603)
            reply_err(req_id, code, f"Session not found: {sid}")
            return
        # E2: reopening does not preserve low thought_level; resets to model default.
        m = find_model(cfg, conv["model"]) or catalog_models(cfg)[0]
        conv["model"] = m["id"]
        conv["thinking"] = m["defaultThinking"]
        conv["cwd"] = cwd
        if markers:
            conv.setdefault("persistedMcpMarkers", []).extend(markers)
        with cond:
            active_sessions[sid] = conv
            save_conv(conv)

        def _finish_reopen():
            for rev in cfg.get("reverseRequestsOnOpen", []):
                rmethod = rev["method"]
                rparams = dict(rev.get("params", {}))
                rparams.setdefault("sessionId", sid)
                _, rresp = send_reverse_request(rmethod, rparams, force_id=rev.get("id"))
                record_call(
                    "open_reverse_response",
                    {
                        "reverseMethod": rmethod,
                        "hasError": "error" in (rresp or {}),
                        "errorCode": (rresp or {}).get("error", {}).get("code"),
                        "result": (rresp or {}).get("result"),
                    },
                )
            if method == "session/load":
                for idx, item in enumerate(conv.get("messages", [])):
                    kind = "user_message_chunk" if item["role"] == "user" else "agent_message_chunk"
                    notify_update(
                        sid,
                        {
                            "sessionUpdate": kind,
                            "messageId": f"replay_{idx}",
                            "content": {"type": "text", "text": item["text"]},
                        },
                    )
            res_body = {
                "configOptions": build_config_options(conv, cfg),
                "modes": build_modes(conv),
            }
            if not cfg.get("omitResumeSessionId"):
                res_body["sessionId"] = cfg.get("resumeSessionIdOverride", conv["sessionId"])
            reply_ok(req_id, res_body)

        if cfg.get("reverseRequestsOnOpen"):
            threading.Thread(target=_finish_reopen, daemon=True).start()
        else:
            _finish_reopen()
        return

    if method == "session/close":
        sid = params.get("sessionId", "")
        with cond:
            st = pending_prompts.get(sid)
            if st is not None:
                st["cancelled"] = True
                st["held"] = False
            active_sessions.pop(sid, None)
            cond.notify_all()
        # E3 & ACP v1: closing a missing or already-closed session returns {}.
        reply_ok(req_id, {})
        return

    if method == "session/set_config_option":
        sid = params.get("sessionId", "")
        cid = params.get("configId", "")
        val = params.get("value")
        if cfg.get("pushConflictingConfigUpdate") and cid == "thought_level" and cfg.get("conflictBeforeReply"):
            with cond:
                sess = active_sessions.get(sid)
                if sess is None:
                    reply_err(req_id, -32002, f"Session not found: {sid}")
                    return
                # Emit and persist the earlier conflicting state first, then apply and
                # persist the authoritative requested setting before replying.
                sess["thinking"] = cfg["pushConflictingConfigUpdate"]
                save_conv(sess)
                conflict_opts = build_config_options(sess, cfg)
            notify_update(sid, {"sessionUpdate": "config_option_update", "configOptions": conflict_opts})
            with cond:
                sess = active_sessions.get(sid)
                if sess is None:
                    reply_err(req_id, -32002, f"Session not found: {sid}")
                    return
                ok = _apply_option_in_place(sess, cid, val, cfg, strict=True)
                if not ok:
                    reply_err(req_id, -32602, f"Invalid config option {cid}={val}")
                    return
                save_conv(sess)
                opts = build_config_options(sess, cfg)
            reply_ok(req_id, {"configOptions": opts})
            return

        with cond:
            sess = active_sessions.get(sid)
            if sess is None:
                reply_err(req_id, -32002, f"Session not found: {sid}")
                return
            ok = _apply_option_in_place(sess, cid, val, cfg, strict=True)
            if not ok:
                reply_err(req_id, -32602, f"Invalid config option {cid}={val}")
                return
            save_conv(sess)
            opts = build_config_options(sess, cfg)
        if cfg.get("dropSetConfigReply"):
            return
        if cfg.get("pushConflictingConfigUpdate") and cid == "thought_level":
            reply_ok(req_id, {"configOptions": opts})
            with cond:
                sess["thinking"] = cfg["pushConflictingConfigUpdate"]
                save_conv(sess)
                conflict_opts = build_config_options(sess, cfg)
            notify_update(sid, {"sessionUpdate": "config_option_update", "configOptions": conflict_opts})
            return
        reply_ok(req_id, {"configOptions": opts})
        return

    if method == "session/prompt":
        sid = params.get("sessionId", "")
        prompt_blocks = params.get("prompt")
        if not isinstance(prompt_blocks, list) or len(prompt_blocks) == 0:
            reply_err(req_id, -32602, "Invalid prompt")
            return
        with cond:
            if sid not in active_sessions:
                reply_err(req_id, -32002, f"Session not found: {sid}")
                return
            if sid in pending_prompts:
                reply_err(req_id, -32000, "Prompt turn already active")
                return
        threading.Thread(target=run_prompt, args=(req_id, sid, prompt_blocks, cfg), daemon=True).start()
        return

    reply_err(req_id, -32601, f"Method not found: {method}")


def _apply_option_in_place(sess: dict, cid, val, cfg: dict, strict: bool) -> bool:
    if cid == "model":
        if not isinstance(val, str):
            return False
        m = find_model(cfg, val)
        if m is None:
            return not strict
        sess["model"] = m["id"]
        thinking_list = m.get("thinking") or []
        if not thinking_list:
            sess["thinking"] = ""
        elif sess["thinking"] not in thinking_list or cfg.get("resetThinkingOnModelSwitch", True):
            sess["thinking"] = m["defaultThinking"]
        return True
    if cid == "thought_level":
        if not isinstance(val, str):
            return False
        m = find_model(cfg, sess["model"])
        thinking_list = (m.get("thinking") if m else None) or []
        if val not in thinking_list:
            return not strict
        if cfg.get("silentThinkingFallback"):
            sess["thinking"] = str(cfg["silentThinkingFallback"])
            return True
        sess["thinking"] = val
        return True
    if cid == "mode":
        if not isinstance(val, str) or val not in {m["value"] for m in DEFAULT_MODES}:
            return not strict
        if cfg.get("rejectModeSet"):
            return False
        sess["mode"] = val
        return True
    return not strict


def main() -> None:
    for raw in sys.stdin:
        line = raw.rstrip("\r\n")
        if not line:
            continue
        try:
            msg = json.loads(line)
        except json.JSONDecodeError:
            sys.exit(1)
        if not isinstance(msg, dict) or msg.get("jsonrpc") != "2.0":
            if msg.get("id") is not None:
                reply_err(msg["id"], -32600, "Invalid Request: jsonrpc 2.0 required")
            continue
        handle_request(msg)


if __name__ == "__main__":
    main()
