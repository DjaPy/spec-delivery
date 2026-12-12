#!/usr/bin/env python3
"""Compare framed replies and observation on disposable, offline Git fixtures."""

import argparse
import json
import os
from pathlib import Path
import platform
import select
import subprocess
import tempfile
import time


class Connection:
    def __init__(self, proc):
        self.proc = proc
        self.buffer = bytearray()

    def receive(self):
        end = time.monotonic() + 180
        while True:
            header, split, body = self.buffer.partition(b"\r\n\r\n")
            if split:
                length = int(header.removeprefix(b"Content-Length: "))
                if len(body) >= length:
                    del self.buffer[: len(header) + len(split) + length]
                    return json.loads(body[:length])
            seconds = end - time.monotonic()
            if seconds <= 0 or not select.select([self.proc.stdout], [], [], seconds)[0]:
                raise TimeoutError("sdd did not send a complete frame")
            chunk = os.read(self.proc.stdout.fileno(), 65536)
            if not chunk:
                raise EOFError("sdd closed stdout")
            self.buffer.extend(chunk)

    def request(self, request_id, method, params):
        body = json.dumps({"jsonrpc": "2.0", "id": request_id, "method": method, "params": params}).encode()
        self.proc.stdin.write(b"Content-Length: %d\r\n\r\n" % len(body) + body)
        self.proc.stdin.flush()
        while True:
            message = self.receive()
            if "id" in message:
                assert message["id"] == request_id, message
                return message["result"], time.monotonic()
            if message.get("method") == "state/changed" and message["params"].get("initial"):
                self.initial = time.monotonic()

    def changed(self, initial):
        while True:
            message = self.receive()
            if message.get("method") == "state/changed" and message["params"]["initial"] is initial:
                return time.monotonic()


def fixture(root, count, env):
    tasks = root / "projects/messages/openspec/changes/demo/tasks.md"
    tasks.parent.mkdir(parents=True)
    tasks.write_text("## 1. Step\n\n- [ ] Work\n", encoding="utf-8")
    for start in range(0, count, 250):
        folder = root / "payload" / f"group-{start // 250:04}"
        folder.mkdir(parents=True)
        for n in range(start, min(start + 250, count)):
            (folder / f"file-{n:06}.txt").write_bytes(f"{n:07}\n".encode() + b"x" * 248)
    for args in [
        ("init", "--quiet", "--template="),
        ("add", "--all"),
        ("-c", "user.name=sdd-bench", "-c", "user.email=bench@example.invalid", "commit", "--quiet", "-m", "fixture"),
    ]:
        subprocess.run(["git", *args], cwd=root, env=env, check=True, timeout=180)
    return tasks


def run(binary, tasks, env, new_server):
    tasks.write_text("## 1. Step\n\n- [ ] Work\n", encoding="utf-8")
    project = tasks.parents[3]
    with subprocess.Popen([str(binary), "serve", "--stdio"], cwd=project, env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        connection = Connection(proc)
        connection.initial = None
        try:
            start = time.monotonic()
            hello, handshake = connection.request(1, "initialize", {"protocol": 1})
            assert hello["protocol"] == 1 and Path(hello["root"]) == project, hello
            original, status = connection.request(2, "status", {})
            if new_server and connection.initial is None:
                connection.initial = connection.changed(initial=True)
            edit = time.monotonic()
            tasks.write_text("## 1. Step\n\n- [ ] Work\n- [ ] New work\n", encoding="utf-8")
            updated = connection.changed(initial=False)
            latest, _ = connection.request(3, "status", {})
            assert latest["changes"] != original["changes"], latest
            return {
                "initialize_s": round(handshake - start, 3),
                "status_s": round(status - start, 3),
                "initial_notification_s": round(connection.initial - start, 3) if connection.initial is not None else None,
                "update_notification_s": round(updated - edit, 3),
            }
        finally:
            proc.stdin.close()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--before", type=Path, required=True)
    parser.add_argument("--after", type=Path, required=True)
    parser.add_argument("--large-files", type=int, default=60_000)
    parser.add_argument("--repeats", type=int, default=2)
    args = parser.parse_args()
    before, after = args.before.resolve(strict=True), args.after.resolve(strict=True)
    env = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
    with tempfile.TemporaryDirectory(prefix="sdd-observer-bench-") as temp:
        base = Path(temp).resolve()
        env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1", HOME=str(base), XDG_CONFIG_HOME=str(base))
        print(json.dumps({"host": platform.platform(),
                          "git": subprocess.check_output(["git", "--version"], text=True).strip(),
                          "os_filesystem_cache": "unflushed"}), flush=True)
        binaries = {"before": before, "after": after}
        for name, count in (("small", 16), ("large", args.large_files)):
            tasks = fixture(base / f"repo-{name}-{count}", count, env)
            for repeat in range(1, args.repeats + 1):
                pair_order = ("before", "after") if repeat % 2 else ("after", "before")
                for position, version in enumerate(pair_order, start=1):
                    times = run(binaries[version], tasks, env, new_server=version == "after")
                    print(json.dumps({"fixture": name, "fixture_files": count + 1, "repeat": repeat,
                                      "pair_order": pair_order, "pair_position": position,
                                      "version": version, **times}), flush=True)


if __name__ == "__main__":
    main()
