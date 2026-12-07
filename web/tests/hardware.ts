import { vi } from 'vitest'
import type { SerialAdapter, FlashSession } from '../src/serial'

export function hardware() {
  const session = {
    identify: vi.fn<FlashSession['identify']>().mockResolvedValue('ESP32-C5'),
    flashSize: vi.fn<FlashSession['flashSize']>().mockResolvedValue('16MB'),
    write: vi.fn<FlashSession['write']>().mockResolvedValue(undefined),
    reset: vi.fn<FlashSession['reset']>().mockResolvedValue(undefined),
    close: vi.fn<FlashSession['close']>().mockResolvedValue(undefined),
  }
  const serial = {
    available: () => true,
    select: vi.fn<SerialAdapter['select']>().mockResolvedValue(session),
  }
  return { serial, session }
}
