import type { EngineInterface, Register } from 'claude-code'

// texview mod: `/texview <file.tex>` starts the Go helper for that file and
// opens its viewer in the desktop app's Browser pane; `/texview stop` ends
// the helpers. Edits Claude makes to .tex/.bib files are reported to the
// helper (/hint) so their highlights are tinted "Claude".

type $ = EngineInterface

type Helper = {
  main: string // the main .tex file as the helper resolved it (% !TEX root)
  root: string // the helper's project root, normalised (for matching edited files)
  child: Parameters<$['process']['end']>[0]['token']
  url: string
  token: string
  port: number
  exited: Promise<void>
  isAlive: boolean
}

const ENGINES = ['pdflatex', 'xelatex', 'lualatex']
const USAGE = 'Usage: /texview <file.tex> to open the live PDF viewer, /texview stop to close it.'
const START_TIMEOUT_MS = 20000
const STOP_WAIT_MS = 3000

// One helper per resolved main file, keyed by its normalised path.
const helpers = new Map<string, Helper>()
// The file a user typed (normalised) -> the resolved main it led to.
const aliases = new Map<string, string>()
// Starts in flight, by typed file, so a quick second /texview waits for it.
const pending = new Map<string, Promise<{ h: Helper; isReused: boolean }>>()
let binary: string | undefined
let isWindows = false

function isAbs(p: string): boolean {
  return /^[A-Za-z]:[\\/]/.test(p) || p.startsWith('/') || p.startsWith('\\\\')
}

function joinPath(dir: string, rel: string): string {
  const sep = isWindows ? '\\' : '/'
  return dir.replace(/[\\/]+$/, '') + sep + rel
}

function dirname(p: string): string {
  const i = Math.max(p.lastIndexOf('/'), p.lastIndexOf('\\'))
  return i <= 0 ? p : p.slice(0, i)
}

function basename(p: string): string {
  return p.slice(Math.max(p.lastIndexOf('/'), p.lastIndexOf('\\')) + 1)
}

// norm makes a comparable key: forward slashes, no `.` segments, `..`
// resolved, case-folded on Windows.
function norm(p: string): string {
  const out: string[] = []
  for (const part of p.replace(/\\/g, '/').split('/')) {
    if (part === '.' || (part === '' && out.length > 0)) continue
    if (part === '..' && out.length > 1) out.pop()
    else out.push(part)
  }
  const s = out.join('/')
  return isWindows ? s.toLowerCase() : s
}

