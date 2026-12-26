#!/bin/sh
set -eu

listen=${CHAT_HTTP_LISTEN:-127.0.0.1:9991}
binary=${CHAT_BINARY:-/opt/chat-agent/current/chat-agent}

# Local in-process shell budget: one 384 MiB task plus the 128 MiB reserve
# written below (384 + 128 = 512 MiB). The independent worker service keeps its
# own env file and concurrency gate; this default only applies to this process.
CHAT_SHELL_TASK_MEMORY_BYTES="${CHAT_SHELL_TASK_MEMORY_BYTES:-402653184}"
export CHAT_SHELL_TASK_MEMORY_BYTES

prepare_shell_cgroup() {
    # The main process starts in DelegateSubgroup=manager. Only the unit's own
    # delegated cgroup subtree is writable inside its mount namespace.
    unit=/sys/fs/cgroup/system.slice/chat-agent.service
    [ "${CHAT_SHELL_CGROUP_ROOT:-}" = "$unit/shell" ] || return 1
    IFS= read -r current < /proc/self/cgroup || return 1
    [ "$current" = "0::/system.slice/chat-agent.service/manager" ] || return 1
    printf '%s\n' '+cpu +memory +pids' > "$unit/cgroup.subtree_control" || return 1
    mkdir -p "$unit/shell" || return 1
    # Must hold the per-task limit (default 384 MiB) plus the 128 MiB reserve;
    # the code verifies this ceiling before writing per-task memory.max.
    printf '%s\n' '536870912' > "$unit/shell/memory.max" || return 1
    printf '%s\n' '0' > "$unit/shell/memory.swap.max" || return 1
    printf '%s\n' '48' > "$unit/shell/pids.max" || return 1
    printf '%s\n' '+cpu +memory +pids' > "$unit/shell/cgroup.subtree_control" || return 1
}

if [ "${CHAT_SHELL_MANAGE_CGROUP:-0}" = 1 ]; then
    if prepare_shell_cgroup; then
        echo 'Task cgroup ready (512 MiB combined workspace shell budget).'
    else
        echo 'Task cgroup initialization failed; background workspace shell is unavailable.' >&2
        unset CHAT_SHELL_CGROUP_ROOT
    fi
fi

case "${CHAT_MODE:-demo}" in
    demo) set -- -demo -data "${CHAT_DATA_DIR:-/var/lib/chat-agent/demo-sessions}" ;;
    live)
        if [ -z "${CHAT_BASE_URL:-}" ] || [ -z "${CHAT_API_KEY:-}" ] || [ -z "${CHAT_MODEL:-}" ]; then
            echo 'Live mode requires CHAT_BASE_URL, CHAT_API_KEY and CHAT_MODEL.' >&2
            exit 1
        fi
        case "$CHAT_BASE_URL" in
            https://*) ;;
            *) echo 'Live mode requires an HTTPS model endpoint.' >&2; exit 1 ;;
        esac
        set -- -data "${CHAT_DATA_DIR:-/var/lib/chat-agent/sessions}"
        ;;
    *) echo 'CHAT_MODE must be demo or live.' >&2; exit 1 ;;
esac
if [ -n "${CHAT_INSTANCE:-}" ]; then
    set -- "$@" -instance "$CHAT_INSTANCE"
fi

case "${CHAT_ENABLE_WEB:-0}" in
    0) ;;
    1) set -- "$@" -enable-web ;;
    *) echo 'CHAT_ENABLE_WEB must be 0 or 1.' >&2; exit 1 ;;
esac

# The turn budget covers every model call in one turn, not just one request: a
# turn that runs a tool and then asks the model to read the result spends it
# twice. The built-in default is a continuous loop with a five-minute wall-clock
# budget. Operators may restore explicit count ceilings without changing code.
if [ -n "${CHAT_TURN_TIMEOUT:-}" ]; then
    set -- "$@" -timeout "$CHAT_TURN_TIMEOUT"
fi
if [ -n "${CHAT_MAX_TURNS:-}" ]; then
    set -- "$@" -max-turns "$CHAT_MAX_TURNS"
fi
if [ -n "${CHAT_MAX_TOOLS:-}" ]; then
    set -- "$@" -max-tools "$CHAT_MAX_TOOLS"
fi

exec "$binary" -listen "$listen" "$@"
