# R2 Adversarial Review — Glue (round2)

Method: falsification-first. Each GLUE-N claim from `artifacts/review-10r/round1/glue.md` re-checked against source at cited lines. Verdicts: confirmed / refuted / downgrade / upgrade. Severity shown as `orig -> r2`.

## GLUE-1 | P1 -> P1 | confirmed
- Claim: CI all `ubuntu-latest`, no windows cross-compile; windows-tagged glue never compiled.
- Evidence:
  - `.github/workflows/ci.yml:9,24,39,55` — all four jobs `runs-on: ubuntu-latest`; steps are `go build ./...` (:21), `go vet ./...` (:36), `go test ./...` (:52) with no `GOOS` env, no matrix, no `windows-latest`.
  - `.github/workflows/docker.yml:16,55` — both jobs `ubuntu-latest`; docker job builds `platforms: linux/amd64,linux/arm64` (:89) only.
  - Windows-tagged files (exist, `//go:build windows` at :1): `utils/callback_proc_windows.go`, `utils/processlist_windows.go`, `utils/memlimit_windows.go`, `stdout_windows.go` (package main, repo root). On a linux runner `go build/vet ./...` excludes them by constraint — the claim "never compiled" is literally true.
  - ios/android files also excluded: `utils/path_ios.go:1` (`//go:build ios`), `utils/path_android.go:1` (`//go:build android`), each imports `github.com/wailsapp/wails/v3/pkg/application` — also never compiled in CI.
  - Makefile confirms windows is a supported release target: `Makefile:54,57,60` (`GOOS=windows` amd64/arm64/386), `Makefile:63-67` darwin, `Makefile:70-81` build-all.
- Falsification attempt: searched `.github/workflows/**` for `GOOS`, `windows-latest`, `matrix` — zero hits outside `artifacts/`. No hidden cross-compile job exists.
- Caveat (does not change verdict): `stdout_windows.go`'s `getStdout` has no callers (prior rounds), so that file alone is low-risk; but `callback_proc_windows.go` (Job Object, unsafe) and `processlist_windows.go` are live production paths on Windows startup (`utils/instance.go:173` gate). A type error there merges green.
- Verdict: **confirmed, P1 stands.**

## GLUE-2 | P2 -> P2 | confirmed
- Claim: `.dockerignore` misses orphan temp files with secrets (`.subctl-*.tmp`, `*.tmp-*`), nested `.env`, `*.pem`/`*.key`.
- Evidence: `.dockerignore:70-79` excludes `.env`, `.env.*` (root-only patterns, no `**/`), `config/auth.json`, `config/config.yaml`, `config/config.yaml.bak.*`, `config/auth-initial-password.txt`, `config/cache/`. No pattern matches `config/.subctl-*.tmp` (created by `cmd/subctl/main.go:116` `os.CreateTemp(dir, ".subctl-*.tmp")`) or `config/config.yaml.tmp-*` (`app/atomicfile.go:33` `base+".tmp-*"`). `Dockerfile:15` `COPY . .` pulls them into the builder layer.
- Nuance: final image copies only the binary (`Dockerfile:46`), so exposure is builder-layer/cache only — exactly as R1 stated. Verdict **confirmed, P2 stands.**

## GLUE-3 | P2 -> P3 | downgrade
- Claim: whitelist TOCTOU — check uses `realScript`, exec uses pathname string `realScript`, window between EvalSymlinks and exec.
- Evidence: `utils/callback.go:65` EvalSymlinks -> `realScript`; whitelist :75-78; exec :129 `buildCallbackCmd(ctx, realScript)`. The comment at :118-125 explicitly claims "改为检查与执行同路径后，这个窗口自然消失" — but the pathname-based race remains: replacing the file at `realScript` between :65 and :129 still swaps content.
- Why downgrade to P3: R1's own reachability admits "requires write access to output/ ... same trust domain that can already place scripts in output/". An attacker with output/ write can already drop an arbitrary script there and have it whitelisted-executed; the swap grants nothing new except bypassing the is-inside-output intent for a path already inside output. The residual window is real but impact-bounded to the operator's own trust domain. Code comment at :90-94 acknowledges it as accepted boundary.
- Verdict: **downgrade P2 -> P3** (fact correct, severity overstated).

