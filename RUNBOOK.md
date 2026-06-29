# RUNBOOK — Zed fork intranet update server

Operations guide for `zed-fork-update-worker` + nginx.

Audience: the on-call engineer for the internal Zed distribution.
Companion to `ROADMAP.md` (design) and the upstream spec at
`docs/fork-update-system.spec.md` (protocol contract).

---

## 1. Server prerequisites

- Linux host (Debian 12 / Ubuntu 22.04+ tested).
- `nginx`, `systemd`, `flock` (`util-linux`), `curl`, `jq`.
- Go 1.22+ on a build host (not required on the runtime host — ship the
  compiled binary).
- DNS: `intra.update.corp` (or whatever you chose in
  `config.example.yaml -> server.base_url`) resolves to this host on the
  intranet.

## 2. One-time install

### 2.1 Build the worker binary

On a build host:

```bash
git clone <internal-mirror>/intranet-update-server
cd intranet-update-server
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -ldflags='-s -w' -o zed-fork-update-worker ./cmd/worker
```

Copy the resulting binary to the runtime host's `/usr/local/bin/`.

### 2.2 Create the service user and directories

On the runtime host as root:

```bash
useradd --system --no-create-home --shell /usr/sbin/nologin zed-update

install -d -o root      -g root      -m 0755 /etc/zed-fork-update-worker
install -d -o zed-update -g zed-update -m 0755 /var/lib/zed-fork-update-worker
install -d -o zed-update -g zed-update -m 0755 /var/www/zed-fork-update
install -d -o zed-update -g zed-update -m 0755 /var/www/zed-fork-update/blob
install -d -o zed-update -g zed-update -m 0755 /var/www/zed-fork-update/releases/fork
```

### 2.3 Provision the GitHub token

Generate a fine-grained PAT on `github.com` with read-only access to the
fork repo (`Contents: Read`, `Metadata: Read`). Save it on the runtime host:

```bash
install -m 0600 -o zed-update -g zed-update /dev/null /etc/zed-fork-update-worker/gh-token
# paste the token, then save
$EDITOR /etc/zed-fork-update-worker/gh-token
```

The trailing newline is OK — the binary `strings.TrimSpace`s the file.

### 2.4 Drop in the config

```bash
install -m 0644 -o root -g root \
  /path/to/intranet-update-server/config.example.yaml \
  /etc/zed-fork-update-worker/config.yaml
$EDITOR /etc/zed-fork-update-worker/config.yaml
```

Required edits: `github.owner`, `github.repo`, `server.base_url`.

### 2.5 Install the systemd units

```bash
install -m 0644 deploy/zed-fork-update-worker.service /etc/systemd/system/
install -m 0644 deploy/zed-fork-update-worker.timer   /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now zed-fork-update-worker.timer
```

Sanity-check:

```bash
systemctl list-timers zed-fork-update-worker.timer
systemctl status      zed-fork-update-worker.timer
```

Force-trigger a first run:

```bash
systemctl start zed-fork-update-worker.service
journalctl -u zed-fork-update-worker -n 50 --no-pager
```

After the first successful run you should see
`/var/www/zed-fork-update/releases/fork/<ver>/asset.json` and
`/var/www/zed-fork-update/releases/fork/latest` (symlink).

### 2.6 Install nginx

```bash
apt install -y nginx
install -m 0644 deploy/nginx.conf /etc/nginx/sites-available/zed-fork-update
ln -sf /etc/nginx/sites-available/zed-fork-update /etc/nginx/sites-enabled/zed-fork-update
nginx -t && systemctl reload nginx
```

### 2.7 Pre-launch checklist — access log MUST be telemetry-free

Spec §7.5 is non-negotiable. Verify before announcing the service:

```bash
curl -s 'http://intra.update.corp/releases/fork/latest/asset?metrics_id=abc&system_id=def' >/dev/null
grep -E 'abc|def' /var/log/nginx/zed-fork-update.log
```

The `grep` MUST return zero lines. If it matches anything, the log format
fell back to `combined` or a previous `access_log` directive is still
active — fix that, do not ship.

Also verify the manifest endpoint:

```bash
curl -s http://intra.update.corp/releases/fork/latest/asset | jq .
# Expect: {"version":"...","url":"http://intra.update.corp/blob/...","sha256":"<hex>"}
```

---

## 3. Token rotation

