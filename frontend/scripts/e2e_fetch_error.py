"""端到端验证：拉取失败原因能否真的经 /api/groups/stats 传到前端。

为什么必须做这一步：单测用的是内存里注入的 SubStats，证明的是「接口能透传」。
真正要验的是「一次真实拉取失败 → SubStats 被写入 → 接口读出来」这条完整链路。
构造手法：给组配一个必然连不上的地址（127.0.0.1 上一个关闭的端口），
触发单组检测，然后读统计接口看 error 字段。

注意：本脚本只用临时目录 + 空闲端口，不碰仓库 config/output，
也不动本机可能在跑的实例（用 pick_free_port 先真连探测是否被占）。
"""
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import time
import urllib.request
from pathlib import Path

ROOT = Path(r"D:\newC\work\submatrix")
D = ROOT / "frontend" / "scripts" / ".e2e-err"
PORT = 18290
GO = r"C:\Users\Administrator\sdk\go1.26.5\bin\go.exe"


def port_free(p: int) -> bool:
    with socket.socket() as s:
        s.settimeout(0.3)
        try:
            s.connect(("127.0.0.1", p))
            return False
        except OSError:
            return True


def main() -> int:
    shutil.rmtree(D, ignore_errors=True)
    D.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ)
    env["PATH"] = r"C:\Users\Administrator\sdk\go1.26.5\bin;" + env.get("PATH", "")

    port = PORT if port_free(PORT) else 0
    if port == 0:
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]

    # 首轮生成默认配置
    subprocess.run([GO, "run", ".", "-f", str(D / "config.yaml")],
                   cwd=str(ROOT), env=env, capture_output=True, text=True)

    # 逐行精确改写：端口 + 一个必然失败的订阅地址，其余保持默认。
    cfg = D / "config.yaml"
    lines = cfg.read_text(encoding="utf-8").splitlines(keepends=True)
    out = []
    for ln in lines:
        if ln.lstrip().startswith("listen-port:"):
            eol = "\r\n" if ln.endswith("\r\n") else "\n"
            out.append("listen-port: ':%d'%s" % (port, eol))
        else:
            out.append(ln)
    cfg.write_text("".join(out), encoding="utf-8", newline="")

    # 向已有的 groups 列表插入一项，**不能追加第二个 groups: 键**。
    # 默认配置第 5 行已有 `groups:`（记忆库实测），重复键会让 YAML 解析失败、
    # 服务直接退出——这不是产品缺陷，是我第一版脚本的错，实测表现为「服务未监听」。
    # 做法：找到 entries 的第一条 `- name:` 行，在它之前插入本组；
    # 缩进与该行保持一致（默认配置用两组格缩进的列表项）。
    body = cfg.read_text(encoding="utf-8").splitlines(keepends=True)
    insert_at = None
    indent = ""
    for i, ln in enumerate(body):
        stripped = ln.lstrip()
        if ln.strip() == "groups:":
            continue
        if stripped.startswith("- name:") or stripped.startswith("- name :"):
            insert_at = i
            indent = ln[: len(ln) - len(stripped)]
            break
    if insert_at is None:
        print("默认配置里找不到 groups 列表项，无法插入测试组")
        return 1
    eol = "\r\n" if body[insert_at].endswith("\r\n") else "\n"
    test_group = [
        "%s- name: e2efail%s" % (indent, eol),
        "%s  enabled: true%s" % (indent, eol),
        "%s  urls:%s" % (indent, eol),
        "%s    - http://127.0.0.1:1/never.yaml%s" % (indent, eol),
        "%s  check-alive: true%s" % (indent, eol),
    ]
    body[insert_at:insert_at] = test_group
    cfg.write_text("".join(body), encoding="utf-8", newline="")

    exe = D / "svc.exe"
    r = subprocess.run([GO, "build", "-o", str(exe), "."], cwd=str(ROOT), env=env,
                       capture_output=True, text=True)
    if r.returncode != 0:
        print("构建失败:", r.stderr[-800:])
        return 1

    proc = subprocess.Popen([str(exe), "-f", str(cfg)], cwd=str(ROOT), env=env,
                            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        for _ in range(200):
            if not port_free(port):
                break
            time.sleep(0.25)
        else:
            print("服务未监听")
            return 1

        base = "http://127.0.0.1:%d" % port

        # 该实例是首次初始化，凭据在 auth-initial-password.txt 里。
        pw_file = D / "auth-initial-password.txt"
        if not pw_file.exists():
            print("缺少初始密码文件，无法认证")
            return 1
        creds = pw_file.read_text(encoding="utf-8")
        user = re.search(r"用户名[:：]\s*([^\s]+)", creds)
        pwd = re.search(r"密码[:：]\s*([^\s]+)", creds)
        if not user or not pwd:
            print("密码文件格式不符:", creds[:200])
            return 1

        # 登录拿会话 Cookie
        req = urllib.request.Request(
            base + "/api/auth/login",
            data=json.dumps({"username": user.group(1), "password": pwd.group(1)}).encode(),
            headers={"Content-Type": "application/json"},
        )
        with urllib.request.urlopen(req, timeout=15) as resp:
            cookie = resp.headers.get("Set-Cookie") or ""
        if "scp_session" not in cookie:
            print("登录未拿到会话 Cookie")
            return 1
        sess = cookie.split(";")[0]

        def api(path: str, method: str = "GET"):
            req = urllib.request.Request(base + path, method=method, headers={"Cookie": sess})
            with urllib.request.urlopen(req, timeout=60) as resp:
                return json.loads(resp.read().decode("utf-8"))

        # 触发单组检测（这是让 SubStats 真正被写入的一步）
        api("/api/groups/e2efail/check", method="POST")

        # 等检测结束：轮询状态，最多 60 秒
        for _ in range(120):
            st = api("/api/status")
            if not st.get("checking"):
                break
            time.sleep(0.5)

        stats = api("/api/groups/stats")
        grp = (stats.get("groups") or {}).get("e2efail") or {}
        sources = grp.get("sources") or []
        print("组统计:", json.dumps(grp, ensure_ascii=False)[:400])

        ok = False
        for s in sources:
            if s.get("error"):
                ok = True
                print("来源失败原因:", s["error"][:160])
        if not ok:
            print("未找到带 error 的来源——拉取失败原因没有传出来")
            return 1

        # 泄漏检查：整份响应不得含任何凭据痕迹
        raw = json.dumps(stats, ensure_ascii=False)
        if "token=" in raw or "password" in raw.lower():
            print("响应体疑似泄漏凭据")
            return 1

        print("端到端通过：真实拉取失败的原因经 /api/groups/stats 传到了前端数据层")
        return 0
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=8)
        except subprocess.TimeoutExpired:
            proc.kill()
        shutil.rmtree(D, ignore_errors=True)


if __name__ == "__main__":
    sys.exit(main())
