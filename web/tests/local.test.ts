import { Uint8ArrayReader, Uint8ArrayWriter, ZipWriter } from '@zip.js/zip.js/index-native.js'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { afterAll, afterEach, beforeAll, expect, test, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import App from '../src/App.vue'
import { hardware } from './hardware'
import { manifest } from './fixture'

enableAutoUnmount(afterEach)
afterEach(() => vi.unstubAllGlobals())

const root = mkdtempSync(join(tmpdir(), 'esp32-airdrop-contract-'))
const directory = join(root, 'dist', 'firmware')
const zipName = 'esp32-airdrop-firmware-v0.1.4.zip'
const hostName = 'esp32-airdrop.exe'
const hostUrl = 'https://github.com/Curtion/esp32-airdrop/releases/download/v0.1.4/' + hostName
const expected = {
  flashSettings: { flashMode: 'dio', flashFreq: '80m', flashSize: '16MB' },
  eraseAll: false,
  parts: [
    { name: 'bootloader', address: 0x2000, data: Uint8Array.of(0xe9, 0x05) },
    { name: 'partition-table', address: 0x8000, data: Uint8Array.of(0xaa, 0x50) },
    { name: 'app', address: 0x10000, data: Uint8Array.of(0xe9, 0x00, 0xf1) },
  ],
}

beforeAll(() => {
  const build = join(root, 'build')
  mkdirSync(join(build, 'bootloader'), { recursive: true })
  mkdirSync(join(build, 'partition_table'))
  const files = ['bootloader/bootloader.bin', 'partition_table/partition-table.bin', 'esp32-airdrop.bin']
  const flashFiles: Record<string, string> = {}
  const entries: Record<string, object> = {}
  expected.parts.forEach(({ name, address, data }, i) => {
    const offset = '0x' + address.toString(16)
    flashFiles[offset] = files[i]
    entries[name] = { offset, file: files[i], encrypted: 'false' }
    writeFileSync(join(build, files[i]), data)
  })
  writeFileSync(join(build, 'flasher_args.json'), JSON.stringify({
    write_flash_args: ['--flash-mode', 'dio', '--flash-size', '16MB', '--flash-freq', '80m'],
    flash_settings: { flash_mode: 'dio', flash_size: '16MB', flash_freq: '80m' },
    flash_files: flashFiles,
    ...entries,
    extra_esptool_args: { after: 'hard-reset', before: 'default-reset', stub: true, chip: 'esp32c5' },
  }))
  writeFileSync(join(root, hostName), Uint8Array.of(0x4d, 0x5a))
  const packager = join(process.cwd(), '../tools/package_firmware.py')
  execFileSync(process.platform === 'win32' ? 'python' : 'python3', [
    packager, '--build-dir', build, '--output-dir', join(root, 'dist'), '--tag', 'v0.1.4',
    '--published-at', '2026-12-06T12:00:00Z',
    '--release-url', 'https://github.com/Curtion/esp32-airdrop/releases/tag/v0.1.4',
    '--host-file', join(root, hostName), '--host-url', hostUrl,
  ])
})
afterAll(() => rmSync(root, { recursive: true, force: true }))

test('正式打包脚本产出的在线文件与本地 ZIP 均按构建参数刷写相同分区', async () => {
  const network = vi.fn(async (path: string) => {
    if (!path.startsWith('./firmware/')) throw new Error('未预期的地址 ' + path)
    return new Response(readFileSync(join(directory, path.slice('./firmware/'.length))))
  })
  vi.stubGlobal('fetch', network)
  const { serial, session } = hardware()
  const page = mount(App, { props: { serial } })
  const flash = page.get('button.flash')
  await vi.waitFor(() => expect(page.text()).toContain('v0.1.4'))
  await flash.trigger('click')
  await vi.waitFor(() => expect(page.text()).toContain('刷写完成'))
  expect(session.write.mock.calls[0][0]).toEqual(expected)

  await page.findAll('button.source-tab')[1].trigger('click')
  const archive = new File([Uint8Array.from(readFileSync(join(root, 'dist', zipName)))], zipName)
  await page.get('.drop-zone').trigger('drop', { dataTransfer: { files: [archive] } })
  await vi.waitFor(() => expect(flash.element).toHaveProperty('disabled', false))
  expect(page.text()).toContain('v0.1.4')
  for (const part of expected.parts) expect(page.text()).toContain('0x' + part.address.toString(16))
  await flash.trigger('click')
  await vi.waitFor(() => expect(session.close).toHaveBeenCalledTimes(2))
  expect(session.write.mock.calls[1][0]).toEqual(expected)
  expect(session.reset).toHaveBeenNthCalledWith(2, true)
  expect(page.get('.result a').attributes('href')).toBe(hostUrl)
  expect(network).toHaveBeenCalledTimes(4)
})
test('在线清单缺失时可选择单 BIN，自定义偏移，通过同一擦写流程写入', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => new Response(null, { status: 404 })))
  const { serial, session } = hardware()
  const page = mount(App, { props: { serial } })
  await vi.waitFor(() => expect(page.text()).toContain('暂无在线固件'))
  await page.findAll('button.source-tab')[1].trigger('click')
  const bin = new File([Uint8Array.of(0xe9, 0x17, 0, 0x80)], 'dev.bin')
  const picker = page.get<HTMLInputElement>('input[type=file]')
  const files = new DataTransfer()
  files.items.add(bin)
  picker.element.files = files.files
  await picker.trigger('change')
  const flash = page.get('button.flash')
  await vi.waitFor(() => expect(flash.element).toHaveProperty('disabled', false))
  const offset = page.get<HTMLInputElement>('input[name=offset]')
  expect(offset.element.value).toBe('0x10000')
  await flash.trigger('click')
  await vi.waitFor(() => expect(session.close).toHaveBeenCalledOnce())
  const original = {
    flashSettings: { flashMode: 'keep', flashFreq: 'keep', flashSize: 'keep' },
    eraseAll: false,
    parts: [{ name: 'dev.bin', address: 0x10000, data: Uint8Array.of(0xe9, 0x17, 0, 0x80) }],
  }
  expect(session.write.mock.calls[0][0]).toEqual(original)
  expect(session.reset).toHaveBeenCalledWith(false)
  expect(page.find('.result a').exists()).toBe(false)

  for (const invalid of ['-0x1000', '0x1000z', '0.5', '0x10001', '0x1000000000', '']) {
    await offset.setValue(invalid)
    expect(page.get('[role=alert]').text()).toMatch(/偏移|容量/)
    expect(flash.element).toHaveProperty('disabled', true)
  }
  await offset.setValue('0xA000')
  await page.get('input[type=checkbox]').setValue(true)
  await flash.trigger('click')
  await vi.waitFor(() => expect(session.close).toHaveBeenCalledTimes(2))
  expect(session.write.mock.calls[1][0]).toEqual({
    ...original, eraseAll: true, parts: [{ ...original.parts[0], address: 0xa000 }],
  })
  await page.findAll('button.source-tab')[0].trigger('click')
  expect(page.text()).toContain('暂无在线固件')
  expect(page.find('input[type=file]').exists()).toBe(false)
  expect(flash.element).toHaveProperty('disabled', true)
})
async function editedArchive(edit: (files: Map<string, Uint8Array>) => void) {
  const files = new Map<string, Uint8Array>()
  for (const name of ['manifest.json', 'bootloader.bin', 'partition-table.bin', 'esp32-airdrop.bin']) {
    files.set(name, readFileSync(join(directory, name)))
  }
  edit(files)
  const writer = new ZipWriter(new Uint8ArrayWriter(), { level: 0, useWebWorkers: false })
  for (const [name, bytes] of files) await writer.add(name, new Uint8ArrayReader(bytes))
  return new File([await writer.close()], 'altered.zip')
}

