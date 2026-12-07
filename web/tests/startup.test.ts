import { Transport } from 'esptool-js'
import { afterEach, expect, test, vi } from 'vitest'
import { webSerial } from '../src/serial'

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('原生 USB 上的损坏 READY 不确认启动，随后完整的 v1 READY 可以确认', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('navigator', { serial: { requestPort: async () => ({
    getInfo: () => ({ usbVendorId: 0x303a, usbProductId: 0x1001 }), setSignals: async () => {},
  }) } })
  // A v1 READY with reset_reason=3, encoded with Python zlib.crc32.
  const ready = Uint8Array.from(Buffer.from('004144ff010002000000000074220bb50103', 'hex'))
  const corrupt = ready.slice()
  corrupt[17] = 7
  const peek = vi.spyOn(Transport.prototype, 'peek').mockReturnValue(corrupt)
  const log = vi.fn()
  const session = (await webSerial.select(log))!
  const timedOut = expect(session.reset(true)).rejects.toThrow(/启动.*READY/)
  await vi.runAllTimersAsync()
  await timedOut
  expect(log).not.toHaveBeenCalledWith(expect.stringContaining('已发送启动就绪事件'))

  const noise = [0xff, 0, 0x41, ...corrupt]
  peek.mockReturnValueOnce(Uint8Array.from([...noise, ...ready.slice(0, 17)]))
    .mockReturnValue(Uint8Array.from([...noise, ...ready]))
  const rebooted = session.reset(true)
  await vi.runAllTimersAsync()
  await rebooted
  expect(log).toHaveBeenCalledWith(expect.stringContaining('已发送启动就绪事件'))

  peek.mockReturnValue(new Uint8Array())
  const silentBin = session.reset(false)
  await vi.runAllTimersAsync()
  await silentBin
  await session.close()
})
