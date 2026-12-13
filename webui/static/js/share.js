// 分享页（share.html）的前端逻辑。
//
// 为什么必须是外链而不是内联：全站中间件下发
// Content-Security-Policy: default-src 'self'; script-src 'self'
// 不含 'unsafe-inline'，浏览器会拒绝执行任何内联 <script> 与内联
// onclick/onkeydown 处理器。此前这段逻辑内联在 share.html 里，
// 导致「验证并进入」「复制链接」「主题切换」三个交互在浏览器中全部失效。
// 抽成外链后 CSP 无需放宽，安全基线保持严格。
//
// 依赖约定：本文件假定 DOM 已就绪（脚本以 defer 方式加载于 </body> 前），
// 且模板已提供 #themeToggle、#iconMoon、#iconSun、#shareCode、
// .btn-auth、.copy-btn 等元素。

(function () {
  const html = document.documentElement;
  const toggleBtn = document.getElementById("themeToggle");
  const iconMoon = document.getElementById("iconMoon");
  const iconSun = document.getElementById("iconSun");

  function resolveTheme(t) {
    if (t === "auto" || !t) {
      return window.matchMedia("(prefers-color-scheme: dark)").matches
        ? "dark"
        : "light";
    }
    return t;
  }

  function applyTheme(theme) {
    html.setAttribute("data-theme", theme);
    const isDark = theme === "dark";
    if (iconMoon) iconMoon.style.display = isDark ? "block" : "none";
    if (iconSun) iconSun.style.display = isDark ? "none" : "block";
    if (toggleBtn) toggleBtn.setAttribute("aria-pressed", String(isDark));
    if (window.__WAILS_ANDROID_GUI && window.WailsBridge) {
      // 同步系统状态栏图标颜色（安卓/iOS 原生调用）。
      // 此处必须用参数 theme，不能写 t —— 参数名是 theme，
      // 写 t 会在严格模式下抛 ReferenceError 并中断整个 applyTheme。
      // 同时用 try/catch 兜住原生桥缺方法的情况。
      try {
        window.WailsBridge?.SetStatusBarAppearance?.(theme === "dark");
      } catch (_) {
        /* 原生桥不可用时忽略，不影响页面主题 */
      }
    }
  }

  function saveTheme(t) {
    fetch("/admin/theme", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ theme: t }),
    }).catch(function () {
      /* 访客未登录时服务端会 401，主题只在前端本地生效，属预期 */
    });
  }

  // 初始化：从服务端读取主题
  fetch("/admin/theme")
    .then(function (r) {
      return r.json();
    })
    .then(function (d) {
      applyTheme(resolveTheme(d.theme));
    })
    .catch(function () {
      applyTheme(resolveTheme("auto"));
    });

  if (toggleBtn) {
    toggleBtn.addEventListener("click", function () {
      const next =
        html.getAttribute("data-theme") === "dark" ? "light" : "dark";
      applyTheme(next);
      saveTheme(next);
    });
    toggleBtn.addEventListener("dblclick", function () {
      saveTheme("auto");
      applyTheme(resolveTheme("auto"));
    });
  }

  // ── 访问码验证跳转 ────────────────────────────────────────
  // 分享码走 POST 请求体提交到 /sub/verify，服务端校验后种 HttpOnly Cookie
  // 并 302 到不带码的 /sub/。这样分享码不会出现在 URL 路径、
  // 浏览器历史、截图或上游代理日志里——此前用 location.href 拼接
  // "/sub/<码>/" 会把这些全部泄漏，绕过了 2026-11-26 的凭据分离加固。
  function go() {
    const el = document.getElementById("shareCode");
    const v = el && el.value ? el.value.trim() : "";
    if (!v) return;
    // 用隐藏表单 POST：整个流程是普通导航，Cookie 由服务端 302 响应种下，
    // 不需要 fetch，也不会把码写进地址栏。
    const form = document.createElement("form");
    form.method = "POST";
    form.action = "/sub/verify";
    const input = document.createElement("input");
    input.type = "hidden";
    input.name = "code";
    input.value = v;
    form.appendChild(input);
    document.body.appendChild(form);
    form.submit();
  }

  const codeInput = document.getElementById("shareCode");
  if (codeInput) {
    codeInput.addEventListener("keydown", function (event) {
      if (event.key === "Enter" || event.keyCode === 13) {
        event.preventDefault();
        go();
      }
    });
  }

  const authBtn = document.querySelector(".btn-auth");
  if (authBtn) {
    authBtn.addEventListener("click", go);
  }

  // ── 复制订阅链接（通过 data-* 属性取值，安全无注入） ─────
  function copyItem(btn) {
    const name = btn.dataset.name;
    // 链接不再包含分享码：验证状态由 HttpOnly Cookie 承载。
    const url =
      window.location.origin + "/sub/" + encodeURIComponent(name);

    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard
        .writeText(url)
        .then(function () {
          showSuccess(btn);
        })
        .catch(function () {
          fallbackCopy(url, btn);
        });
    } else {
      fallbackCopy(url, btn);
    }
  }

  function fallbackCopy(text, btn) {
    const textarea = document.createElement("textarea");
    textarea.value = text;
    textarea.style.position = "fixed";
    textarea.style.opacity = "0";
    document.body.appendChild(textarea);
    textarea.focus();
    textarea.select();
    try {
      document.execCommand("copy");
      showSuccess(btn);
    } catch (err) {
      prompt("请手动复制链接：", text);
    }
    document.body.removeChild(textarea);
  }

  function showSuccess(btn) {
    const original = btn.innerHTML;
    btn.innerHTML = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor"
        stroke-width="3" stroke-linecap="round" stroke-linejoin="round">
        <polyline points="20 6 9 17 4 12"/>
    </svg>`;
    btn.style.color = "var(--success)";
    setTimeout(function () {
      btn.innerHTML = original;
      btn.style.color = "";
    }, 2000);
  }

  // 绑定所有复制按钮（外链脚本下不能用内联 onclick，必须在此显式绑定）
  const copyBtns = document.querySelectorAll(".copy-btn");
  for (let i = 0; i < copyBtns.length; i++) {
    (function (btn) {
      btn.addEventListener("click", function () {
        copyItem(btn);
      });
    })(copyBtns[i]);
  }
})();
