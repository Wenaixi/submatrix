// prune-orphan-chunks：构建后清理未被入口引用的孤儿 chunk（glue NEW-3）。
// 背景：vite 配置现为 emptyOutDir=true（构建开始即清空 dist），正常构建不会再
// 累积孤儿 chunk；本脚本与自测保留为兜底（CI 仍调用）。一旦有人关掉 emptyOutDir，
// chunkFileNames 带 hash 的旧文件就会被 webui/embed.go 的 //go:embed static/* 打进二进制。
// 用法：npm run build 之后、或定期手动运行：node scripts/prune-orphan-chunks.mjs
// 行为：从 <dist>/{*.js,*.html,auth/*.html} 入口出发做可达性闭包，解析每个文件
//   引用的 .js 路径（含 chunk 之间互相 import 的相对路径），删除
//   <dist>/chunks/ 下不在闭包内的文件；可达文件一律不动。
// 清理内核 pruneOrphanChunks(dist) 只依赖传入目录并返回结果，便于自测
// （见 check-prune-orphan-chunks.mjs）；不要在构建中途运行。
import { readdirSync, readFileSync, rmSync, existsSync } from 'node:fs'
import { join, dirname, basename } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

// 从文件文本里取出所有形似 JS 路径的字符串字面量（"..."、'...'、`...`）。
// 构建产物里的引用都带引号：import("./A.js")、src="/chunks/A.js" 等。
function extractJsRefs(text) {
  const refs = new Set()
  for (const m of text.matchAll(/["'`]([^"'`\s]+\.js)["'`]/g)) refs.add(m[1])
  return [...refs]
}

// 把一条引用解析成磁盘路径；不认识的形态（裸包名、外部 URL 等）返回 null。
function resolveRef(dist, fromFile, spec) {
  if (/^[a-z]+:\/\//i.test(spec)) return null
  if (spec.startsWith('/')) return join(dist, spec.slice(1))
  const chunkAt = spec.indexOf('chunks/')
  if (chunkAt >= 0) return join(dist, spec.slice(chunkAt))
  if (spec.startsWith('./') || spec.startsWith('../')) return join(dirname(fromFile), spec)
  return null
}

// pruneOrphanChunks 清理 dist/chunks 下不可达的 chunk。
// 返回 { skipped: true, removed: [] } 表示没有 chunks 目录（安全跳过）；
// 否则返回 { skipped: false, removed: [被删文件名], kept: 剩余个数 }。
export function pruneOrphanChunks(dist) {
  const chunksDir = join(dist, 'chunks')
  if (!existsSync(chunksDir)) {
    return { skipped: true, removed: [] }
  }

  // 入口文件：根 *.js / *.html 与 auth/*.html（与 vite.config.ts 的 input 一致）
  const entryFiles = []
  for (const name of readdirSync(dist)) {
    if (name.endsWith('.js') || name.endsWith('.html')) entryFiles.push(join(dist, name))
  }
  const authDir = join(dist, 'auth')
  if (existsSync(authDir)) {
    for (const name of readdirSync(authDir)) {
      if (name.endsWith('.html')) entryFiles.push(join(authDir, name))
    }
  }

  // 可达性闭包：入口 -> chunk A -> chunk B -> ...。
  // 只扫入口是不够的：共享 chunk 往往只被另一个 chunk import，
  // 按入口引用直接删会把它们当孤儿误删，运行时报模块缺失。
  const referenced = new Set()
  const seen = new Set()
  const queue = [...entryFiles]
  while (queue.length > 0) {
    const file = queue.pop()
    if (seen.has(file)) continue
    seen.add(file)
    const text = readFileSync(file, 'utf8')
    for (const spec of extractJsRefs(text)) {
      const target = resolveRef(dist, file, spec)
      if (!target || !existsSync(target)) continue
      if (dirname(target) === chunksDir) referenced.add(basename(target))
      queue.push(target)
    }
  }

  const removed = []
  for (const name of readdirSync(chunksDir)) {
    if (!referenced.has(name)) {
      rmSync(join(chunksDir, name))
      removed.push(name)
    }
  }
  return { skipped: false, removed, kept: readdirSync(chunksDir).length }
}

// 仅直接运行时执行真实清理；被自测 import 时不产生副作用。
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const dist = join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'webui', 'static', 'dist')
  const res = pruneOrphanChunks(dist)
  if (res.skipped) {
    console.log('无 chunks 目录，跳过')
  } else {
    for (const name of res.removed) console.log('删除孤儿 chunk:', name)
    console.log(`清理完成：删除 ${res.removed.length} 个，未引用保留 ${res.kept} 个`)
  }
}