## GLUE-4 | P2 -> P2 | confirmed
- Claim: `utils/notify.go:235` logs raw `proxyURL` (may embed userinfo); redactor exists and is used elsewhere (:99, :125).
- Evidence: `utils/notify.go:235` `slog.Warn("代理地址无效...", "proxy", proxyURL, ...)` — raw. `redactNotifyURL` defined :79-92, used at :99 and :125 for sibling lines. `proxyURL` originates from `system-proxy` config (`utils/notify.go:232` `if proxyURL != ""`).
- Verdict: **confirmed, P2 stands.**

## GLUE-5 | P2 -> P2 | confirmed
- Claim: stale-instance PID race — identity checked once, then Signal/Kill by PID without revalidation; `processAliveToday` only checks existence; relative `-f` normalized against new process cwd.
- Evidence: `utils/instance.go:30-52` `selectStaleInstances` validates exe+cmdline once; `terminateStaleInstance` :123-143 does `proc.Signal` (:131) then a 3s loop calling `processAliveToday(pid)` (:134) then `proc.Kill()` (:140) with no revalidation. `processAliveToday` :152-163 only checks PID presence in enumeration. `normalizeInstancePath` :59 `filepath.Abs(p)` resolves relative `-f` paths against the *current* process cwd; `configPathFromCmdline` :74-87 returns the raw token.
- Note: `instance.go:70-73` comment acknowledges "对端进程的工作目录无从得知" yet `normalizeInstancePath` still Abs-resolves — the misclassification concern stands.
- Verdict: **confirmed, P2 stands** (narrow timing window, as R1 conceded).

## GLUE-6 | P2 -> P2 | confirmed
- Claim: `exec.Command("powershell", ...).Output()` no timeout; `processAliveToday` respawns PowerShell every 100ms up to 3s.
- Evidence: `utils/processlist_windows.go:32` `exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script).Output()` — no `CommandContext`. `utils/instance.go:133-138` loop sleeps 100ms and calls `processAliveToday` (:152) which calls `listProcessInstances()` (:153) — a fresh PowerShell spawn per iteration, up to ~30 in 3s. `PurgeStaleInstances` gate at `instance.go:173` (windows only, every startup).
- Verdict: **confirmed, P2 stands.**

## GLUE-7 | P2 -> P2 | confirmed
- Claim: fixed temp name `dbPath + ".tmp"` in both decompress and install paths; no Sync before rename; concurrent writers interleave.
- Evidence: `assets/maxmind_db_process.go:107` `tmpPath := targetPath + ".tmp"` (decompress), `:283` `tmpPath := dbPath + ".tmp"` (install). `decompressEmbeddedMMDB` :115 opens with `O_TRUNC`, writes (:127), closes (:132), validates (:139), renames (:143) — no `Sync` anywhere in file. `installMMDBDownload` :290-296 same pattern. Contrast `app/atomicfile.go:45` `f.Sync()` + dir sync :64-67.
- Concurrency reachability (cron update vs check-round open) is as R1 described; validate-before-rename mitigates truncation but not mixed-writer interleave on the shared `.tmp`.
- Verdict: **confirmed, P2 stands.**

## GLUE-8 | P2 -> P2 | confirmed
- Claim: `subctl get sub-urls` / `get groups.0.urls` prints full URLs with `?token=` because whole-section redaction misses single-segment slice fields and >=3-segment group sub-paths.
- Evidence: `cmd/subctl/config_cmds.go:213-218` — `len(segs)==1` returns false unless `"groups"`; `:227-230` — groups paths with `len(segs) >= 3` return false. Non-whole paths fall to `maskSensitiveValue` (:315), which at :336-341 only strips query for a scalar string and returns slices/maps verbatim (:340 `return v.Interface()`).
- Verdict: **confirmed, P2 stands.**

