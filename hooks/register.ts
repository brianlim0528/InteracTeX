import type { EngineInterface, Register } from 'claude-code'

// InteracTeX mod: `/interactex <file.tex>` (or Claude, through the open tool)
// starts the Go helper for that file and opens its viewer in the desktop
// app's Browser pane, or answers a link for any browser where there is no
// pane; `/interactex stop` (or the stop tool) ends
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
  // Who opened it, which says how it ends: 'you' (/interactex) and 'claude'
  // (the person asked Claude) close after idleMinutes with no viewer window
  // open; 'auto' (Claude by itself, under the autoOpen setting) after
  // autoIdleMinutes. Both are settings; 0 means never.
  origin: Origin
  started: number
  idledOut?: number // set when the helper closed itself for idleness (minutes)
}

const ENGINES = ['pdflatex', 'xelatex', 'lualatex']
type Origin = 'you' | 'claude' | 'auto'
// How long a viewer stays with no window showing it (the idleMinutes and
// autoIdleMinutes settings, read in register).
let idleMinutes = 180
let autoIdleMinutes = 10
const idleFor = (origin: Origin) => (origin === 'auto' ? autoIdleMinutes : idleMinutes)

// Viewers that closed themselves for idleness since the list tool last ran:
// it shows each once.
const closed: Helper[] = []

const NAME = 'interactex' // the plugin, command and binary name
const DISPLAY = 'InteracTeX'
// The autoOpen setting's value that lets Claude open a viewer on its own.
const AUTO_ON = 'when I work on a LaTeX document'
const USAGE = `Usage: /${NAME} <file.tex> to open the live PDF viewer, /${NAME} stop to close it (/${NAME} stop force also drops unapplied edits).`
const START_TIMEOUT_MS = 20000
const STOP_WAIT_MS = 3000

// One helper per resolved main file, keyed by its normalised path.
const helpers = new Map<string, Helper>()
// The file a user typed (normalised) -> the resolved main it led to.
const aliases = new Map<string, string>()
// Starts in flight, by typed file, so a quick second /interactex waits for it.
const pending = new Map<string, Promise<Ensured>>()
// from: the document a reused automatic viewer showed before.
type Ensured = { h: Helper; isReused: boolean; from?: string }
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
  unsupported = SHIPPED.includes(target) ? '' : `${DISPLAY} has no binary for ${goos}/${goarch} yet.`
  return joinPath(joinPath($.plugin.root, 'bin'), `${NAME}-${target}${goos === 'windows' ? '.exe' : ''}`)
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
  if (h.idledOut !== undefined) closed.push(h)
}

// switched follows the viewer's folder button: the helper prints
// {"switched":true,"main":...,"root":...} when the user opens another main
// file, and the helper is re-keyed under it.
function switched(h: Helper, line: string): void {
  let info: { switched?: boolean; main?: string; root?: string; exit?: string; minutes?: number }
  try {
    info = JSON.parse(line)
  } catch {
    return
  }
  // {"exit":"idle"}: the helper closes itself, no window having shown it.
  if (info.exit === 'idle') {
    h.idledOut = Number(info.minutes) || idleFor(h.origin)
    return
  }
  if (!info.switched || !info.main) return
  rekey(h, info.main, info.root)
}

// rekey files a helper under the main file it now shows.
function rekey(h: Helper, main: string, root?: string): void {
  if (helpers.get(norm(h.main)) === h) helpers.delete(norm(h.main))
  h.main = main
  h.root = norm(root || dirname(main))
  const other = helpers.get(norm(h.main))
  if (!other?.isAlive) helpers.set(norm(h.main), h)
}

