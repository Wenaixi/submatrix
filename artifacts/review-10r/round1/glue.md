# R1 Glue Review (round1)

Scope: utils/**, cmd/**, assets/**, webui/** (embed/templates), Dockerfile, .dockerignore, .github/workflows/**, frontend/package.json + build config. Working tree reviewed (includes uncommitted changes on top of HEAD).

Baseline check vs CLAUDE.md section 37 glue conclusions: the claimed fixes are present in current code — signal ordering/SIGTERM semantics (utils/signal.go:84-125), callback timeout + process-tree kill + realScript exec (utils/callback.go:126-149, callback_proc_*.go), UpdateSubs timeouts/budget (utils/updatesubs.go:29-68,105-157), MMDB temp-file+validate+rename (assets/maxmind_db_process.go:102-147,279-300), subctl validate exit 2 (cmd/subctl/config_cmds.go:93, main.go:27-39), CI frontend dist gate (uncommitted), Docker non-root + VERSION/GITHUB_SHA args (Dockerfile:24-71). Items below are residual/new issues, not re-reports of those fixed items.

---

## GLUE-1 | P1 | .github/workflows/ci.yml:9,24,39,55; .github/workflows/docker.yml:16,55
- Evidence: every job uses `runs-on: ubuntu-latest` only; no GOOS matrix anywhere. Windows-only glue (utils/callback_proc_windows.go Job Object unsafe structs, utils/processlist_windows.go, utils/memlimit_windows.go, stdout_windows.go) and darwin/android/ios path files (utils/path_ios.go, path_android.go) are never compiled by CI; `go vet ./...` on Linux skips windows-tagged files.
- Reachability: any break in windows-tagged files merges green, breaks Windows build/release (Makefile has windows targets).
- Trigger: edit callback_proc_windows.go / processlist_windows.go with a type error.
- Fix: add a cross-compile job `GOOS=windows go build ./... && GOOS=windows go vet ./...` (and darwin) — no cgo needed anymore per CLAUDE sec.23 correction.
- Confidence: high.

## GLUE-2 | P2 | .dockerignore:70-79; Dockerfile:15
- Evidence: `.dockerignore` excludes config/auth.json, config.yaml, .bak.*, auth-initial-password.txt, config/cache/ — but not orphan temp files that carry the same plaintext secrets: subctl writes `config/.subctl-*.tmp` (cmd/subctl/main.go:116) and app atomic writes use `<base>.tmp-*` in the same dir (app/atomicfile.go CreateTemp). A crash/power loss mid-save leaves exactly those files behind. Also `.env`/`.env.*` rules (lines 70-72) only match repo-root, not nested (no `**/`), and `*.pem`/`*.key` are not excluded at all. All of it enters the builder layer via `COPY . .`.
- Reachability: local `docker build` after an interrupted config/auth save; leak channel is `--target builder`, buildx cache export/share (same channel documented for C-37).
- Trigger: kill subctl/app during saveConfig, then docker build on same tree.
- Fix: add `config/.subctl-*`, `config/*.tmp-*`, `**/*.tmp`, `**/.env`, `**/.env.*` (keep `!.env.example`), `*.pem`, `*.key` to .dockerignore.
- Confidence: medium-high (final image copies only the binary, so exposure is builder-layer only).

## GLUE-3 | P2 | utils/callback.go:65,96-115,129
- Evidence: whitelist check uses `EvalSymlinks` -> `realScript` (L65-78), but exec later runs the pathname string `realScript` (L129). Between check and exec, Stat/Chmod/ReadFile happen on the same pathname (L96-115). Code comment at L90-94 admits the residual window. Replacing the file (or re-pointing a symlink at that path) after L65 makes exec follow the new target outside output/.
- Reachability: requires write access to output/ in the window between EvalSymlinks and exec (same trust domain that can already place scripts in output/, so impact is bounded) — but the whitelist's whole value is defeating exactly this swap.
- Trigger: attacker/script-dropper with output/ write swaps output/x.sh -> symlink to /usr/bin/evil between check and exec.
- Fix: hold an open fd: os.Open(realScript), fstat/re-validate, then exec via /proc/self/fd/<fd> (unix) / execveat; on Windows re-EvalSymlinks immediately before exec to shrink the window.
- Confidence: high (code admits it).

## GLUE-4 | P2 | utils/notify.go:235
- Evidence: `slog.Warn("代理地址无效...", "proxy", proxyURL, ...)` logs the raw proxy URL. proxyURL comes from system-proxy config and commonly embeds userinfo (`http://user:pass@host:port`). A redactor exists (`redactNotifyURL`, L79) and is used for sibling log lines (L149), just not here.
- Reachability: any invalid proxy URL parse failure; logs are readable via /api/logs and retained (lumberjack MaxBackups 3 / MaxAge 7d).
- Trigger: set system-proxy to a malformed credentialed URL.
- Fix: log `redactNotifyURL(proxyURL)`.
- Confidence: high.

