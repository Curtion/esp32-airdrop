import { z } from 'zod'
import type { FlashOptions } from 'esptool-js'

export class FirmwareError extends Error {}

const sha256 = z.string().regex(/^[\da-f]{64}$/)
const positiveSize = z.number().int().positive()
const httpsUrl = z.url({ protocol: /^https$/ })
const binaryName = z.string().regex(/^[\w.-]+\.bin$/i)
const number = '(?:0|[1-9][0-9]*)'
const identifiers = '[0-9A-Za-z-]+(?:\\.[0-9A-Za-z-]+)*'
const version = new RegExp('^' + [number, number, number].join('\\.') + '(?:-(' + identifiers + '))?(?:\\+' + identifiers + ')?$')

const schema = z.object({
  schemaVersion: z.literal(1),
  version: z.string().refine(value => {
    const match = version.exec(value)
    return match !== null && !match[1]?.split('.').some(id => /^0[0-9]+$/.test(id))
  }),
  tag: z.string(),
  chip: z.literal('esp32c5'),
  publishedAt: z.iso.datetime(),
  releaseUrl: httpsUrl,
  host: z.object({
    windowsAmd64Url: httpsUrl,
    fileName: z.string().min(1),
    size: positiveSize,
    sha256,
  }).optional(),
  flashSettings: z.object({
    flashMode: z.enum(['dio', 'dout', 'qio', 'qout']),
    flashFreq: z.enum(['80m', '40m', '20m']),
    flashSize: z.enum(['1MB', '2MB', '4MB', '8MB', '16MB', '32MB', '64MB', '128MB']),
  }),
  parts: z.array(z.object({
    name: z.string(),
    file: binaryName,
    offset: z.string().regex(/^0x[\da-f]+$/i),
    size: positiveSize,
    sha256,
  })).length(3),
})

export type FirmwareManifest = z.infer<typeof schema>

export function parseManifest(input: unknown): FirmwareManifest {
  const result = schema.safeParse(input)
  if (!result.success) {
    const field = result.error.issues[0]?.path.join('.') || 'manifest.json'
    if (field === 'chip') throw new FirmwareError('固件清单的目标芯片必须是 ESP32-C5（chip 字段）。')
    throw new FirmwareError('固件清单无效，请检查 ' + field + ' 字段。')
  }
  const manifest = result.data
  if (manifest.tag !== 'v' + manifest.version) throw new FirmwareError('固件清单的版本号与标签不一致。')
  const layout = [
    { name: 'bootloader', offset: 0x2000, end: 0x8000 },
    { name: 'partition-table', offset: 0x8000, end: 0x9000 },
    { name: 'app', offset: 0x10000, end: parseInt(manifest.flashSettings.flashSize) * 1024 * 1024 },
  ]
  const files = new Set<string>()
  manifest.parts.forEach((part, index) => {
    const expected = layout[index]
    if (part.name !== expected.name || Number(part.offset) !== expected.offset ||
        expected.offset + part.size > expected.end || files.has(part.file)) {
      throw new FirmwareError('固件清单的分区名称、文件、偏移或大小有误：' + part.name)
    }
    files.add(part.file)
  })
  return manifest
}

export async function fetchManifest() {
  const response = await fetch('./firmware/manifest.json', { cache: 'no-store' })
  if (response.status === 404) return null
  if (!response.ok) throw new FirmwareError('无法读取在线固件清单（HTTP ' + response.status + '）。')
  let json: unknown
  try { json = await response.json() }
  catch { throw new FirmwareError('固件清单不是有效的 JSON 文件。') }
  return parseManifest(json)
}

export interface FlashPlan {
  flashSettings: Pick<FlashOptions, 'flashMode' | 'flashFreq' | 'flashSize'>
  parts: { name: string; address: number; data: Uint8Array }[]
}

export async function verifyParts(manifest: FirmwareManifest, readFile: (file: string, size: number) => Promise<ArrayBuffer>): Promise<FlashPlan> {
  const parts: FlashPlan['parts'] = []
  for (const part of manifest.parts) {
    const bytes = await readFile(part.file, part.size)
    if (bytes.byteLength !== part.size) throw new FirmwareError(part.file + ' 大小与清单不符。')
    const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes))
    const hex = Array.from(digest, byte => byte.toString(16).padStart(2, '0')).join('')
    if (hex !== part.sha256) throw new FirmwareError(part.file + ' 的 SHA-256 校验失败，请重新获取固件。')
    parts.push({ name: part.name, address: Number(part.offset), data: new Uint8Array(bytes) })
  }
  return { flashSettings: manifest.flashSettings, parts }
}

export function prepareOnline(manifest: FirmwareManifest) {
  return verifyParts(manifest, async file => {
    const response = await fetch('./firmware/' + file, { cache: 'no-store' })
    if (!response.ok) throw new FirmwareError('下载 ' + file + ' 失败（HTTP ' + response.status + '）。')
    return response.arrayBuffer()
  })
}
