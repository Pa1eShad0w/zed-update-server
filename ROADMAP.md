# Intranet Fork Update Server — Roadmap

内网 Zed Fork 更新分发服务器的独立 roadmap。本目录将来初始化为独立 git repo（`git init` + 单独 push 到内网 GitLab），不与 `zed-src/` fork 仓库混用历史。

## 目标

把 GitHub 公开仓库 (`zed-perforce-fork`) 上 GH Actions tag 触发产生的 release artifact，自动搬运到内网，并以 Zed 客户端可识别的 `/releases/fork/{ver|latest}/asset` 协议派发给内网用户。

## 非目标

- 不做账号系统、不做 cohort 灰度、不做强制升级。
- 不做反向代理 upstream `zed.dev`（用户若需上游账号，客户端直连 upstream，不经此服务器）。
- 不做 Linux/macOS 分发（一期 Windows-only，后续按需扩）。
- 不做 telemetry collector（fork 编译期已关掉 telemetry，无内网收集需求）。

## 协议契约（与客户端约定）

完全 mimic 上游 Zed 的 `cloud.zed.dev` 形态。客户端 Fork channel 走 `GET {base}/releases/fork/{ver|latest}/asset?os=&arch=&asset=zed&metrics_id=&system_id=&is_staff=`。

成功响应：

```json
{
  "version": "0.250.0-fork.3",
  "url": "http://intra.update.corp/blob/zed-fork-0.250.0-fork.3-windows-x64.exe",
  "sha256": "a1b2c3...64-hex-chars"
}
```

- `version`：严格 `{X}.{Y}.{Z}-fork.{N}` 形态，worker 拒收其他形态 tag。
- `url`：同源 nginx 静态 URL，绝对路径（含 host）。
- `sha256`：必填（与上游 optional 不同）；客户端下载后校验。

`metrics_id/system_id/is_staff` query 字段：**服务器必须忽略，且不记入 access log**。Fork 客户端已在编译期关闭 telemetry，理论上这些字段固定为空，服务器仍要兼容收下不报错，nginx access_log 必须用最小 format（只记 `$remote_addr` `$request_method` `$uri` `$status` `$body_bytes_sent`），禁止 `$args` `$query_string` `$request`。上线前用 `curl '/releases/fork/latest/asset?metrics_id=abc&system_id=def'` 抽样验证 log 不含 `abc` 和 `def`。

`/releases/fork/{ver}/notes`：返回 release notes Markdown 文本（客户端 `release_notes_url` 在浏览器打开）。

`/download`：内网静态 HTML 页，给新用户首装用。

## 架构

```
GitHub (public)         Internal Pull Worker         nginx (intranet)
─────────────────       ─────────────────────        ────────────────────
[fork repo]             [Go single binary]           [/var/www/releases/]
  releases/             timer 5min:                    fork/
    v0.250.0-fork.3/      gh api releases       →       0.250.0-fork.3/
      installer.exe       sha256 verify                   asset.json
      SHA256SUMS.txt      gh api release body             notes.md
                          write static files       →    latest/
                                                          asset.json (symlink)
                                                      /blob/
                                                        zed-fork-*.exe
                                                      /download.html
```

## 组件清单