## GLUE-9 | P2 -> P2 | confirmed
- Claim: `saveConfig` lossy rewrite (comments/key order destroyed, unknown keys dropped), no Sync, second-resolution backup silently skipped on read failure.
- Evidence: `cmd/subctl/main.go:92-95` comment admits lossy Marshal; `:103` backup only if `rerr == nil` (silent skip otherwise); `:104` backup name `20060102-150405` (second resolution); `:116-136` CreateTemp+Write+Close+Rename with no `Sync` (contrast `app/atomicfile.go:45,64-67`).
- Verdict: **confirmed, P2 stands.**

## GLUE-10 | P2 -> P2 | confirmed
- Claim: two independent sources for login/setup/share pages; vite-built `dist/auth/*.html` reference root paths (`/login.js`, `/chunks/...`, `/auth.css`) that don't exist under the `/static` mount; editing either source doesn't affect the served page.
- Evidence:
  - Server source: `webui/templates/login.html:9-14` references `/static/dist/app.css`, `/static/dist/auth.css`, `/static/dist/login.js`; loaded via `app/server.go:146` `ParseFS(webui.TemplatesFS, ...)`; static mount `app/server.go:149-150` `router.StaticFS(StaticPrefix, ...)` with `StaticPrefix=/static`.
  - Vite source: `frontend/auth/login.html:9` (`/src/auth/main-login.tsx` source) builds to `webui/static/dist/auth/login.html:6-10` referencing `/login.js`, `/chunks/...`, `/auth.css` — root-absolute, not under `/static`. These files exist on disk (`webui/static/dist/auth/{login,setup,share}.html`) and are embedded via `webui/embed.go:9-10`, but no route serves them.
  - `frontend/vite.config.ts:12-17` lists all four entries including the three auth pages.
- Verdict: **confirmed, P2 stands.** (Dead artifacts shipped; drift undetectable by CI dist gate.)

## GLUE-11 | P2 -> P2 | confirmed
- Claim: fixed unhashed entry names (`app.js`/`login.js`/`setup.js`); embed.FS zero modtime defeats revalidation; no Cache-Control in glue layer → stale JS after upgrade.
- Evidence: `frontend/vite.config.ts:20` `entryFileNames: (chunk) => `${chunk.name}.js}`` (only chunks hashed, :21). `webui/embed.go:9-10` embed. `app/server.go:150` `router.StaticFS` serves with no Cache-Control override in the glue layer (the `noStoreMiddleware` at `app/server.go:86-91` is applied to specific route groups, not the static mount).
- Nuance: this is the documented CLAUDE sec.20 pain ("普通 reload 会用缓存的旧 JS"); not new, but still unfixed.
- Verdict: **confirmed, P2 stands.**

## GLUE-12 | P2 -> P2 | confirmed (secondarily noted)
- Claim: `io.ReadAll(resp.Body)` unbounded in `makeRequest`; `updateSubs` returns nil whenever ok>0 even if some providers failed.
- Evidence: `utils/updatesubs.go:93` `body, err := io.ReadAll(resp.Body)` — no `LimitReader`. Client timeouts exist (:30-33, :58-68) bounding time not bytes. `utils/updatesubs.go:228-231` — returns error only when `ok == 0`; partial failure returns nil.
- Reachability as R1 stated: operator-configured `MihomoAPIURL`, usually local — robustness issue.
- Verdict: **confirmed, P2 stands.**

## GLUE-13 | P3 -> P3 | confirmed
- Claim: SIGTERM during checking goes to `beginShutdown`; `Shutdown` never joins the checking goroutine; 8s fallback's `BeforeExitHook` is an empty func.
- Evidence: `utils/signal.go:88-99` — SIGTERM during checking falls through to `beginShutdown` (only SIGINT first-press is swallowed, :93-96). `app/app.go:245-247` `utils.BeforeExitHook = func() {}` — empty. `app/app.go:831-904` `Shutdown` waits only for HTTP server (5s, :894-896); no wait on checking goroutine.
- Verdict: **confirmed, P3 stands.**

