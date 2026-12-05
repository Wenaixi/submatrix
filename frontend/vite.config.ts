import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import path from 'path'

export default defineConfig({
  plugins: [react()],
  build: {
    outDir: path.resolve(__dirname, '../webui/static/dist'),
    // 多入口共享同一个输出目录，不能清空——否则后构建的入口会清掉前一个的产物
    emptyOutDir: false,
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
