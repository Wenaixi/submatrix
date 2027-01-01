"""同组启用开关单飞队列的真实浏览器验收（手工运行，不进 required 清单）。

用系统临时目录与空闲端口自建实例，绝不连接或终止本机 8199 上可能运行的进程；
参考 browser_smoke.py 的两轮首次启动与初始化/登录流程。页面 window.fetch 包装中：
第一笔 POST /api/groups/toggle 收到真实 200 后延迟 1800ms 才把 Response 交还应用；
第二次点击安排在第一笔点击后约 600ms 发出。延迟全部由这个固定包装器与固定点击
时刻控制，不做人工 sleep 观察自然时序。

断言：
1. 第二笔网络 toggle 的 start 晚于第一笔响应交还应用的时间，同组最大在途数为 1；
2. 两次点击结束后开关 aria-checked/checked=true 且 GET /api/groups 的 enabled=true；
3. 保存配置的 POST /api/groups 中目标组 enabled=true，保存后磁盘仍为 true；
4. 其它组成员与字段不变，页面无 console/page error。
"""
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parents[2]
PREFERRED_PORT = 18212
# 基线既有噪声：Vite 产物未配置 base，/admin 下的 modulepreload 相对链接被解析成
# 根路径 /chunks/<name> 而 404。只精确豁免这 5 个固定基线文件（含当前构建哈希）；
# /static/dist/chunks/...、其它 /chunks/ 文件或任何其它 404 都不在集合内，必须判失败。
BASELINE_PRELOAD_PATHS = (
    "/chunks/ConfigView.DUhCgL3n.js",
    "/chunks/vendor-react.DfPfl6xF.js",
    "/chunks/vendor.ny7xfhoJ.js",
    "/chunks/ErrorBoundary.BslwXZ09.js",
    "/chunks/shareUrl.C2grNUZ7.js",
)


def pick_free_port(preferred):
    """优先用 preferred，被占用则让系统挑一个空闲端口。

    与 browser_smoke.py 同口径：Windows 的 SO_REUSEADDR 允许绑定已被监听的端口，
    所以先真连一次确认是否被占；绝不探测 8199 这类本机既有实例端口。
    """
    def in_use(p):
        with socket.socket() as s:
            s.settimeout(0.3)
            try:
                s.connect(("127.0.0.1", p))
                return True
            except OSError:
                return False

    for candidate in (preferred, 0):
        if candidate and in_use(candidate):
            continue
        with socket.socket() as s:
            s.bind(("127.0.0.1", candidate))
            got = s.getsockname()[1]
        if candidate == 0 and in_use(got):
            continue
        return got
    raise RuntimeError("无法获取空闲端口")


def wait_port(port, timeout=45.0):
    end = time.time() + timeout
    while time.time() < end:
        with socket.socket() as s:
            s.settimeout(0.4)
            try:
                s.connect(("127.0.0.1", port))
                return True
            except OSError:
                time.sleep(0.25)
    return False


def configure_config(cfg, port):
    """逐行改写临时配置：监听端口与各组 enabled（第一个组 true，其余 false）。

    只动生成模板里的对应行，保留其它字段与行尾；返回第一个组的名字。
    """
    lines = cfg.read_text(encoding="utf-8").splitlines(keepends=True)
    out = []
    in_groups = False
    first_group = None
    current = None
    for line in lines:
        if line.startswith("groups:"):
            in_groups = True
            out.append(line)
            continue
        if in_groups and line.strip() and not line[0].isspace() \
                and not line.lstrip().startswith("#") and not line.lstrip().startswith("-"):
            in_groups = False
        stripped = line.lstrip()
        if stripped.startswith("listen-port:"):
            indent = line[: len(line) - len(stripped)]
            eol = "\r\n" if line.endswith("\r\n") else "\n"
            out.append("%slisten-port: ':%d'%s" % (indent, port, eol))
            continue
        if in_groups:
            m = re.match(r'^(\s*)-\s+name:\s*["\']?([A-Za-z0-9_-]+)', line)
            if m:
                current = m.group(2)
                if first_group is None:
                    first_group = current
                out.append(line)
                continue
            if current and re.match(r'^\s*enabled:', line):
                indent = line[: len(line) - len(stripped)]
                eol = "\r\n" if line.endswith("\r\n") else "\n"
                value = "true" if current == first_group else "false"
                out.append("%senabled: %s%s" % (indent, value, eol))
                continue
        out.append(line)
    cfg.write_text("".join(out), encoding="utf-8", newline="")
    return first_group