## GLUE-14 | P3 -> P3 | confirmed
- Claim: shebang check `os.ReadFile(realScript)` loads whole script before timeout context exists; `cmd.Env` passes full environment.
- Evidence: `utils/callback.go:105` `content, err := os.ReadFile(realScript)` (whole file, only bytes [0:2] inspected at :108), before `:126` context creation. `:135` `cmd.Env = append(os.Environ(), ...)`.
- Verdict: **confirmed, P3 stands** (operator-trusted script; robustness/least-privilege).

## GLUE-15 | P3 -> P3 | confirmed
- Claim: `set` splits []string on commas (mangles URLs with commas, empty clears silently); almost no post-write validation (only rule-preset pre-checked).
- Evidence: `cmd/subctl/config_cmds.go:541-552` `strings.Split(raw, ",")` with empty parts skipped — a URL `https://x/?a=1,b=2` becomes two entries. `:373-375` only rule-preset is validated before `setPath` (:376) and `saveConfig` (:380) with no re-run of validate problems.
- Verdict: **confirmed, P3 stands.**

## GLUE-16 | P3 -> P3 | confirmed
- Claim: `emptyOutDir: false` → stale hashed chunks accumulate in git/embed; CI forces committing new chunks but not deleting orphans.
- Evidence: `frontend/vite.config.ts:9-10` `emptyOutDir: false` with multi-entry rationale comment. Current tree has superseded chunks alongside current ones (e.g. `webui/static/dist/chunks/AuthShell.BUgEDeCg.js` vs `AuthShell.CxA4A0yo.js`, `auth.BzZZIqSi.js` vs `auth.BInNKEwg.js` both present). `webui/embed.go:10` embeds all of `static/*`.
- Note: R1's fix (single vite invocation already builds all four inputs at `vite.config.ts:12-17`, so `emptyOutDir: true` is safe) is correct.
- Verdict: **confirmed, P3 stands.**

## GLUE-17 | P3 -> P3 | confirmed
- Claim: no top-level `permissions:`; actions pinned to major tags only; no `-race`/govulncheck/golangci; docker job no `timeout-minutes`; unpinned base images; no HEALTHCHECK.
- Evidence:
  - `permissions:` — zero hits in `.github/workflows/**` (grep).
  - Actions: `ci.yml:13,16,28,31,43,62` (`checkout@v7`, `setup-go@v5`, `setup-node@v4`), `docker.yml:61,64,67,74,86` — major tags only.
  - No `go test -race`, no govulncheck/golangci steps in either workflow (grep: only `timeout-minutes` hits). `.dockerignore:21` references `.golangci-lint.yml` which does not exist on disk.
  - Docker job timeout: `docker.yml:53-55` job `docker` has no `timeout-minutes` (verify job at :17 has 30; ci jobs all have 30 at `ci.yml:10,25,40,56`).
  - `Dockerfile:2` `golang:1.24-bookworm`, `:32` `busybox:glibc` — mutable tags, no digest. No `HEALTHCHECK` in Dockerfile (grep: zero hits).
- Verdict: **confirmed, P3 stands** (hardening class).

---

## Summary

| Verdict | Count | IDs |
|---|---|---|
| confirmed | 16 | GLUE-1,2,4,5,6,7,8,9,10,11,12,13,14,15,16,17 |
| downgrade | 1 | GLUE-3 (P2 -> P3) |
| refuted | 0 | — |
| upgrade | 0 | — |

P1 after R2: GLUE-1 only.
P2 after R2: GLUE-2,4,5,6,7,8,9,10,11,12 (10 items).
P3 after R2: GLUE-3,13,14,15,16,17 (6 items).

Most overstated: **GLUE-3** — the TOCTOU window is real but the attacker precondition (write access to `output/`) already grants whitelisted script execution; severity P2 overstated the marginal gain. Downgraded to P3.
