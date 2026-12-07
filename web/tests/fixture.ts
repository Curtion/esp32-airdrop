export const binaries = [[233, 3], [170, 80], [255, 0, 128]]
export const manifest = {
  schemaVersion: 1,
  chip: 'esp32c5',
  version: '0.2.0',
  tag: 'v0.2.0',
  publishedAt: '2026-12-05T12:00:00Z',
  releaseUrl: 'https://github.com/Curtion/esp32-airdrop/releases/tag/v0.2.0',
  host: {
    windowsAmd64Url: 'https://github.com/Curtion/esp32-airdrop/releases/download/v0.2.0/host.exe',
    fileName: 'host.exe', size: 1024, sha256: 'a'.repeat(64),
  },
  flashSettings: { flashMode: 'dio', flashFreq: '80m', flashSize: '16MB' },
  parts: [
    { name: 'bootloader', file: 'bootloader.bin', offset: '0x2000', size: 2, sha256: '52eab3a09db06cbe891cff18fbfa3ab6d8b0a24326d65a0f774d2b67857a7249' },
    { name: 'partition-table', file: 'partition-table.bin', offset: '0x8000', size: 2, sha256: 'e7a57de6c2ae556e31ff2b8c037ced8e848c8978b4c2c4e84620a2de88b9e788' },
    { name: 'app', file: 'app.bin', offset: '0x10000', size: 3, sha256: 'ef192b7af54e943f206ab27075ec1805384c972c9959fc5820f1fa7d5268fcef' },
  ],
}

export function onlineResponse(path: string) {
  if (path === './firmware/manifest.json') return Response.json(manifest)
  const index = manifest.parts.findIndex(part => './firmware/' + part.file === path)
  if (index === -1) throw new Error('未预期的请求 ' + path)
  return new Response(Uint8Array.from(binaries[index]))
}
