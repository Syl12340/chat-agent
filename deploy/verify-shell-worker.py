"""Exercise a dedicated worker/workspace; never point this at a user's workspace."""
import hashlib
import http.client
import json
import pathlib
import socket
import sys
import time
import uuid

sock, workspace = sys.argv[1:3]
scope = hashlib.sha256(str(pathlib.Path(workspace).resolve()).encode()).hexdigest()
session = "shell-acceptance-" + uuid.uuid4().hex[:12]


class Connection(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.settimeout(20)
        self.sock.connect(sock)


def call(args=None, operation=None):
    conn = Connection("worker", timeout=20)
    if args is None:
        conn.request("GET", "/v1/info?session=" + session, headers={"X-CA-Workspace": scope})
    else:
        body = json.dumps({"scope": scope, "session": session, "id": operation or "", "args": {"workspace": "server", **args}})
        conn.request("POST", "/v1/shell", body, {"Content-Type": "application/json"})
    response = conn.getresponse()
    data = response.read()
    conn.close()
    assert response.status == 200, (response.status, data[:1500])
    return json.loads(data)


def run(command, **options):
    operation = uuid.uuid4().hex
    result = call({"action": "run", "command": command, **options}, operation)
    deadline = time.monotonic() + 180
    while result["status"] in ("running", "cancel_requested"):
        assert time.monotonic() < deadline, "operation did not settle"
        time.sleep(0.3)
        result = call({"action": "status", "operation_id": operation})
    assert result["status"] == "succeeded", result
    return result


info = call()
assert info["backend"] == "bubblewrap" and info["persistent_home"] and info["package_proxy"]
run("""set -eu
test ! -e /etc/chat-agent
test ! -e /var/lib/chat-agent
test ! -e /proc/1/root/etc/chat-agent
test ! -w /proc/sys/kernel/core_pattern
mkdir -p project "$HOME/.config/chat-agent"
printf 'export CA_ACCEPTANCE=persisted\n' > "$HOME/.config/chat-agent/env.sh"
cd project
python3 -m venv .venv
.venv/bin/pip install --quiet --disable-pip-version-check packaging==24.2
.venv/bin/python -c 'import json, packaging; open("result.json", "w").write(json.dumps({"package": packaging.__version__, "answer": 6*7}))'
""", mode="workspace-write", timeout_seconds=180)
assert call()["workdir"] == "project", "working directory was not preserved"
result = run("test \"$CA_ACCEPTANCE\" = persisted && .venv/bin/python -c 'import packaging; print(packaging.__version__)' && cat result.json", mode="read-only")
assert '24.2' in result["stdout"] and '42' in result["stdout"]
run("""python3 - <<'PY'
import http.server, threading, urllib.request
s = http.server.HTTPServer(('127.0.0.1', 0), http.server.SimpleHTTPRequestHandler)
t = threading.Thread(target=s.serve_forever); t.start()
try:
    assert b'42' in urllib.request.urlopen('http://127.0.0.1:%d/result.json' % s.server_port).read()
finally:
    s.shutdown(); t.join(); s.server_close()
PY
""", mode="read-only")
operation = uuid.uuid4().hex
result = call({"action": "run", "command": "sleep 120", "background": True}, operation)
assert result["status"] == "running"
call({"action": "cancel", "operation_id": operation})
for _ in range(50):
    result = call({"action": "status", "operation_id": operation})
    if result["status"] == "canceled":
        break
    time.sleep(0.1)
assert result["status"] == "canceled", result
print(json.dumps({"status": "passed", "backend": info["backend"], "checks": ["host-isolation", "pip-install", "cwd-and-env-continuity", "read-only-dependencies", "loopback", "cancel"], "artifact": "project/result.json"}))
