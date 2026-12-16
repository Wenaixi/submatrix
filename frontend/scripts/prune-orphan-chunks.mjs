// prune-orphan-chunks：构建后清理未被入口引用的孤儿 chunk（glue NEW-3）。
// 背景：vite 配置 emptyOutDir=false（多入口共享 dist 目录必需），chunkFileNames
// 带 hash，每次 vite build 只增不减，未引用的旧哈希文件会永久堆积并被
// webui/embed.go 的 //go:embed static/* 打进二进制。
// 用法：npm run build 之后、或定期手动运行：node scripts/prune-orphan-chunks.mjs
// 行为：扫描 webui/static/dist/{*.js,*.html,auth/*.html} 的引用集合，
//   删除 chunks/ 下未被任何入口引用的文件；被引用的文件一律不动。
// 业务代码无引用即不加载，删除安全；不要在构建中途运行。
import { readdirSync, readFileSync, rmSync, existsSync } from 'node:fs'
import { join, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

const dist = join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'webui', 'static', 'dist')
const chunksDir = join(dist, 'chunks')
if (!existsSync(chunksDir)) {
  console.log('无 chunks 目录，跳过')
  process.exit(0)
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

const referenced = new Set()
for (const f of entryFiles) {
  const text = readFileSync(f, 'utf8')
  for (const m of text.matchAll(/chunks\/([A-Za-z0-9._-]+\.js)/g)) referenced.add(m[1])
}

let removed = 0
for (const name of readdirSync(chunksDir)) {
  if (!referenced.has(name)) {
    rmSync(join(chunksDir, name))
    removed++
    console.log('删除孤儿 chunk:', name)
  }
}
console.log(`清理完成：删除 ${removed} 个，未引用保留 ${readdirSync(chunksDir).length} 个`)
