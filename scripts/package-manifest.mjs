import { createHash } from 'node:crypto'
import { createReadStream } from 'node:fs'
import { readdir, readFile, stat, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { execFileSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')

async function main() {
  const [command, input, target, resourcesDir = 'resources', frontendEntry] = process.argv.slice(2)
  if (command === 'version') {
    process.stdout.write(await readAppVersion())
    return
  }
  if (command === 'checksum' && input) {
    await writeChecksum(input)
    return
  }
  if (command !== 'write' || !input) {
    throw new Error('usage: node scripts/package-manifest.mjs version | write <package-dir> <os/arch> [resources-dir] [frontend-entry] | checksum <file>')
  }
  await writeManifest(path.resolve(input), target ?? '', resourcesDir, frontendEntry)
}

async function writeManifest(packageDir, target, resourcesDir, frontendEntry) {
  const appVersion = await readAppVersion()
  const nativeTools = await readNativeToolVersions()
  const commit = readCommit()
  const manifestRelative = `${resourcesDir}/version.json`
  const files = await collectFiles(packageDir, manifestRelative)
  const targetKey = target.replace('/', '-')
  const nativePrefix = `${resourcesDir}/bin/${target ? `${targetKey}/` : ''}`
  const manifest = {
    schemaVersion: 1,
    appVersion,
    commit,
    builtAt: new Date().toISOString(),
    target: target || undefined,
    frontend: {
      entry: frontendEntry || `${resourcesDir}/frontend/index.html`,
    },
    nativeTools: {
      ...nativeTools,
      bundled: files.some((file) => file.path.startsWith(nativePrefix)),
    },
    files,
  }
  const manifestPath = path.join(packageDir, resourcesDir, 'version.json')
  await writeFile(manifestPath, `${JSON.stringify(manifest, null, 2)}\n`, 'utf8')
  process.stdout.write(`manifest: ${path.relative(repoRoot, manifestPath)}\n`)
}

async function collectFiles(root, manifestRelative) {
  const files = []
  async function walk(dir) {
    const entries = await readdir(dir, { withFileTypes: true })
    entries.sort((a, b) => a.name.localeCompare(b.name))
    for (const entry of entries) {
      const absolute = path.join(dir, entry.name)
      const relative = path.relative(root, absolute).split(path.sep).join('/')
      if (relative === manifestRelative || entry.name === '.DS_Store') continue
      if (entry.isSymbolicLink()) {
        throw new Error(`package contains symlink: ${relative}`)
      }
      if (entry.isDirectory()) {
        await walk(absolute)
        continue
      }
      if (!entry.isFile()) continue
      const fileStat = await stat(absolute)
      const hash = createHash('sha256')
      for await (const chunk of createReadStream(absolute)) hash.update(chunk)
      files.push({
        path: relative,
        sha256: hash.digest('hex'),
        size: fileStat.size,
      })
    }
  }
  await walk(root)
  return files
}

async function readAppVersion() {
  const config = await readFile(path.join(repoRoot, 'build', 'config.yml'), 'utf8')
  const info = config.split(/^info:\s*$/m)[1]?.split(/^\S/m)[0]
  const version = info?.match(/^[ \t]+version:[ \t]*["']?([\w.+-]+)/m)?.[1]
  if (!version) throw new Error('未找到 build/config.yml 中的 info.version')
  return version
}

async function readNativeToolVersions() {
  const versions = JSON.parse(await readFile(path.join(repoRoot, 'assets', 'bin', 'versions.json'), 'utf8'))
  if (!versions.rg || !versions.fd) throw new Error('assets/bin/versions.json 必须声明 rg 与 fd 版本')
  return { rg: versions.rg, fd: versions.fd }
}

function readCommit() {
  try {
    return execFileSync('git', ['rev-parse', 'HEAD'], { cwd: repoRoot, encoding: 'utf8' }).trim()
  } catch {
    return 'unknown'
  }
}

async function writeChecksum(file) {
  const absolute = path.resolve(file)
  const hash = createHash('sha256')
  for await (const chunk of createReadStream(absolute)) hash.update(chunk)
  const output = `${absolute}.sha256`
  await writeFile(output, `${hash.digest('hex')}  ${path.basename(absolute)}\n`, 'utf8')
  process.stdout.write(`checksum: ${path.relative(repoRoot, output)}\n`)
}

main().catch((error) => {
  process.stderr.write(`package-manifest: ${error.message}\n`)
  process.exitCode = 1
})
