import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import path from 'path'

export default defineConfig({
  plugins: [react()],
  build: {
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
