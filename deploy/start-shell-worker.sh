#!/bin/sh
set -eu

unit=/sys/fs/cgroup/system.slice/chat-agent-shell-worker.service
root="$unit/workloads"
printf '%s\n' '+cpu +memory +pids' > "$unit/cgroup.subtree_control"
mkdir -p "$root"
printf '%s\n' '+cpu +memory +pids' > "$root/cgroup.subtree_control"
export CHAT_SHELL_CGROUP_ROOT="$root"

exec /opt/chat-agent/current/chat-agent __shell-worker
