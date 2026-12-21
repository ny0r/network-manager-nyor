#!/usr/bin/env bash
# Builds the portable Windows EXE and its checksum (needs Go 1.24+; no other dependencies).
set -euo pipefail
VERSION="${1:?usage: ./build.sh 1.2.3}"
mkdir -p dist
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-H=windowsgui -s -w -X main.version=${VERSION}" -o dist/NYOR-Network-Manager.exe .
(cd dist && sha256sum NYOR-Network-Manager.exe | awk '{print $1"  NYOR-Network-Manager.exe"}' > NYOR-Network-Manager.exe.sha256)
echo "Built dist/NYOR-Network-Manager.exe (v${VERSION})"
echo "Publish a GitHub release tagged v${VERSION} with BOTH files from dist/ attached."
