import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'
import { staticPages } from './scripts/static-pages.ts'

export default defineConfig({
	plugins: [react(), tailwindcss(), staticPages()],
	server: { port: 18081 },
})
