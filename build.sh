#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p third_party
archive=third_party/sleuthkit-4.15.0-win32.zip
digest=c2ebab8105b893d97bd8ce35b88e01985e2a106efc97f03adf95840a631b20ce
if [[ ! -f "$archive" ]]; then
  curl --fail --location --retry 3 https://github.com/sleuthkit/sleuthkit/releases/download/sleuthkit-4.15.0/sleuthkit-4.15.0-win32.zip -o "$archive.partial"
  mv "$archive.partial" "$archive"
fi
echo "$digest  $archive" | sha256sum -c -
go test -v ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o MokRecovery.exe .
sha256sum MokRecovery.exe > SHA256SUMS.txt
