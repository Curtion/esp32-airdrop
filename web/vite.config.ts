import { defineConfig } from 'vitest/config'
import vue from '@vitejs/plugin-vue'
import UnoCSS from 'unocss/vite'

export default defineConfig({
  base: './',
  plugins: [vue(), UnoCSS()],
  // After the page opens, local firmware flashing must also work offline.
  build: { rolldownOptions: { output: { codeSplitting: false } } },
  test: { environment: 'happy-dom' },
})
