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
const { busy, flash, stage, percent, logs, error, completed, clearResult } = useFlasher(adapter)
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

function toggleSource() {
  if (busy.value) return
  localMode.value = !localMode.value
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
      <h1>桥接器固件刷写</h1>
      <p>通过 USB 为 ESP32-C5 安装或更新 AirDrop 桥接器固件。</p>
    </header>
    <aside v-if="!supported" class="notice flex items-start gap-3">
      <Info :size="19" aria-hidden="true" />
      <div><strong>当前浏览器无法访问串口</strong><p>请使用桌面版 Chrome 或 Edge 打开本页。你仍可查看固件和下载上位机。</p></div>
    </aside>
    <section class="panel firmware" aria-labelledby="firmware-title">
      <div class="firmware-head">
        <div class="release-copy">
          <h2 id="firmware-title">{{ localMode ? '本地固件' : '在线固件' }}</h2>
          <p v-if="!localMode && loading" class="version muted" role="status">正在加载固件…</p>
          <div v-else-if="!localMode && loadError" role="alert">
            <p class="headline">在线固件加载失败</p>
            <p class="body-muted">{{ loadError }}</p>
            <button class="retry small-button" @click="load">重试</button>
          </div>
          <template v-else-if="activeManifest">
            <p class="version">{{ activeManifest.tag }}</p>
            <div class="release-meta flex flex-wrap items-center gap-x-3 gap-y-1">
              <time :datetime="activeManifest.publishedAt">{{ dateFormat.format(new Date(activeManifest.publishedAt)) }} 发布</time>
              <a :href="activeManifest.releaseUrl" target="_blank" rel="noopener">发行说明 <ArrowUpRight :size="14" /></a>
            </div>
          </template>
          <div v-else-if="!localMode">
            <p class="headline">暂无在线固件</p>
            <p class="body-muted">首个正式版发布后会在这里显示。已有固件包时，可使用本地固件。</p>
          </div>
        </div>
        <div class="chip-shell" aria-label="目标芯片 ESP32-C5">
          <span class="chip"><span>ESP32-C5</span></span>
        </div>
      </div>
      <LocalFirmwareInput v-if="localMode" v-model="local" :busy="busy" />
      <div v-if="activeManifest?.host" class="host-row flex flex-wrap items-center justify-between gap-3">
        <div><h3>Windows 上位机</h3><p class="caption">64 位便携版 <span aria-hidden="true">·</span> {{ activeManifest.tag }}</p></div>
        <a class="small-button download" :href="activeManifest.host.windowsAmd64Url"><Download :size="16" /> 下载上位机</a>
      </div>
      <div class="source-row"><button class="source-toggle small-button" :disabled="busy" @click="toggleSource">
        {{ localMode ? '切回在线固件' : '使用本地固件' }}
      </button></div>
    </section>
    <section class="panel controls" aria-labelledby="controls-title">
      <h2 id="controls-title">刷写设置</h2>
      <p class="instructions">用 USB 数据线连接桥接器。请先退出或断开托盘中的上位机，释放串口。</p>
      <label class="erase-row flex items-start gap-3">
        <input v-model="eraseAll" type="checkbox" :disabled="busy" aria-describedby="erase-help">
        <span><strong>刷写前擦除全部 Flash</strong><span id="erase-help" class="caption block">{{ localMode && local && !local.manifest ? '单 BIN 将覆盖指定偏移所在的扇区。' : '默认保留 NVS 分区中缓存的苹果设备名称。' }}勾选后会清空全部片上数据。</span></span>
      </label>
      <button class="flash" :disabled="!supported || !prepare || busy" @click="start">
        <Usb :size="19" aria-hidden="true" />{{ busy ? '刷写进行中' : '连接桥接器并刷写固件' }}
      </button>
      <div class="progress-area">
        <div class="flex justify-between items-center gap-3"><span role="status">{{ stage }}</span><span class="number">{{ percent }}%</span></div>
        <progress max="100" :value="percent" aria-label="刷写进度"></progress>
      </div>
      <p v-if="error" class="failure" role="alert">{{ error }}</p>
      <button v-if="error && !busy && !localMode" class="reload-release small-button" @click="load">重新获取在线固件</button>
      <div v-if="completed" class="result">
        <Check :size="19" aria-hidden="true" />
        <div>桥接器已复位，串口已释放。<a v-if="activeManifest?.host" :href="activeManifest.host.windowsAmd64Url">下载匹配版本的上位机</a></div>
      </div>
      <details class="log" :open="Boolean(error)">
        <summary><ScrollText :size="17" /><span>刷写日志</span><ChevronDown class="chevron" :size="16" /></summary>
        <pre>{{ logs || '暂无日志' }}</pre>
        <div class="flex flex-wrap items-center gap-3"><button class="small-button" :disabled="!logs" @click="copyLogs"><Copy :size="14" /> 复制日志</button><span role="status" class="caption">{{ copyStatus }}</span></div>
      </details>
    </section>
  </main>
</template>
