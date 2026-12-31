#!/bin/bash
# Builds dist/dingo. With CODESIGN_IDENTITY set it is signed too, so macOS keeps
# the permissions it was given from one build to the next.
set -eo pipefail
cd "$(dirname "$0")"
go build -o dist/dingo .
if [ -n "$CODESIGN_IDENTITY" ]; then
	codesign --force --sign "$CODESIGN_IDENTITY" --identifier "${CODESIGN_ID:-dingo}" dist/dingo
fi
