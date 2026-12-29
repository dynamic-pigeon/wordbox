import { writeFileSync } from 'node:fs'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// 开发：vite dev server 把 /api 代理到 Go 后端；后端地址取 WORDBOX_ADDR（默认 127.0.0.1:7610）
// 构建：产物输出到 ../internal/web/dist，由 go:embed 打进二进制
const backend = process.env.WORDBOX_ADDR || 'http://127.0.0.1:7610'

export default defineConfig({
  plugins: [
    react(),
    // emptyOutDir 会清空 dist；重新放回 .gitkeep，保证仓库里有这个目录、go:embed 能匹配到
    {
      name: 'wordbox:keep-dist',
      closeBundle() {
        writeFileSync(new URL('../internal/web/dist/.gitkeep', import.meta.url), '')
      },
    },
  ],
  base: './',
  build: { outDir: '../internal/web/dist', emptyOutDir: true, sourcemap: false },
  server: { port: Number(process.env.WORDBOX_DEV_PORT || 5173), proxy: { '/api': backend } },
})
