#!/bin/sh
# Checks every file of this tree against SHA256SUMS. For the full check (signatures, attestations) use: nebula ext tree verify
set -eu
cd "$(dirname "$0")"
sha256sum -c SHA256SUMS
echo "files ok. Signatures: nebula ext tree verify . --index-key <the index.pub you pinned>"
