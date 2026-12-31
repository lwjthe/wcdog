// Regenerate the Windows x64 Go resource after changing web/src/dog.svg.
// Needs sharp, Windows SDK rc.exe and .NET Framework cvtres.exe only at generation.
const fs = require('node:fs')
const path = require('node:path')
const { execFileSync } = require('node:child_process')
const sharp = require('sharp')

const dest = path.resolve(__dirname, '../internal/appicon')
const sizes = [16, 20, 24, 28, 32, 36, 40, 48, 64, 72, 96, 128, 256]
async function generate() {
  const svg = fs.readFileSync(path.resolve(__dirname, '../web/src/dog.svg'))
  const head = Buffer.alloc(6 + sizes.length * 16)
  head.writeUInt16LE(1, 2)
  head.writeUInt16LE(sizes.length, 4)
  const images = []
  let offset = head.length
  for (const size of sizes) {
    const png = await sharp(svg, { density: 720 })
      .resize(size, size, { fit: 'contain', background: '#00000000' })
      .png()
      .toBuffer()
    const at = 6 + 16 * images.length
    head[at] = head[at + 1] = size % 256
    head.writeUInt16LE(1, at + 4)
    head.writeUInt16LE(32, at + 6)
    head.writeUInt32LE(png.length, at + 8)
    head.writeUInt32LE(offset, at + 12)
    offset += png.length
    images.push(png)
  }
  const sdk = path.join(process.env['ProgramFiles(x86)'], 'Windows Kits/10/bin')
  const rc =
    process.env.RC ||
    fs
      .readdirSync(sdk)
      .sort()
      .reverse()
      .map((v) => path.join(sdk, v, 'x64/rc.exe'))
      .find((p) => fs.existsSync(p))
  const cvtres =
    process.env.CVTRES ||
    path.join(
      process.env.SystemRoot,
      'Microsoft.NET/Framework64/v4.0.30319/cvtres.exe',
    )
  if (!rc || !fs.existsSync(cvtres)) throw Error('Missing rc.exe or cvtres.exe')
  const tmp = fs.mkdtempSync(path.join(dest, 'build-'))
  try {
    fs.writeFileSync(
      path.join(tmp, 'wcdog.ico'),
      Buffer.concat([head, ...images]),
    )
    fs.writeFileSync(path.join(tmp, 'icon.rc'), '101 ICON "wcdog.ico"\r\n')
    const options = { cwd: tmp, windowsHide: true, stdio: 'inherit' }
    execFileSync(rc, ['/nologo', '/fo', 'icon.res', 'icon.rc'], options)
    execFileSync(
      cvtres,
      ['/NOLOGO', '/MACHINE:X64', '/OUT:icon.obj', 'icon.res'],
      options,
    )
    const obj = fs.readFileSync(path.join(tmp, 'icon.obj'))
    // Older cvtres emits @comp.id as an absolute symbol, which Go's internal
    // linker rejects. Treat just this compiler metadata as a debug symbol.
    const symbols = obj.readUInt32LE(8)
    for (let i = 0; i < obj.readUInt32LE(12); i++) {
      const pos = symbols + 18 * i
      if (
        obj.toString('ascii', pos, pos + 8) === '@comp.id' &&
        obj.readInt16LE(pos + 12) === -1
      ) {
        obj.writeInt16LE(-2, pos + 12)
      }
      i += obj[pos + 17]
    }
    fs.writeFileSync(path.join(dest, 'icon_windows_amd64.syso'), obj)
    fs.copyFileSync(path.join(tmp, 'wcdog.ico'), path.join(dest, 'wcdog.ico'))
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
}
generate().catch((error) => {
  console.error(error)
  process.exitCode = 1
})
