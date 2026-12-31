#!/usr/bin/env python3
"""Compare Tiny Helper with OpenCode 2.x on identical disposable file fixtures.

Linux only (bubblewrap isolates OpenCode from the host workspace/credentials).
Both harnesses use a caller-configured loopback OpenAI-compatible endpoint.
Use a fixed model/provider, temperature/seed and output cap at the endpoint;
never give this runner production data or API keys. No shell approvals.
"""
import argparse
import json
import os
import pathlib
import shutil
import subprocess
import tempfile
import time
import urllib.parse

from tiny_eval import Tiny, fixture, summarize

TASKS = {
    "cn_create": ["record.txt"], "cn_patch": ["project.md"], "cn_report": [],
    "jsonmerge": ["summary.json"], "long_find": [], "reconcile": ["report.json"],
    "release_ops": ["config.ini", "README.md", "release.json"],
}


def config_for(base_url, model, context, output, targets):
    rules = [{"action": "*", "resource": "*", "effect": "deny"}]
    # Actual sandbox mounts only these fixtures and an empty private home.
    for op in ("read", "glob", "grep", "list"):
        rules.append({"action": op, "resource": "*", "effect": "allow"})
    for target in targets:
        for path in (target, "/work/" + target):
            rules.append({"action": "edit", "resource": path, "effect": "allow"})
    for op in ("shell", "bash", "subagent", "task", "webfetch", "websearch",
               "external_directory", "lsp", "skill", "mcp_*"):
        rules.append({"action": op, "resource": "*", "effect": "deny"})
    return {
        "$schema": "https://opencode.ai/config.json",
        "model": "bench/coder",
        "providers": {
            "bench": {
                "name": "Local comparison provider",
                "package": "@opencode/ai/providers/openai-compatible",
                "settings": {"baseURL": base_url, "apiKey": "local-benchmark"},
                "models": {
                    "coder": {
                        "modelID": model, "name": model,
                        "capabilities": {"tools": True, "input": ["text"], "output": ["text"]},
                        "limit": {"context": context, "output": output},
                    }
                },
            }
        },
        "permissions": rules,
        "agents": {"build": {"permissions": rules}},
    }


def run_opencode(binary, home, workspace, prompt, config, timeout):
    for name in ("config", "data", "cache", "state"):
        (home / name).mkdir(parents=True)
    path = home / "config" / "opencode"
    path.mkdir()
    (path / "opencode.json").write_text(json.dumps(config), encoding="utf-8")
    cmd = ["bwrap"]
    for p in ("/usr", "/bin", "/lib", "/lib64", "/etc"):
        if pathlib.Path(p).exists():
            cmd += ["--ro-bind", p, p]
    cmd += ["--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp",
            "--dir", "/opt", "--ro-bind", str(binary), "/opt/opencode",
            "--dir", "/home", "--bind", str(home), "/home/bench",
            "--bind", str(workspace), "/work", "--chdir", "/work",
            "--unshare-pid", "--clearenv"]
    env = {"PATH": "/usr/bin:/bin", "HOME": "/home/bench", "LANG": "C.UTF-8",
           "XDG_CONFIG_HOME": "/home/bench/config", "XDG_DATA_HOME": "/home/bench/data",
           "XDG_CACHE_HOME": "/home/bench/cache", "XDG_STATE_HOME": "/home/bench/state",
           "OPENCODE_CONFIG": "/home/bench/config/opencode/opencode.json",
           "OPENCODE_DISABLE_AUTOUPDATE": "1", "OPENCODE_DISABLE_DEFAULT_PLUGINS": "1",
           "OPENCODE_DISABLE_LSP": "1", "OPENCODE_DISABLE_MODELS_FETCH": "1"}
    for key, value in env.items():
        cmd += ["--setenv", key, value]
    cmd += ["/opt/opencode", "--standalone", "run", "--format", "json", "--model",
            "bench/coder", "--agent", "build", "--auto", "--archived",
            "--title", "Fixture comparison", prompt]
    start = time.monotonic()
    p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    events = []
    for line in p.stdout.splitlines():
        try:
            events.append(json.loads(line))
        except ValueError:
            continue
    return p.returncode, events, round(time.monotonic() - start, 3)


