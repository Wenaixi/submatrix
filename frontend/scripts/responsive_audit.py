#!/usr/bin/env python3
"""响应式视口矩阵审计。

用途：在真实浏览器里把 WebUI 逐一放进 15 档视口（280px 折叠屏到 3440px 超宽屏），
断言「无水平溢出、触控目标尺寸、导航形态、堆叠表头、抽屉可开关」。

依赖（均不写入项目）：
  - Python Playwright（本机已安装）
  - 已安装的 Chrome 或 Edge（通过 channel 启动，不下载浏览器）

用法：
  python frontend/scripts/responsive_audit.py                 # 15 档 x 深浅两主题
  python frontend/scripts/responsive_audit.py --only groups   # 只审分组页
  python frontend/scripts/responsive_audit.py --shots         # 同时保存截图
  python frontend/scripts/responsive_audit.py --full-pointer  # 每档都跑粗细两种指针

退出码：0 全部通过；1 存在失败断言或环境错误。

它会：生成 .audit/fixture 临时配置、构建并启动 Go 服务、登录拿会话 Cookie、
跑矩阵、截图写 .audit/shots、打印汇总。所有产物都在 .audit/（已 gitignore）。
"""
from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
AUDIT = ROOT / "frontend" / ".audit"
# 程序以可执行文件所在目录为工作根（config/ 与 output/ 都在二进制旁边），
# 所以 fixture 直接复用 .audit 目录，不再单开子目录。
FIXTURE = AUDIT
SHOTS = AUDIT / "shots"
EXE = AUDIT / "submatrix-audit.exe"
SERVER_LOG = AUDIT / "server.log"
BASE = "http://127.0.0.1:18199"

# 15 档视口：覆盖折叠屏、手机、横屏矮屏、平板、桌面、超宽。
VIEWPORTS = [
    ("280x653", 280, 653),
    ("320x568", 320, 568),
    ("360x740", 360, 740),
    ("390x844", 390, 844),
    ("414x896", 414, 896),
    ("480x320", 480, 320),
    ("568x320", 568, 320),
    ("640x360", 640, 360),
    ("768x1024", 768, 1024),
    ("1024x768", 1024, 768),
    ("1280x800", 1280, 800),
    ("1440x900", 1440, 900),
    ("1920x1080", 1920, 1080),
    ("2560x1080", 2560, 1080),
    ("3440x1440", 3440, 1440),
]

THEMES = ["light", "dark"]

# 管理台四个标签（SPA 内 hash 切换，同一次页面加载内完成）
ADMIN_VIEWS = [
    ("groups", ""),
    ("monitor", "#monitor"),
    ("analysis", "#analysis"),
    ("config", "#config"),
]

FAILURES: list[str] = []


def log(msg: str) -> None:
    print(msg, flush=True)


def fail(where: str, what: str, detail: str = "") -> None:
    line = f"FAIL [{where}] {what}" + (f" — {detail}" if detail else "")
    FAILURES.append(line)
    log(line)


def ok(where: str, what: str) -> None:
    log(f"  ok  [{where}] {what}")


# ── 环境准备 ────────────────────────────────────────────────────────────

def go_bin() -> str:
    """定位 go：GO_BIN 环境变量 > PATH > Windows 默认 SDK 路径。"""
    env = os.environ.get("GO_BIN")
    if env:
        return env
    found = shutil.which("go")
    if found:
        return found
    fallback = Path("C:/Users/Administrator/sdk/go1.26.5/bin/go.exe")
    if fallback.exists():
        return str(fallback)
    sys.exit("找不到 go：请设置 GO_BIN 或把 go 加入 PATH")


def prepare_fixture() -> None:
    """生成一次性测试配置。每轮删掉旧凭据，保证初始密码文件一定存在。"""
    config_dir = FIXTURE / "config"
    (FIXTURE / "output").mkdir(parents=True, exist_ok=True)
    config_dir.mkdir(parents=True, exist_ok=True)
    for name in ("auth.json", "auth-initial-password.txt"):
        p = config_dir / name
        if p.exists():
            p.unlink()
    src = (ROOT / "config" / "config.yaml.example").read_text(encoding="utf-8")
    out = []
    for line in src.splitlines():
        stripped = line.lstrip()
        if stripped.startswith("listen-port:"):
            line = "listen-port: ':18199'"
        elif stripped.startswith("api-key:"):
            line = "api-key: 'audit-fixture-key'"
        elif stripped.startswith("enable-web-ui:"):
            line = "enable-web-ui: true"
        out.append(line)
    (config_dir / "config.yaml").write_text("\n".join(out) + "\n", encoding="utf-8")


