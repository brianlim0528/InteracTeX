import type { EngineInterface, Register } from 'claude-code'

// texview mod: `/texview <file.tex>` starts the Go helper for that file and
// opens its viewer in the desktop app's Browser pane; `/texview stop` ends
// the helpers. Edits Claude makes to .tex/.bib files are reported to the
// helper (/hint) so their highlights are tinted "Claude".

type $ = EngineInterface

type Helper = {
  main: string // absolute path of the main .tex file
  root: string // its directory, normalised (for matching edited files)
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

// One helper per main file, keyed by its normalised absolute path.
const helpers = new Map<string, Helper>()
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

async function pickBinary($: $): Promise<string> {
  const info = await $.session.info()
  const platform = info.platform ?? 'unknown'
  isWindows = platform === 'windows'
  let name = 'texview-linux-amd64'
  if (platform === 'windows') name = 'texview-windows-amd64.exe'
  else if (platform === 'macos') {
    let arch = 'amd64'
    try {
      const { stdout } = await $.process.run(['uname', '-m'])
      if (stdout.trim() === 'arm64') arch = 'arm64'
    } catch {
      // keep amd64 (runs under Rosetta)
    }
    name = `texview-darwin-${arch}`
  }
  return joinPath(joinPath($.plugin.root, 'bin'), name)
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
  try {
    for (;;) {
      const piece = await $.process.read({ token: h.child })
      if ('exit' in piece) break
    }
  } catch {
    // token ended
  }
  h.isAlive = false
  if (helpers.get(norm(h.main)) === h) helpers.delete(norm(h.main))
}

async function start($: $, main: string, engine: string): Promise<Helper> {
  if (!binary) binary = await pickBinary($)
  if (!(await $.fs.exists(binary))) {
    throw new Error(`the helper binary is missing: ${binary}`)
  }
  const { token: child } = await $.process.open({
    argv: [binary, '--main', main, '--engine', engine],
    cwd: dirname(main),
  })
  const timeout = $.clock.sleep(START_TIMEOUT_MS).then(() => ({ line: undefined, err: 'timed out waiting for the helper to start' }))
  const first = await Promise.race([readFirstLine($, child), timeout])
  if (!first.line) {
    await $.process.close({ token: child }).catch(() => {})
    throw new Error(first.err.trim() || 'the helper did not start')
  }
  const info = JSON.parse(first.line) as { url: string; token: string; port: number }
  const h: Helper = {
    main,
    root: norm(dirname(main)),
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
  helpers.delete(norm(h.main))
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

async function view($: $, main: string, engine: string) {
  const key = norm(main)
  let h = helpers.get(key)
  const isReused = !!h && h.isAlive
  if (!h || !h.isAlive) {
    h = await start($, main, engine)
    helpers.set(key, h)
  }
  const name = basename(main)
  if (await openViewer($, h.url)) {
    return {
      text: `texview: ${isReused ? 'reopened' : 'showing'} ${name} in the Browser pane. ` +
        'If it is hidden, press Ctrl+Shift+B (Cmd+Shift+B on a Mac). /texview stop closes it.',
    }
  }
  return {
    text: `texview: the viewer for ${name} is running, but the Browser pane could not be opened automatically.`,
    context: [
      `The texview viewer for ${main} is running. Open it for the user in the built-in Browser pane ` +
        `by calling mcp__Claude_Browser__preview_start with url "${h.url}". ` +
        'If that tool is not available, tell the user to open that link in the Browser pane themselves.',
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