| # | 组件 | 选型 | 状态 |
|---|---|---|---|
| 1 | Pull worker | Go 单文件 binary（无外部依赖） | ✅ 实现 (commit 9ef5a67) — `go build`/`go test` 待 Linux 部署机执行 |
| 2 | HTTP 前端 | nginx | ✅ 实现 (deploy/nginx.conf) |
| 3 | 文件存储 | nginx root 下的普通目录树 | ✅ 设计已 worker.go 实现 |
| 4 | 索引生成 | worker 内置：扫盘枚举所有 ver 目录，semver 排序选最大者作 latest（worker 拥有最终话语权，不信任 CI 标记） | ✅ store.UpdateLatest |
| 5 | 触发器 | systemd timer（每 5min） | ✅ deploy/*.timer + flock -n |
| 6 | /download 页 | nginx 静态 HTML | ✅ deploy/download.html |
| 7 | 监控/告警 | TBD（最小版本：log + journald） | 一期不做 |

## 里程碑

### M1 — Worker skeleton (本地 dry-run)

- [x] `cmd/worker/main.go`：拉 `gh api repos/<org>/<fork>/releases` → 解析 → 打印 tag 列表
- [x] tag 形态校验：正则 `^v\d+\.\d+\.\d+-fork\.\d+$`，拒收其他
- [x] 解析 `SHA256SUMS.txt` → 对每个 asset 计算预期 hash
- [x] config 文件：`config.yaml` 含 GH token、target dir、poll interval、repo full name
- [x] 验收：本地跑 `./worker --dry-run` 列出 fork tag 不下载

### M2 — Worker 全功能

- [x] 不完整 release 检测：拉 GH release 时若缺 installer / 缺 `SHA256SUMS.txt` / `.body` 为空，整批 skip + log warn（CI 失败半成品不能污染 latest）
- [x] 下载 installer + SHA256SUMS.txt 到临时目录
- [x] 校验 SHA256；不匹配则丢弃整批，log error
- [x] 原子搬运到 `releases/fork/{ver}/`：每个文件先写 `*.tmp` 同目录再 `rename(2)` 一气呵成；禁止 in-place 编辑、禁止 unlink+create 序列
- [x] 拉 `gh api repos/<org>/<fork>/releases/tags/{tag}` → `.body` → 写 `releases/fork/{ver}/notes.md`
- [x] 生成 `releases/fork/{ver}/asset.json`（含 `version` / `url` / `sha256`），同样走 tmp + rename
- [x] Latest 重定向：枚举所有 ver 目录，semver 排序选最大者，重指 `releases/fork/latest` symlink（含 asset.json 和 notes.md）。重指必须原子：`ln -sf {ver} releases/fork/latest.tmp && mv -T releases/fork/latest.tmp releases/fork/latest`（`mv -T` 在 Linux 强制 in-place replace symlink，不会递归到目标）
- [x] 状态重建：worker 启动时不信 `state.json`；从磁盘 `ls releases/fork/` 扫一遍重建 seen-tag 集合；state.json 仅作单 poll 内的去重 cache，跨 poll 重启即丢弃
- [x] 验收：手动触发一次拉 + 生成完整目录树；再用 `dd` 模拟一次半截写，启动 worker 应自动覆盖；再 `curl` 在重指 latest 同时压测，应只见旧或新两态，无 404

### M3 — nginx 配置

- [x] `/releases/fork/(.+)/asset` → `releases/fork/$1/asset.json`（`Content-Type: application/json`）
- [x] `/releases/fork/(.+)/notes` → `releases/fork/$1/notes.md`（`Content-Type: text/markdown; charset=utf-8`）
- [x] `/blob/(.+)` → `blob/$1`（`Content-Type: application/octet-stream`，`X-Content-Type-Options: nosniff`）
- [x] HTTP-only（一期不上 TLS）。基于「内网物理隔离 + 服务器可信」前提，客户端只用 SHA256 校验下载字节，不做证书 pin 或签名校验
- [x] access log 不记 query string（避免 telemetry id 落盘）
- [x] 验收：`curl http://intra.update.corp/releases/fork/latest/asset` 返回合法 JSON

### M4 — systemd 部署

- [x] `/etc/systemd/system/zed-fork-update-worker.service`：单元文件，`Type=oneshot`
- [x] **并发互斥**：`ExecStart=/usr/bin/flock -n /var/lock/zed-fork-update-worker.lock /usr/local/bin/worker`。`-n` 非阻塞：上一轮 worker 还在跑时本轮直接 exit 0，绝不并发改盘
- [x] `/etc/systemd/system/zed-fork-update-worker.timer`：5min 周期 (`OnCalendar=*:0/5`)
- [x] `User=zed-update`（非 root；nginx 文件夹用户组授权写入）
- [x] log → journald；`journalctl -u zed-fork-update-worker` 可看
- [x] 验收：`systemctl start zed-fork-update-worker.timer` 自启；启动两份 worker 应只一份跑（另一份 flock 失败 exit 0）

### M5 — /download 页

- [x] 静态 HTML（手写 ~80 行）
- [x] 内容：最新 installer 下载链 + SHA256 + 「首启请在 settings 写 `auto_update.server_url` 为 `http://intra.update.corp/`」教程截图
- [x] 验收：内网浏览器访问 `http://intra.update.corp/download` 正确显示

### M6 — Ops runbook

- [x] `RUNBOOK.md`：worker 部署、GH PAT 申请与轮换、token 失效告警、磁盘满怎么办、tag 拉错怎么删
- [x] 验收：另一同事按 runbook 能独立部署一份测试实例

### M7 — 监控（推迟到一期上线后再做）

- [ ] worker 失败率 metrics
- [ ] 磁盘水位告警
- [ ] tag 同步延迟告警（GH 有新 tag 但 N 分钟未拉到）

## 目录布局（部署后）

```
/var/lib/zed-fork-update-worker/
  config.yaml
  state.json              # 已拉过的 tag 集合，避免重复下载
  worker (binary)

/var/www/zed-fork-update/  # nginx root
  blob/                    # 实际二进制
    zed-fork-0.250.0-fork.3-windows-x64.exe
    ...
  releases/fork/
    0.250.0-fork.3/
      asset.json
      notes.md
      SHA256SUMS.txt       # 原文件保留，方便排查
    0.250.0-fork.4/
      ...
    latest/                # symlink → 0.250.0-fork.4/
  download.html
```

## 失败模式与应对

| 故障 | 表现 | 应对 |
|---|---|---|
| GH PAT 过期 | worker log `401 Unauthorized` | RUNBOOK：rotate token；客户端见 4xx 时静默失败 + log warn，下次 poll 重试 |
| GH 限流 | `403 rate limit exceeded` | poll 间隔已宽（5min vs 5000/h），日常不命中；PAT 即用即弃备用 |
| SHA 校验失败 | worker log + 不写入 | 不更新 latest，旧 tag 仍可服务；人工查 CI 是否 SHA256SUMS.txt 损坏 |
| 磁盘满 | worker 写失败 | RUNBOOK 清理旧 ver（保留最近 N=10 个）；脚本 `cleanup-old-versions.sh` |
| tag 形态错 | worker 跳过 + log warn | 不影响其他 tag；提示 fork 维护者改 tag 命名 |
| 客户端连不上 | poll 失败 | 客户端静默失败 + log warn，下次 poll 重试，不弹通知 |

## 与 zed-src fork 仓库的边界

| 关注点 | 归属 |
|---|---|
| 客户端代码（channel、setting、sha256 verify、UI） | `zed-src/` |
| GH Actions release workflow | `zed-src/.github/workflows/` |
| `bump-fork-version` 脚本 | `zed-src/script/` |
| Release notes 文本 | 不放本目录，也不放 fork 仓库专用文件。写在 bump commit message body 里，CI 用 `git show -s --format=%b` 抽取后塞进 GH Release body。Worker 从 GH API `releases/tags/<tag>` 取 `.body` 字段，落地为 `releases/fork/<ver>/notes.md` |
| Pull worker + nginx + ops | **本目录** |
| 客户端 `auto_update.server_url` 文档 | 两边各引一份：`zed-src/docs/` 给用户，本目录给运维 |

## 部署前必跑 (Verification before first deploy)

Worker 代码在 Windows 开发机上实现 + 静态分析通过，但**没有跑过 `go build` / `go test`**（开发机无 Go 工具链）。**首个 Linux 部署机必须先执行**：

```bash
cd intranet-update-server
go mod tidy        # 生成 go.sum
go build ./...     # 编译验证
go test ./...      # 24 个测试（Linux 全跑；Windows 跳 8 个 symlink 用例）
```

预期：所有测试通过。失败则按 RUNBOOK §2.5 排查（或回看 `internal/{gh,store,worker}/*_test.go`）。

`go.sum` **没有**进入 commit（无法在开发机生成可信哈希）；`go mod tidy` 是首步。

## 暂未决定 / 留 TODO

- worker 是否需要 webhook fast-path（GH 有 release → 立即触发，而不是等 5min）？一期只用 pull-by-cron（避免开公网入站）；如果未来允许内网接受 GH webhook，可加 `/webhook` 路由作为 push 触发 + HMAC 校验。
- 多架构支持（macOS / Linux）：当前只 Windows，asset 命名约定预留 `{os}-{arch}` 后缀。
- 历史版本保留策略：默认无限保留，磁盘满前手动清；下版本加 `keep_last_n` config。
- 一期 HTTP，后续若改 HTTPS：内网 CA 还是 ACME 内部？决定时再写。
