// Node 自测：node --test doc/cloudflare/worker_test.mjs
// 锁住两条安全修复：路径拼接后的 authority 校验、转发头白名单。
import assert from 'node:assert/strict';
import test from 'node:test';
import { parseGithubTarget, pickUpstreamHeaders } from './worker.js';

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