async function start($: $, main: string, engine: string, origin: Origin): Promise<Helper> {
  if (!binary) binary = await pickBinary($)
  if (unsupported) throw new Error(unsupported)
  if (!(await $.fs.exists(binary))) {
    throw new Error(`the helper binary is missing: ${binary}`)
  }
  const { token: child } = await $.process.open({
    argv: [binary, '--main', main, '--engine', engine, '--idle-exit', String(idleFor(origin))],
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
    origin,
    started: Date.now(),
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
async function ensure($: $, typed: string, engine: string, origin: Origin): Promise<Ensured> {
  const typedKey = norm(typed)
  const known = helpers.get(aliases.get(typedKey) ?? typedKey)
  if (known?.isAlive) {
    await adopt($, known, origin)
    return { h: known, isReused: true }
  }
  const inFlight = pending.get(typedKey)
  if (inFlight) return inFlight
  // An automatic viewer nobody is watching takes the new document instead
  // of a second helper starting.
  if (origin === 'auto') {
    const spare = await spareAuto($)
    if (spare) {
      const from = spare.main
      const d = await helperPost($, spare, '/switch', { main: typed })
      if (typeof d?.main === 'string') {
        rekey(spare, d.main)
        aliases.set(typedKey, norm(d.main))
        return { h: spare, isReused: true, from }
      }
    }
  }
  const p = (async () => {
    const fresh = await start($, typed, engine, origin)
    const key = norm(fresh.main)
    aliases.set(typedKey, key)
    const existing = helpers.get(key)
    if (existing?.isAlive) {
      // Same project already running (reached via another file): keep it.
      await stop($, fresh)
      await adopt($, existing, origin)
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

// spareAuto finds a running automatic viewer with no window open and no
// unapplied edits, to show another document.
async function spareAuto($: $): Promise<Helper | undefined> {
  for (const h of helpers.values()) {
    if (!h.isAlive || h.origin !== 'auto') continue
    const st = await helperGet($, h, '/status')
    if (st && Number(st.pages) === 0 && Number(st.unapplied) === 0) return h
  }
  return undefined
}

// adopt: a viewer Claude opened by itself that the person now asks for
// (the command, or asking Claude) becomes theirs and no longer idles out.
async function adopt($: $, h: Helper, origin: Origin): Promise<void> {
  if (h.origin !== 'auto' || origin === 'auto') return
  h.origin = origin
  await helperPost($, h, '/idle', { minutes: idleFor(origin) })
}

// helperPost calls one of the helper's own routes (signed with its token).
async function helperPost($: $, h: Helper, route: string, body: unknown = {}): Promise<Record<string, unknown> | undefined> {
  try {
    const r = await $.http.fetch(`http://127.0.0.1:${h.port}${route}`, {
      method: 'POST',
      headers: { 'X-Texview-Token': h.token, 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      timeoutMs: 5000,
    })
    return r.ok ? (JSON.parse(r.text) as Record<string, unknown>) : undefined
  } catch {
    return undefined
  }
}


type Where = 'pane' | 'browser'

// view starts (or reuses) the viewer for a file and shows it: in the
// desktop app's Browser pane, or in the system's default browser; where there
// is no pane (a terminal) it answers a link for any browser. It answers
// what to tell the person.
async function view($: $, typed: string, engine: string, origin: Origin, where: Where = 'pane'): Promise<{ text: string; url?: string }> {
  const { h, isReused, from } = await ensure($, typed, engine, origin)
  // A reused automatic viewer names both documents by folder and file, as
  // they are often both main.tex.
  const short = (p: string) => `${basename(dirname(p))}${isWindows ? '\\' : '/'}${basename(p)}`
  const name = from ? short(h.main) : basename(h.main)
  const verb = isReused && !from ? 'reopened' : 'showing'
  const reuse = from ? ` (reusing the unwatched viewer that showed ${short(from)})` : ''
  if (where === 'pane' && (await openViewer($, h.url))) {
    return {
      text: `${DISPLAY}: ${verb} ${name} in the Browser pane${reuse}. If it is hidden, press Ctrl+Shift+B (Cmd+Shift+B on a Mac). ` +
        `/${NAME} stop closes it.`,
    }
  }
  // No pane here (a terminal): hand out a link, and open a browser only when asked.
  const opened = where === 'browser' ? await helperPost($, h, '/browser') : undefined
  if (typeof opened?.url === 'string') {
    return { text: `${DISPLAY}: ${verb} ${name} in your default browser${reuse}. /${NAME} stop closes it.`, url: opened.url }
  }
  return {
    text: `${DISPLAY}: the viewer for ${name} is running. Open this link in any browser (it works until the viewer stops): ${h.url}`,
    url: h.url,
  }
}

// stopViewers stops the viewer for one main file (or a file it includes), or
// all of them; it answers what to tell the person.
async function stopViewers($: $, file?: string, careful = false, byPerson = false): Promise<string> {
  let all = [...helpers.values()].filter((h) => h.isAlive)
  if (file) {
    const key = norm(file)
    all = all.filter((h) => norm(h.main) === key || key.startsWith(h.root + '/') || basename(h.main).toLowerCase() === basename(file).toLowerCase())
  }
  if (all.length === 0) return `${DISPLAY}: no viewer${file ? ` for ${file}` : ''} is running.`
  // careful (Claude's stop without force): a viewer whose window holds
  // unapplied edits stays open, and its Apply buttons flash.
  const kept: Helper[] = []
  if (careful) {
    for (const h of all) {
      const st = await helperGet($, h, '/status')
      if (Number(st?.unapplied) > 0) {
        kept.push(h)
        await helperPost($, h, '/flash-apply')
      }
    }
    all = all.filter((h) => !kept.includes(h))
  }
  await Promise.all(all.map((h) => stop($, h)))
  const parts: string[] = []
  if (all.length) parts.push(`stopped ${all.length === 1 ? `the viewer for ${basename(all[0]!.main)}` : `${all.length} viewers`}`)
  if (kept.length) {
    const names = kept.map((h) => basename(h.main)).join(', ')
    parts.push(byPerson
      ? `left ${names} open: it has unapplied edits (its Apply button is flashing). Apply or discard them, or run /${NAME} stop force to close it anyway and lose them`
      : `left ${names} open: the person has unapplied edits there (its Apply button is flashing). ` +
        'Ask them to apply or discard them; call stop again with force: true only if they say to drop them')
  }
  return `${DISPLAY}: ${parts.join('; ')}.`
}

// helperGet reads one of the helper's own routes.
async function helperGet($: $, h: Helper, route: string): Promise<Record<string, unknown> | undefined> {
  try {
    const r = await $.http.fetch(`http://127.0.0.1:${h.port}${route}`, {
      method: 'GET',
      headers: { 'X-Texview-Token': h.token },
      timeoutMs: 5000,
    })
    return r.ok ? (JSON.parse(r.text) as Record<string, unknown>) : undefined
  } catch {
    return undefined
  }
}

const WHO: Record<Origin, string> = {
  you: 'opened by the person (/interactex)',
  claude: 'opened by Claude at the person\'s request',
  auto: 'opened by Claude on its own',
}
const ends = (origin: Origin) =>
  idleFor(origin) > 0 ? `closes after ${idleFor(origin)} minutes with no window showing it` : 'stays until stopped'

// listViewers describes every running viewer, for the list tool.
async function listViewers($: $): Promise<string> {
  // Viewers that closed themselves since the last list: shown this once.
  const gone = closed.splice(0).map((h) =>
    `- ${h.main}: ${WHO[h.origin]}; CLOSED: no window showed it for ${h.idledOut} minutes (killed for idleness).`)
  const goneText = gone.length ? `\nClosed since the last list (shown once):\n${gone.join('\n')}` : ''
  const live = [...helpers.values()].filter((h) => h.isAlive)
  if (!live.length) return `${DISPLAY}: no viewer is running.${goneText}`
  const lines = await Promise.all(live.map(async (h) => {
    const st = await helperGet($, h, '/status')
    const main = typeof st?.main === 'string' ? st.main : h.main
    const min = (ms: number) => `${Math.max(0, Math.round(ms / 60000))} min`
    let state = 'state unknown'
    if (st) {
      const pages = Number(st.pages)
      state = pages > 0
        ? `${pages} window${pages === 1 ? '' : 's'} open${Number(st.unapplied) > 0 ? `, unapplied edits in ${st.unapplied}` : ''}`
        : `no window open for ${min(Number(st.idleSeconds) * 1000)}`
    }
    return `- ${main}: ${WHO[h.origin]}, ${ends(h.origin)}; running ${min(Date.now() - h.started)}; ${state}.`
  }))
  return `${DISPLAY} viewers running:\n${lines.join('\n')}${goneText}`
}

function running(): string {
  const live = [...helpers.values()].filter((h) => h.isAlive)
  return live.length ? `Viewers running: ${live.map((h) => h.main).join(', ')}.` : 'No viewer is running.'
}

// resolveTex turns a typed or model-given path into an existing .tex file,
// or answers why not. (At the top level: the engine follows $ only into
// functions declared here.)
async function resolveTex($: $, arg: string): Promise<{ main?: string; error?: string }> {
  if (binary === undefined) binary = await pickBinary($) // sets isWindows
  if (unsupported) return { error: unsupported }
  if (!/\.tex$/i.test(arg)) return { error: `${DISPLAY}: expected a .tex file. ${USAGE}` }
  const main = isAbs(arg) ? arg : joinPath(await $.session.cwd(), arg)
  if (!(await $.fs.exists(main))) return { error: `${DISPLAY}: File not found: ${main}` }
  return { main }
}

export const register: Register = (on, options) => {
  const configured = String(options.engine ?? 'pdflatex').trim().toLowerCase()
  const engine = ENGINES.includes(configured) ? configured : 'pdflatex'
  const autoOpen = String(options.autoOpen ?? '') === AUTO_ON
  const minutes = (v: unknown, d: number) => (typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : d)
  idleMinutes = minutes(options.idleMinutes, 180)
  autoIdleMinutes = minutes(options.autoIdleMinutes, 10)

  on('session.start', async ($, e, next) => {
    // Tools, so Claude can open and close viewers without the person typing
    // the command. When to open one on its own follows the autoOpen setting.
    const when = autoOpen
      ? 'The person turned on automatic opening: call it on your own (with reason "auto") as soon as you start working on a LaTeX document with them ' +
        '(editing or writing its .tex files), unless a viewer for that document is already open. When the person asks for it, use reason "asked".'
      : 'Call it when the person asks to see, preview or render the PDF of a .tex document, or to edit it interactively; ' +
        'do not open it on your own just because a .tex file is being edited.'
    await $.tool.register({
      name: 'open',
      title: 'Open InteracTeX viewer',
      description:
        `Opens ${DISPLAY}, a live PDF viewer for a LaTeX document: it compiles the document on every save, highlights what changed, ` +
        'and lets the person double-click the PDF to edit the source. Pass the main .tex file (the one with \\documentclass); ' +
        'a chapter file with a "% !TEX root" line works too. In the desktop app it opens in the Browser pane; where there is none (a terminal) it answers ' +
        'a link to give the person (it works in any browser while the viewer runs), and where="browser" opens it in the system\'s default browser. Calling it again for an open document just shows it again. ' +
        when,
      whenToUse: autoOpen
        ? 'When you start working on a LaTeX (.tex) document, or the person asks to see its PDF.'
        : 'When the person asks to see/preview the PDF of a .tex file or to edit LaTeX interactively.',
      searchHint: 'latex tex pdf preview viewer interactex',
      isDeferred: false,
      inputSchema: {
        type: 'object',
        properties: {
          file: { type: 'string', description: 'The main .tex file, absolute or relative to the working directory.' },
          reason: {
            type: 'string',
            enum: ['asked', 'auto'],
            description: 'asked (default): the person asked for the viewer. auto: you open it on your own (automatic opening is on); it closes sooner when no window shows it, and an unwatched automatic viewer is reused for the next document instead of starting another.',
          },
          where: {
            type: 'string',
            enum: ['pane', 'browser'],
            description: 'pane (default): the desktop app\'s Browser pane, or a link for any browser where there is none. browser: the system\'s default browser (Chrome, Edge, Safari...).',
          },
        },
        required: ['file'],
      },
    })
    await $.tool.register({
      name: 'stop',
      title: 'Stop InteracTeX viewer',
      description:
        `Closes ${DISPLAY} viewers: the one for the given .tex file, or all of them when no file is given. ` +
        'Call it when the person asks to close or stop the PDF viewer, or is done with the document. ' +
        'A viewer whose window holds edits the person has not applied stays open (its Apply button flashes) unless force is true.',
      searchHint: 'latex pdf viewer close stop interactex',
      isDeferred: false,
      inputSchema: {
        type: 'object',
        properties: {
          file: { type: 'string', description: 'The main .tex file whose viewer to close; leave out to close all.' },
          force: { type: 'boolean', description: 'Close even a viewer where the person has unapplied edits (they are lost). Only when the person said to drop them.' },
        },
      },
    })
    await $.tool.register({
      name: 'list',
      title: 'List InteracTeX viewers',
      description:
        `Lists the running ${DISPLAY} viewers: each one's main .tex file, who opened it (the person, Claude at their request, or ` +
        'Claude on its own) and so how it will end, how long it has run, how many windows show it and whether any hold unapplied edits.',
      searchHint: 'latex pdf viewer list running interactex',
      isReadOnly: true,
      isDeferred: false,
      inputSchema: { type: 'object', properties: {} },
    })
    // The command last: if the engine refuses its name, the tools above are
    // still there (a refusal throws, and would skip whatever came after).
    try {
      await $.command.register({
        name: 'interactex',
        description: `${DISPLAY}: live PDF preview of a LaTeX file, with change highlights and click-to-edit`,
        argumentHint: '<file.tex> | stop [force]',
      })
    } catch (err) {
      $.ui.log(`${DISPLAY}: the /interactex command is not available: ${(err as Error).message}`)
    }
    return next(e)
  })

  on('tool.run', { tool: 'mcp__interactex__list' }, async ($) => {
    const text = await listViewers($)
    return { result: text }
  })

  on('command.run', { command: 'interactex' }, async ($, e) => {
    const arg = unquote(e.args)
    if (!arg) return { text: `${USAGE} ${running()}` }
    // A viewer with unapplied edits in a window stays open unless forced.
    if (arg === 'stop') return { text: await stopViewers($, undefined, true, true) }
    if (arg === 'stop force') return { text: await stopViewers($) }
    const { main, error } = await resolveTex($, arg)
    if (!main) return { text: error! }
    try {
      return await view($, main, engine, 'you')
    } catch (err) {
      return { text: `${DISPLAY}: could not start the viewer: ${(err as Error).message}` }
    }
  })

  on('tool.run', { tool: 'mcp__interactex__open' }, async ($, e) => {
    const args = e as unknown as { file?: unknown; where?: unknown; reason?: unknown }
    const file = typeof args.file === 'string' ? unquote(args.file) : ''
    if (!file) return { deny: 'Give the main .tex file to open.' }
    const { main, error } = await resolveTex($, file)
    if (!main) return { deny: error! }
    try {
      const origin: Origin = args.reason === 'auto' ? 'auto' : 'claude'
      const r = await view($, main, engine, origin, args.where === 'browser' ? 'browser' : 'pane')
      const text = r.url && !/default browser/.test(r.text)
        ? `${r.text}\nTell the person this link; it works in any browser while the viewer runs.`
        : r.text
      return { result: text }
    } catch (err) {
      return { deny: `${DISPLAY}: could not start the viewer: ${(err as Error).message}` }
    }
  })

  on('tool.run', { tool: 'mcp__interactex__stop' }, async ($, e) => {
    const args = e as unknown as { file?: unknown; force?: unknown }
    const file = typeof args.file === 'string' && args.file ? unquote(args.file) : undefined
    const text = await stopViewers($, file, args.force !== true)
    return { result: text }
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
    // The session is ending and cannot be held up; say where unapplied edits
    // are left (the viewer windows keep them, marked, until closed).
    for (const h of helpers.values()) {
      const st = h.isAlive ? await helperGet($, h, '/status') : undefined
      if (Number(st?.unapplied) > 0) {
        $.ui.log(`${DISPLAY}: ${basename(h.main)} had unapplied edits in its viewer window. They are still in that window: copy them before closing it.`)
      }
    }
    await Promise.all([...helpers.values()].map((h) => stop($, h)))
    return next(e)
  })
}
