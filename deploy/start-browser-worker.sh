#!/bin/sh
set -eu
umask 077
HOME=$(mktemp -d)
export HOME
export LD_LIBRARY_PATH=/opt/google/chrome/runtime-libs/usr/lib/x86_64-linux-gnu

# CDP is confined to the accepted local socket. Chromium keeps its user
# namespace and renderer sandboxes and cannot originate network requests.
exec /opt/google/chrome/chrome --remote-debugging-pipe --headless \
    --no-first-run --no-default-browser-check --disable-background-networking \
    --disable-gpu --disable-crash-reporter --disable-dev-shm-usage \
    --disable-setuid-sandbox --renderer-process-limit=2 --user-data-dir="$HOME/profile" \
    about:blank 3<&0 4>&1 </dev/null >/dev/null