def disk_group_enabled(cfg, target):
    """从落盘 config.yaml 的 groups 段读取目标组的 enabled 值（True/False/None）。"""
    lines = cfg.read_text(encoding="utf-8").splitlines()
    in_groups = False
    item_indent = None
    blocks = []
    current = None
    for line in lines:
        if line.startswith("groups:"):
            in_groups = True
            continue
        if not in_groups:
            continue
        s = line.strip()
        if line and not line[0].isspace() and not s.startswith("-"):
            in_groups = False
            continue
        stripped = line.lstrip()
        indent = len(line) - len(stripped)
        # 组项首个键不一定是 name（goccy 按字母序输出时会先写 check-alive），
        # 所以按「与首个列表项同缩进的 - 」切块，再在块内找 name 与 enabled。
        if stripped.startswith("- "):
            if item_indent is None:
                item_indent = indent
            if indent == item_indent:
                current = [line]
                blocks.append(current)
                continue
        if current is not None:
            current.append(line)
    for block in blocks:
        name = None
        enabled = None
        for line in block:
            body = line.lstrip()
            if body.startswith("-"):
                body = re.sub(r'^-+\s*', '', body, count=1)
            m = re.match(r'^name:\s*["\']?([A-Za-z0-9_-]+)', body)
            if m:
                name = m.group(1)
            m2 = re.match(r'^enabled:\s*(\S+)', body)
            if m2:
                enabled = m2.group(1).strip('"\'') == "true"
        if name == target:
            return enabled
    return None


def read_initial_credentials(path):
    creds = path.read_text(encoding="utf-8")
    user = re.search(r"用户名[:：]\s*([^\s]+)", creds)
    pwd = re.search(r"密码[:：]\s*([^\s]+)", creds)
    if not user or not pwd:
        raise RuntimeError("初始密码文件格式不符: %s" % creds[:200])
    return user.group(1), pwd.group(1)


# 页面 fetch 包装：只记录并延迟目标 toggle / 保存请求，其它请求原样透传。
# 返回一个转发对象而不是改写原生 Response，正文仍由原 Response 消费；
# textDone 记录应用真正读走正文的时刻，用于确定两次点击都已结算。
INSTALL_FETCH_WRAPPER = r"""
() => {
  const orig = window.fetch.bind(window);
  window.__toggleTrace = {
    toggles: [], saves: [], inflight: 0,
    inflightByName: {}, maxInflightByName: {}
  };
  window.fetch = async function(input, init) {
    const url = typeof input === 'string' ? input : (input && input.url) || '';
    const method = String((init && init.method) || (input && input.method) || 'GET').toUpperCase();
    const path = url.split('?')[0];
    const isToggle = method === 'POST' && path.endsWith('/api/groups/toggle');
    const isSave = method === 'POST' && path.endsWith('/api/groups');
    if (!isToggle && !isSave) return orig(input, init);

    let body = null;
    if (init && init.body !== undefined) body = String(init.body);
    let name = null;
    if (isToggle && body) {
      try { name = JSON.parse(body).name; } catch (e) {}
    }
    const entry = { name: name, start: performance.now(), body: body };
    const trace = window.__toggleTrace;
    if (isToggle) {
      trace.inflight += 1;
      trace.inflightByName[name] = (trace.inflightByName[name] || 0) + 1;
      trace.maxInflightByName[name] = Math.max(
        trace.maxInflightByName[name] || 0, trace.inflightByName[name]);
      trace.toggles.push(entry);
    } else {
      trace.saves.push(entry);
    }

    let resp;
    try {
      resp = await orig(input, init);
    } catch (err) {
      if (isToggle) {
        trace.inflight -= 1;
        trace.inflightByName[name] -= 1;
      }
      throw err;
    }
    entry.status = resp.status;
    entry.gotResponse = performance.now();
    if (isToggle) {
      if (trace.toggles[0] === entry && resp.status === 200) {
        entry.delayMs = 1800;
        await new Promise(function(resolve) { setTimeout(resolve, 1800); });
      }
      entry.delivered = performance.now();
      trace.inflight -= 1;
      trace.inflightByName[name] -= 1;
    } else {
      entry.delivered = performance.now();
    }
    return {
      status: resp.status,
      ok: resp.ok,
      statusText: resp.statusText,
      headers: resp.headers,
      url: resp.url,
      redirected: resp.redirected,
      type: resp.type,
      text: async function() {
        const text = await resp.text();
        entry.textDone = performance.now();
        return text;
      },
      json: async function() {
        const data = await resp.json();
        entry.textDone = performance.now();
        return data;
      }
    };
  };
}
"""


