<script setup lang="ts">
import { ref, shallowRef } from 'vue'
import { FirmwareError } from './firmware'
import { readArchive, type LocalFirmware } from './localFirmware'

const props = defineProps<{ busy: boolean }>()
const selection = defineModel<LocalFirmware | null>({ required: true })
const error = ref('')
const loading = ref(false)
const offset = ref('0x10000')
const binary = shallowRef<{ name: string; data: Uint8Array } | null>(null)
const maxFlashBytes = 128 * 1024 * 1024
let request = 0

function updateOffset(value: string) {
  if (props.busy || !binary.value) return
  offset.value = value
  const { name, data } = binary.value
  const hex = value.trim()
  const address = Number.parseInt(hex, 16)
  if (!/^(?:0x)?[a-f0-9]+$/i.test(hex) || address % 0x1000 !== 0) {
    error.value = '请输入非负十六进制偏移，按 0x1000 扇区对齐。'
  } else if (!Number.isSafeInteger(address) || address + data.byteLength > maxFlashBytes) {
    error.value = '偏移与文件大小超出可支持的 Flash 容量。'
  } else {
    error.value = ''
  }
  selection.value = error.value ? null : {
    plan: {
      flashSettings: { flashMode: 'keep', flashFreq: 'keep', flashSize: 'keep' },
      parts: [{ name, address, data }],
    },
  }
}

async function selectFiles(files: FileList | null) {
  if (props.busy || !files?.length) return
  const current = ++request
  const file = files[0]
  selection.value = null
  binary.value = null
  error.value = ''
  loading.value = true
  try {
    if (files.length !== 1) throw new FirmwareError('请每次选择一个固件文件。')
    if (/\.bin$/i.test(file.name)) {
      if (!file.size || file.size > maxFlashBytes) throw new FirmwareError('BIN 文件为空或超出可支持的 Flash 容量。')
      const data = new Uint8Array(await file.arrayBuffer())
      if (current === request) {
        binary.value = { name: file.name, data }
        updateOffset('0x10000')
      }
    } else if (/\.zip$/i.test(file.name)) {
      const firmware = await readArchive(file)
      if (current === request) selection.value = firmware
    } else {
      throw new FirmwareError('请选择 ZIP 固件包或单个 BIN 文件。')
    }
  } catch (cause) {
    if (current === request) error.value = cause instanceof FirmwareError ? cause.message : '无法读取固件文件，请重新选择。'
  } finally {
    if (current === request) loading.value = false
  }
}

function choose(event: Event) {
  const input = event.target as HTMLInputElement
  void selectFiles(input.files)
  input.value = ''
}
</script>

<template>
  <div class="local-files">
    <label class="drop-zone" @dragover.prevent @drop.prevent="selectFiles($event.dataTransfer?.files ?? null)">
      <span>拖入或选择固件文件</span>
      <span class="caption">Release 固件包（.zip）或单个镜像（.bin）</span>
      <input type="file" accept=".zip,.bin" :disabled="busy" @change="choose">
    </label>
    <div v-if="binary" class="binary-offset">
      <p>{{ binary.name }}</p>
      <label>写入偏移（十六进制）
        <input name="offset" :value="offset" :disabled="busy" :aria-invalid="!!error"
          spellcheck="false" autocomplete="off" @input="updateOffset(($event.target as HTMLInputElement).value)">
      </label>
    </div>
    <p v-if="loading" role="status">正在读取并校验固件…</p>
    <p v-if="error" class="failure" role="alert">{{ error }}</p>
    <ul v-if="selection?.manifest" class="part-list">
      <li v-for="part in selection.manifest.parts" :key="part.file"><span>{{ part.file }}</span><code>{{ part.offset }}</code></li>
    </ul>
  </div>
</template>
