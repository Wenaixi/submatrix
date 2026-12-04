// login.js
// 本文件同时服务两个页面：
//   - login.html：账号密码登录（会话由服务端以 HttpOnly Cookie 下发，前端不保存任何凭据）
//   - setup.html：首次初始化的管理员账号设置（要求已持有有效会话）
// 两者靠页面元素判断：存在 confirmInput 即为初始化页。
(function () {
    'use strict';

    // 页面骨架可能不含某些可选元素（主题切换按钮等），统一跳过 null，避免整页脚本崩掉
    function on(el, event, handler) {
        if (el && el.addEventListener) el.addEventListener(event, handler);
    }

    const els = {
        usernameInput: document.getElementById('usernameInput'),
        passwordInput: document.getElementById('passwordInput'),
        confirmInput: document.getElementById('confirmInput'),
        showPassword: document.getElementById('showPassword'),
        genBtn: document.getElementById('genBtn'),
        strengthBar: document.getElementById('strengthBar'),
        loginBtn: document.getElementById('login-button'),
        errorMsg: document.getElementById('loginError'),
        themeToggle: document.getElementById('loginThemeToggle'),
        iconMoon: document.getElementById('loginIconMoon'),
        iconSun: document.getElementById('loginIconSun'),
        versionLogin: document.getElementById('version-login'),
        versionBadge: document.getElementById('version-badge')
    };

    function showError(msg) {
        if (!els.errorMsg) return;
        els.errorMsg.textContent = msg;
        els.errorMsg.style.display = msg ? 'block' : 'none';
    }

    // 获取后台版本号
    async function fetchVersion() {
        if (!els.versionLogin) return;
        try {
            const r = await fetch('/admin/version');
            const d = await r.json();
            if (d && d.version) {
                els.versionLogin.textContent = d.version;
                if (d.version.includes('-')) {
                    els.versionLogin.classList.add('is-pre');
                    els.versionBadge?.classList.add('is-pre');
                }
            }
        } catch (e) { console.error('获取版本号失败', e); }
    }

    // 登录：账号密码换服务端会话 Cookie
    async function doLogin(username, password) {
        if (!username || !password) { showError('请填写用户名和密码'); return; }
        els.loginBtn.disabled = true;
        els.loginBtn.textContent = '验证中…';
        showError('');

        try {
            const resp = await fetch('/api/auth/login', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                // 会话以 HttpOnly Cookie 下发，前端不保存任何密钥
                credentials: 'same-origin',
                body: JSON.stringify({ username: username, password: password })
            });

            if (resp.status === 401) {
                showError('用户名或密码错误');
                els.passwordInput.value = '';
                els.passwordInput.focus();
                return;
            }
            if (resp.status === 429) {
                // 【修复 2026-12-04】限流（app/login_throttle.go，5 次失败封 5 分钟）
                // 原本落进下面的 `!resp.ok` 泛化分支，只显示「登录失败（429）」——
                // 用户不知道该等多久，会继续重试，而每次重试都在刷新冷却起点。
                // 与 401 一样清空密码框，避免用户误以为密码对了只是网络问题。
                showError('尝试次数过多，请 5 分钟后再试（上限 5 次 / 10 分钟）');
                els.passwordInput.value = '';
                els.passwordInput.focus();
                return;
            }
            if (resp.status === 503) {
                showError('凭据未加载，请检查服务端日志');
                return;
            }
            if (!resp.ok) {
                showError('登录失败（' + resp.status + '）');
                return;
            }

            const data = await resp.json();

            // 首次登录必须先改初始账号
            if (data.needSetup) {
                window.location.replace('/setup');
                return;
            }

            // 【安全修复 2026-11-10】开放重定向加固：仅允许站内相对路径跳转
            // （拒绝 // 协议相对、\ 反斜杠、javascript: 等），防登录后钓鱼跳转。
            const urlParams = new URLSearchParams(window.location.search);
            let redirectTarget = urlParams.get('redirect') || '/admin';
            try {
                const u = new URL(redirectTarget, window.location.origin);
                const allowed = (
                    u.origin === window.location.origin &&
                    !redirectTarget.startsWith('//') &&
                    !redirectTarget.startsWith('\\')
                );
                if (!allowed) redirectTarget = '/admin';
            } catch (e) {
                redirectTarget = '/admin';
            }
            window.location.replace(redirectTarget);

        } catch (e) {
            showError('网络请求失败');
        } finally {
            els.loginBtn.disabled = false;
            els.loginBtn.textContent = '进入控制台';
        }
    }

    // 初始化：提交新账号密码，成功后会话失效，回登录页用新密码重登
    async function doSetup() {
        const username = els.usernameInput.value.trim();
        const password = els.passwordInput.value;
        const confirm = els.confirmInput.value;

        if (!username) { showError('请填写用户名'); return; }
        if (password !== confirm) { showError('两次输入的密码不一致'); return; }
        if (password.length < 8) { showError('密码长度至少 8 位'); return; }

        els.loginBtn.disabled = true;
        els.loginBtn.textContent = '保存中…';
        showError('');

        try {
            const resp = await fetch('/api/auth/setup', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                credentials: 'same-origin',
                body: JSON.stringify({ username: username, password: password })
            });

            if (resp.status === 401) {
                showError('会话已失效，请重新登录');
                setTimeout(function () { window.location.replace('/login'); }, 1200);
                return;
            }

            let data = null;
            try { data = await resp.json(); } catch (e) { /* 忽略非 JSON 响应 */ }

            if (!resp.ok) {
                showError((data && data.error) || '保存失败（' + resp.status + '）');
                return;
            }

            showError('');
            if (els.errorMsg) {
                els.errorMsg.style.color = 'var(--text-secondary)';
                els.errorMsg.textContent = '账号已更新，请用新密码重新登录';
                els.errorMsg.style.display = 'block';
            }
            setTimeout(function () { window.location.replace('/login'); }, 1200);
        } catch (e) {
            showError('网络请求失败');
        } finally {
            els.loginBtn.disabled = false;
            els.loginBtn.textContent = '保存并重新登录';
        }
    }

    // 密码强度条（仅初始化页有）
    function updateStrength() {
        if (!els.passwordInput || !els.strengthBar) return;
        const v = els.passwordInput.value;
        let score = 0;
        if (v.length >= 8) score++;
        if (v.length >= 12) score++;
        if (/[A-Za-z]/.test(v) && /[0-9]/.test(v)) score++;
        if (/[^A-Za-z0-9]/.test(v)) score++;
        els.strengthBar.style.width = (score * 25) + '%';
    }

    // 生成强密码：纯前端便利功能，熵略损可接受
    function generatePassword() {
        const chars = 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789';
        const arr = new Uint8Array(16);
        crypto.getRandomValues(arr);
        let out = '';
        for (let i = 0; i < arr.length; i++) out += chars[arr[i] % chars.length];
        els.passwordInput.value = out;
        els.confirmInput.value = out;
        els.passwordInput.type = 'text';
        updateStrength();
        showError('已生成，请先复制保存再提交');
        if (els.errorMsg) els.errorMsg.style.color = 'var(--text-secondary)';
    }

    // 主题与动画逻辑
    const applyTheme = t => {
        document.documentElement.setAttribute('data-theme', t);
        if (els.iconMoon) els.iconMoon.style.display = t === 'dark' ? '' : 'none';
        if (els.iconSun) els.iconSun.style.display = t === 'light' ? '' : 'none';
        document.querySelector('meta[name="theme-color"]')?.setAttribute('content', t === 'dark' ? '#18191b' : '#ffffff');
        if (window.__WAILS_ANDROID_GUI && window.WailsBridge) {
            // 同步系统状态栏图标颜色（安卓/iOS 原生调用）
            window.WailsBridge?.SetStatusBarAppearance?.(t === 'dark')
        }
    };
    const initTheme = () => {
        let t = null;
        try { t = localStorage.getItem('scp_theme'); } catch (e) { /* 隐私模式可能不可读 */ }
        if (!t) t = window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
        applyTheme(t);
    };
    on(els.themeToggle, 'click', () => {
        const next = document.documentElement.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
        try { localStorage.setItem('scp_theme', next); } catch (e) { /* 忽略写入失败 */ }
        applyTheme(next);
    });

    function initLoginAnimation() {
        const cv = document.getElementById('login-cv');
        const ctx = cv?.getContext('2d');
        if (!ctx) return;
        let W, H, P = [];
        function resize() {
            W = cv.width = window.innerWidth; H = cv.height = window.innerHeight;
            P = Array.from({ length: 40 }, () => ({
                x: Math.random() * W, y: Math.random() * H, vx: (Math.random() - .5) * .3, vy: (Math.random() - .5) * .3,
                r: Math.random() * 2 + 1.5, ba: Math.random() * 0.3 + 0.3, ph: Math.random() * Math.PI * 2
            }));
        }
        resize(); window.addEventListener('resize', resize);
        function loop(ts) {
            ctx.clearRect(0, 0, W, H);
            const gb = .8 + .2 * (.5 - .5 * Math.cos(2 * Math.PI * ts / 5000));
            for (const p of P) { p.x = (p.x + p.vx + W) % W; p.y = (p.y + p.vy + H) % H; }
            ctx.lineWidth = 0.4;
            for (let i = 0; i < 40; i++) {
                for (let j = i + 1; j < 40; j++) {
                    const d = Math.sqrt((P[i].x - P[j].x) ** 2 + (P[i].y - P[j].y) ** 2);
                    if (d < 120) {
                        ctx.strokeStyle = `rgba(14,165,160,${(.9 * (1 - d / 120) * gb).toFixed(3)})`;
                        ctx.beginPath(); ctx.moveTo(P[i].x, P[i].y); ctx.lineTo(P[j].x, P[j].y); ctx.stroke();
                    }
                }
            }
            for (const p of P) {
                ctx.beginPath(); ctx.arc(p.x, p.y, p.r, 0, Math.PI * 2);
                ctx.fillStyle = `rgba(14,165,160,${(p.ba * (.72 + .28 * Math.sin(ts * .0011 + p.ph)) * gb).toFixed(2)})`; ctx.fill();
            }
            requestAnimationFrame(loop);
        }
        requestAnimationFrame(loop);
    }

    on(els.showPassword, 'change', function () {
        els.passwordInput.type = els.showPassword.checked ? 'text' : 'password';
    });

    on(els.genBtn, 'click', generatePassword);
    on(els.passwordInput, 'input', updateStrength);

    // 启动：按页面形态分派
    initTheme();
    initLoginAnimation();
    fetchVersion();

    if (els.confirmInput) {
        // 初始化页：回车依次推进，最后提交
        on(els.passwordInput, 'keydown', function (e) {
            if (e.key === 'Enter') els.confirmInput.focus();
        });
        on(els.confirmInput, 'keydown', function (e) {
            if (e.key === 'Enter') doSetup();
        });
        on(els.loginBtn, 'click', doSetup);
        els.usernameInput?.focus();
    } else {
        on(els.loginBtn, 'click', function () {
            doLogin(els.usernameInput.value.trim(), els.passwordInput.value);
        });
        // 密码框回车即提交，用户名框回车跳到密码框（符合表单习惯）
        on(els.passwordInput, 'keydown', function (e) {
            if (e.key === 'Enter') doLogin(els.usernameInput.value.trim(), els.passwordInput.value);
        });
        on(els.usernameInput, 'keydown', function (e) {
            if (e.key === 'Enter') els.passwordInput.focus();
        });
        // 自动聚焦用户名框
        els.usernameInput?.focus();
    }
})();