def build() -> None:
    log(f"构建 {EXE.name} ...")
    env = dict(os.environ, GOTOOLCHAIN=os.environ.get("GOTOOLCHAIN", "auto"))
    r = subprocess.run([go_bin(), "build", "-o", str(EXE), "."], cwd=ROOT, env=env)
    if r.returncode != 0:
        sys.exit("go build 失败")


def port_open() -> bool:
    try:
        with urllib.request.urlopen(BASE + "/login", timeout=1):
            return True
    except Exception:
        return False


def start_server() -> subprocess.Popen:
    if port_open():
        sys.exit(f"{BASE} 已有服务在跑，先停掉它（或换端口）再审计，避免测到旧进程")
    log("启动审计服务 ...")
    logf = open(SERVER_LOG, "w", encoding="utf-8")
    proc = subprocess.Popen([str(EXE)], cwd=FIXTURE, stdout=logf, stderr=subprocess.STDOUT)
    for _ in range(80):
        if port_open():
            log("服务已就绪")
            return proc
        if proc.poll() is not None:
            sys.exit(f"服务提前退出，见 {SERVER_LOG}")
        time.sleep(0.5)
    proc.terminate()
    sys.exit("服务 40 秒内未就绪")


def parse_initial_credentials() -> tuple[str, str]:
    text = (FIXTURE / "config" / "auth-initial-password.txt").read_text(encoding="utf-8")
    user = re.search(r"用户名:\s*(\S+)", text)
    pw = re.search(r"密码:\s*(\S+)", text)
    if not user or not pw:
        sys.exit(f"无法解析初始凭据文件：\n{text}")
    return user.group(1), pw.group(1)


# ── 页面断言 ──────────────────────────────────────────────────────────

# 在页面里执行的度量：可见交互元素尺寸、溢出、导航形态、堆叠表头。
MEASURE_JS = """
() => {
  const shown = (el) => {
    // 视觉隐藏的跳转链接是 1x1，聚焦时才展开，不应算作日常触控目标
    if (el.classList.contains('visually-hidden') && document.activeElement !== el) return false;
    const r = el.getBoundingClientRect();
    const s = getComputedStyle(el);
    return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none';
  };
  const targets = [...document.querySelectorAll('button, a, input, select, textarea, [role="button"]')]
    .filter(shown)
    .map((el) => {
      // 复选框/单选框的可点目标是外层 label，原生小方块本身不是目标
      let target = el;
      if (el.matches('input[type="checkbox"], input[type="radio"]')) {
        const lab = el.closest('label');
        if (lab) target = lab;
      }
      const r = target.getBoundingClientRect();
      return {
        tag: el.tagName,
        label: (el.getAttribute('aria-label') || el.textContent || '').trim().slice(0, 40),
        ph: (el.getAttribute('placeholder') || '').slice(0, 24),
        w: Math.round(r.width), h: Math.round(r.height),
      };
    });
  const nav = (sel) => { const el = document.querySelector(sel); return !!el && shown(el); };
  const wrap = document.querySelector('.table-wrapper--stack');
  const thead = wrap ? wrap.querySelector('thead') : null;
  return {
    overflow: document.scrollingElement.scrollWidth <= document.scrollingElement.clientWidth + 1,
    scrollW: document.scrollingElement.scrollWidth,
    clientW: document.scrollingElement.clientWidth,
    coarse: matchMedia('(pointer: coarse)').matches,
    targets,
    tabbar: nav('.app-tabbar'),
    sidebar: nav('.app-sidebar'),
    wrapperW: wrap ? Math.round(wrap.getBoundingClientRect().width) : null,
    theadVisible: thead ? getComputedStyle(thead).display !== 'none' : null,
    theme: document.documentElement.getAttribute('data-theme') || '',
  };
}
"""

# 抽屉打开后的内部度量：dialog 与内容滚动区都不得横向溢出。
DRAWER_PROBE_JS = """
() => {
  const d = document.querySelector('dialog[open]');
  if (!d) return ['找不到打开的抽屉'];
  const body = d.querySelector('.group-drawer-body > div:last-child');
  const bad = [];
  for (const el of [d, body]) {
    if (el && el.scrollWidth > el.clientWidth + 1) {
      const cn = typeof el.className === 'string' ? el.className.split(' ')[0] : '';
      bad.push((cn || el.tagName) + ': ' + el.scrollWidth + ' > ' + el.clientWidth);
    }
  }
  return bad;
}
"""


