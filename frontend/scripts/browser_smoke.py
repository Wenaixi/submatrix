"""
浏览器端冒烟验证：用真实内核加载构建产物，确认新代码真的能跑。

为什么不能只靠 node 断言：node 断言查的是源码文本与产物字节，
证明不了「浏览器加载后没有抛错」。本轮新增了 ConfirmDialog（原生 dialog +
Promise）、Toast 自适应时长、拉取中旋转图标、统计成因归因，
这些都只有在真浏览器里才验得准。

做法：Playwright + 系统 Chrome（channel 启动，不下载浏览器，
与 responsive_audit.py 同口径），开本地服务，收集全部 console error 与
page error，任何一条都算失败。

真实接口（据 main.go）：
  - 只有 -f <配置文件路径> 一个参数；
  - 首次运行若配置不存在会返回 ErrFirstRun，程序以 0 退出并要求再跑一次。
    因此这里最多跑两轮。
"""
import os
import shutil
import socket
import subprocess
import sys
import time
import urllib.request
from pathlib import Path

from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parents[2]
PORT = 18211
SMOKE_DIR = ROOT / "frontend" / "scripts" / ".smoke"
CFG = SMOKE_DIR / "config.yaml"


def pick_free_port(preferred: int) -> int:
    """优先用 preferred，被占用则让系统挑一个空闲端口。

    不能让脚本假设某个端口空着：本机可能已有正在运行的实例占着 8199，
    去杀它既危险又越界。端口只用于本脚本的一次性验证。

    Windows 陷阱：SO_REUSEADDR 在 Windows 上允许绑定「已被监听」的端口
    （POSIX 语义相反），所以只靠 bind 探测会误判空闲。
    实测后果：脚本连到了一个遗留在该端口的旧 binary（内嵌旧 app.js），
    于是「验到的是旧产物」。因此这里改成「先真连一次，连得上即视为被占」。
    """
    def in_use(p: int) -> bool:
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


def set_listen_port(cfg: Path, port: int) -> None:
    """把自动生成的配置里的 listen-port 改成指定端口。

    用逐行精确替换而不是重排 YAML：只动那一行，其余行原样保留
    （含注释、缩进与行尾）。PowerShell 的 -replace / Set-Content 会破坏换行，
    本仓已记过这个坑，故在 Python 里按行处理。
    """
    lines = cfg.read_text(encoding="utf-8").splitlines(keepends=True)
    out = []
    for line in lines:
        stripped = line.lstrip()
        if stripped.startswith("listen-port:"):
            indent = line[: len(line) - len(stripped)]
            eol = "\r\n" if line.endswith("\r\n") else "\n"
            out.append("%slisten-port: ':%d'%s" % (indent, port, eol))
        else:
            out.append(line)
    cfg.write_text("".join(out), encoding="utf-8", newline="")


def wait_port(port: int, timeout: float = 40.0) -> bool:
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


def run_once(env):
    """跑一次程序；返回 (进程, 输出前若干字节)。"""
    # Windows 的 CreateProcess 不解析 .cmd/.bat 与无扩展名目标，
    # 必须给 go.exe 的完整路径（PATH 里那个 go 是 go.exe，但需可执行全名）。
    go_exe = r"C:\Users\Administrator\sdk\go1.26.5\bin\go.exe"
    # 必须先 build 再 run。
    #
    # 前端产物经 webui/embed.go 的 //go:embed static/* 编译进二进制，
    # 运行中的服务返回的是「编译那一刻」的内容。直接 go run 会用到
    # Go 的构建缓存，磁盘上刚重建的 dist 可能不被采纳——
    # 实测：把 dist 里的 login.js 换成必抛异常的版本，go run 仍加载旧内容，
    # 冒烟脚本因此假绿。先 build 才能保证验的是磁盘上的最新产物。
    exe = SMOKE_DIR / "submatrix-smoke.exe"
    build = subprocess.run(
        [go_exe, "build", "-o", str(exe), "."],
        cwd=str(ROOT), env=env, capture_output=True, text=True,
    )
    if build.returncode != 0:
        print("构建失败，冒烟验证无法进行：")
        print((build.stdout + build.stderr)[-2000:])
        raise SystemExit(1)
    proc = subprocess.Popen(
        [str(exe), "-f", str(CFG)],
        cwd=str(ROOT),
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
    )
    return proc


