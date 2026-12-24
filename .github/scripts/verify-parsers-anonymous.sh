#!/usr/bin/env bash
# Prove the just-published parser artifact can be pulled with NO credentials.
#
set -euo pipefail

REGISTRY="${PARSERS_REGISTRY:-ghcr.io}"
REPO="${PARSERS_REPO:?PARSERS_REPO is required (e.g. datamitsu/datamitsu-parsers)}"
DIGEST="${PARSERS_DIGEST:?PARSERS_DIGEST is required (sha256:<64 hex>)}"
SHA256="${PARSERS_SHA256:?PARSERS_SHA256 is required (the module sha256, sha256:<64 hex>)}"
SHA256="${SHA256#sha256:}"

CONTROL_ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
STAGING=$(mktemp -d)
trap 'rm -rf -- "$STAGING"' EXIT
go -C "$CONTROL_ROOT" run ./internal/releaseoci --anonymous graph copy \
  "${REGISTRY}/${REPO}" "$DIGEST" "oci:${STAGING}" checked

echo "→ anonymous manifest pull of ${REPO}@${DIGEST}"
MANIFEST_SHA256=$(sha256sum "$STAGING/blobs/sha256/${DIGEST#sha256:}" | awk '{print $1}')
if [[ "sha256:$MANIFEST_SHA256" != "$DIGEST" ]]; then
  echo "error: the anonymously pulled manifest hashes sha256:$MANIFEST_SHA256, expected $DIGEST" >&2
  exit 1
fi

echo "→ anonymous blob pull, verifying it hashes to ${SHA256}"
ACTUAL=$(sha256sum "$STAGING/blobs/sha256/${SHA256}" | awk '{print $1}')
if [[ "$ACTUAL" != "$SHA256" ]]; then
  echo "error: the anonymously pulled blob hashes ${ACTUAL}, expected ${SHA256}" >&2
  exit 1
fi

echo "✓ ${REGISTRY}/${REPO}@${DIGEST} pulls anonymously and its layer is the published module"