def audit_view(page, where: str, min_target: int, expect_nav: str | None,
               expect_coarse: bool, check_drawer: bool, expect_theme: str) -> None:
    m = page.evaluate(MEASURE_JS)

    if not m["overflow"]:
        fail(where, "水平溢出", f"scrollWidth {m['scrollW']} > clientWidth {m['clientW']}")
    else:
        ok(where, "无水平溢出")

    if expect_coarse and not m["coarse"]:
        fail(where, "粗指针前置断言", "has_touch 已开启但 (pointer: coarse) 不匹配，触控断言不可信")
    elif expect_coarse:
        ok(where, "粗指针环境成立")

    small = [t for t in m["targets"] if min(t["w"], t["h"]) < min_target]
    if small:
        detail = "; ".join(f"{t['tag']} '{t['label']}' {t['w']}x{t['h']}" for t in small[:6])
        fail(where, f"触控目标 < {min_target}px（共 {len(small)} 个）", detail)
    else:
        ok(where, f"触控目标 >= {min_target}px（{len(m['targets'])} 个）")

    if expect_nav == "compact":
        if m["tabbar"] and not m["sidebar"]:
            ok(where, "compact 导航：底部标签栏可见、侧栏隐藏")
        else:
            fail(where, "compact 导航形态不符", f"tabbar={m['tabbar']} sidebar={m['sidebar']}")
    elif expect_nav == "wide":
        if m["sidebar"] and not m["tabbar"]:
            ok(where, "宽屏导航：侧栏可见、底部标签栏隐藏")
        else:
            fail(where, "宽屏导航形态不符", f"tabbar={m['tabbar']} sidebar={m['sidebar']}")

    if m["theme"] != expect_theme:
        fail(where, "主题未按预期生效", f"data-theme={m['theme']!r} 期望 {expect_theme!r}")

    # 宽度为 0 的包装器在隐藏区域里，没有布局，不参与堆叠断言
    if m["wrapperW"] is not None and 0 < m["wrapperW"] < 720:
        if m["theadVisible"]:
            fail(where, "堆叠表格仍显示 thead", f"容器宽 {m['wrapperW']}")
        else:
            ok(where, "堆叠表格 thead 已隐藏")

    if check_drawer:
        def close_any_dialog() -> None:
            # 前一条断言失败时弹层可能仍开着；先关掉，避免后续点击被模态挡住而级联超时
            if page.locator("dialog[open]").count() > 0:
                page.keyboard.press("Escape")
                page.wait_for_selector("dialog[open]", state="detached", timeout=3000)

        # compact 工具栏「更多」菜单：键盘可开、Esc 可关
        if expect_nav == "compact":
            summary = page.locator(".toolbar-more summary").first
            if summary.count() > 0:
                summary.focus()
                page.keyboard.press("Enter")
                menu = page.locator(".toolbar-more-menu")
                opened = menu.is_visible()
                page.keyboard.press("Escape")
                closed = not menu.is_visible()
                if opened and closed:
                    ok(where, "工具栏更多菜单键盘可开可关")
                else:
                    fail(where, "工具栏更多菜单键盘交互失败", f"opened={opened} closed={closed}")
        trigger = page.get_by_role("button", name=re.compile("详细编辑分组")).first
        if trigger.count() == 0:
            log(f"  skip [{where}] 抽屉检查（没有分组行）")
            return
        trigger.click()
        try:
            page.wait_for_selector("dialog[open]", timeout=3000)
            # 抽屉内部：内容区不得横向溢出，打开态下目标尺寸也要合规
            inner = page.evaluate(DRAWER_PROBE_JS)
            if inner:
                fail(where, "抽屉内部横向溢出", ", ".join(inner))
            else:
                ok(where, "抽屉内部无横向溢出")
            m2 = page.evaluate(MEASURE_JS)
            small2 = [t for t in m2["targets"] if min(t["w"], t["h"]) < min_target]
            if small2:
                detail2 = "; ".join(f"{t['tag']} '{t['label']}' ph='{t['ph']}' {t['w']}x{t['h']}" for t in small2[:6])
                fail(where, f"抽屉打开时触控目标 < {min_target}px（共 {len(small2)} 个）", detail2)
            else:
                ok(where, "抽屉打开时触控目标合规")
            page.keyboard.press("Escape")
            page.wait_for_selector("dialog[open]", state="detached", timeout=3000)
            ok(where, "抽屉可打开并 Esc 关闭")
        except Exception as e:  # noqa: BLE001 - 断言失败要带原因继续下一档
            fail(where, "抽屉开关失败", str(e).splitlines()[0][:160])

        # 分享面板：底部 sheet 形态冒烟（打开、Esc 关闭）
        close_any_dialog()
        share_btn = page.get_by_role("button", name=re.compile("管理分组")).first
        if share_btn.count() > 0:
            share_btn.click()
            try:
                page.wait_for_selector("dialog.app-sheet[open]", timeout=3000)
                page.keyboard.press("Escape")
                page.wait_for_selector("dialog.app-sheet[open]", state="detached", timeout=3000)
                ok(where, "分享面板可打开并 Esc 关闭")
            except Exception as e:  # noqa: BLE001
                fail(where, "分享面板开关失败", str(e).splitlines()[0][:160])

        # 下滑关闭：把手下拉超过阈值即关闭（只在把手显示的尺寸上测）
        trigger.click()
        page.wait_for_selector("dialog[open]", timeout=3000)
        handle = page.locator(".sheet-handle").first
        if handle.is_visible():
            hb = handle.bounding_box()
            if hb:
                hx = hb["x"] + hb["width"] / 2
                hy = hb["y"] + hb["height"] / 2
                page.mouse.move(hx, hy)
                page.mouse.down()
                page.mouse.move(hx, hy + 200, steps=12)
                page.mouse.up()
                try:
                    page.wait_for_selector("dialog[open]", state="detached", timeout=3000)
                    ok(where, "下滑手势可关闭抽屉")
                except Exception:  # noqa: BLE001
                    fail(where, "下滑手势未关闭抽屉")
        else:
            # 宽屏没有把手：关掉抽屉继续
            page.keyboard.press("Escape")
            page.wait_for_selector("dialog[open]", state="detached", timeout=3000)
            log(f"  skip [{where}] 下滑手势（把手在此尺寸不显示）")

        # 手势中断：拖动中按 Esc 关闭后，位移变量必须被清理，下次打开不能带旧位移
        close_any_dialog()
        trigger.click()
        page.wait_for_selector("dialog[open]", timeout=3000)
        handle = page.locator(".sheet-handle").first
        hb = handle.bounding_box()
        if hb:
            ix = hb["x"] + hb["width"] / 2
            iy = hb["y"] + hb["height"] / 2
            page.mouse.move(ix, iy)
            page.mouse.down()
            page.mouse.move(ix, iy + 100, steps=6)
            page.keyboard.press("Escape")
            page.mouse.up()
            page.wait_for_timeout(120)
            offset = page.evaluate(
                "() => { const d = document.querySelector('dialog.group-drawer-dialog');"
                " return d ? d.style.getPropertyValue('--sheet-offset') : ''; }"
            )
            if offset.strip():
                fail(where, "手势中断后位移变量残留", f"--sheet-offset={offset!r}")
            else:
                ok(where, "手势中断后无位移残留")
        else:
            page.keyboard.press("Escape")
            page.wait_for_selector("dialog[open]", state="detached", timeout=3000)
            log(f"  skip [{where}] 手势中断检查（把手在此尺寸不显示）")

        # 指针重排：用真实鼠标从把手拖动第一行，行顺序必须变化
        grip = page.locator(".row-grip").first
        if grip.count() == 0:
            log(f"  skip [{where}] 重排检查（没有把手）")
            return
        cell = page.locator("tbody tr[data-reorder-row] th").first
        before = cell.inner_text()
        # 抽屉关闭后焦点回到触发按钮可能滚动主容器（浏览器标准行为），先确保把手可见
        grip.scroll_into_view_if_needed()
        gb = grip.bounding_box()
        rb = page.locator("tbody tr[data-reorder-row]").first.bounding_box()
        if gb and rb:
            x = gb["x"] + gb["width"] / 2
            y = gb["y"] + gb["height"] / 2
            hit = page.evaluate(
                "([x, y]) => { const el = document.elementFromPoint(x, y); if (!el) return null;"
                " return el.closest('.row-grip') ? 'grip' : el.tagName + '.' + (typeof el.className === 'string' ? el.className : ''); }",
                [x, y],
            )
            page.mouse.move(x, y)
            page.mouse.down()
            page.mouse.move(x, y + rb["height"] + 40, steps=10)
            page.mouse.up()
            page.wait_for_timeout(200)
            after = page.locator("tbody tr[data-reorder-row] th").first.inner_text()
            if after == before:
                order = [t.strip() for t in page.locator("tbody tr[data-reorder-row] th").all_inner_texts()][:5]
                toasts = page.locator(".matrix-toast-center").all_inner_texts()
                fail(where, "指针拖拽未改变行顺序", f"before={before!r} after={after!r} order={order} toast={toasts[:2]} hit={hit} grip={gb}")
            else:
                ok(where, "指针拖拽重排生效")


