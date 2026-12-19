// Node 自测：node --test doc/cloudflare/worker_test.mjs
// 锁住四条安全修复：路径拼接后的 authority 校验、端口限制、
// 重定向逐跳主机校验、转发头白名单。
import assert from 'node:assert/strict';
import test from 'node:test';
import { fetchGithubDownload, isAllowedDownloadTarget, parseGithubTarget, pickUpstreamHeaders } from './worker.js';

test('目标地址只允许 github.com / raw.githubusercontent.com', () => {
    assert.equal(parseGithubTarget('https://github.com/owner/repo/archive/x.zip').hostname, 'github.com');
    assert.equal(parseGithubTarget('https://raw.githubusercontent.com/owner/repo/main/a.yaml').hostname, 'raw.githubusercontent.com');
    for (const bad of [
        'https://github.com@evil.com/x',
        'https://raw.githubusercontent.com@evil.com/x',
        'https://github.com.evil.com/x',
        'https://evil.com/github.com/x',
        'http://github.com/x',
        'not a url',
    ]) {
        assert.equal(parseGithubTarget(bad), null, bad);
    }
});

test('目标端口必须为空或 443', () => {
    assert.equal(parseGithubTarget('https://github.com:8443/owner/repo/archive/x.zip'), null);
    assert.equal(parseGithubTarget('https://raw.githubusercontent.com:8080/o/r/main/a.yaml'), null);
    const ok = parseGithubTarget('https://github.com:443/owner/repo/archive/x.zip');
    assert.ok(ok);
    assert.equal(ok.port, '');
});

test('重定向逐跳校验：跨主机被拒，GitHub 下载域放行', async () => {
    assert.equal(isAllowedDownloadTarget('https://codeload.github.com/o/r/tar.gz/main'), true);
    assert.equal(isAllowedDownloadTarget('https://objects.githubusercontent.com/x'), true);
    assert.equal(isAllowedDownloadTarget('https://evil.com/x'), false);
    assert.equal(isAllowedDownloadTarget('https://codeload.github.com:8443/x'), false);

    const seen = [];
    const toEvil = async (url) => {
        seen.push(url);
        return new Response(null, { status: 302, headers: { Location: 'https://evil.com/steal' } });
    };
    await assert.rejects(
        fetchGithubDownload('https://github.com/o/r/archive/x.zip', {}, toEvil),
        /白名单/
    );
    assert.deepEqual(seen, ['https://github.com/o/r/archive/x.zip']);

    const toCodeload = async (url) => {
        if (url.startsWith('https://github.com/')) {
            return new Response(null, { status: 302, headers: { Location: 'https://codeload.github.com/o/r/tar.gz/main' } });
        }
        return new Response('payload', { status: 200 });
    };
    const ok = await fetchGithubDownload('https://github.com/o/r/archive/x.zip', {}, toCodeload);
    assert.equal(ok.status, 200);
    assert.equal(await ok.text(), 'payload');
});

test('转发头只保留白名单，凭据不随行', () => {
    const src = new Headers({
        'X-API-Key': 'secret',
        'Authorization': 'Bearer secret',
        'Cookie': 'session=secret',
        'Accept': 'application/json',
        'If-None-Match': 'W/"etag"',
        'Range': 'bytes=0-99',
    });
    const out = pickUpstreamHeaders(src);
    assert.equal(out.get('Accept'), 'application/json');
    assert.equal(out.get('If-None-Match'), 'W/"etag"');
    assert.equal(out.get('Range'), 'bytes=0-99');
    for (const h of ['X-API-Key', 'Authorization', 'Cookie']) {
        assert.equal(out.get(h), null, h);
    }
});
