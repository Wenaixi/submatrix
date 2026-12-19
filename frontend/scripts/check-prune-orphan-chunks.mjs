// prune-orphan-chunks 的纯函数内核自测：
// 入口引用 A 保留、孤儿 B 删除、无 chunks 目录安全跳过。
// 在临时目录构造最小 dist，不碰真实 webui/static/dist。
import assert from 'node:assert/strict'
import { mkdtempSync, mkdirSync, writeFileSync, readdirSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pruneOrphanChunks } from './prune-orphan-chunks.mjs'

const dist = mkdtempSync(join(tmpdir(), 'prune-chunks-'))
try {
  // 1. 无 chunks 目录：安全跳过，不抛错
  assert.deepEqual(pruneOrphanChunks(dist), { skipped: true, removed: [] })

  // 2. 入口 index.js 引用 A：A 必须保留；无人引用的 B 必须删除
  mkdirSync(join(dist, 'chunks'))
  writeFileSync(join(dist, 'index.js'), 'import("./chunks/A.js")')
  writeFileSync(join(dist, 'chunks', 'A.js'), 'export const a = 1')
  writeFileSync(join(dist, 'chunks', 'B.js'), 'export const b = 2')

  const res = pruneOrphanChunks(dist)
  assert.equal(res.skipped, false)
  assert.deepEqual(res.removed, ['B.js'])
  assert.deepEqual(readdirSync(join(dist, 'chunks')), ['A.js'])
} finally {
  rmSync(dist, { recursive: true, force: true })
}
console.log('prune-orphan-chunks 自测通过')