def run_matrix(only: str | None, only_theme: str | None, shots: bool, full_pointer: bool, only_viewport: str | None) -> None:
    from playwright.sync_api import sync_playwright

    user, password = parse_initial_credentials()
    SHOTS.mkdir(parents=True, exist_ok=True)

    with sync_playwright() as p:
        # 优先 Chrome，其次 Edge；都通过 channel 使用系统已安装的浏览器，不下载二进制。
        browser = None
        for channel in ("chrome", "msedge"):
            try:
                browser = p.chromium.launch(channel=channel, headless=True)
                break
            except Exception:  # noqa: BLE001 - 逐个尝试已安装的浏览器
                continue
        if browser is None:
            sys.exit("找不到可用的 Chrome/Edge")

        for vp_name, width, height in VIEWPORTS:
            if only_viewport and vp_name != only_viewport:
                continue
            # 指针模式按设备类别取默认：<1024 视为触屏，否则鼠标；
            # --full-pointer 时两者都跑。
            pointer_modes = [True, False] if full_pointer else [width < 1024]
            for coarse in pointer_modes:
                for theme in THEMES:
                    if only_theme and theme != only_theme:
                        continue
                    ctx = browser.new_context(
                        viewport={"width": width, "height": height},
                        has_touch=coarse,
                        color_scheme=theme,
                    )
                    page = ctx.new_page()
                    where_base = f"{vp_name} {'coarse' if coarse else 'fine'} {theme}"
                    min_target = 44 if coarse else 24
                    try:
                        # 登录一次，Cookie 存进 context，后续页面共享。
                        resp = ctx.request.post(
                            BASE + "/api/auth/login",
                            data=json.dumps({"username": user, "password": password}),
                            headers={"Content-Type": "application/json"},
                        )
                        if not resp.ok:
                            sys.exit(f"登录失败: {resp.status} {resp.text()[:200]}")

                        # 管理台四视图：一次加载 + hash 切换
                        if only in (None, "groups", "monitor", "analysis", "config"):
                            page.goto(BASE + "/admin", wait_until="networkidle")
                            for view, hash_part in ADMIN_VIEWS:
                                if only and only != view:
                                    continue
                                page.evaluate("(h) => { window.location.hash = h; }", hash_part)
                                page.wait_for_timeout(350)  # 视图切换与懒加载 chunk
                                where = f"{where_base} {view}"
                                audit_view(
                                    page, where, min_target,
                                    expect_nav="compact" if width < 640 else "wide",
                                    expect_coarse=coarse,
                                    check_drawer=(view == "groups"),
                                    expect_theme=theme,
                                )
                                if shots:
                                    page.screenshot(path=str(SHOTS / f"{vp_name}-{theme}-{'coarse' if coarse else 'fine'}-{view}.png"))

                        # 登录页：未认证入口，单独审计
                        if only in (None, "auth"):
                            anon = browser.new_context(
                                viewport={"width": width, "height": height},
                                has_touch=coarse,
                                color_scheme=theme,
                            )
                            anon_page = anon.new_page()
                            anon_page.goto(BASE + "/login", wait_until="networkidle")
                            audit_view(anon_page, f"{where_base} login", min_target, None, coarse, False, expect_theme=theme)
                            if shots:
                                anon_page.screenshot(path=str(SHOTS / f"{vp_name}-{theme}-{'coarse' if coarse else 'fine'}-login.png"))
                            anon.close()
                    finally:
                        ctx.close()
        browser.close()


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--only", choices=["groups", "monitor", "analysis", "config", "auth"], help="只审一个视图")
    ap.add_argument("--theme", choices=THEMES, help="只跑一个主题")
    ap.add_argument("--shots", action="store_true", help="保存每档截图到 .audit/shots")
    ap.add_argument("--full-pointer", action="store_true", help="每个视口都跑粗细两种指针")
    ap.add_argument("--viewport", help="只跑一个视口，例如 360x740（调试用）")
    ap.add_argument("--report-only", action="store_true", help="只出报告，不因断言失败退出非零（基线/冒烟用）")
    args = ap.parse_args()

    AUDIT.mkdir(exist_ok=True)
    prepare_fixture()
    build()
    server = start_server()
    try:
        run_matrix(args.only, args.theme, args.shots, args.full_pointer, args.viewport)
    finally:
        server.terminate()
        try:
            server.wait(timeout=10)
        except subprocess.TimeoutExpired:
            server.kill()

    log("")
    if FAILURES:
        log(f"审计失败：共 {len(FAILURES)} 条")
        for f in FAILURES:
            log("  " + f)
        if not args.report_only:
            sys.exit(1)
        log("（--report-only：不判失败，仅报告）")
    else:
        log("审计通过：全部断言 PASS")


if __name__ == "__main__":
    main()
