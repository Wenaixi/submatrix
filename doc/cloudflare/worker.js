// 私有部署须配置 AUTH_TOKEN 环境变量；未配置时 validateToken 一律拒绝（fail-closed）。
// CORS 来源收紧为配置白名单（env.ALLOWED_ORIGINS，逗号分隔），默认无 *；
// 命中白名单的 Origin 才回显，否则不带 Access-Control-Allow-Origin 头。
const corsOrigin = (request, env) => {
    const origin = request.headers.get('Origin');
    if (!origin || !env || !env.ALLOWED_ORIGINS) return null;
    const allowed = env.ALLOWED_ORIGINS.split(',').map(s => s.trim()).filter(Boolean);
    return allowed.includes(origin) ? origin : null;
};

const corsHeaders = (request, env) => {
    const origin = corsOrigin(request, env);
    const h = {
        'Access-Control-Allow-Methods': 'GET, POST, PUT, DELETE, OPTIONS',
        'Access-Control-Allow-Headers': 'Content-Type, Authorization',
        'Vary': 'Origin'
    };
    if (origin) h['Access-Control-Allow-Origin'] = origin;
    return h;
};

const createResponse = (data, status = 200, contentType = 'application/json', env, request) => {
    const body = contentType === 'application/json' ? JSON.stringify(data) : data;
    const headers = {
        'Content-Type': `${contentType}; charset=utf-8`,
        'Vary': 'Origin',
        ...(env && request ? corsHeaders(request, env) : {})
    };
    return new Response(body, { status, headers });
};

// 转发上游只带必要头：白名单之外一律丢弃，调用方凭据（X-API-Key / Authorization /
// Cookie 等）绝不随行。逐个 pick 而不是「复制全部再删几个」，新增敏感头不会被漏删。
const upstreamHeaderAllowlist = ['Accept', 'Accept-Language', 'Content-Type', 'If-None-Match', 'If-Modified-Since', 'Range'];
const pickUpstreamHeaders = (source) => {
    const headers = new Headers();
    for (const name of upstreamHeaderAllowlist) {
        const value = source.get(name);
        if (value !== null) headers.set(name, value);
    }
    return headers;
};

// GitHub 代理只允许这两个上游主机，且必须精确相等：
// 路径片段里的 @ 会改写 authority（https://github.com@evil.com/x 的真实 host 是
// evil.com），子域名（github.com.evil.com）同理，字符串前缀判断挡不住。
// 端口也必须为空或 443：https://github.com:8443/x 的 hostname 仍是 github.com，
// 只查 hostname 会放行任意端口。
const allowedGithubHosts = new Set(['github.com', 'raw.githubusercontent.com']);
// 下载重定向的官方落点：release/archive 会跳到 codeload，
// Release 资产会跳到 objects.githubusercontent.com。只在这里追加下载域，
// 入口仍只认上面两个主机。
const allowedDownloadHosts = new Set([...allowedGithubHosts, 'codeload.github.com', 'objects.githubusercontent.com']);
const parseGithubTarget = (targetUrl) => {
    let parsed;
    try {
        parsed = new URL(targetUrl);
    } catch {
        return null;
    }
    if (parsed.protocol !== 'https:' || !allowedGithubHosts.has(parsed.hostname)) {
        return null;
    }
    // URL 会把默认端口 443 归一成空串；显式非默认端口一律拒绝。
    if (parsed.port !== '') {
        return null;
    }
    return parsed;
};

const isAllowedDownloadTarget = (targetUrl) => {
    let parsed;
    try {
        parsed = new URL(targetUrl);
    } catch {
        return false;
    }
    return parsed.protocol === 'https:' && parsed.port === '' && allowedDownloadHosts.has(parsed.hostname);
};

