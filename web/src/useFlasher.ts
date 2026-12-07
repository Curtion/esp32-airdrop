import { computed, ref } from 'vue'
import { FirmwareError, type FlashPlan } from './firmware'
import type { FlashSession, SerialAdapter } from './serial'

const labels = {
  idle: '等待刷写', connect: '连接桥接器', identify: '校验芯片', prepare: '准备并校验固件',
  erase: '正在擦除 Flash', write: '正在刷写分区', reset: '硬件复位', done: '刷写完成', failed: '刷写失败',
}
type Phase = keyof typeof labels

function flashError(cause: unknown, phase: Phase) {
  if (cause instanceof FirmwareError) return cause.message
  if (phase === 'prepare') return '获取固件失败，请检查网络或重新选择固件后重试。'
  if (phase === 'connect' || phase === 'identify') {
    const detail = String(cause)
    if (/open.*port|access.*denied|permission|NetworkError|SecurityError|NotAllowedError|InvalidStateError/i.test(detail)) {
      return '无法打开串口。请先退出或断开托盘中的上位机，关闭其他串口工具后重试。'
    }
    return '无法与桥接器握手。请检查 USB 数据线，或按住 BOOT 重新连接后重试。'
  }
  if (phase === 'erase') return '擦除 Flash 时中断，请检查 USB 连接并重新刷写。'
  if (phase === 'reset') return '硬件复位失败。请重新插入 USB，再连接上位机。'
  return '写入中断，请检查 USB 连接并重新刷写。'
}

export function useFlasher(serial: SerialAdapter) {
  const busy = ref(false)
  const phase = ref<Phase>('idle')
  const writingPart = ref('')
  const stage = computed(() => phase.value === 'write' && writingPart.value
    ? '正在刷写 ' + writingPart.value : labels[phase.value])
  const percent = ref(0)
  const logs = ref('')
  const error = ref('')
  const completed = computed(() => phase.value === 'done')
  const active = computed(() => phase.value !== 'idle')

  function clearResult() {
    phase.value = 'idle'
    writingPart.value = ''
    logs.value = ''
    error.value = ''
    percent.value = 0
  }

  async function flash(prepare: () => Promise<FlashPlan>, eraseAll: boolean, requireReady: boolean) {
    if (busy.value) return
    function guardUnload(event: BeforeUnloadEvent) {
      event.preventDefault()
      event.returnValue = ''
    }
    window.addEventListener('beforeunload', guardUnload)
    busy.value = true
    clearResult()
    phase.value = 'connect'
    let session: FlashSession | null = null
    try {
      session = await serial.select(text => { logs.value += text })
      if (!session) { phase.value = 'idle'; return }
      phase.value = 'identify'
      const chip = await session.identify()
      if (chip !== 'ESP32-C5') throw new FirmwareError('芯片不匹配：检测到 ' + chip + '，请选择 ESP32-C5 桥接器。')
      const size = await session.flashSize()
      logs.value += chip + (size ? ' · Flash ' + size : '') + '\n'
      phase.value = 'prepare'
      const plan = await prepare()
      const detected = /^(\d+)(KB|MB)$/.exec(size ?? '')
      if (!detected) throw new FirmwareError('无法确认桥接器的 Flash 容量，请检查连接后重试。')
      const capacity = Number(detected[1]) * (detected[2] === 'KB' ? 1024 : 1024 * 1024)
      const required = plan.flashSettings.flashSize
      if (required !== 'keep' && parseInt(required) * 1024 * 1024 > capacity) {
        throw new FirmwareError('固件需要 ' + required + '，桥接器的 Flash 容量为 ' + size + '。')
      }
      if (plan.parts.some(part => part.address + part.data.byteLength > capacity)) {
        throw new FirmwareError('镜像写入范围超出桥接器的 Flash 容量（' + size + '）。')
      }
      phase.value = eraseAll ? 'erase' : 'write'
      const total = plan.parts.reduce((sum, part) => sum + part.data.byteLength, 0)
      await session.write({ ...plan, eraseAll }, (index, fraction) => {
        const part = plan.parts[index]
        phase.value = 'write'
        writingPart.value = part.name
        const previous = plan.parts.slice(0, index).reduce((sum, entry) => sum + entry.data.byteLength, 0)
        percent.value = Math.round((previous + part.data.byteLength * fraction) / total * 100)
      })
      phase.value = 'reset'
      await session.reset(requireReady)
    } catch (cause) {
      logs.value += String(cause) + '\n'
      error.value = flashError(cause, phase.value)
    } finally {
      try { await session?.close() }
      catch (cause) { error.value += ' 串口释放失败，请重新插入 USB。'; logs.value += String(cause) + '\n' }
      if (error.value) {
        phase.value = 'failed'
        logs.value += error.value + '\n'
      } else if (session) {
        phase.value = 'done'
        percent.value = 100
      }
      window.removeEventListener('beforeunload', guardUnload)
      busy.value = false
    }
  }
  return { busy, active, stage, percent, logs, error, completed, flash, clearResult }
}
