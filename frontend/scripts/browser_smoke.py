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
        # 首轮可能只写出默认配置（ErrFirstRun）后退出，故最多跑两轮。
        for attempt in range(2):
            if CFG.exists():
                set_listen_port(CFG, port)
            proc = run_once(env)
            procs.append(proc)
            if wait_port(port, 45):
                break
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

        # 一、服务端内容一致性：验「下发的产物是不是磁盘上最新那份」。
        # 与用哪个浏览器无关，所以用一次独立 HTTP 请求，不经过内核。
        # 这条断言抓到过一次真实的假绿：//go:embed 把产物烤进二进制，
        # 构建缓存或端口上残留旧进程时，页面看起来一切正常却验的是旧内容。
        def _fetch(path: str) -> bytes:
            return urllib.request.urlopen("http://127.0.0.1:%d%s" % (port, path), timeout=15).read()

        try:
            app_served = _fetch("/static/dist/app.js")
            disk = (ROOT / "webui" / "static" / "dist" / "app.js").stat().st_size
            if len(app_served) != disk:
                failures.append("服务返回的 app.js 与磁盘不一致（%d vs %d）——验到的是旧产物"
                                % (len(app_served), disk))
            login_served = _fetch("/static/dist/login.js").decode("utf-8", "replace")
            login_disk = (ROOT / "webui" / "static" / "dist" / "login.js").read_text(encoding="utf-8")
            if login_served.strip() != login_disk.strip():
                failures.append("服务返回的 login.js 与磁盘不一致——验到的是旧产物")
        except Exception as exc:  # noqa: BLE001 - 诊断用途，要看原始异常
            failures.append("静态资源一致性检查失败：%r" % (exc,))

        # 二、懒加载产物必须真的存在且可下载。
        # 只断言「首屏变小」不够：lazy 写错（漏 Suspense、chunk 名不匹配）
        # 要在这里暴露成「取不到」。
        cfg = [n for n in os.listdir(str(ROOT / "webui" / "static" / "dist" / "chunks"))
               if n.startswith("ConfigView.") and n.endswith(".js")]
        if not cfg:
            failures.append("产物里没有 ConfigView 的独立 chunk——懒加载没生效")
        else:
            try:
                body = _fetch("/static/dist/chunks/%s" % cfg[0])
                if len(body) < 1000:
                    failures.append("ConfigView chunk 取不到（%d 字节）" % len(body))
            except Exception as exc:  # noqa: BLE001
                failures.append("ConfigView chunk 取不到：%r" % (exc,))

        # 三、真浏览器渲染。单内核足够：本轮所有真实问题
        # （旧产物 / 白屏 / React 未挂载 / chunk 缺失）都是内核无关的，
        # 双内核只增加复杂度。要扩到 Edge 时，注意不能在同一个进程里
        # 开两个 sync_playwright 实例——实测会让第二个内核 goto 直接超时。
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
                failures.append("本机没有可用的 Chrome/Edge channel，浏览器验证实际未执行")
            else:
                errors = []
                browser = pw.chromium.launch(channel=channel, headless=True)
                try:
                    page = browser.new_page()
                    page.on("console", lambda m: errors.append("console.%s: %s" % (m.type, m.text))
                            if m.type == "error" else None)
                    page.on("pageerror", lambda e: errors.append("pageerror: %s" % e))

                    # domcontentloaded 而不是 networkidle：后者要求 500ms 内完全无网络活动，
                    # 某条请求挂住就会等到 30s 超时，把「页面已渲染好」误报成失败。
                    # 超时给宽一些：本脚本每次都要 go build（约 10–20s）+ 服务启动 +
                    # Playwright 冷启动。机器有负载时（例如同时跑全量 go test）
                    # 30s 实测偶发不够，而失败位置固定在 goto，容易误判成「页面打不开」。
                    # 这是超时预算问题，不是被测对象的问题——所以放宽，不是掩盖。
                    page.goto("http://127.0.0.1:%d/login" % port,
                              wait_until="domcontentloaded", timeout=90000)
                    try:
                        page.wait_for_function(
                            "document.querySelector('#root') && document.querySelector('#root').children.length > 0",
                            timeout=30000)
                    except Exception:
                        pass  # 交给下面的断言报出「白屏」

                    # 判据必须钉在「React 真的挂载了」，不能用「#root 有文字」——
                    # 模板里的占位提示本身就有文字，用它判白屏会永远通过（假绿）。
                    # createRoot 挂载时会清空 #root，所以「占位文字消失」= 挂载成功。
                    placeholder = [
                        t for t in (page.eval_on_selector("#root", "el => el.innerText") or "").splitlines()
                        if "正在加载" in t
                    ]
                    if placeholder:
                        failures.append("[%s] 登录页占位提示未消失，React 未挂载" % channel)
                    if page.eval_on_selector("#root", "el => el.children.length") == 0:
                        failures.append("[%s] 登录页 React 未挂载" % channel)
                    reqs = page.evaluate("performance.getEntriesByType('resource').map(r => r.name)")
                    if not any("vendor-react" in u for u in reqs):
                        failures.append("[%s] 未加载 vendor-react 块（分包契约失效）" % channel)
                    for e in errors:
                        failures.append("[%s] %s" % (channel, e))
                finally:
                    browser.close()

                # 四、旧内核模拟：**已撤除**（本轮实测后如实回退，不是没做）。
                #
                # 思路本来是：用 add_init_script 在页面脚本执行前删掉 ES2018+ 的
                # 运行时 API，再看应用能否挂载。这对「语法合法、运行时才炸」那一类
                # 缺陷是最直接的判据，比静态字符串扫描可靠。
                #
                # 实测走不通，两条证据：
                #
                # 1. 在 data: URL 上逐个 delete 这 12 个 API，goto 与 evaluate
                #    全部正常，删除也确实生效（Promise.allSettled 的 removed=True）。
                #    所以问题不在「删 API 会弄坏 Playwright 自己」。
                #
                # 2. 但同一份 shim 注入到真实 Go 服务的 /login 上，
                #    wait_until="commit"（最早的导航阶段）也 30s 超时，
                #    且一个 pageerror 都没有。同样的页面不打 shim 时几秒就加载完。
                #
                # 结论：现象是「注入 shim 后导航本身卡住」，而它的根因没能定位。
                # 一个稳定误报的断言比没有断言更糟——它会把每次冒烟都判成失败，
                # 于是所有人都学会忽略它。因此撤除，改由
                # `check-browser-compat.mjs` 在产物层做静态守卫（那一层能精确
                # 扫出 ES2018+ API 的实际使用，且已验证先能红）。
                #
                # 要真验旧内核，正确做法是装上真实的旧版浏览器（或旧 Android
                # 镜像）跑端到端，而不是在同内核里删 API 去模拟。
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
    print("浏览器冒烟验证通过：登录页渲染正常、React 已挂载、vendor-react 已加载、"
          "ConfigView chunk 可达、零 console/page 错误")
    return 0


if __name__ == "__main__":
    sys.exit(main())
