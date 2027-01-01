#!/bin/bash
set -euo pipefail

IMAGE="localhost/payguard:latest"
mkdir -p output

echo "Building Payguard image..."
podman build -f Containerfile.payguard -t "$IMAGE" .
podman save --format oci-archive -o output/payguard-image.tar "$IMAGE"
echo "Saved Payguard image archive to output/payguard-image.tar"
