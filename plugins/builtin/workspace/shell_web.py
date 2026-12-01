#!/usr/bin/python3 -I
"""Client for the per-operation Chat Agent web pipes."""

import fcntl
import json
import os
import sys


def main():
    if len(sys.argv) == 2 and sys.argv[1] in ("help", "--help", "-h"):
        print(json.dumps({
            "usage": "ca-web fetch URL | ca-web search QUERY | ca-web get URL",
            "request_limit": 6,
            "response_limit_bytes": 65536,
            "network": "host broker; public destinations under host policy",
            "output": "JSON with code, result and optional failure",
            "exit_codes": {"0": "OK or LOW_RELEVANCE", "1": "request failed", "2": "invalid arguments"},
            "notes": ["Help does not consume a web request.",
                      "Quote URLs and multi-word queries.",
                      "LOW_RELEVANCE is not verified evidence; read candidate pages.",
                      "With allowed_domains, get returns a temporary path to a file up to 8 MiB.",
                      "Copy the file into the workspace if needed after this operation."]
        }, ensure_ascii=False))
        return 0
    if len(sys.argv) != 3 or sys.argv[1] not in ("fetch", "search", "get"):
        print("usage: ca-web {fetch URL | search QUERY | get URL}", file=sys.stderr)
        return 2
    request = (json.dumps({"action": sys.argv[1], "value": sys.argv[2]},
                          ensure_ascii=False) + "\n").encode()
    if len(request) >= 4096:
        print("ca-web: request too long", file=sys.stderr)
        return 2
    try:
        with open(os.path.join(os.environ["TMPDIR"], "ca-web.lock"), "ab") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            os.write(3, request)
            with os.fdopen(4, "rb", buffering=0) as responses:
                response = responses.readline(65537)
        if not response or len(response) > 65536:
            raise ValueError("broker closed")
        outcome = json.loads(response)["code"]
        sys.stdout.buffer.write(response)
        return 0 if outcome in ("OK", "LOW_RELEVANCE") else 1
    except (OSError, ValueError, KeyError):
        print("ca-web: broker is unavailable or its operation ended", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
