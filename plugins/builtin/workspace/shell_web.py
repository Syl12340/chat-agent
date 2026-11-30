#!/usr/bin/python3 -I
"""Client for the per-operation Chat Agent web pipes."""

import fcntl
import json
import os
import sys


def main():
    if len(sys.argv) != 3 or sys.argv[1] not in ("fetch", "search"):
        print("usage: ca-web {fetch URL | search QUERY}", file=sys.stderr)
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
    except (OSError, ValueError):
        print("ca-web: broker is unavailable or its operation ended", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
