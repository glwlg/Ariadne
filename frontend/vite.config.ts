import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'

// https://vite.dev/config/
export default defineConfig({
  plugins: [vue(), tailwindcss()],
  build: {
    target: 'chrome115',
    rolldownOptions: {
      output: {
        codeSplitting: {
          minSize: 12 * 1024,
          groups: [
            { name: 'vendor-vue', test: /node_modules[\\/](?:vue|@vue|pinia)[\\/]/, priority: 30 },
            { name: 'vendor-wails', test: /node_modules[\\/]@wailsio[\\/]/, priority: 25 },
            { name: 'vendor-icons', test: /node_modules[\\/]@lucide[\\/]vue[\\/]/, priority: 20 },
          ],
        },
      },
    },
  },
})
