import { Transport } from 'esptool-js'
import { afterEach, expect, test, vi } from 'vitest'
import { webSerial } from '../src/serial'

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

async function selectNativeUsb() {
  vi.useFakeTimers()
  vi.stubGlobal('navigator', { serial: { requestPort: async () => ({
    getInfo: () => ({ usbVendorId: 0x303a, usbProductId: 0x1001 }), setSignals: async () => {},
  }) } })
  const log = vi.fn()
  const session = (await webSerial.select(log))!
  return { session, log }
}

// READY frames with reset_reason=3, encoded independently with Python zlib.crc32.
const v0 = Buffer.from('004144ff0100020000000000351310ac0003', 'hex')
const v1 = Buffer.from('004144ff010002000000000074220bb50103', 'hex')
const v2 = Buffer.from('004144ff0100020000000000b771269e0203', 'hex')
const v3 = Buffer.from('004144ff0100020000000000f6403d870303', 'hex')

test.each([['v1', v1], ['v2', v2]] as const)('原生 USB 确认 %s 固件启动', async (_, ready) => {
  const { session, log } = await selectNativeUsb()
  const noise = [0xff, 0, 0x41]
  vi.spyOn(Transport.prototype, 'peek')
    .mockReturnValueOnce(Uint8Array.from([...noise, ...ready.subarray(0, 17)]))
    .mockReturnValue(Uint8Array.from([...noise, ...ready]))
  await Promise.all([session.reset(true), vi.runAllTimersAsync()])
  expect(log).toHaveBeenCalledWith(expect.stringContaining('已发送启动就绪事件'))
})

test('原生 USB 拒绝无效或未知版本、坏 CRC 和不完整的 READY', async () => {
  const { session, log } = await selectNativeUsb()
  const corruptV1 = Uint8Array.from(v1)
  corruptV1[12] ^= 0xff
  const corruptV2 = Uint8Array.from(v2)
  corruptV2[17] = 7
  const invalid = Uint8Array.from([...v0, ...v3, ...corruptV1, ...corruptV2, ...v1.subarray(0, 17)])
  vi.spyOn(Transport.prototype, 'peek').mockReturnValue(invalid)
  await Promise.all([expect(session.reset(true)).rejects.toThrow(/启动.*READY/), vi.runAllTimersAsync()])
  expect(log).not.toHaveBeenCalledWith(expect.stringContaining('已发送启动就绪事件'))
})

test('本地 BIN 可在没有 READY 的情况下完成复位', async () => {
  const { session } = await selectNativeUsb()
  vi.spyOn(Transport.prototype, 'peek').mockReturnValue(new Uint8Array())
  const silentBin = session.reset(false)
  await vi.runAllTimersAsync()
  await silentBin
  await session.close()
})