def score_opencode(events, verify, returncode):
    trace, answer = [], ""
    calls, failures = 0, 0
    usage = []
    for event in events:
        part = event.get("part", {})
        typ = event.get("type")
        if typ == "text":
            answer += part.get("text", "")
        elif typ == "step_finish":
            if isinstance(part.get("tokens"), dict):
                usage.append(part["tokens"])
        elif typ == "tool_use":
            calls += 1
            state = part.get("state", {})
            if state.get("status") != "completed":
                failures += 1
                continue
            tool = part.get("tool")
            path = state.get("input", {}).get("path", "").removeprefix("/work/")
            if tool == "read":
                trace.append({"kind": "tool_result", "op": "read", "path": path,
                              "text": state.get("output", "")})
            if tool in ("edit", "write"):
                trace.append({"kind": "file_change", "path": path})
            if tool in ("shell", "bash"):
                failures += 1
    verified = bool(verify(trace, answer))
    return {"verified": verified, "pass": returncode == 0 and failures == 0 and verified,
            "returncode": returncode, "answer": answer, "tool_calls": calls,
            "tool_failures": failures, "model_requests": sum(e.get("type") == "step_start" for e in events),
            # Preserve the provider SDK's counters rather than guessing how a
            # provider categorizes cache or reasoning tokens.
            "opencode_reported_usage": usage, "tool_trace": trace}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tiny-binary", type=pathlib.Path, required=True)
    parser.add_argument("--opencode-binary", type=pathlib.Path, required=True)
    parser.add_argument("--base-url", required=True, help="local model server/authorized local relay")
    parser.add_argument("--model", required=True)
    parser.add_argument("--tasks", default="long_find,reconcile,release_ops")
    parser.add_argument("--seeds", default="823,824")
    parser.add_argument("--context", type=int, default=65536)
    parser.add_argument("--output", type=int, default=2048)
    parser.add_argument("--steps", type=int, default=18)
    parser.add_argument("--timeout", type=int, default=360)
    parser.add_argument("--results", type=pathlib.Path, required=True)
    args = parser.parse_args()
    url = urllib.parse.urlsplit(args.base_url)
    if url.scheme != "http" or url.hostname not in ("127.0.0.1", "localhost", "::1"):
        parser.error("comparison accepts only a local HTTP provider")
    if not shutil.which("bwrap"):
        parser.error("bubblewrap is required to isolate OpenCode; do not run unisolated")
    tasks = args.tasks.split(",")
    if not tasks or any(t not in TASKS for t in tasks):
        parser.error("only known no-shell file fixtures are supported")
    seeds = [int(v) for v in args.seeds.split(",")]
    if not 1 <= len(seeds) <= 20:
        parser.error("provide 1–20 fixture seeds")
    binary = args.opencode_binary.resolve(strict=True)
    tiny_binary = args.tiny_binary.resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix="tiny-oc-eval-") as temp, args.results.open("w", encoding="utf-8") as out:
        root = pathlib.Path(temp)
        tiny = Tiny(tiny_binary, root / "tiny-state", args.base_url, args.model)
        try:
            for seed in seeds:
                for task in tasks:
                    for label in ("Tiny Helper", "OpenCode"):
                        work = pathlib.Path(tempfile.mkdtemp(prefix=task + "-", dir=root))
                        prompt, allow, verify = fixture(task, seed, work)
                        try:
                            if label == "Tiny Helper":
                                events, elapsed = tiny.run(work, prompt, allow, args.context, args.output,
                                                           args.steps, f"{task}-{seed}", "native")
                                answer = "".join(e.get("text", "") for e in events if e["kind"] == "text")
                                row = summarize(events, verify(events, answer), elapsed)
                            else:
                                rc, events, elapsed = run_opencode(binary, root / f"oc-{task}-{seed}", work,
                                                                   prompt, config_for(args.base_url, args.model,
                                                                   args.context, args.output, TASKS[task]), args.timeout)
                                row = score_opencode(events, verify, rc)
                                row["seconds"] = elapsed
                        except (OSError, ValueError, RuntimeError, subprocess.TimeoutExpired) as exc:
                            row = {"pass": False, "verified": False, "error_type": type(exc).__name__}
                        row.update(harness=label, task=task, seed=seed, model=args.model,
                                   context=args.context, output=args.output)
                        out.write(json.dumps(row, ensure_ascii=False) + "\n")
                        out.flush()
                        print(json.dumps({k: v for k, v in row.items() if k not in ("answer", "tool_trace")}, ensure_ascii=False), flush=True)
        finally:
            tiny.close()


if __name__ == "__main__":
    main()