## GLUE-5 | P2 | utils/instance.go:131,152,172-195
- Evidence: stale-instance identity is checked once at enumeration, then (a) `terminateStaleInstance` signals by PID without re-validating exe/cmdline, and (b) `processAliveToday` (L152) checks only "PID still exists" during the 3s grace loop before `Kill()`. If the old instance exits and the PID is reused inside that window, Kill lands on an innocent process. Separately, relative `-f` paths are normalized with `filepath.Abs` against the *new* process's cwd (normalizeInstancePath), so an instance started from a different cwd with `-f config/config.yaml` can be misclassified as same-config (or a true stale instance missed).
- Reachability: Windows-only path, every startup (main.go:26). PID reuse within ~3s + heavy process churn.
- Trigger: old instance exits during grace period, OS recycles PID.
- Fix: re-run selectStaleInstances-style exe+cmdline validation immediately before Signal and again before Kill; treat relative -f from other processes as unverifiable (skip) instead of Abs-resolving against self cwd.
- Confidence: medium-high (logic certain, PID-reuse timing narrow).

## GLUE-6 | P2 | utils/processlist_windows.go:32; utils/instance.go:132-138,152-163
- Evidence: `exec.Command("powershell", ...).Output()` with no context/timeout. PurgeStaleInstances runs at every Windows startup (main.go:26) before Initialize; a hung/slow CIM query stalls startup indefinitely. Worse, `processAliveToday` re-enumerates via a fresh PowerShell spawn every 100ms for up to 3s (~30 spawns) per stale instance.
- Reachability: any Windows start; slow/AV-scanned PowerShell or constrained-language environments.
- Trigger: Get-CimInstance Win32_Process hangs on a wedged WMI provider.
- Fix: CommandContext with 5-10s timeout; cache one enumeration per grace loop (re-check only the target PID/exe).
- Confidence: high.

## GLUE-7 | P2 | assets/maxmind_db_process.go:107,115,143,283,296,405
- Evidence: both decompress and online-install use the fixed temp name `dbPath + ".tmp"` (L107, L283), and neither path calls Sync before Rename (no file or directory fsync anywhere in the file; contrast app/atomicfile.go which Syncs). Concurrent OpenMaxMindDB decompress vs UpdateGeoLite2DB install — or two concurrent opens after a corrupt-DB delete-retry — interleave writes into the same .tmp; validate can pass on one writer's bytes while rename publishes the other's mix. Crash after rename can also persist the directory entry without the data.
- Reachability: cron GeoIP update overlapping a check round that opens/rebuilds the DB (app/cron.go:208 vs check/check.go:458); power loss right after update.
- Trigger: overlapping update+open, or host crash post-rename -> truncated DB (mitigated only by OpenMaxMindDB delete-and-retry at L75-82).
- Fix: unique temp via os.CreateTemp in same dir + file Sync (+dir sync) before Rename, same as writeFileAtomic.
- Confidence: medium-high.

## GLUE-8 | P2 | cmd/subctl/config_cmds.go:205-233,326-354
- Evidence: whole-section redaction only triggers for paths `isWholeSectionPath` classifies as containers. Top-level slice fields (`sub-urls`, single segment, not "groups" -> false at L213-218) and group sub-paths with >=3 segments (`groups.0.urls` -> false at L227-230) fall through to `maskSensitiveValue`, which only strips query for scalar strings (L336-341) and returns slices/maps verbatim (L340). So `subctl get sub-urls` / `get groups.0.urls` prints full subscription URLs including `?token=`.
- Reachability: local CLI; the stated purpose of the redaction is preventing pasted output leaking credentials into issues/chats (maskKeyForCLI comment L613-618).
- Trigger: `subctl get sub-urls` in a bug report.
- Fix: route any non-scalar result (slice/map/struct) through redactYAMLValue regardless of path shape; keep scalar fast-path.
- Confidence: high.

