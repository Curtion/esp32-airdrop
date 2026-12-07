import { hardware } from './hardware'
import type { SerialAdapter } from '../src/serial'
import { afterEach, expect, test, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import App from '../src/App.vue'

enableAutoUnmount(afterEach)
afterEach(() => vi.unstubAllGlobals())

test('尚未发布正式版时展示空态', async () => {
  const fetchManifest = vi.fn().mockResolvedValue(new Response(null, { status: 404 }))
  vi.stubGlobal('fetch', fetchManifest)
  const page = mount(App)
  await vi.waitFor(() => expect(page.text()).toContain('暂无在线固件'))
  expect(fetchManifest).toHaveBeenCalledWith('./firmware/manifest.json', { cache: 'no-store' })
})

import { binaries, manifest, onlineResponse } from './fixture'

test('浏览器无法刷写时仍可查看正式版并下载匹配上位机', async () => {
  vi.stubGlobal('fetch', vi.fn(async (path: string) => onlineResponse(path)))
  const page = mount(App)
  await vi.waitFor(() => expect(page.text()).toContain('v0.2.0'))
  expect(page.text()).toContain('2026')
  expect(page.text()).toContain('ESP32-C5')
  expect(page.get('a[href="' + manifest.releaseUrl + '"]').text()).toContain('发行说明')
  expect(page.get('a[href="' + manifest.host.windowsAmd64Url + '"]').attributes('aria-label')).toContain('上位机')
  expect(page.text()).toMatch(/桌面版 Chrome.*Edge/)
  expect(page.get('button.flash').element).toHaveProperty('disabled', true)
})

test.each([
  ['网络中断', () => Promise.reject(new TypeError('Failed to fetch')), /网络/],
  ['非法清单', () => Promise.resolve(Response.json({ ...manifest, chip: 'esp32s3' })), /清单.*chip/],
])('%s 后可重试并恢复在线固件', async (_name, fail, explanation) => {
  const network = vi.fn().mockImplementationOnce(fail).mockResolvedValueOnce(Response.json(manifest))
  vi.stubGlobal('fetch', network)
  const page = mount(App)
  await vi.waitFor(() => expect(page.get('[role="alert"]').text()).toMatch(explanation))
  await page.get('button.retry').trigger('click')
  await vi.waitFor(() => expect(page.text()).toContain('v0.2.0'))
})

test.each(['1.0.0-rc..1', '1.0.0-01', '1.0.0+ci_7'])('拒绝与打包器契约不符的版本 %s', async version => {
  vi.stubGlobal('fetch', vi.fn(async () => Response.json({ ...manifest, version, tag: 'v' + version })))
  const page = mount(App, { props: { serial: hardware().serial } })
  await vi.waitFor(() => expect(page.get('[role="alert"]').text()).toContain('version'))
  expect(page.get('button.flash').element).toHaveProperty('disabled', true)
})

async function ready(serial: SerialAdapter, response = onlineResponse) {
  const network = vi.fn(async (path: string) => response(path))
  vi.stubGlobal('fetch', network)
  const page = mount(App, { props: { serial } })
  await vi.waitFor(() => expect(page.get('button.flash').element).toHaveProperty('disabled', false))
  return { page, network }
}

test('升级仅写入已核验的三个分区，复位并释放桥接器', async () => {
  const { serial, session } = hardware()
  const { page } = await ready(serial)
  expect(page.get('input[type="checkbox"]').element).toHaveProperty('checked', false)
  await page.get('button.flash').trigger('click')
  await vi.waitFor(() => expect(page.text()).toContain('刷写完成'))
  expect(session.write.mock.calls[0][0]).toEqual({
    flashSettings: { flashMode: 'dio', flashFreq: '80m', flashSize: '16MB' },
    eraseAll: false,
    parts: [
      { name: 'bootloader', address: 8192, data: Uint8Array.from(binaries[0]) },
      { name: 'partition-table', address: 32768, data: Uint8Array.from(binaries[1]) },
      { name: 'app', address: 65536, data: Uint8Array.from(binaries[2]) },
    ],
  })
  expect(session.reset).toHaveBeenCalledAfter(session.write)
  expect(session.reset).toHaveBeenCalledWith(true)
  expect(session.close).toHaveBeenCalledAfter(session.reset)
  expect(page.get('.result a').attributes('href')).toBe(manifest.host.windowsAmd64Url)
})

test('全片擦除与写入期间锁定控件、显示分区进度并拦截离开', async () => {
  const { serial, session } = hardware()
  let finish!: () => void
  session.write.mockImplementation(() => new Promise<void>(resolve => { finish = resolve }))
  const { page } = await ready(serial)
  await page.get('input[type="checkbox"]').setValue(true)
  await page.get('button.flash').trigger('click')
  await vi.waitFor(() => expect(page.text()).toContain('正在擦除 Flash'))
  expect(session.write.mock.calls[0][0].eraseAll).toBe(true)
  expect(page.get('input[type="checkbox"]').element).toHaveProperty('disabled', true)
  expect(page.get('button.flash').element).toHaveProperty('disabled', true)
  const leave = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(leave)
  expect(leave.defaultPrevented).toBe(true)
  session.write.mock.calls[0][1](2, 0.5)
  await vi.waitFor(() => expect(page.text()).toContain('正在刷写 app'))
  expect(page.get('progress').element).toHaveProperty('value', 79)
  finish()
  await vi.waitFor(() => expect(page.text()).toContain('刷写完成'))
  const after = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(after)
  expect(after.defaultPrevented).toBe(false)
})

test('非 C5 在下载或擦写前即断开，并展示芯片型号', async () => {
  const { serial, session } = hardware()
  session.identify.mockResolvedValue('ESP32-C3')
  const { page, network } = await ready(serial)
  await page.get('button.flash').trigger('click')
  await vi.waitFor(() => expect(page.text()).toContain('芯片不匹配'))
  expect(page.text()).toContain('ESP32-C3')
  expect(network).toHaveBeenCalledTimes(1)
  expect(session.write).not.toHaveBeenCalled()
  expect(session.close).toHaveBeenCalledOnce()
})

test('末分区 SHA-256 错误时，全片擦除和写入都不会开始', async () => {
  const { serial, session } = hardware()
  const { page } = await ready(serial, path => path.endsWith('app.bin')
    ? new Response(Uint8Array.of(255, 0, 129)) : onlineResponse(path))
  await page.get('input[type="checkbox"]').setValue(true)
  await page.get('button.flash').trigger('click')
  await vi.waitFor(() => expect(page.text()).toMatch(/app.bin.*SHA-256/))
  expect(session.write).not.toHaveBeenCalled()
  expect(session.reset).not.toHaveBeenCalled()
  expect(session.close).toHaveBeenCalledOnce()
})

test.each(['8MB', undefined])('检测到 %s 时拒绝需要 16MB 的固件并释放端口', async size => {
  const { serial, session } = hardware()
  session.flashSize.mockResolvedValue(size)
  const { page } = await ready(serial)
  await page.get('input[type="checkbox"]').setValue(true)
  await page.get('button.flash').trigger('click')
  await vi.waitFor(() => expect(session.close).toHaveBeenCalledOnce())
  expect(page.get('[role="alert"]').text()).toMatch(/Flash 容量/)
  expect(session.write).not.toHaveBeenCalled()
})

test('取消选口静默返回就绪态', async () => {
  const { serial } = hardware()
  serial.select.mockResolvedValue(null)
  const { page } = await ready(serial)
  await page.get('button.flash').trigger('click')
  await vi.waitFor(() => expect(page.get('button.flash').element).toHaveProperty('disabled', false))
  expect(page.find('.progress-area').exists()).toBe(false)
  expect(page.find('[role="alert"]').exists()).toBe(false)
})

test('打开页面后发布新版时，校验失败可重新获取版本信息，确认后才刷入', async () => {
  const { serial, session } = hardware()
  let latest = false
  let released!: () => void
  session.close.mockImplementationOnce(() => new Promise<void>(resolve => { released = resolve }))
  const { page } = await ready(serial, path => {
    if (path.endsWith('manifest.json') && latest) {
      const parts = manifest.parts.map(part => part.name === 'app'
        ? { ...part, sha256: '039058c6f2c0cb492c533b0a4d14ef77cc0f78abccced5287d84a1a2011cfb81' } : part)
      return Response.json({ ...manifest, version: '0.2.1', tag: 'v0.2.1', parts })
    }
    if (latest && path.endsWith('app.bin')) return new Response(Uint8Array.of(1, 2, 3))
    return onlineResponse(path)
  })
  const flash = page.get('button.flash')
  latest = true
  await flash.trigger('click')
  await vi.waitFor(() => expect(page.get('[role="alert"]').text()).toContain('SHA-256'))
  expect(page.find('button.reload-release').exists()).toBe(false)
  released()
  await vi.waitFor(() => expect(page.find('button.reload-release').exists()).toBe(true))
  await page.get('button.reload-release').trigger('click')
  await vi.waitFor(() => expect(page.text()).toContain('v0.2.1'))
  expect(page.find('[role="alert"]').exists()).toBe(false)
  expect(session.write).not.toHaveBeenCalled()
  await flash.trigger('click')
  await vi.waitFor(() => expect(page.text()).toContain('刷写完成'))
  expect(session.write).toHaveBeenCalledOnce()
})

test('写入异常仍释放串口，展开日志可复制完整输出', async () => {
  const { serial, session } = hardware()
  serial.select.mockImplementation(async log => { log('esptool: start\n'); return session })
  session.write.mockRejectedValue(new Error('write timed out'))
  const { page } = await ready(serial)
  expect(page.get('details.log').element).toHaveProperty('open', false)
  await page.get('button.flash').trigger('click')
  await vi.waitFor(() => expect(page.get('details.log').element).toHaveProperty('open', true))
  expect(session.close).toHaveBeenCalledOnce()
  expect(session.reset).not.toHaveBeenCalled()
  await page.get('details button').trigger('click')
  const copied = await navigator.clipboard.readText()
  expect(copied).toContain('esptool: start')
  expect(copied).toContain('write timed out')
})

test('擦除阶段失败时明确提示擦除中断并释放端口', async () => {
  const { serial, session } = hardware()
  session.write.mockRejectedValue(new Error('erase timeout'))
  const { page } = await ready(serial)
  await page.get('input[type="checkbox"]').setValue(true)
  await page.get('button.flash').trigger('click')
  await vi.waitFor(() => expect(session.close).toHaveBeenCalledOnce())
  expect(page.get('[role="alert"]').text()).toMatch(/擦除.*中断/)
})

test.each([
  [new DOMException('Failed to open serial port', 'NetworkError'), /退出.*托盘.*上位机/],
  [new Error('Failed to connect with the device'), /数据线.*BOOT/],
])('连接失败时释放已选串口并给出可执行的排障提示', async (failure, hint) => {
  const { serial, session } = hardware()
  session.identify.mockRejectedValue(failure)
  const { page } = await ready(serial)
  await page.get('button.flash').trigger('click')
  await vi.waitFor(() => expect(page.get('[role="alert"]').text()).toMatch(hint))
  expect(session.close).toHaveBeenCalledOnce()
})

test('外观可从跟随系统切换到深色和浅色', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => new Response(null, { status: 404 })))
  const page = mount(App)
  await page.get('button[aria-label="深色外观"]').trigger('click')
  expect(document.documentElement.dataset.theme).toBe('dark')
  await page.get('button[aria-label="浅色外观"]').trigger('click')
  expect(document.documentElement.dataset.theme).toBe('light')
  await page.get('button[aria-label="跟随系统外观"]').trigger('click')
  expect(page.get('button[aria-label="跟随系统外观"]').attributes('aria-pressed')).toBe('true')
})