// 逐跳校验的重定向跟随：默认 fetch 自动跟随，只验首跳等于把白名单交给上游决定。
// redirect:'manual' 后每一跳都重新过 hostname 白名单，最多 5 跳。
const fetchGithubDownload = async (targetUrl, init = {}, fetchImpl = fetch) => {
    let current = targetUrl;
    for (let hop = 0; hop < 5; hop++) {
        if (!isAllowedDownloadTarget(current)) {
            throw new Error('重定向目标不在 GitHub 下载白名单: ' + current);
        }
        const response = await fetchImpl(current, { ...init, redirect: 'manual' });
        if (response.status >= 300 && response.status < 400) {
            const location = response.headers.get('Location');
            if (!location) {
                return response;
            }
            if (response.body) {
                await response.body.cancel();
            }
            current = new URL(location, current).toString();
            continue;
        }
        return response;
    }
    throw new Error('GitHub 下载重定向次数过多');
};

// handleError 统一出口：所有调用点必须传 env, request，才能带上配置白名单的 CORS 头，
// 否则 400/401/500 无 CORS 头时跨源浏览器读不到错误体。签名 (message, status, env, request)。
const handleError = (message, status = 500, env, request) => {
    return createResponse({ code: status, message }, status, 'application/json', env, request);
};

