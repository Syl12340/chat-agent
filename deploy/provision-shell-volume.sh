#!/bin/sh
# Run once as root, with Core and Worker stopped and their data backed up.
set -eu
umask 077
image=/var/lib/chat-agent-task-volume.ext4
volume=/var/lib/chat-agent-task-volume
workspace=/var/lib/chat-agent/workspace
homes=/var/lib/chat-agent-shell/homes
scratch=/var/lib/chat-agent/shell-scratch

test "$(id -u)" -eq 0
for unit in chat-agent.service chat-agent-shell-worker.service; do
    test "$(systemctl show -p MainPID --value "$unit")" = 0
done
test ! -e "$image"
for path in "$volume" "$workspace" "$homes" "$scratch"; do
    test ! -L "$path"
    ! mountpoint -q "$path"
done
test "$(df -Pk /var/lib | awk 'NR == 2 {print $4}')" -ge 5242880
# Preallocate so a guest cannot take additional space from Core as the image fills.
install -d -m 0755 "$volume"
install -d -o chat-agent -g chat-agent -m 0700 "$workspace" "$homes" "$scratch"
fallocate -l 2G "$image"
mkfs.ext4 -q -m 0 -N 131072 "$image"
mount -o loop,nodev,nosuid "$image" "$volume"
cleanup() {
    rc=$?
    trap - EXIT
    if [ "$rc" -ne 0 ]; then
        for path in "$scratch" "$homes" "$workspace" "$volume"; do
            if mountpoint -q "$path"; then umount "$path" || true; fi
        done
    fi
    exit "$rc"
}
trap cleanup EXIT
install -d -o chat-agent -g chat-agent -m 0700 "$volume/workspace" "$volume/homes" "$volume/scratch"
cp -a "$workspace/." "$volume/workspace/"
cp -a "$homes/." "$volume/homes/"
install -d -o chat-agent -g chat-agent -m 0700 "$volume/homes/.scratch"
mount --bind "$volume/workspace" "$workspace"
mount --bind "$volume/homes" "$homes"
mount --bind "$volume/scratch" "$scratch"
test "$(stat -c %d "$workspace")" = "$(stat -c %d "$homes")"
test "$(stat -c %d "$workspace")" != "$(stat -c %d /var/lib/chat-agent)"
next=$(mktemp /etc/.ca-fstab-XXXXXX)
cp -p /etc/fstab "$next"
cat >> "$next" <<EOF

# chat-agent bounded execution volume
$image $volume ext4 loop,nodev,nosuid,nofail 0 0
$volume/workspace $workspace none bind,nofail,x-systemd.requires-mounts-for=$volume 0 0
$volume/homes $homes none bind,nofail,x-systemd.requires-mounts-for=$volume 0 0
$volume/scratch $scratch none bind,nofail,x-systemd.requires-mounts-for=$volume 0 0
EOF
mv -T "$next" /etc/fstab
trap - EXIT