## GLUE-9 | P2 | cmd/subctl/main.go:96-136
- Evidence: saveConfig marshals the whole struct (L97) — comment at L92-95 admits comments/key order are destroyed and unknown keys are dropped — using CreateTemp+Write+Close+Rename with no Sync (L116-136; contrast app/atomicfile.go). Backup is second-resolution timestamped (L104) and silently skipped if the read fails (L103), so two saves in one second overwrite the only backup.
- Reachability: any `subctl set` / `groups toggle`; crash/power loss after rename can yield an empty config (app-side .bak recovery only covers app writes).
- Trigger: set listen-port on a heavily commented config; comments and any not-yet-in-struct keys vanish; power loss post-rename loses the file content.
- Fix: line-level key edit (app/config_migrate.go renameKeyLine pattern) or at minimum Sync before/after rename + unique backup name (nanoseconds/random suffix) + fail loudly if backup read fails.
- Confidence: high (lossy rewrite admitted in code).

## GLUE-10 | P2 | webui/templates/login.html:13-14, setup.html, share.html; webui/static/dist/auth/login.html:8; frontend/vite.config.ts:12-17; webui/embed.go:6-10
- Evidence: two independent sources for login/setup/share pages. The server renders `webui/templates/*.html` via TemplatesFS (app/server.go:146,556,599), which hard-reference `/static/dist/*.js|css`. Vite separately builds `frontend/auth/*.html` into `webui/static/dist/auth/*.html` whose script tags point at root `/login.js`, `/chunks/...`, `/auth.css` — paths that do not exist under the StaticPrefix `/static` mount, i.e. dead/broken artifacts that are nevertheless embedded and shipped. Editing vite auth entries never changes the served page; editing templates never changes dist — CI's dist-diff gate (ci.yml frontend job) cannot detect template drift.
- Reachability: current login works only because templates are the live source; any maintainer trusting dist/auth or "fixing" vite entries breaks nothing visibly — or breaks login if routes ever switch.
- Trigger: change frontend/auth/login.html expecting effect; rebuild; commit; served page unchanged, CI green.
- Fix: single source — either serve dist/auth html (fixing its asset paths) or stop emittingdist/auth/*.html (drop those inputs, keep templates canonical) and add a CI check that templates/ exists and is non-empty.
- Confidence: high.

## GLUE-11 | P2 | frontend/vite.config.ts:20; webui/embed.go:10; app/server.go:149-150
- Evidence: `entryFileNames: (chunk) => `${chunk.name}.js}`` gives app.js/login.js/setup.js fixed, unhashed names (only chunks are hashed). html/templates reference those fixed names. StaticFS serves embed.FS files (zero modtime -> ineffective conditional revalidation), and no Cache-Control handling is set in the glue layer. Result: browsers/proxies keep serving stale app.js after an upgrade until manual cache clear — the exact pain CLAUDE sec.20 documents ("普通 reload 会用缓存的旧 JS").
- Reachability: every frontend deploy to existing users.
- Trigger: ship new app.js under same name (same-origin cache heuristic).
- Fix: hash entry names too (and reference via build) or serve entry/html with `Cache-Control: no-cache` / version query from template; simplest: hashed entries + templates generated from build.
- Confidence: high.

## GLUE-12 | P2 | utils/updatesubs.go:93,228-231
- Evidence: `io.ReadAll(resp.Body)` unbounded in makeRequest (L93) — client Timeout (60s) bounds time, not bytes; a misbehaving/compromised MihomoAPIURL endpoint can stream unbounded data into memory within that window. Secondarily, updateSubs returns nil whenever ok>0 even if some providers failed (L228-231), so partial failure is indistinguishable from success to callers (app ignores the return anyway, app/app.go:719).
- Reachability: MihomoAPIURL is operator-configured (often local), so exploit needs a hostile/broken local API — mostly an OOM/robustness issue.
- Trigger: /providers/proxies endpoint returns a huge/chunked-never-ending body.
- Fix: io.LimitReader with a sane cap (e.g. 32MB) like notify.go's 8KB error-body cap; return aggregated error when ok < len(names).
- Confidence: medium.

## GLUE-13 | P3 | utils/signal.go:88-99,111-115; app/app.go:245-249 (caller chain)
- Evidence: SIGTERM during checking goes straight to beginShutdown (by design, L91-92), which closes stop -> Run -> Shutdown cancels app ctx; Shutdown never joins the checking goroutine (it waits only for HTTP 5s + 500ms sleep). If the check goroutine is mid-SaveGroup (multi-file publish per group), process exit (normal return or 8s fallback) can cut between files, leaving an inconsistent group artifact set. The 8s fallback's BeforeExitHook is registered as an empty func by the app (app/app.go:245-247), so the fallback force-exit performs no flush of its own.
- Reachability: docker stop / systemd stop during a check round — i.e. the normal upgrade path.
- Trigger: SIGTERM while SaveGroup is writing group files.
- Fix: Shutdown waits (bounded, e.g. until exitTimeout budget) for checking==false before final exit; make BeforeExitHook flush shares or drop the misleading empty registration.
- Confidence: medium.

## GLUE-14 | P3 | utils/callback.go:105-115,135
- Evidence: shebang check does `os.ReadFile(realScript)` on the whole script (L105) although only the first 2 bytes are inspected (L108), and this happens before the timeout context is created (L126). A multi-GB file dropped in output/ is loaded fully into memory before any timeout applies. Also `cmd.Env = append(os.Environ(), ...)` (L135) passes the entire process environment (any injected secrets) to the script and its children.
- Reachability: script author is the operator (trusted), so this is robustness/least-privilege, not remote exploit.
- Trigger: oversized/no-shebang binary placed as callback script.
- Fix: read only 2 bytes (small ReadAt); pass a minimal env (PATH, HOME, SUCCESS_COUNT) instead of full environ.
- Confidence: high.

## GLUE-15 | P3 | cmd/subctl/config_cmds.go:360-386,541-552
- Evidence: `set` on []string splits the raw value on commas (L542) — a URL containing a comma is silently mangled into two entries, and an empty value silently clears the slice. Semantically, set performs almost no validation after writing: only rule-preset is pre-checked (L373-375); empty api-key, malformed listen-port, or bad URL schemes are persisted (validate's checks L35-73 are not re-run), leaving the next app start to cleanup (ensureCredentials regenerates keys).
- Reachability: headless operator scripting subctl (its stated purpose).
- Trigger: `subctl set groups.0.urls https://x/?a=1,b=2`; or `subctl set api-key ""`.
- Fix: accept YAML/JSON arrays for slice fields (or split only on whitespace for urls); run the validate problem-list after mutation and refuse to save on problems.
- Confidence: high.

## GLUE-16 | P3 | frontend/vite.config.ts:10
- Evidence: `emptyOutDir: false` (rationale comment: multi-entry shared output). Vite therefore never removes stale hashed chunks; every rebuild adds new hash-named chunks while old ones stay tracked in git and embedded in the binary (git ls-files already shows superseded chunk hashes alongside current ones; working tree has 3 untracked new chunks). Dist grows monotonically; CI porcelain check forces committing new chunks but nothing forces deleting orphans.
- Reachability: every frontend change.
- Trigger: repeated builds -> repo/binary bloat, higher chance of serving mixed-generation chunks.
- Fix: build all four entries in one vite invocation (already the case) and set emptyOutDir: true; the multi-entry concern applies to separate invocations, not one build with four inputs.
- Confidence: high.

## GLUE-17 | P3 | .github/workflows/ci.yml (whole file); .github/workflows/docker.yml:55; Dockerfile:2,32
- Evidence: no top-level `permissions:` (GITHUB_TOKEN gets default broad scope); actions pinned only to major tags (checkout@v7, setup-go@v5, etc.); no `go test -race`, no govulncheck/golangci-lint (the .dockerignore even references a .golangci-lint.yml that does not exist), no `npm audit`; the docker job has no timeout-minutes (default 360m for a QEMU multi-arch build); Dockerfile bases `golang:1.24-bookworm` and `busybox:glibc` are unpinned mutable tags; no HEALTHCHECK in either Dockerfile (busybox wget is available in the final image).
- Reachability: supply-chain/upstream drift and hung-build surfaces; a compromised action tag or base-image retag flows straight into published images.
- Trigger: upstream tag move; hung QEMU build burning runner time.
- Fix: `permissions: contents: read`, pin actions/base images by digest (or at least minor+patch), add timeout-minutes to docker job, add HEALTHCHECK using wget against /login or a dedicated health route, consider -race on the utils/cmd packages.
- Confidence: medium (hardening class, no single exploitable instance proven).

---

Summary: 17 items — P1: GLUE-1. P2: GLUE-2..GLUE-12. P3: GLUE-13..GLUE-17. No P0 found in glue scope; previously fixed section-37 glue items verified present.