The binary re-reads the token file on every run, so rotation is just:

```bash
$EDITOR /etc/zed-fork-update-worker/gh-token   # paste new PAT
```

No service restart required. The next timer-fired run picks it up.
Revoke the old PAT on `github.com` after one successful run with the new
one (look for the `worker run complete` log line).

If the PAT expires unannounced: clients keep working off the existing
`latest`, but no new releases get mirrored until the token is replaced.
`journalctl -u zed-fork-update-worker` shows `401 Bad credentials`.

---

## 4. Common operations

### 4.1 Tail the worker log

```bash
journalctl -u zed-fork-update-worker -f
```

The worker writes to stderr; systemd captures it.

### 4.2 Force a poll outside the 5-minute window

```bash
systemctl start zed-fork-update-worker.service
```

Returns immediately (`Type=oneshot`); wait for the next `worker run
complete` log line.

### 4.3 Disk full / cleanup old versions

The worker never deletes anything by itself. To prune (keep newest 10):

```bash
cd /var/www/zed-fork-update/releases/fork
ls -d [0-9]*-fork.[0-9]* | sort -V | head -n -10 | xargs -r rm -rf
# Also delete orphaned blob binaries — match by name from removed asset.json's url field.
```

Then force-run the worker so `latest` is recomputed against what's left.

You can rerun the worker manually to recompute the symlink without
mirroring any new release:

```bash
systemctl start zed-fork-update-worker.service
```

If the only remaining versions are all valid the symlink stays the same;
if you accidentally removed the current `latest` target, the worker
relatches it to the highest remaining version automatically.

### 4.4 A bad tag was mirrored — how do I remove it?

Two-step (the GitHub side and the local mirror):

1. Remove the local copy:

   ```bash
   ver=0.250.0-fork.7   # the offender
   rm -rf /var/www/zed-fork-update/releases/fork/$ver
   rm  /var/www/zed-fork-update/blob/Zed-Fork-${ver}-windows-x64.exe
   ```

2. Either delete the tag on GitHub (`git push origin :v$ver`) **or** the
   worker will re-mirror it on the next poll. If the tag is bad but you
   cannot delete it (history-preserving policy), tighten the regex in
   `gh.IsForkTag` temporarily and rebuild.

3. Force a worker run to relatch `latest`:

   ```bash
   systemctl start zed-fork-update-worker.service
   ```

### 4.5 GitHub rate limit hit

At 5-min poll, 5000 req/h PAT quota, with ~3 GH API calls per run, we
spend ~36 req/h — three orders of magnitude under the cap. If you ever
see `403 rate limit exceeded` it means something else is using the same
PAT. Rotate to a dedicated one.

---

## 5. Failure modes (cross-reference spec §13)

| Symptom in `journalctl` | Cause | Action |
|---|---|---|
| `401 Bad credentials` | PAT expired/revoked | §3 token rotation |
| `403 rate limit exceeded` | PAT shared with other automation | dedicated PAT |
| `warn: skipping vX-fork.Y: incomplete release` | CI half-finished | check GH Actions, retag if needed |
| `warn: skipping vX-fork.Y: sha256 mismatch` | corrupt download or tampered file | retry; if persistent, escalate to fork CI |
| `warn: skipping vX-fork.Y: empty release body` | bump script bypassed | dev must re-run `bump-fork-version` with notes |
| `warn: update latest: no valid versions in ...` | first-ever boot with no successful pull yet | wait for next poll; check token first |
| nginx 404 on `/releases/fork/latest/asset` | symlink missing (worker has never landed a release) | force-run the worker; check token & connectivity |
| `flock: ... Resource temporarily unavailable` (from `systemctl status`) | previous run still going | benign; next timer fires in 5 min |

---

## 6. Uninstall

```bash
systemctl disable --now zed-fork-update-worker.timer
systemctl stop zed-fork-update-worker.service
rm /etc/systemd/system/zed-fork-update-worker.{service,timer}
systemctl daemon-reload

rm -f /usr/local/bin/zed-fork-update-worker
rm -rf /etc/zed-fork-update-worker
rm -rf /var/lib/zed-fork-update-worker
# Leave /var/www/zed-fork-update in place if existing clients still need to download.
# Otherwise: rm -rf /var/www/zed-fork-update

rm /etc/nginx/sites-enabled/zed-fork-update
nginx -t && systemctl reload nginx

userdel zed-update
```
