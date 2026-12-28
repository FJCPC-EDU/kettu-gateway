#!/usr/bin/env node
import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')
const pluginRoot = path.join(repoRoot, 'plugin')
const gatewayRoot = path.join(repoRoot, 'gateway')
const manifestPath = path.join(pluginRoot, 'plugin.json')

// Compilation targets, not Kettu installation entries. In particular, the
// Darwin binaries need packaging as .app bundles before they can be declared.
const TARGETS = [
  { platform: 'win32', arch: 'x64', goos: 'windows', goarch: 'amd64', filename: 'kettu-gateway-win32-x64.exe' },
  { platform: 'linux', arch: 'x64', goos: 'linux', goarch: 'amd64', filename: 'kettu-gateway-linux-x64' },
  { platform: 'linux', arch: 'arm64', goos: 'linux', goarch: 'arm64', filename: 'kettu-gateway-linux-arm64' },
  { platform: 'darwin', arch: 'x64', goos: 'darwin', goarch: 'amd64', filename: 'kettu-gateway-darwin-x64' },
  { platform: 'darwin', arch: 'arm64', goos: 'darwin', goarch: 'arm64', filename: 'kettu-gateway-darwin-arm64' },
]

function resolveGoBinary() {
  if (process.env.GO_BIN && fs.existsSync(process.env.GO_BIN)) {
    return process.env.GO_BIN
  }
  if (process.platform === 'win32') {
    const localAppData = process.env.LOCALAPPDATA
    if (localAppData) {
      const candidate = path.join(localAppData, 'Programs', 'Go', 'bin', 'go.exe')
      if (fs.existsSync(candidate)) {
        return candidate
      }
    }
  }
  return 'go'
}

function readManifest() {
  const raw = fs.readFileSync(manifestPath, 'utf8')
  return JSON.parse(raw)
}

function buildPluginJS() {
  const buildScript = path.join(pluginRoot, 'src', 'build.mjs')
  console.log('[build] Bundling plugin/sh.kettu/main.js ...')
  execFileSync(process.execPath, [buildScript], {
    cwd: repoRoot,
    stdio: 'inherit',
  })
}

function validateLocalPrograms(manifest) {
  const programs = manifest.extensions?.['sh.kettu']?.native?.programs
  if (!Array.isArray(programs) || programs.length !== 1) {
    throw new Error('Declare only the local program in plugin.json, not the --all matrix')
  }
  const [program] = programs
  const local = TARGETS.find(t => t.platform === 'win32' && t.arch === 'x64')
  if (program.platform !== local.platform || program.arch !== local.arch ||
      program.path !== `./sh.kettu/bin/${local.filename}` || program.url !== undefined) {
    throw new Error('Expected the local win32-x64 gateway executable in native.programs')
  }
}

function buildGateway(targets, version) {
  const goBin = resolveGoBinary()
  const ldflags = `-s -w -X main.Version=${version}`

  for (const target of targets) {
    const key = `${target.platform}-${target.arch}`
    const outPath = path.join(pluginRoot, 'sh.kettu', 'bin', target.filename)
    fs.mkdirSync(path.dirname(outPath), { recursive: true })

    console.log(`[build] Building Go gateway for ${key} (${target.goos}/${target.goarch}) -> ${path.relative(repoRoot, outPath)}`)
    // The vendored Magpie core builds headless with -tags nogui (no Wails
    // desktop window); gateway/cmd/kettugw mounts gui.Handler in process.
    // grpcnotrace is the upstream Makefile's LEAN tag (drops gRPC request
    // tracing, which magpie never serves).
    const overlay = execFileSync(process.execPath, [path.join(__dirname, 'provider-transaction-overlay.mjs')], { encoding: 'utf8' }).trim()
    try {
      execFileSync(
        goBin,
        ['build', `-overlay=${overlay}`, '-trimpath', '-tags', 'nogui,grpcnotrace', `-ldflags=${ldflags}`, '-o', outPath, './cmd/kettugw'],
        {
          cwd: gatewayRoot,
          stdio: 'inherit',
          env: {
            ...process.env,
            CGO_ENABLED: '0',
            GOOS: target.goos,
            GOARCH: target.goarch,
          },
        }
      )
    } finally {
      fs.rmSync(path.dirname(overlay), { recursive: true, force: true })
    }

    const stat = fs.statSync(outPath)
    const mb = (stat.size / (1024 * 1024)).toFixed(2)
    console.log(`[build] Output: ${path.relative(repoRoot, outPath)} (${mb} MB, ${stat.size} bytes)`)
  }
}

function main() {
  const args = new Set(process.argv.slice(2))
  const buildAll = args.has('--all')
  const manifest = readManifest()
  const version = manifest.version || '0.1.0'

  validateLocalPrograms(manifest)
  buildPluginJS()

  let selected = TARGETS
  if (!buildAll) {
    const hostTarget = TARGETS.find(
      (t) => t.platform === process.platform && t.arch === process.arch
    )
    if (!hostTarget) {
      throw new Error(`Unsupported host platform/arch: ${process.platform}-${process.arch}. Pass --all to cross-compile.`)
    }
    selected = [hostTarget]
  }

  buildGateway(selected, version)
  console.log('[build] Done.')
}

main()
