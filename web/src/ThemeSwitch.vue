<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { Monitor, Moon, Sun } from '@lucide/vue'

const choices = [
  { id: 'system', label: '跟随系统外观', icon: Monitor },
  { id: 'light', label: '浅色外观', icon: Sun },
  { id: 'dark', label: '深色外观', icon: Moon },
] as const
type Theme = typeof choices[number]['id']
const mode = ref<Theme>('system')
const preference = window.matchMedia('(prefers-color-scheme: dark)')
function apply() {
  document.documentElement.dataset.theme = mode.value === 'system'
    ? (preference.matches ? 'dark' : 'light')
    : mode.value
}
function select(theme: Theme) {
  mode.value = theme
  apply()
  try { localStorage.setItem('appearance', theme) } catch { /* Storage is optional. */ }
}
onMounted(() => {
  try {
    const saved = localStorage.getItem('appearance')
    if (saved === 'light' || saved === 'dark') mode.value = saved
  } catch { /* Follow the OS when storage is unavailable. */ }
  apply()
  preference.addEventListener('change', apply)
})
onUnmounted(() => preference.removeEventListener('change', apply))
</script>

<template>
  <div class="theme-switch inline-flex" role="group" aria-label="外观">
    <button v-for="choice in choices" :key="choice.id" :aria-label="choice.label" :title="choice.label"
      :aria-pressed="mode === choice.id" @click="select(choice.id)">
      <component :is="choice.icon" :size="16" aria-hidden="true" />
    </button>
  </div>
</template>
