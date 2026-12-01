#!/bin/sh
set -eu

if [ "$#" -ne 3 ] ||
   ! printf '%s\n' "$1" | grep -Eq '^docker\.io/library/debian@sha256:[0-9a-f]{64}$' ||
   ! printf '%s\n' "$2" | grep -Eq '^docker\.io/library/golang@sha256:[0-9a-f]{64}$'; then
    printf '%s\n' 'Usage: sh deploy/vm-image/build-rootfs.sh docker.io/library/debian@sha256:<digest> docker.io/library/golang@sha256:<digest> /absolute/graph-root' >&2
    exit 2
fi
case "$3" in
    /*) ;;
    *) printf '%s\n' 'Graph root must be an absolute path' >&2; exit 2 ;;
esac
repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
context=$(mktemp -d)
trap 'rm -r -- "$context"' 0
cd "$repo"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$context/ca-guestd" ./cmd/ca-guestd
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$context/ca-hypercall" ./cmd/ca-hypercall
cp deploy/vm-image/Dockerfile "$context/Dockerfile"
podman --remote=false --root="$3" --storage-driver=overlay build \
    --platform linux/amd64 --pull=missing --build-arg "BASE_IMAGE=$1" --build-arg "GO_IMAGE=$2" \
    --iidfile "$context/image-id" "$context" >&2
cat "$context/image-id"