function editManifest(edit: (manifest: Record<string, unknown>) => void) {
  return (files: Map<string, Uint8Array>) => {
    const manifest = JSON.parse(new TextDecoder().decode(files.get('manifest.json')))
    edit(manifest)
    files.set('manifest.json', new TextEncoder().encode(JSON.stringify(manifest)))
  }
}

test.each([
  ['损坏 ZIP', () => new File(['broken'], 'broken.zip'), /解压.*损坏/],
  ['缺少清单', () => editedArchive(files => files.delete('manifest.json')), /缺少 manifest.json/],
  ['清单格式错误', () => editedArchive(files => files.set('manifest.json', Uint8Array.of(0))), /清单.*JSON/],
  ['未知清单格式', () => editedArchive(editManifest(m => { m.schemaVersion = 2 })), /schemaVersion/],
  ['其他芯片', () => editedArchive(editManifest(m => { m.chip = 'esp32s3' })), /芯片.*ESP32-C5/],
  ['缺少分区', () => editedArchive(files => files.delete('partition-table.bin')), /缺少 partition-table.bin/],
  ['大小错误', () => editedArchive(files => files.set('bootloader.bin', Uint8Array.of(0))), /bootloader.bin.*大小/],
  ['摘要错误', () => editedArchive(files => files.set('esp32-airdrop.bin', Uint8Array.of(0, 1, 2))), /esp32-airdrop.bin.*SHA-256/],
] as const)('%s 会在选口前拒绝并清除先前可用镜像', async (_name, makeInvalid, message) => {
  vi.stubGlobal('fetch', vi.fn(async () => { throw new Error('offline') }))
  const { serial } = hardware()
  const page = mount(App, { props: { serial } })
  await vi.waitFor(() => expect(page.text()).toContain('加载失败'))
  await page.findAll('button.source-tab')[1].trigger('click')
  const drop = page.get('.drop-zone')
  const flash = page.get('button.flash')
  await drop.trigger('drop', { dataTransfer: { files: [new File(['previous'], 'old.bin')] } })
  await vi.waitFor(() => expect(flash.element).toHaveProperty('disabled', false))
  await drop.trigger('drop', { dataTransfer: { files: [await makeInvalid()] } })
  await vi.waitFor(() => expect(page.get('[role=alert]').text()).toMatch(message))
  expect(flash.element).toHaveProperty('disabled', true)
  await flash.trigger('click')
  expect(serial.select).not.toHaveBeenCalled()
})
test('回退旧版本后只展示旧版上位机，活动刷写期间锁定文件和固件来源', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => Response.json(manifest)))
  const { serial, session } = hardware()
  let finish!: () => void
  session.write.mockImplementation(() => new Promise<void>(resolve => { finish = resolve }))
  const page = mount(App, { props: { serial } })
  await vi.waitFor(() => expect(page.text()).toContain('v0.2.0'))
  const [onlineTab, localTab] = page.findAll('button.source-tab')
  const flash = page.get('button.flash')
  await localTab.trigger('click')
  expect(page.find('a.download').exists()).toBe(false)
  const drop = page.get('.drop-zone')
  const zip = new File([Uint8Array.from(readFileSync(join(root, 'dist', zipName)))], zipName)
  await drop.trigger('drop', { dataTransfer: { files: [zip] } })
  await vi.waitFor(() => expect(page.get('a.download').attributes('href')).toBe(hostUrl))
  await page.get('input[type=checkbox]').setValue(true)
  await flash.trigger('click')
  await vi.waitFor(() => expect(session.write).toHaveBeenCalledOnce())
  expect(session.write.mock.calls[0][0]).toEqual({ ...expected, eraseAll: true })
  expect(onlineTab.element).toHaveProperty('disabled', true)
  expect(localTab.element).toHaveProperty('disabled', true)
  expect(page.get('input[type=file]').element).toHaveProperty('disabled', true)
  await drop.trigger('drop', { dataTransfer: { files: [new File([''], 'broken.bin')] } })
  expect(page.get('a.download').attributes('href')).toBe(hostUrl)
  finish()
  await vi.waitFor(() => expect(page.get('.result a').attributes('href')).toBe(hostUrl))
  await onlineTab.trigger('click')
  expect(page.get('a.download').attributes('href')).toBe(manifest.host.windowsAmd64Url)
  expect(page.find('.result').exists()).toBe(false)
  expect(page.find('.progress-area').exists()).toBe(false)
})