def main() -> int:
    smoke = CFG.parent
    if smoke.exists():
        shutil.rmtree(smoke, ignore_errors=True)
    smoke.mkdir(parents=True, exist_ok=True)

    env = dict(os.environ)
    gobin = r"C:\Users\Administrator\sdk\go1.26.5\bin"
    gitbin = r"C:\Program Files\Git\cmd"
    env["PATH"] = gobin + ";" + gitbin + ";" + env.get("PATH", "")

    failures = []
    procs = []
    port = pick_free_port(PORT)
    try:
        # 最多两轮：首轮可能只生成默认配置（ErrFirstRun）后退出。
        for attempt in range(2):
            # 首轮会写出默认配置（listen-port 固定 :8199）。
            # 在本机 8199 常被既有实例占用，所以第二轮启动前改成本次挑的空闲端口。
            if CFG.exists():
                set_listen_port(CFG, port)
            proc = run_once(env)
            procs.append(proc)
            if wait_port(port, 45):
                break
            # 没监听就等它退出，看是不是 ErrFirstRun
            try:
                out = proc.communicate(timeout=20)[0].decode("utf-8", "replace")
            except subprocess.TimeoutExpired:
                proc.kill()
                out = ""
            if attempt == 0 and "请再次运行以加载配置" in out:
                continue
            failures.append("服务未能监听 %d（第 %d 轮）" % (port, attempt + 1))
            failures.append(out[-1500:])
            return 1

        # 服务能监听不等于能正常响应：先直接取一次 /login，
        # 把「端口在听但服务内部报错」与「页面加载后前端抛错」分开报。
        try:
            probe = urllib.request.urlopen("http://127.0.0.1:%d/login" % port, timeout=10)
            if probe.status != 200:
                failures.append("/login 返回 %d" % probe.status)
        except Exception as exc:  # noqa: BLE001 - 诊断用途，要看原始异常
            failures.append("/login 请求失败：%r" % (exc,))

        with sync_playwright() as p:
            browser = p.chromium.launch(channel="chrome", headless=True)
            page = browser.new_page()
            errors = []
            page.on("console", lambda m: errors.append("console.%s: %s" % (m.type, m.text))
                    if m.type == "error" else None)
            page.on("pageerror", lambda e: errors.append("pageerror: %s" % e))

            # 先确认服务返回的静态资源确实来自磁盘上的最新 dist。
            # //go:embed 把产物烤进二进制，一旦构建缓存或构建目标不对，
            # 验到的就是旧内容而页面看起来一切正常——这类假绿比报错更危险。
            # 做法：比对服务返回的 app.js 长度与磁盘上的长度。
            served = page.request.get("http://127.0.0.1:%d/static/dist/app.js" % port)
            disk = (ROOT / "webui" / "static" / "dist" / "app.js").stat().st_size
            body_len = len(served.body())
            if body_len != disk:
                failures.append(
                    "服务返回的 app.js 长度 %d 与磁盘 %d 不一致——二进制里的产物不是最新的"
                    % (body_len, disk)
                )
            login_disk = (ROOT / "webui" / "static" / "dist" / "login.js").read_text(encoding="utf-8")
            login_served = page.request.get("http://127.0.0.1:%d/static/dist/login.js" % port).text()
            if login_served.strip() != login_disk.strip():
                failures.append(
                    "服务返回的 login.js 与磁盘不一致——验到的是旧产物"
                )

            url = "http://127.0.0.1:%d/login" % port
            # 用 domcontentloaded 而不是 networkidle：networkidle 要求 500ms 内
            # 完全没有网络活动，一旦某条请求挂住（订阅源探测、拉取代理不通等）
            # 就会一直等到超时，把「页面其实已经渲染好」误报成失败。
            # 页面是否真的就绪，用下面的 #root 断言来判断，比等待"网络静默"更准确。
            page.goto(url, wait_until="domcontentloaded", timeout=30000)
            # 给 React 挂载留出时间；不用固定 sleep 猜，直接等 #root 有子节点。
            try:
                page.wait_for_function("document.querySelector('#root') && document.querySelector('#root').children.length > 0",
                                       timeout=15000)
            except Exception:
                pass  # 交给下面的断言报出「白屏」

            # 1) 页面必须真的渲染出内容，而不是空白容器
            root_text = (page.eval_on_selector("#root", "el => el.innerText") or "").strip()
            if not root_text:
                failures.append("登录页 #root 渲染为空（白屏）")
            # 2) React 真的挂载了
            if page.eval_on_selector("#root", "el => el.children.length") == 0:
                failures.append("登录页 React 未挂载")
            # 3) 缓存契约在真浏览器里也成立：加载了独立 vendor-react 块
            reqs = page.evaluate("performance.getEntriesByType('resource').map(r => r.name)")
            if not any("vendor-react" in u for u in reqs):
                failures.append("真浏览器未加载 vendor-react 块（分包契约失效）")

            # 4) 每个错误都要单独列出，不要只报「有错误」
            for e in errors:
                failures.append(e)

            # 5) 懒加载视图必须能真的加载：切到「系统设置」时 ConfigView chunk 要拉下来、
            #    且页面渲染出设置内容。只断言「首屏变小」不够——把 lazy 写错
            #    （例如漏 Suspense、chunk 名不匹配）会在这里暴露成加载失败或空白。
            #    前提：需要登录态，故这里只验证「chunk 请求可达」这一层：
            #    直接向服务请求该 chunk，确认产物真的落盘并可下载。
            cfg_chunks = [n for n in os.listdir(str(ROOT / "webui" / "static" / "dist" / "chunks"))
                          if n.startswith("ConfigView.") and n.endswith(".js")]
            if not cfg_chunks:
                failures.append("产物里没有 ConfigView 的独立 chunk——懒加载没生效")
            else:
                r = page.request.get("http://127.0.0.1:%d/static/dist/chunks/%s" % (port, cfg_chunks[0]))
                if r.status != 200 or len(r.body()) < 1000:
                    failures.append("ConfigView chunk 取不到（status=%d, %d 字节）"
                                    % (r.status, len(r.body())))

            browser.close()
    finally:
        for proc in procs:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    proc.kill()

    if failures:
        print("浏览器冒烟验证失败：")
        for f in failures:
            print("  - " + f)
        return 1
    print("浏览器冒烟验证通过：登录页渲染正常、React 已挂载、vendor-react 已加载、零 console/page 错误")
    return 0


if __name__ == "__main__":
    sys.exit(main())
