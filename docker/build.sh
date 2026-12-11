#!/usr/bin/env bash
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
image_id=$(mktemp)
trap 'rm -f -- "$image_id"' EXIT

docker buildx build --load --file "$root/docker/Dockerfile" \
	--tag stuntgres/postgres:18.6 --tag stuntgres/postgres:latest \
	--iidfile "$image_id" "$root"
cat "$image_id"
