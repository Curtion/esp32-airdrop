<script setup lang="ts">
import { computed, onMounted, ref, shallowRef, watch } from 'vue'
import { ArrowUpRight, Check, ChevronDown, Copy, Download, Info, ScrollText, Usb } from '@lucide/vue'
import LocalFirmwareInput from './LocalFirmwareInput.vue'
import type { LocalFirmware } from './localFirmware'
import ThemeSwitch from './ThemeSwitch.vue'
import { fetchManifest, FirmwareError, prepareOnline, type FirmwareManifest } from './firmware'
import { webSerial, type SerialAdapter } from './serial'
import { useFlasher } from './useFlasher'

const brandIcon = import.meta.env.BASE_URL + 'app.png'
const props = defineProps<{ serial?: SerialAdapter }>()
const adapter = props.serial ?? webSerial
const supported = adapter.available()
const { busy, active, flash, stage, percent, logs, error, completed, clearResult } = useFlasher(adapter)
const eraseAll = ref(false)
const release = shallowRef<FirmwareManifest | null>(null)
const localMode = ref(false)
const local = shallowRef<LocalFirmware | null>(null)
const activeManifest = computed(() => localMode.value ? local.value?.manifest : release.value)
const prepare = computed(() => {
  if (localMode.value) {
    const firmware = local.value
    return firmware && (async () => firmware.plan)
  }
  const manifest = release.value
  return manifest && (() => prepareOnline(manifest))
})
const loading = ref(true)
const loadError = ref('')
const copyStatus = ref('')
const dateFormat = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'long', timeStyle: 'short' })

async function load() {
  release.value = null
  clearResult()
  copyStatus.value = ''
  loading.value = true
  loadError.value = ''
  try {
    release.value = await fetchManifest()
  } catch (cause) {
    loadError.value = cause instanceof FirmwareError ? cause.message : '无法加载在线固件，请检查网络后重试。'
  } finally {
    loading.value = false
  }
}

function setSource(isLocal: boolean) {
  if (busy.value || localMode.value === isLocal) return
  localMode.value = isLocal
  local.value = null
}

watch([localMode, local], () => {
  clearResult()
  copyStatus.value = ''
})

function start() {
  if (!supported || busy.value || !prepare.value) return
  copyStatus.value = ''
  void flash(prepare.value, eraseAll.value, Boolean(activeManifest.value))
}

async function copyLogs() {
  try {
    await navigator.clipboard.writeText(logs.value)
    copyStatus.value = '日志已复制'
  } catch {
    copyStatus.value = '无法访问剪贴板，请选中日志并复制。'
  }
}

onMounted(load)
</script>

<template>
  <header class="mast">
    <div class="mast-inner flex items-center justify-between">
      <div class="brand inline-flex items-center"><img :src="brandIcon" width="28" height="28" alt="">ESP32 AirDrop</div>
      <ThemeSwitch />
    </div>
  </header>
  <main>
    <header class="page-title">
      <h1>固件刷写</h1>
    </header>
    <aside v-if="!supported" class="notice flex items-center gap-3">
      <Info :size="19" aria-hidden="true" />
      <span>当前浏览器不支持串口，请使用桌面版 Chrome 或 Edge。</span>
    </aside>
    <section class="panel firmware" aria-label="固件">
      <div class="firmware-head">
        <div class="release-copy">
          <div class="source-switch inline-flex" role="group" aria-label="固件来源">
            <button type="button" class="source-tab" :aria-pressed="!localMode" :disabled="busy" @click="setSource(false)">在线固件</button>
            <button type="button" class="source-tab" :aria-pressed="localMode" :disabled="busy" @click="setSource(true)">本地固件</button>
          </div>
          <p v-if="!localMode && loading" class="version muted" role="status">加载中…</p>
          <div v-else-if="!localMode && loadError" role="alert">
            <p class="headline">加载失败</p>
            <p class="body-muted">{{ loadError }}</p>
            <button class="retry small-button" @click="load">重试</button>
          </div>
          <template v-else-if="activeManifest">
            <p class="version">{{ activeManifest.tag }}</p>
            <div class="release-meta flex flex-wrap items-center gap-x-3 gap-y-1">
              <time :datetime="activeManifest.publishedAt">{{ dateFormat.format(new Date(activeManifest.publishedAt)) }}</time>
              <a :href="activeManifest.releaseUrl" target="_blank" rel="noopener">发行说明 <ArrowUpRight :size="14" /></a>
            </div>
          </template>
          <div v-else-if="!localMode">
            <p class="headline">暂无在线固件</p>
          </div>
        </div>
        <div class="chip-shell" aria-label="目标芯片 ESP32-C5">
          <span class="chip"><span>ESP32-C5</span></span>
        </div>
      </div>
      <LocalFirmwareInput v-if="localMode" v-model="local" :busy="busy" />
      <div v-if="activeManifest?.host" class="host-row flex flex-wrap items-center justify-between gap-3">
        <div><h3>Windows 上位机</h3><p class="caption">64 位便携版</p></div>
        <a class="small-button download" :href="activeManifest.host.windowsAmd64Url" aria-label="下载 Windows 上位机"><Download :size="16" /> 下载</a>
      </div>
    </section>
    <section class="panel controls" aria-label="刷写操作">
      <label class="erase-row flex flex-wrap items-center gap-x-2.5 gap-y-1">
        <input v-model="eraseAll" type="checkbox" :disabled="busy">
        <strong>擦除 Flash</strong>
        <span class="caption">{{ localMode && local && !local.manifest ? '清空全部数据' : '清空苹果设备名称缓存' }}</span>
      </label>
      <button class="flash" :disabled="!supported || !prepare || busy" @click="start">
        <Usb :size="19" aria-hidden="true" />{{ busy ? '刷写中…' : '连接并刷写' }}
      </button>
      <div v-if="active" class="progress-area">
        <div class="flex justify-between items-center gap-3"><span role="status">{{ stage }}</span><span class="number">{{ percent }}%</span></div>
        <progress max="100" :value="percent" aria-label="刷写进度"></progress>
      </div>
      <p v-if="error" class="failure" role="alert">{{ error }}</p>
      <button v-if="error && !busy && !localMode" class="reload-release small-button" @click="load">重新获取</button>
      <div v-if="completed" class="result">
        <Check :size="19" aria-hidden="true" />
        <div>刷写完成，桥接器已重启。<a v-if="activeManifest?.host" :href="activeManifest.host.windowsAmd64Url">下载上位机</a></div>
      </div>
      <details class="log" :open="Boolean(error)">
        <summary><ScrollText :size="17" /><span>刷写日志</span><ChevronDown class="chevron" :size="16" /></summary>
        <pre>{{ logs || '暂无日志' }}</pre>
        <div class="flex flex-wrap items-center gap-3"><button class="small-button" :disabled="!logs" @click="copyLogs"><Copy :size="14" /> 复制</button><span role="status" class="caption">{{ copyStatus }}</span></div>
      </details>
    </section>
  </main>
</template>