test('芯片实际容量不足时在擦除和写入之前拒绝单 BIN 并释放端口', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => new Response(null, { status: 404 })))
  const { serial, session } = hardware()
  session.flashSize.mockResolvedValue('2MB')
  const page = mount(App, { props: { serial } })
  await page.findAll('button.source-tab')[1].trigger('click')
  await page.get('.drop-zone').trigger('drop', { dataTransfer: { files: [new File(['app'], 'app.bin')] } })
  const flash = page.get('button.flash')
  await vi.waitFor(() => expect(flash.element).toHaveProperty('disabled', false))
  await page.get('input[name=offset]').setValue('0x200000')
  await page.get('input[type=checkbox]').setValue(true)
  await flash.trigger('click')
  await vi.waitFor(() => expect(session.close).toHaveBeenCalledOnce())
  expect(page.get('[role=alert]').text()).toMatch(/Flash 容量.*2MB/)
  expect(session.write).not.toHaveBeenCalled()
})
test('文件读取期间重新选取文件时，较早的本地文件与在线清单不能恢复已作废的选择', async () => {
  let publish!: (response: Response) => void
  vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(resolve => { publish = resolve })))
  const { serial } = hardware()
  const page = mount(App, { props: { serial } })
  await page.findAll('button.source-tab')[1].trigger('click')
  const drop = page.get('.drop-zone')
  const previous = drop.trigger('drop', { dataTransfer: { files: [new File(['old'], 'old.bin')] } })
  const replacement = drop.trigger('drop', { dataTransfer: { files: [new File(['bad'], 'readme.txt')] } })
  publish(Response.json(manifest))
  await Promise.all([previous, replacement])
  await flushPromises()
  expect(page.get('[role=alert]').text()).toMatch(/ZIP.*BIN/)
  expect(page.get('button.flash').element).toHaveProperty('disabled', true)
  expect(page.find('input[name=offset]').exists()).toBe(false)
  expect(page.find('a.download').exists()).toBe(false)
  await page.findAll('button.source-tab')[0].trigger('click')
  expect(page.get('a.download').attributes('href')).toBe(manifest.host.windowsAmd64Url)
  expect(page.get('button.flash').element).toHaveProperty('disabled', false)
})