def main():
    failures = []
    tmp = Path(tempfile.mkdtemp(prefix="submatrix-toggle-e2e-"))
    cfg = tmp / "config.yaml"
    log_path = tmp / "server.log"
    env = dict(os.environ)
    go_exe = os.environ.get("GO_BIN") or shutil.which("go")
    known_go = r"C:\Users\Administrator\sdk\go1.26.5\bin\go.exe"
    if not go_exe and os.path.exists(known_go):
        go_exe = known_go
    gobin = os.path.dirname(go_exe) if go_exe else r"C:\Users\Administrator\sdk\go1.26.5\bin"
    gitbin = r"C:\Program Files\Git\cmd"
    env["PATH"] = gobin + ";" + gitbin + ";" + env.get("PATH", "")

    procs = []
    log_fh = None
    browser = None
    port = pick_free_port(PREFERRED_PORT)
    print("临时目录: %s" % tmp)
    print("隔离端口: %d" % port)
    try:
        if not go_exe:
            failures.append("找不到 go 可执行文件，无法构建待测二进制")
            return 1
        exe = tmp / "submatrix-toggle-e2e.exe"
        build = subprocess.run(
            [go_exe, "build", "-o", str(exe), "."],
            cwd=str(ROOT), env=env, capture_output=True, text=True,
        )
        if build.returncode != 0:
            print("构建失败，无法进行真实浏览器验收：")
            print((build.stdout + build.stderr)[-2000:])
            return 1

        log_fh = open(log_path, "ab")
        listening = False
        for attempt in range(2):
            if cfg.exists():
                configure_config(cfg, port)
            proc = subprocess.Popen(
                [str(exe), "-f", str(cfg)],
                cwd=str(ROOT), env=env, stdout=log_fh, stderr=subprocess.STDOUT,
            )
            procs.append(proc)
            if wait_port(port, 45):
                listening = True
                break
            if attempt == 0:
                if proc.poll() is None:
                    try:
                        proc.wait(timeout=20)
                    except subprocess.TimeoutExpired:
                        proc.kill()
                text = log_path.read_text(encoding="utf-8", errors="replace") if log_path.exists() else ""
                if "请再次运行以加载配置" in text:
                    continue
            break
        if not listening:
            text = log_path.read_text(encoding="utf-8", errors="replace") if log_path.exists() else ""
            print("服务未能在第 %d 轮监听端口。" % (len(procs)))
            print(text[-1500:])
            return 1

        log_fh.flush()
        pw_file = tmp / "auth-initial-password.txt"
        if not pw_file.exists():
            failures.append("缺少初始密码文件 %s" % pw_file)
            return 1
        init_user, init_pwd = read_initial_credentials(pw_file)
        new_user, new_pwd = "admin", "ToggleE2E-Pass123!"

        with sync_playwright() as pw:
            channel = None
            for c in ("chrome", "msedge"):
                try:
                    pw.chromium.launch(channel=c, headless=True).close()
                    channel = c
                    break
                except Exception:
                    continue
            if channel is None:
                failures.append("本机没有可用的 Chrome/Edge channel，真实浏览器验收未执行")
                return 1
            print("浏览器内核: %s" % channel)
            browser = pw.chromium.launch(channel=channel, headless=True)
            page = browser.new_page(viewport={"width": 1280, "height": 900})
            errors = []
            preload_noise = []
            bad_responses = []
            page.on("response", lambda r: bad_responses.append((r.status, r.url))
                    if r.status >= 400 else None)
            baseline_preload_urls = {
                "http://127.0.0.1:%d%s" % (port, p) for p in BASELINE_PRELOAD_PATHS
            }

            def on_console(m):
                if m.type != "error":
                    return
                loc = (m.location or {}).get("url", "")
                msg = "console.error: %s @ %s" % (m.text, loc)
                # 只豁免固定白名单里根路径 /chunks/ 的 404；/static/dist/chunks/...
                # 或其它任何 404 都必须进 errors 判失败。
                if "Failed to load resource: the server responded with a status of 404" in m.text \
                        and loc in baseline_preload_urls:
                    preload_noise.append(loc)
                else:
                    errors.append(msg)
            page.on("console", on_console)
            page.on("pageerror", lambda e: errors.append("pageerror: %s" % e))

            base = "http://127.0.0.1:%d" % port
            page.goto(base + "/login", wait_until="domcontentloaded", timeout=90000)
            page.wait_for_selector("#username", timeout=30000)

            # 初始密码登录 -> 初始化管理员账号
            page.fill("#username", init_user)
            page.fill("#password", init_pwd)
            page.click("button.auth-submit")
            page.wait_for_selector("#setup-username", timeout=30000)
            page.fill("#setup-username", new_user)
            page.fill("#setup-password", new_pwd)
            page.fill("#setup-confirm", new_pwd)
            page.click("button.auth-submit")
            page.wait_for_selector("#username", timeout=30000)

            # 新账号重新登录 -> 分组页
            page.fill("#username", new_user)
            page.fill("#password", new_pwd)
            page.click("button.auth-submit")
            page.wait_for_function("() => location.pathname === '/admin'", timeout=30000)
            page.wait_for_selector("table caption#groups-table-caption, table caption", timeout=30000)

            groups_before = page.evaluate(
                "() => fetch('/api/groups').then(r => r.json()).then(d => d.groups)")
            if not groups_before:
                failures.append("分组页初始 GET /api/groups 未返回任何组")
                return 1
            target = next((g for g in groups_before if g.get("enabled") is True), None)
            if target is None:
                failures.append("初始没有启用的组（期望第一个组为 true）")
                return 1
            target_name = target["name"]
            page.wait_for_selector(
                'input[role="switch"][aria-label="启用分组 %s"]' % target_name,
                state="attached", timeout=30000)
            switch = page.locator('input[role="switch"][aria-label="启用分组 %s"]' % target_name)
            # 原生 checkbox 被样式隐藏，真实用户点的是外层可见的 label 轨道。
            toggle_control = switch.locator("xpath=ancestor::label[1]")
            if switch.get_attribute("aria-checked") != "true" or not switch.is_checked():
                failures.append("初始开关 UI 不是 true")
            print("目标组: %s（初始 enabled=true）" % target_name)

            page.evaluate(INSTALL_FETCH_WRAPPER)

            # 第一次点击后约 600ms 第二次点击；第一笔响应由包装器固定延迟 1800ms。
            first_click = time.monotonic()
            toggle_control.click()
            page.wait_for_function(
                "() => window.__toggleTrace && window.__toggleTrace.toggles.length >= 1",
                timeout=15000)
            elapsed_ms = (time.monotonic() - first_click) * 1000.0
            if elapsed_ms < 600.0:
                page.wait_for_timeout(600.0 - elapsed_ms)
            toggle_control.click()
            page.wait_for_function(
                "() => window.__toggleTrace.toggles.length >= 2", timeout=15000)

            # 等应用消费完两次 toggle 的正文（结算），再用两帧确认 React 渲染落地。
            page.wait_for_function(
                "() => { const t = window.__toggleTrace;"
                " return t.toggles.length >= 2 && t.inflight === 0 &&"
                " t.toggles.every(function(x) { return x.textDone !== undefined; }); }",
                timeout=20000)
            page.evaluate(
                "() => new Promise(function(resolve) {"
                " requestAnimationFrame(function() { requestAnimationFrame(resolve); }); })")

            trace = page.evaluate("() => window.__toggleTrace")
            toggles = trace.get("toggles", [])
            if len(toggles) < 2:
                failures.append("应观察到至少两笔 toggle 请求，实际 %d 笔" % len(toggles))
            else:
                t0, t1 = toggles[0], toggles[1]
                print("第一笔 toggle: start=%.1fms gotResponse=%.1fms delivered=%.1fms delay=%sms"
                      % (t0.get("start", -1), t0.get("gotResponse", -1),
                         t0.get("delivered", -1), t0.get("delayMs")))
                print("第二笔 toggle: start=%.1fms delivered=%.1fms"
                      % (t1.get("start", -1), t1.get("delivered", -1)))
                if not (t1.get("start", -1) > t0.get("delivered", 0)):
                    failures.append(
                        "第二笔 toggle 的 start=%.1fms 早于第一笔响应交还应用的时间 delivered=%.1fms，"
                        "同组请求发生并发（期望串行：第二笔 start 晚于第一笔 delivered）"
                        % (t1.get("start", -1), t0.get("delivered", -1)))
            max_inflight = trace.get("maxInflightByName", {}).get(target_name, 0)
            print("同组最大在途数: %s" % max_inflight)
            if max_inflight != 1:
                failures.append("同组最大在途数应为 1，实际 %s" % max_inflight)

            aria_checked = switch.get_attribute("aria-checked")
            checked = switch.is_checked()
            groups_after_clicks = page.evaluate(
                "() => fetch('/api/groups').then(r => r.json()).then(d => d.groups)")
            target_after_clicks = next(
                (g for g in groups_after_clicks if g.get("name") == target_name), None)
            disk_after_clicks = target_after_clicks.get("enabled") if target_after_clicks else None
            print("两次点击后: UI aria-checked=%s checked=%s, GET enabled=%s"
                  % (aria_checked, checked, disk_after_clicks))
            if aria_checked != "true" or checked is not True:
                failures.append("两次点击结束后开关 UI 应为 true：aria-checked=%s checked=%s"
                                % (aria_checked, checked))
            if disk_after_clicks is not True:
                failures.append("两次点击结束后 GET /api/groups 的 enabled 应为 true，实际 %r"
                                % disk_after_clicks)
            if aria_checked != "true" or checked is not True or disk_after_clicks is not True:
                failures.append("两次点击后 UI 与磁盘不一致（期望同为 true）")

            # 保存配置
            page.get_by_role("button", name="保存配置").click()
            page.wait_for_function(
                "() => { const t = window.__toggleTrace;"
                " return t.saves.length >= 1 && t.saves.every(function(x) { return x.textDone !== undefined; }); }",
                timeout=30000)
            page.wait_for_function(
                "() => { const b = Array.from(document.querySelectorAll('button')).find("
                "function(x) { return x.textContent.indexOf('保存配置') !== -1; });"
                " return !!b && !b.disabled; }",
                timeout=30000)
            page.evaluate(
                "() => new Promise(function(resolve) {"
                " requestAnimationFrame(function() { requestAnimationFrame(resolve); }); })")

            trace2 = page.evaluate("() => window.__toggleTrace")
            saves = trace2.get("saves", [])
            if not saves:
                failures.append("点击保存配置后未观察到 POST /api/groups 请求")
            else:
                save_entry = saves[0]
                print("保存请求: status=%s body 长度=%d"
                      % (save_entry.get("status"), len(save_entry.get("body") or "")))
                try:
                    payload = json.loads(save_entry.get("body") or "{}")
                except Exception as exc:  # noqa: BLE001
                    payload = {}
                    failures.append("保存请求体不是合法 JSON: %r" % (exc,))
                saved_target = next(
                    (g for g in payload.get("groups", []) if g.get("name") == target_name), None)
                if not saved_target:
                    failures.append("POST /api/groups 请求体中找不到目标组 %s" % target_name)
                elif saved_target.get("enabled") is not True:
                    failures.append("POST /api/groups 中目标组 enabled 应为 true，实际 %r"
                                    % saved_target.get("enabled"))

            groups_after_save = page.evaluate(
                "() => fetch('/api/groups').then(r => r.json()).then(d => d.groups)")
            by_name = {g.get("name"): g for g in groups_after_save}
            saved_target_after = by_name.get(target_name)
            if not saved_target_after or saved_target_after.get("enabled") is not True:
                failures.append("保存后 GET /api/groups 中目标组 enabled 应为 true，实际 %r"
                                % (saved_target_after or {}).get("enabled"))
            disk_enabled = disk_group_enabled(cfg, target_name)
            print("保存后: GET enabled=%r, 磁盘 config.yaml enabled=%r"
                  % ((saved_target_after or {}).get("enabled"), disk_enabled))
            if disk_enabled is not True:
                failures.append("保存后落盘 config.yaml 中目标组 enabled 应为 true，实际 %r"
                                % disk_enabled)

            before_by_name = {g.get("name"): g for g in groups_before}
            if set(before_by_name) != set(by_name):
                failures.append("保存后分组成员集合发生变化: %s -> %s"
                                % (sorted(before_by_name), sorted(by_name)))
            for name, before in before_by_name.items():
                after = by_name.get(name)
                if after is None:
                    continue
                if name == target_name:
                    before_rest = {k: v for k, v in before.items() if k != "enabled"}
                    after_rest = {k: v for k, v in after.items() if k != "enabled"}
                    if before_rest != after_rest:
                        failures.append("目标组除 enabled 外的字段发生变化: %r -> %r"
                                        % (before_rest, after_rest))
                elif after != before:
                    failures.append("其它组 %s 的成员或字段发生变化: %r -> %r"
                                    % (name, before, after))

            if errors:
                for e in errors:
                    failures.append("页面错误: %s" % e)
            expected_bad = {(404, u) for u in baseline_preload_urls}
            observed_bad = set(bad_responses)
            if len(bad_responses) != len(expected_bad) or observed_bad != expected_bad:
                failures.append(
                    "非 2xx 响应集合/条数与固定基线不一致：期望 %d 条 %s，实际 %d 条 %s"
                    % (len(expected_bad), sorted(expected_bad), len(bad_responses),
                       sorted(observed_bad)))
            if len(preload_noise) != len(BASELINE_PRELOAD_PATHS) \
                    or set(preload_noise) != baseline_preload_urls:
                failures.append(
                    "modulepreload 404 豁免集合/条数与固定白名单不一致：期望 %d 条 %s，实际 %d 条 %s"
                    % (len(BASELINE_PRELOAD_PATHS), sorted(baseline_preload_urls),
                       len(preload_noise), sorted(preload_noise)))
            if preload_noise:
                print("基线既有 modulepreload 404 噪声（固定白名单，已豁免）: %d 条"
                      % len(preload_noise))
            if bad_responses:
                print("非 2xx 响应（应恰为固定基线 5 条）: %s"
                      % "; ".join("%s %s" % (status, url) for status, url in bad_responses))

            if not failures:
                print("真实浏览器验收通过：第二笔 toggle 晚于第一笔响应交还时间、"
                      "同组最大在途数=1、两次点击后 UI 与磁盘均为 true、"
                      "保存请求与落盘均为 true、其它组成员与字段不变；"
                      "除基线既有 modulepreload 404 噪声外无 console/page error")
            return 1 if failures else 0
    except Exception as exc:  # noqa: BLE001 - 失败要保留完整原因
        failures.append("验收过程抛出异常: %r" % (exc,))
        return 1
    finally:
        if browser is not None:
            try:
                browser.close()
            except Exception:
                pass
        for proc in procs:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    proc.kill()
        if log_fh is not None:
            try:
                log_fh.close()
            except Exception:
                pass
        if failures:
            print("真实浏览器验收失败：")
            for f in failures:
                print("  - " + f)
            if log_path.exists():
                tail = log_path.read_text(encoding="utf-8", errors="replace")[-1200:]
                print("服务日志尾部（仅诊断）:")
                print(tail)
        shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    sys.exit(main())
