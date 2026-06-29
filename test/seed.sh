#!/usr/bin/env bash
# Seed the ./data directory with a fake "latest" release the running
# nginx container can serve. Run this once after copying .env.example
# to .env (and editing if needed), before `docker compose up -d`.
#
# Usage:
#   cp .env.example .env
#   ./seed.sh
#   docker compose up -d
#
# Re-run to regenerate (e.g. after changing FAKE_NEW_VERSION in .env).
# Old seed is wiped on each run; no migration logic.

set -euo pipefail

cd "$(dirname "$0")"

if [ ! -f .env ]; then
    echo "error: .env not found. Run: cp .env.example .env" >&2
    exit 1
fi

# shellcheck disable=SC1091
set -a; . ./.env; set +a

FAKE_NEW_VERSION="${FAKE_NEW_VERSION:?set in .env}"
FAKE_INSTALLER_NAME="${FAKE_INSTALLER_NAME:?set in .env}"
FAKE_INSTALLER_KB="${FAKE_INSTALLER_KB:?set in .env}"
TEST_HTTP_PORT="${TEST_HTTP_PORT:-18080}"
TEST_BIND_ADDR="${TEST_BIND_ADDR:-127.0.0.1}"

DATA_DIR="./data"
RELEASES_DIR="$DATA_DIR/releases/fork"
BLOB_DIR="$DATA_DIR/blob"

# Wipe + recreate
rm -rf "$DATA_DIR"
mkdir -p "$RELEASES_DIR/$FAKE_NEW_VERSION" "$BLOB_DIR" "./logs"

# 1) Fake installer payload (random bytes; not a real .exe, by design).
INSTALLER_PATH="$BLOB_DIR/$FAKE_INSTALLER_NAME"
dd if=/dev/urandom of="$INSTALLER_PATH" bs=1024 count="$FAKE_INSTALLER_KB" status=none
ACTUAL_SHA=$(sha256sum -b "$INSTALLER_PATH" | awk '{print $1}')

echo "Generated $INSTALLER_PATH"
echo "  size:   $FAKE_INSTALLER_KB KB"
echo "  sha256: $ACTUAL_SHA"

# 2) SHA256SUMS.txt — same format the production worker would write.
echo "$ACTUAL_SHA *$FAKE_INSTALLER_NAME" > "$RELEASES_DIR/$FAKE_NEW_VERSION/SHA256SUMS.txt"

# 3) notes.md — fake release notes (ASCII-only, mirrors the spec contract).
cat > "$RELEASES_DIR/$FAKE_NEW_VERSION/notes.md" <<EOF
## Highlights

- Fake test release served from the local docker-compose harness.
- Triggers the auto_update poll -> fetch -> SHA verify -> download path
  end-to-end against a locally built Zed Fork client.
- Install step will fail (the payload is random bytes, not a real Inno
  installer) -- by design. The detection + download + verify path runs
  to completion before that failure.
EOF

# 4) asset.json — the contract endpoint a Zed Fork client polls.
# URL must be absolute (spec §6.2) and point at the host:port the client
# can actually reach. Default uses TEST_BIND_ADDR; override URL_HOST in
# .env if your client lives on a different machine than docker.
URL_HOST="${URL_HOST:-${TEST_BIND_ADDR}:${TEST_HTTP_PORT}}"
cat > "$RELEASES_DIR/$FAKE_NEW_VERSION/asset.json" <<EOF
{
  "version": "$FAKE_NEW_VERSION",
  "url": "http://$URL_HOST/blob/$FAKE_INSTALLER_NAME",
  "sha256": "$ACTUAL_SHA"
}
EOF

# 5) latest symlink. The worker uses `mv -T` for atomic replace; for the
# initial seed a plain symlink is fine.
ln -sfn "$FAKE_NEW_VERSION" "$RELEASES_DIR/latest"

# 6) Minimal download.html so / -> /download doesn't 404.
cat > "$DATA_DIR/download.html" <<EOF
<!doctype html>
<title>Zed Fork test harness</title>
<h1>Zed Fork test update server</h1>
<p>This is a docker-compose fake server. Point a locally built Zed Fork
client at <code>http://$URL_HOST</code> via the
<code>auto_update_server_url</code> setting.</p>
<p>Latest fake version: <code>$FAKE_NEW_VERSION</code></p>
EOF

echo ""
echo "Seed complete."
echo ""
echo "Next:"
echo "  docker compose up -d"
echo "  curl http://${TEST_BIND_ADDR}:${TEST_HTTP_PORT}/releases/fork/latest/asset"
echo ""
echo "Then set 'auto_update_server_url' in your Zed settings to:"
echo "  http://${TEST_BIND_ADDR}:${TEST_HTTP_PORT}"