const routeHandlers = {

    async github(request, url, env) {
        if (!await validateToken(request, url, env)) {
            return handleError('未授权访问', 401, env, request);
        }
        try {
            const githubPath = url.pathname.replace('/github/', '');
            const githubUrl = `https://api.github.com/${githubPath}`;
            const headers = pickUpstreamHeaders(request.headers);
            headers.set('User-Agent', 'Cloudflare-Worker');

            const githubResponse = await fetch(githubUrl, {
                method: request.method,
                headers,
                body: request.method !== 'GET' ? await request.text() : undefined
            });

            return new Response(await githubResponse.text(), {
                status: githubResponse.status,
                headers: {
                    ...corsHeaders(request, env),
                    'Content-Type': 'application/json'
                }
            });
        } catch (error) {
            return handleError('GitHub API 请求失败: ' + error.message, 500, env, request);
        }
    },

    async gist(request, url, env) {
        if (!await validateToken(request, url, env)) {
            return handleError('未授权访问', 401, env, request);
        }

        try {
            const key = url.searchParams.get('key');
            // key 会拼进上游 URL 的路径段：先做形状校验再转义。
            // 拒绝 / （改写路径）、.. （路径穿越）、空白（截断/换行注入）。
            if (!key || key.includes('/') || key.includes('..') || /\s/.test(key)) {
                return handleError('key 参数非法', 400, env, request);
            }
            const timestamp = Date.now();
            const gistUrl = `https://gist.githubusercontent.com/${env.GITHUB_USER}/${env.GITHUB_ID}/raw/${encodeURIComponent(key)}?timestamp=${timestamp}`;
            const gistResponse = await fetch(gistUrl);
            if (!gistResponse.ok) {
                return handleError('获取 Gist 内容失败: 上游返回 ' + gistResponse.status, gistResponse.status, env, request);
            }
            const gistContent = await gistResponse.text();
            return createResponse(gistContent, 200, 'text/plain', env, request);
        } catch (error) {
            return handleError('获取 Gist 内容失败: ' + error.message, 500, env, request);
        }
    },

    async storage(request, url, env) {
        if (!await validateToken(request, url, env)) {
            return handleError('未授权访问', 401, env, request);
        }

        if (request.method === 'GET') {
            const filename = url.searchParams.get('filename');
            if (!filename) {
                return handleError('请提供文件名', 400, env, request);
            }

            try {
                const object = await env.SUB_BUCKET.get(filename);
                if (object === null) {
                    return handleError('未找到该键对应的值', 404, env, request);
                }
                return createResponse(await object.text(), 200, 'text/plain', env, request);
            } catch (error) {
                return handleError('读取数据失败: ' + error.message, 500, env, request);
            }
        } else if (request.method === 'POST') {
            try {
                const { filename, value } = await request.json();
                if (!filename || !value) {
                    return handleError('请提供文件名和值', 400, env, request);
                }

                await env.SUB_BUCKET.put(filename, value);
                return createResponse({ code: 200, message: '数据写入成功' }, 200, 'application/json', env, request);
            } catch (error) {
                return handleError('数据写入失败: ' + error.message, 500, env, request);
            }
        }

        return handleError('不支持的请求方法', 405, env, request);
    },
    async speedtest(request, url, env) {
        if (!await validateToken(request, url, env)) {
            return handleError('未授权访问', 401, env, request);
        }
        try {
            const bytes = url.searchParams.get('bytes');
            if (!bytes) {
                return handleError('请提供测试大小(bytes)', 400, env, request);
            }
            if (!/^\d+$/.test(bytes)) {
                return handleError('bytes 必须为纯数字', 400, env, request);
            }
            const byteCount = Number(bytes);
            const maxBytes = 25 * 1024 * 1024;
            if (!Number.isSafeInteger(byteCount) || byteCount <= 0 || byteCount > maxBytes) {
                return handleError(`bytes 必须在 1-${maxBytes} 之间`, 400, env, request);
            }

            const speedTestUrl = `https://speed.cloudflare.com/__down?bytes=${byteCount}`;
            // speed.cloudflare.com 对 bytes >= 1e8 (约 95.37 MiB) 的请求会做来源校验：
            const headers = pickUpstreamHeaders(request.headers);
            headers.set('Referer', 'https://speed.cloudflare.com/');

            const response = await fetch(speedTestUrl, {
                method: request.method,
                headers
            });

            return new Response(response.body, {
                status: response.status,
                headers: {
                    ...corsHeaders(request, env),
                    'Access-Control-Allow-Methods': 'GET, OPTIONS',
                    'Content-Type': 'application/octet-stream'
                }
            });
        } catch (error) {
            return handleError('测速失败: ' + error.message, 500, env, request);
        }
    },
    async raw(request, url, env) {
        if (!await validateToken(request, url, env)) {
            return handleError('未授权访问', 401, env, request);
        }
        try {
            // 从 pathname 中提取 /raw 后的部分
            const inputPath = url.pathname.replace('/raw', '');
            if (!inputPath || inputPath == '/') {
                return handleError('请提供 GitHub 相关路径', 400, env, request);
            }

            let targetUrl;
            // 判断是否包含域名部分
            if (inputPath.includes('raw.githubusercontent.com')) {
                // 提取 raw.githubusercontent.com 后的路径
                const rawIndex = inputPath.indexOf('raw.githubusercontent.com');
                const githubPath = inputPath.substring(rawIndex + 'raw.githubusercontent.com'.length);
                targetUrl = `https://raw.githubusercontent.com${githubPath}`;
            } else if (inputPath.includes('github.com')) {
                // 提取 github.com 后的路径（release 或 archive）
                const githubIndex = inputPath.indexOf('github.com');
                const githubPath = inputPath.substring(githubIndex + 'github.com'.length);
                if (githubPath.includes('/releases/download/') || githubPath.includes('/archive/')) {
                    targetUrl = `https://github.com${githubPath}`;
                } else {
                    return handleError('仅支持 raw 文件、release 或 archive 路径', 400, env, request);
                }
            } else {
                // 不含域名，假设是 raw 文件路径或 release/archive 路径
                const path = inputPath.startsWith('/') ? inputPath : `/${inputPath}`;
                if (path.includes('/releases/download/') || path.includes('/archive/')) {
                    targetUrl = `https://github.com${path}`;
                } else {
                    targetUrl = `https://raw.githubusercontent.com${path}`;
                }
            }

            // 拼接完成后必须解析并精确校验 hostname：路径里的 @ / 子域名
            // 都可能把目标改写到任意主机，不能只看字符串前缀。
            const target = parseGithubTarget(targetUrl);
            if (!target) {
                return handleError('仅支持 github.com / raw.githubusercontent.com 的目标地址', 400, env, request);
            }

            // 设置请求头
            const headers = pickUpstreamHeaders(request.headers);
            headers.set('User-Agent', 'Cloudflare-Worker');

            // 通过 Cloudflare 代理下载
            const response = await fetchGithubDownload(target.toString(), {
                method: 'GET',
                headers
            });

            if (!response.ok) {
                return handleError('GitHub 下载失败', response.status, env, request);
            }

            const contentType = response.headers.get('Content-Type') || 'application/octet-stream';
            return new Response(response.body, {
                status: response.status,
                headers: {
                    ...corsHeaders(request, env),
                    'Access-Control-Allow-Methods': 'GET, OPTIONS',
                    'Content-Type': contentType
                }
            });
        } catch (error) {
            return handleError('GitHub 代理失败: ' + error.message, 500, env, request);
        }
    }
};

