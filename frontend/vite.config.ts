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
