import { BlobReader, ZipReader } from '@zip.js/zip.js/index-native.js'
import { FirmwareError, parseManifest, verifyParts, type FirmwareManifest, type FlashPlan } from './firmware'

export interface LocalFirmware {
  manifest?: FirmwareManifest
  plan: FlashPlan
}

export async function readArchive(file: File): Promise<LocalFirmware> {
  const reader = new ZipReader(new BlobReader(file), { useWebWorkers: false, checkSignature: true })
  try {
    const entries = await reader.getEntries()
    function entryNamed(name: string) {
      const matches = entries.filter(entry => entry.filename === name)
      const entry = matches[0]
      if (!entry || entry.directory) throw new FirmwareError('固件包中缺少 ' + name + '。')
      if (matches.length !== 1) throw new FirmwareError('固件包中有重复文件：' + name)
      return entry
    }
    const metadata = entryNamed('manifest.json')
    if (metadata.uncompressedSize > 64 * 1024) throw new FirmwareError('固件包中的 manifest.json 过大。')
    const text = new TextDecoder().decode(await metadata.arrayBuffer())
    let json: unknown
    try { json = JSON.parse(text) }
    catch { throw new FirmwareError('固件清单不是有效的 JSON 文件。') }
    const manifest = parseManifest(json)
    const plan = await verifyParts(manifest, async (name, size) => {
      const entry = entryNamed(name)
      if (entry.uncompressedSize !== size) throw new FirmwareError(name + ' 大小与清单不符。')
      return entry.arrayBuffer()
    })
    return { manifest, plan }
  } catch (cause) {
    if (cause instanceof FirmwareError) throw cause
    throw new FirmwareError('无法解压 ZIP 固件包，文件可能已损坏。')
  } finally {
    await reader.close()
  }
}