async function validateToken(request, url, env) {
    // 私有部署须配 AUTH_TOKEN；空 env 一律拒（fail-closed），避免空 token 误放行。
    if (!env || !env.AUTH_TOKEN) return false;
    let token = '';
    const authorization = request.headers.get('Authorization') || '';
    const bearer = authorization.match(/^Bearer\s+(.+)$/i);
    if (bearer) {
        token = bearer[1].trim();
    }
    if (!token) {
        token = url.searchParams.get('token') || '';
    }
    if (!token) return false;
    // 恒定时间比较：优先 SubtleCrypto.digest 后逐字节比对摘要，避免计时侧信道；
    // SubtleCrypto 不可用时至少做长度预检 + 逐字比，并在此注明（ponytail: 摘要不可达时降级逐字比）。
    try {
        if (typeof crypto !== 'undefined' && crypto.subtle) {
            const enc = new TextEncoder();
            const [a, b] = await Promise.all([
                crypto.subtle.digest('SHA-256', enc.encode(token)),
                crypto.subtle.digest('SHA-256', enc.encode(env.AUTH_TOKEN))
            ]);
            const ba = new Uint8Array(a), bb = new Uint8Array(b);
            let diff = ba.length ^ bb.length;
            for (let i = 0; i < Math.min(ba.length, bb.length); i++) diff |= ba[i] ^ bb[i];
            return diff === 0;
        }
    } catch (e) { /* fall through */ }
    if (token.length !== env.AUTH_TOKEN.length) return false;
    let diff = 0;
    for (let i = 0; i < token.length; i++) diff |= token.charCodeAt(i) ^ env.AUTH_TOKEN.charCodeAt(i);
    return diff === 0;
}

export default {
    async fetch(request, env) {
        try {
            const url = new URL(request.url);
            const pathname = url.pathname;

            // CORS 预检免鉴权，直接返回 204 + 白名单 CORS 头。
            if (request.method === 'OPTIONS') {
                return new Response(null, { status: 204, headers: corsHeaders(request, env) });
            }

            const routes = {
                '/github/': () => routeHandlers.github(request, url, env),
                '/gist': () => routeHandlers.gist(request, url, env),
                '/storage': () => routeHandlers.storage(request, url, env),
                '/speedtest': () => routeHandlers.speedtest(request, url, env),
                '/raw': () => routeHandlers.raw(request, url, env)
            };

            for (const [route, handler] of Object.entries(routes)) {
                if (pathname === route || pathname.startsWith(route)) {
                    return await handler();
                }
            }

            return handleError('未找到该路径', 404, env, request);
        } catch (error) {
            return handleError('服务器错误: ' + error.message, 500, env, request);
        }
    }
};

// 供 Node 自测（doc/cloudflare/worker_test.mjs）导入；Workers 只消费 default export。
export { parseGithubTarget, pickUpstreamHeaders, isAllowedDownloadTarget, fetchGithubDownload };