function unquote(s: string): string {
  const t = s.trim()
  return /^(["']).*\1$/.test(t) ? t.slice(1, -1) : t
}

// The binaries CI ships, by GOOS-GOARCH.
const SHIPPED = ['windows-amd64', 'darwin-arm64', 'darwin-amd64', 'linux-amd64']
// Set by pickBinary when this machine has no shipped binary.
let unsupported = ''

// machineArch returns the CPU as Go names it (amd64, arm64, ...), or '' if
// it cannot be told.
async function machineArch($: $): Promise<string> {
  let m = ''
  try {
    m = (await $.session.machine()).machine
  } catch {
    try {
      m = (await $.process.run(['uname', '-m'])).stdout
    } catch {
      // unknown
    }
  }
  m = m.trim().toLowerCase()
  if (m === 'x86_64' || m === 'amd64' || m === 'x64') return 'amd64'
  if (m === 'arm64' || m === 'aarch64') return 'arm64'
  return m
}

async function pickBinary($: $): Promise<string> {
  const info = await $.session.info()
  const platform = info.platform ?? 'unknown'
  isWindows = platform === 'windows'
  const arch = await machineArch($)
  let goos = 'linux'
  // Windows on ARM runs the x64 build under emulation; a CPU that cannot be
  // detected keeps the x64 build (the common case) rather than refusing.
  let goarch = arch || 'amd64'
  if (platform === 'windows') {
    goos = 'windows'
    goarch = 'amd64'
  } else if (platform === 'macos') {
    goos = 'darwin'
    if (goarch !== 'arm64') goarch = 'amd64' // runs under Rosetta
  }
  const target = `${goos}-${goarch}`
  unsupported = SHIPPED.includes(target) ? '' : `texview has no binary for ${goos}/${goarch} yet.`
  return joinPath(joinPath($.plugin.root, 'bin'), `texview-${target}${goos === 'windows' ? '.exe' : ''}`)
}

// readFirstLine reads the child's output until stdout holds a full line.
async function readFirstLine($: $, child: Helper['child']): Promise<{ line?: string; err: string }> {
  let out = ''
  let err = ''
  for (;;) {
    const piece = await $.process.read({ token: child })
    if ('exit' in piece) return { err: err || `helper exited (code ${piece.exit.code})` }
    if (!('text' in piece)) continue
    if (piece.stream === 'stderr') err += piece.text
    else {
      out += piece.text
      const nl = out.indexOf('\n')
      if (nl >= 0) return { line: out.slice(0, nl).trim(), err }
    }
  }
}

// drain keeps reading the child's output so its pipes never fill, and
// marks the helper dead when it exits.
async function drain($: $, h: Helper): Promise<void> {
  let out = ''
  try {
    for (;;) {
      const piece = await $.process.read({ token: h.child })
      if ('exit' in piece) break
      if (!('text' in piece) || piece.stream === 'stderr') continue
      out += piece.text
      for (let nl = out.indexOf('\n'); nl >= 0; nl = out.indexOf('\n')) {
        switched(h, out.slice(0, nl).trim())
        out = out.slice(nl + 1)
      }
    }
  } catch {
    // token ended
  }
  h.isAlive = false
  if (helpers.get(norm(h.main)) === h) helpers.delete(norm(h.main))
}

// switched follows the viewer's folder button: the helper prints
// {"switched":true,"main":...,"root":...} when the user opens another main
// file, and the helper is re-keyed under it.
function switched(h: Helper, line: string): void {
  let info: { switched?: boolean; main?: string; root?: string }
  try {
    info = JSON.parse(line)
  } catch {
    return
  }
  if (!info.switched || !info.main) return
  if (helpers.get(norm(h.main)) === h) helpers.delete(norm(h.main))
  h.main = info.main
  h.root = norm(info.root || dirname(info.main))
  const other = helpers.get(norm(h.main))
  if (!other?.isAlive) helpers.set(norm(h.main), h)
}

async function start($: $, main: string, engine: string): Promise<Helper> {
  if (!binary) binary = await pickBinary($)
  if (unsupported) throw new Error(unsupported)
  if (!(await $.fs.exists(binary))) {
    throw new Error(`the helper binary is missing: ${binary}`)
  }
  const { token: child } = await $.process.open({
    argv: [binary, '--main', main, '--engine', engine],
    cwd: dirname(main),
  })
  const timeout = $.clock.sleep(START_TIMEOUT_MS).then(() => ({ line: undefined, err: 'timed out waiting for the helper to start' }))
  // The loser of the race must not reject unhandled (the read fails once
  // the timed-out child is closed).
  const reading = readFirstLine($, child)
  reading.catch(() => {})
  const first = await Promise.race([reading, timeout])
  if (!first.line) {
    await $.process.close({ token: child }).catch(() => {})
    throw new Error(first.err.trim() || 'the helper did not start')
  }
  let info: { url?: string; token?: string; port?: number; main?: string; root?: string }
  try {
    info = JSON.parse(first.line)
  } catch {
    info = {}
  }
  if (!info.url || !info.token || !info.port) {
    await $.process.close({ token: child }).catch(() => {})
    throw new Error(`unexpected helper output: ${first.line.slice(0, 200)}`)
  }
  const h: Helper = {
    main: info.main || main,
    root: norm(info.root || dirname(main)),
    child,
    url: info.url,
    token: info.token,
    port: info.port,
    exited: Promise.resolve(),
    isAlive: true,
  }
  h.exited = drain($, h)
  return h
}

// stop closes the helper's stdin (it exits on EOF and removes its temp
// files), and kills it only if it is still running after a short wait.
async function stop($: $, h: Helper): Promise<void> {
  if (helpers.get(norm(h.main)) === h) helpers.delete(norm(h.main))
  try {
    await $.process.end({ token: h.child })
  } catch {
    // already gone
  }
  const waited = await Promise.race([h.exited.then(() => true), $.clock.sleep(STOP_WAIT_MS).then(() => false)])
  if (!waited) await $.process.close({ token: h.child }).catch(() => {})
}

function resultText(r: Awaited<ReturnType<$['tool']['call']>>): string {
  if ('deny' in r && r.deny) return r.deny
  if (r.text) return r.text
  const res = r.result as unknown
  if (Array.isArray(res)) return res.map((b: { text?: string }) => b.text ?? '').join('\n')
  return typeof res === 'string' ? res : JSON.stringify(res ?? '')
}

// openViewer opens the URL in the Browser pane; false if that was refused.
async function openViewer($: $, url: string): Promise<boolean> {
  try {
    const r = await $.tool.call({ tool: 'mcp__Claude_Browser__preview_start', url } as Parameters<$['tool']['call']>[0])
    if ('deny' in r && r.deny) return false
    if (r.isError) return false
    return /"navOk"\s*:\s*true/.test(resultText(r))
  } catch {
    return false
  }
}

// ensure returns the running helper for the file the user typed, starting
// one if needed. Helpers are keyed by the main file the helper resolved, so
// a chapter file with `% !TEX root` and its main file share one helper.
async function ensure($: $, typed: string, engine: string): Promise<{ h: Helper; isReused: boolean }> {
  const typedKey = norm(typed)
  const known = helpers.get(aliases.get(typedKey) ?? typedKey)
  if (known?.isAlive) return { h: known, isReused: true }
  const inFlight = pending.get(typedKey)
  if (inFlight) return inFlight
  const p = (async () => {
    const fresh = await start($, typed, engine)
    const key = norm(fresh.main)
    aliases.set(typedKey, key)
    const existing = helpers.get(key)
    if (existing?.isAlive) {
      // Same project already running (reached via another file): keep it.
      await stop($, fresh)
      return { h: existing, isReused: true }
    }
    helpers.set(key, fresh)
    return { h: fresh, isReused: false }
  })()
  pending.set(typedKey, p)
  try {
    return await p
  } finally {
    pending.delete(typedKey)
  }
}

async function view($: $, typed: string, engine: string) {
  const { h, isReused } = await ensure($, typed, engine)
  const main = h.main
  const name = basename(main)
  if (await openViewer($, h.url)) {
    return {
      text: `texview: ${isReused ? 'reopened' : 'showing'} ${name} in the Browser pane. ` +
        'If it is hidden, press Ctrl+Shift+B (Cmd+Shift+B on a Mac). /texview stop closes it.',
    }
  }
  return {
    text: `texview: the viewer for ${name} is running, but the Browser pane could not be opened automatically. Claude can open it for you; the link works once, so if the page says "token already used", run /texview again.`,
    context: [
      `The texview viewer for ${main} is running. Open it for the user in the built-in Browser pane ` +
        `by calling mcp__Claude_Browser__preview_start with url "${h.url}". ` +
        'If that tool is not available, tell the user to open that link in the Browser pane themselves. ' +
        'The link is single-use and works in the built-in Browser pane (which keeps the login cookie); ' +
        'if the page says "token already used", run /texview again.',
    ],
  }
}

export const register: Register = (on, options) => {
  const configured = String(options.engine ?? 'pdflatex').trim().toLowerCase()
  const engine = ENGINES.includes(configured) ? configured : 'pdflatex'

  on('session.start', async ($, e, next) => {
    await $.command.register({
      name: 'texview',
      description: 'Live PDF preview of a LaTeX file, with change highlights and click-to-edit',
      argumentHint: '<file.tex> | stop',
    })
    return next(e)
  })

  on('command.run', { command: 'texview' }, async ($, e) => {
    const arg = unquote(e.args)
    if (!arg) return { text: USAGE }
    if (binary === undefined) binary = await pickBinary($) // sets isWindows
    if (arg === 'stop') {
      const all = [...helpers.values()]
      if (all.length === 0) return { text: 'texview: no viewer is running.' }
      await Promise.all(all.map((h) => stop($, h)))
      return { text: `texview: stopped ${all.length === 1 ? 'the viewer' : `${all.length} viewers`}.` }
    }
    if (unsupported) return { text: unsupported }
    if (!/\.tex$/i.test(arg)) return { text: `texview: expected a .tex file. ${USAGE}` }
    const main = isAbs(arg) ? arg : joinPath(await $.session.cwd(), arg)
    if (!(await $.fs.exists(main))) return { text: `texview: File not found: ${main}` }
    try {
      return await view($, main, engine)
    } catch (err) {
      return { text: `texview: could not start the viewer: ${(err as Error).message}` }
    }
  })

  // Tell the helper which files Claude edited, so its highlights are tinted.
  on('tool.call', async ($, e, next) => {
    const result = await next(e)
    const tool = String(e.tool)
    if (helpers.size === 0 || !['Edit', 'Write', 'MultiEdit'].includes(tool)) return result
    const file = (e as { file_path?: unknown }).file_path
    if (typeof file !== 'string' || !/\.(tex|bib)$/i.test(file)) return result
    const key = norm(file)
    for (const h of helpers.values()) {
      if (!h.isAlive || !key.startsWith(h.root + '/')) continue
      void $.http
        .fetch(`http://127.0.0.1:${h.port}/hint`, {
          method: 'POST',
          headers: { 'X-Texview-Token': h.token, 'Content-Type': 'application/json' },
          body: JSON.stringify({ file }),
          timeoutMs: 5000,
        })
        .catch(() => {})
    }
    return result
  }).catch(($, e, next) => next(e))

  on('session.end', async ($, e, next) => {
    await Promise.all([...helpers.values()].map((h) => stop($, h)))
    return next(e)
  })
}
