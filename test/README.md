# Test harness — fake intranet update server

End-to-end test rig for the Zed Fork auto-update flow. Brings up an nginx
container that serves a seeded `releases/fork/...` tree, so a locally built
Zed Fork client can be pointed at it and exercise the
`poll → fetch → SHA verify → download → install` path against real HTTP
without touching GitHub or any production intranet host.

**Production deploy is bare-metal systemd** (see `../deploy/`). This compose
harness is test-only.

## Quick start

```bash
cd intranet-update-server/test
cp .env.example .env             # edit if needed (port, version strings)
./seed.sh                        # generate ./data/* + compute SHA256
docker compose up -d             # start nginx
curl http://127.0.0.1:18080/releases/fork/latest/asset
```

Then set `auto_update_server_url` in your Zed Fork client's `settings.json`:

```jsonc
{
  "auto_update_server_url": "http://127.0.0.1:18080",
  "auto_update": true
}
```

Trigger a manual check via the Zed command palette (`auto update: check`) or
wait the 1h auto-poll interval.

## What the test exercises end-to-end

1. **poll** — Fork channel + valid `auto_update_server_url` → `should_poll` true
   → start_polling fires.
2. **fetch** — `GET http://127.0.0.1:18080/releases/fork/latest/asset` returns
   the seeded JSON `{version, url, sha256}`.
3. **compare** — `check_fork(installed, fetched)` → fetched (default
   `99.99.99-fork.99`) > installed → newer.
4. **download** — Client GETs the `url` and streams the bytes to
   `<exe>/updates/<filename>`.
5. **SHA verify** — Client recomputes SHA-256 over the downloaded file and
   compares case-insensitively to `sha256` from the JSON. Pass.
6. **install** — Client invokes the downloaded "installer". Since
   `seed.sh` writes random bytes (NOT a real Inno installer), this step
   **fails by design**. The `AutoUpdateStatus` transitions to `Errored`
   for a manual check or `Idle` for an automatic poll. Everything up to
   and including the SHA verify ran end-to-end.

If you want the full "Update Ready — Restart" notification + actual
install, replace the random-bytes file with a real Inno installer
(e.g. a prior `Zed-Fork-*.exe` you built locally), recompute the SHA-256
with `sha256sum -b`, and update `asset.json` accordingly. The
`seed.sh` script does not currently support real-installer mode; either
edit `seed.sh` or do it manually.

## Files

| Path | What |
|---|---|
| `docker-compose.yml` | nginx-alpine service definition |
| `.env.example` | Configuration template (copy to `.env`) |
| `nginx.test.conf` | nginx site config — locked-down vs production but same routes |
| `seed.sh` | Generates `./data/*` from `.env` values |
| `data/` | Seeded release tree. Gitignored. Recreated by `seed.sh`. |
| `logs/` | nginx access + error log. Gitignored. |

## Security posture

This rig is designed for localhost-only testing:

- **Binds to 127.0.0.1 by default** (`TEST_BIND_ADDR=127.0.0.1`). Override
  to `0.0.0.0` only if you need the Windows host to reach a WSL container
  on the LAN. Be aware: a permissive Windows firewall + `0.0.0.0` =
  anyone on the LAN can hit the fake server.
- **No admin endpoint, no auth backend**. nginx serves static files only.
  The production server has the same property — the worker writes files
  out-of-band, nginx serves them read-only.
- **Container hardening**: `read_only: true` root FS, `no-new-privileges`,
  `cap_drop: [ALL]` + the minimum cap_add nginx needs.
- **Log discipline mirrors production spec section 7.5**: the access
  log_format records `$remote_addr`, `$request_method`, `$uri`,
  `$status`, `$body_bytes_sent`. NEVER `$args` / `$query_string` /
  `$request`. Fork clients send empty `metrics_id` / `system_id` /
  `is_staff` query keys; the key NAMES alone would fingerprint the
  fork in upstream logs. This test harness mirrors that discipline so
  the operator can curl-test the leak guard:

  ```bash
  curl 'http://127.0.0.1:18080/releases/fork/latest/asset?metrics_id=abc&system_id=def'
  grep -E 'abc|def' logs/zed-fork-update.log
  # expected: zero matches
  ```

- **HTTP only**, no TLS. Spec section 11 defers TLS to a later phase.
  For LAN-exposed test rigs, terminate TLS at a reverse proxy if
  desired; the rig itself is plain HTTP.

## Reset / regenerate

```bash
docker compose down -v
rm -rf ./data ./logs
./seed.sh
docker compose up -d
```

## Reusing the same client across runs

The `<exe>/updates/` directory is wiped on each `InstallerDir::new()`
call (Windows-specific cleanup). To force a fresh poll after seeding a
NEW fake version, just trigger another manual `auto update: check`
from the client palette — no client-side state needs clearing.

If the client status sticks at `Errored` from a prior install failure,
restart the client (the status is in-memory, not persisted).
