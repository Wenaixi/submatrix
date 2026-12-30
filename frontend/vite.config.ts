import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import path from 'path'

export default defineConfig({
  plugins: [react()],
  build: {
    // 兼容性基线：es2017。
    // 不写 target 时 Vite 按 modules 默认（约 es2020）产出，?? 与 ?. 会原样留在产物里，
    // 只支持到 ES2017 的内核（部分 Safari 12/13、旧 Android WebView、旧微信 X5）
    // 在「解析阶段」就抛 SyntaxError，整份入口 JS 不执行，用户看到的是纯白屏。
    // 选 2017 而不是 2015：2017 原生支持 async/await，降到 2015 只会引入 regenerator
    // 运行时把包撑大，对实际兼容面没有增益。
    target: 'es2017',
    // CSS 有自己的一套目标，它**不受上面 target 约束**。上一轮只改了 target，
    // 于是 JS 语法降到了 2017，CSS 仍按新语法产出，产物里出现了 `inset: 0`
    // （Safari 14.1 / Chrome 87 起才有）。老内核丢弃整条声明后，fixed/absolute
    // 元素没有任何定位值：抽屉不再全屏、登录页菱格背景整块消失。
    //
    // 手写兜底（先 top/right/bottom/left 再 inset）这条路行不通：实测 esbuild
    // 的 CSS 压缩器会把四条 0 合并回一条 inset，源码里的兜底在产物里根本不存在。
    // 唯一有效的办法是让压缩器知道目标内核不支持 inset，它就不会生成。
    //
    // 选 safari13 与 JS 的 es2017 大致同代。实测加上这一项后，产物里 inset 归零，
    // 而 position:sticky / grid / clamp / env(safe-area) / dvh 的 vh 兜底全部保留。
    cssTarget: 'safari13',
    outDir: path.resolve(__dirname, '../webui/static/dist'),
    // 单次构建内多入口共享同一 outDir：构建开始时清空一次即可（emptyOutDir:true），
    // 入口之间不会互相清（清空只在构建开始时执行一次），与 Dockerfile 的 rm -rf 对齐防孤儿 hash。
    emptyOutDir: true,
    rollupOptions: {
      input: {
        app: path.resolve(__dirname, 'index.html'),
        login: path.resolve(__dirname, 'auth/login.html'),
        setup: path.resolve(__dirname, 'auth/setup.html'),
        share: path.resolve(__dirname, 'auth/share.html'),
      },
      output: {
        // React 运行时单独成块，不带版本号前缀也不随业务代码变动。
        //
        // 不拆时 Vite 按「谁被最多入口共享」的启发式挑一个业务 chunk 当公共容器，
        // 实测把整份 react + react-dom（约 147 KB）塞进了 ErrorBoundary 那个块。
        // 后果：任何一个业务文件的改动都会让这个 147 KB 产物换新名，
        // 用户每次升级都要重下整份运行时，长期缓存完全失效。
        //
        // 拆出来后文件名带 hash 且内容只在 React 版本变化时才变，
        // 业务迭代时浏览器直接命中缓存。命名固定为 vendor-react 便于排查产物体积。
        manualChunks: (id) => {
          if (id.includes('node_modules')) {
            if (/node_modules\/(react|react-dom|scheduler)\//.test(id)) return 'vendor-react'
            return 'vendor'
          }
          return undefined
        },
        // 每个入口产出固定文件名，供 Go 模板直接引用
        entryFileNames: (chunk) => `${chunk.name}.js`,
        chunkFileNames: 'chunks/[name].[hash].js',
        assetFileNames: (assetInfo) => {
          if (!assetInfo.name) return 'assets/[name].[ext]'
          // 各入口的 CSS 分别命名，避免互相覆盖
          if (assetInfo.name.endsWith('.css')) {
            const base = assetInfo.name.replace(/\.css$/, '')
            return `${base}.css`
          }
          return 'assets/[name].[ext]'
        },
      },
    },
  },
})
