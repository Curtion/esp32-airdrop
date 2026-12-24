import { FirmwareError, type FlashPlan } from './firmware'

export interface FlashSession {
  identify(): Promise<string>
  flashSize(): Promise<string | undefined>
  write(plan: FlashPlan & { eraseAll: boolean }, progress: (part: number, fraction: number) => void): Promise<void>
  reset(requireReady: boolean): Promise<void>
  close(): Promise<void>
}

export interface SerialAdapter {
  available(): boolean
  select(log: (text: string) => void): Promise<FlashSession | null>
}

// READY has a fixed header followed by the protocol version and reset reason.
const protocolVersion = 3
const readyHeader = [0x00, 0x41, 0x44, 0xff, 0x01, 0, 2, 0, 0, 0, 0, 0]

function readyVersion(bytes: Uint8Array): number | undefined {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
  for (let i = 0; i + 18 <= bytes.length; i++) {
    if (!readyHeader.every((value, j) => bytes[i + j] === value)) continue
    const version = bytes[i + 16]
    let crc = 0xffffffff
    for (const byte of [...readyHeader, version, bytes[i + 17]]) {
      crc ^= byte
      for (let bit = 0; bit < 8; bit++) crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0)
    }
    if (view.getUint32(i + 12, true) === (~crc >>> 0)) return version
  }
}

export const webSerial: SerialAdapter = {
  available: () => typeof navigator.serial?.requestPort === 'function',
  async select(log) {
    // Request permission inside the button's activation, before loading esptool-js.
    let port: SerialPort
    try { port = await navigator.serial.requestPort() }
    catch (error) {
      if (error instanceof DOMException && error.name === 'NotFoundError') return null
      throw error
    }
    const { Transport, ESPLoader } = await import('esptool-js')
    const transport = new Transport(port)
    const loader = new ESPLoader({
      transport, baudrate: 115200, romBaudrate: 115200,
      terminal: { clean() {}, write: log, writeLine: line => log(line + '\n') },
    })
    return {
      async identify() {
        await loader.detectChip()
        return loader.chip.CHIP_NAME
      },
      async flashSize() {
        if (loader.secureDownloadMode) throw new FirmwareError('桥接器启用了安全下载模式，无法刷入此固件。')
        await loader.chip.postConnect?.(loader)
        await loader.runStub()
        return loader.detectFlashSize()
      },
      async write(plan, progress) {
        if (plan.eraseAll && !loader.IS_STUB) throw new FirmwareError('芯片未能进入可擦除模式，请按住 BOOT 后重试。')
        // The 0.7.1 writer may change bootloader header bytes after digest verification.
        // A packaged image must already match the IDF settings used to build it.
        const boot = plan.parts.find(part => part.address === loader.chip.BOOTLOADER_FLASH_OFFSET)
        if (boot) {
          const { flashMode, flashFreq, flashSize } = plan.flashSettings
          const image = await loader._updateImageFlashParams(boot.data, boot.address, flashMode, flashFreq, flashSize)
          if (image.length !== boot.data.length || image.some((byte, index) => byte !== boot.data[index])) {
            throw new FirmwareError('引导镜像与清单中的 Flash 参数不一致，请重新打包固件。')
          }
        }
        await loader.writeFlash({
          ...plan.flashSettings,
          fileArray: plan.parts.map(({ address, data }) => ({ address, data })),
          eraseAll: plan.eraseAll, compress: true,
          reportProgress: (part, written, total) => progress(part, written / total),
        })
      },
      async reset(requireReady) {
        // In 0.7.1 HardReset releases RTS; assert it first to generate the EN pulse.
        transport.flushInput()
        await transport.setDTR(false)
        await transport.setRTS(true)
        const { usbVendorId, usbProductId } = port.getInfo()
        const nativeUsb = usbVendorId === 0x303a && usbProductId === 0x1001
        await loader.after('hard_reset', nativeUsb)
        if (nativeUsb && requireReady) {
          // The port can reappear before the bridge firmware accepts commands.
          const deadline = performance.now() + 5000
          while (performance.now() < deadline) {
            const version = readyVersion(transport.peek())
            if (version !== undefined) {
              if (version !== protocolVersion) {
                throw new FirmwareError(`固件已写入，但 USB 协议版本不兼容（检测到 v${version}，需要 v${protocolVersion}）。请同时更新上位机和桥接器固件。`)
              }
              log('桥接器已发送启动就绪事件。\n')
              return
            }
            await new Promise(resolve => setTimeout(resolve, 50))
          }
          throw new FirmwareError('固件已写入，未能确认桥接器启动（未收到有效 READY）。请重新插入 USB 后用上位机检查。')
        }
      },
      async close() {
        if (port.readable || port.writable) await transport.disconnect()
      },
    }
  },
}
