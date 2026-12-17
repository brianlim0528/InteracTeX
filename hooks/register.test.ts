import { expect, mock, test } from 'claude-code/testing'
import type { TestBody } from 'claude-code/testing'

type Engine = Parameters<TestBody>[0]
type OnFn = Parameters<TestBody>[1]

// Stand-ins for the engine beneath the mod: a fake helper child whose first
// read is its JSON line and whose next read waits until stdin is closed.
// resolveMain plays the helper's % !TEX root resolution; badOutput makes the
// first line unparsable.
function fakeEngine(
  on: OnFn,
  files: string[],
  resolveMain = (m: string) => m,
  badOutput = false,
  host = { platform: 'linux', machine: 'x86_64' },
  noPane = false, // no Browser pane (a terminal)
) {
  const opened: string[][] = []
  const ended: string[] = []
  const closed: string[] = []
  const previews: string[] = []
  const waiting = new Map<string, () => void>()
  const reads = new Map<string, number>()
  mock.clock(on)

  on('session.info', () => ({ value: { platform: host.platform } as never }))
  on('session.machine', () => ({ value: { sysname: 'Linux', release: '6', machine: host.machine, packageManagers: [], runtimes: [] } }))
  on('session.cwd', () => ({ value: '/work/my paper' }))
  on('command.register', () => ({ value: { command: 'interactex' } as never }))
  on('session.start', (_, e) => ({ cwd: e.cwd }))
  on('fs.exists', (_, e) => {
    const p = e.path.replace(/\\/g, '/')
    return { value: p.endsWith('/bin/interactex-linux-amd64') || files.some((f) => p.endsWith(f)) }
  })
  on('process.open', (_, e) => {
    opened.push([...e.argv])
    return { value: { pid: opened.length } }
  })
  on('process.read', async (_, e) => {
    const t = String(e.token)
    const i = reads.get(t) ?? 0
    reads.set(t, i + 1)
    if (i === 0) {
      const k = reads.size
      const main = resolveMain(opened[k - 1]![2]!)
      const root = main.slice(0, main.lastIndexOf('/'))
      const text = badOutput
        ? 'panic: something broke\n'
        : JSON.stringify({ url: `http://127.0.0.1:4000${k}/open?t=tok`, token: 'tok', port: 40000 + k, main, root }) + '\n'
      return { value: { stream: 'stdout', text } as never }
    }
    await new Promise<void>((resolve) => waiting.set(t, resolve))
    return { value: { exit: { code: 0, signal: null } } as never }
  })
  on('process.end', (_, e) => {
    ended.push(String(e.token))
    waiting.get(String(e.token))?.()
    return { value: undefined as never }
  })
  on('process.close', (_, e) => {
    closed.push(String(e.token))
    waiting.get(String(e.token))?.()
    return { value: undefined as never }
  })
  on('tool.register', (_, e) => ({ value: { tool: `mcp__interactex__${e.name}` } as never }))
  on('tool.call', (_, e, next) => {
    if (String(e.tool).startsWith('mcp__interactex__')) return next(e) // the plugin's own tools
    if (String(e.tool) !== 'mcp__Claude_Browser__preview_start') return { result: 'ok' } as never // e.g. an Edit
    if (noPane) return { deny: 'No such tool available: mcp__Claude_Browser__preview_start' } as never
    previews.push(String((e as { url?: string }).url))
    return { result: [{ type: 'text', text: '{"tabId":"seed","navOk":true}' }] as never }
  })
  return { opened, ended, closed, previews }
}

async function run($: Engine, args: string) {
  return $.command.run({ command: 'interactex', args } as never)
}

test('no argument prints usage', async ($, on) => {
  fakeEngine(on, [])
  await $.session.start({ cwd: '/work/my paper', surface: 'desktop', isInteractive: true })
  const r = await run($, '')
  expect(r.text).toContain('Usage')
})

test('a missing file is reported', async ($, on) => {
  const f = fakeEngine(on, [])
  await $.session.start({ cwd: '/work/my paper', surface: 'desktop', isInteractive: true })
  const r = await run($, 'missing.tex')
  expect(r.text).toContain('File not found')
  expect(f.opened.length).toBe(0)
})

test('starts the helper, reuses it, and stops it', { options: { engine: 'XeLaTeX' } }, async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex'])
  await $.session.start({ cwd: '/work/my paper', surface: 'desktop', isInteractive: true })

  const r1 = await run($, 'main.tex')
  expect(r1.text).toContain('main.tex')
  expect(f.opened.length).toBe(1)
  const argv = f.opened[0]!
  expect(argv[0]!.endsWith('/bin/interactex-linux-amd64')).toBe(true)
  expect(argv.slice(1)).toEqual(['--main', '/work/my paper/main.tex', '--engine', 'pdflatex', '--idle-exit', '180'])
  expect(f.previews).toEqual(['http://127.0.0.1:40001/open?t=tok'])

  // Same file again: no new process, same URL reopened.
  const r2 = await run($, '"main.tex"')
  expect(r2.text).toContain('reopened')
  expect(f.opened.length).toBe(1)
  expect(f.previews).toEqual(['http://127.0.0.1:40001/open?t=tok', 'http://127.0.0.1:40001/open?t=tok'])

  // Stop closes stdin first; the helper exits by itself, so no kill.
  const r3 = await run($, 'stop')
  expect(r3.text).toContain('stopped')
  expect(f.ended.length).toBe(1)
  expect(f.closed).toEqual([])
  expect((await run($, 'stop')).text).toContain('no viewer')
})

test('engine option is passed lowercase', { options: { engine: 'lualatex' } }, async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex'])
  await $.session.start({ cwd: '/work/my paper', surface: 'desktop', isInteractive: true })
  await run($, 'main.tex')
  expect(f.opened[0]!.slice(-4, -2)).toEqual(['--engine', 'lualatex'])
})

test('an Edit to a .tex file under the project sends a hint', async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex'])
  const hints: { url: string; body?: unknown; token?: string }[] = []
  on('http.fetch', (_, e) => {
    const headers = (e.init?.headers ?? {}) as Record<string, string>
    hints.push({ url: e.url, body: e.init?.body, token: headers['X-Texview-Token'] })
    return { value: { status: 204, ok: true, headers: {}, text: '' } as never }
  })
  await $.session.start({ cwd: '/work/my paper', surface: 'desktop', isInteractive: true })
  await run($, 'main.tex')
  await $.tool.call({ tool: 'Edit', file_path: '/work/my paper/chap/intro.tex', old_string: 'a', new_string: 'b' } as never)
  await $.tool.call({ tool: 'Edit', file_path: '/elsewhere/x.tex', old_string: 'a', new_string: 'b' } as never)
  await $.tool.call({ tool: 'Edit', file_path: '/work/my paper/notes.txt', old_string: 'a', new_string: 'b' } as never)
  expect(hints.length).toBe(1)
  expect(hints[0]!.url).toBe('http://127.0.0.1:40001/hint')
  expect(hints[0]!.token).toBe('tok')
  expect(JSON.parse(String(hints[0]!.body))).toEqual({ file: '/work/my paper/chap/intro.tex' })
  expect(f.opened.length).toBe(1)
})

const START = { cwd: '/work/my paper', surface: 'desktop', isInteractive: true } as const
const toMain = (m: string) => (m.endsWith('/chap/intro.tex') ? '/work/my paper/main.tex' : m)

test('a chapter file with TEX root shares the main file helper and gets hints', async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex', '/work/my paper/chap/intro.tex'], toMain)
  const hints: string[] = []
  on('http.fetch', (_, e) => {
    hints.push(e.url)
    return { value: { status: 204, ok: true, headers: {}, text: '' } as never }
  })
  await $.session.start(START)
  await run($, 'chap/intro.tex')
  expect(f.opened.length).toBe(1)

  // An edit to main.tex (the resolved root's file) is hinted.
  await $.tool.call({ tool: 'Edit', file_path: '/work/my paper/main.tex', old_string: 'a', new_string: 'b' } as never)
  expect(hints).toEqual(['http://127.0.0.1:40001/hint'])

  // The main file itself, and the chapter again, reuse the same helper.
  expect((await run($, 'main.tex')).text).toContain('reopened')
  expect((await run($, 'chap/intro.tex')).text).toContain('reopened')
  expect(f.opened.length).toBe(1)
  expect(f.previews.length).toBe(3)
})

test('main first, then its chapter: the duplicate helper is stopped', async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex', '/work/my paper/chap/intro.tex'], toMain)
  await $.session.start(START)
  await run($, 'main.tex')
  const r = await run($, 'chap/intro.tex')
  expect(r.text).toContain('reopened')
  expect(f.opened.length).toBe(2) // the second start found an existing project
  expect(f.ended.length).toBe(1) // and was closed again
  expect(f.previews).toEqual(['http://127.0.0.1:40001/open?t=tok', 'http://127.0.0.1:40001/open?t=tok'])
  await run($, 'stop')
  expect(f.ended.length).toBe(2)
})

test('two quick /interactex calls start one helper', async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex'])
  await $.session.start(START)
  await Promise.all([run($, 'main.tex'), run($, 'main.tex')])
  expect(f.opened.length).toBe(1)
})

test('unparsable helper output closes the child', async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex'], undefined, true)
  await $.session.start(START)
  const r = await run($, 'main.tex')
  expect(r.text).toContain('could not start')
  expect(f.closed.length).toBe(1)
})

test('a machine with no shipped binary gets a clear message', async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex'], undefined, false, { platform: 'linux', machine: 'aarch64' })
  await $.session.start(START)
  const r = await run($, 'main.tex')
  expect(r.text).toContain('InteracTeX has no binary for linux/arm64 yet')
  expect(f.opened.length).toBe(0)
  // stop still works (nothing is running)
  expect((await run($, 'stop')).text).toContain('no viewer')
})

test('Apple silicon picks the darwin-arm64 binary', async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex', '/bin/interactex-darwin-arm64'], undefined, false, { platform: 'macos', machine: 'arm64' })
  await $.session.start(START)
  await run($, 'main.tex')
  expect(f.opened.length).toBe(1)
  expect(f.opened[0]![0]!.endsWith('/bin/interactex-darwin-arm64')).toBe(true)
})

test('a start timeout closes the child', async ($, on) => {
  const clock = mock.clock(on)
  const closed: string[] = []
  let failRead: ((err: Error) => void) | undefined
  on('session.info', () => ({ value: { platform: 'linux' } as never }))
  on('session.machine', () => ({ value: { sysname: 'Linux', release: '6', machine: 'x86_64', packageManagers: [], runtimes: [] } }))
  on('session.cwd', () => ({ value: '/work/my paper' }))
  on('command.register', () => ({ value: { command: 'interactex' } as never }))
  on('session.start', (_, e) => ({ cwd: e.cwd }))
  on('fs.exists', () => ({ value: true }))
  on('tool.register', (_, e) => ({ value: { tool: `mcp__interactex__${e.name}` } as never }))
  on('process.open', () => ({ value: { pid: 1 } }))
  // The helper never prints; its pending read fails once it is closed.
  on('process.read', () => new Promise<never>((_, reject) => { failRead = reject }))
  on('process.close', (_, e) => {
    closed.push(String(e.token))
    failRead?.(new Error('process closed'))
    return { value: undefined as never }
  })
  // (The losing read then rejects; the mod catches it. The test sandbox does
  // not surface unhandled rejections, so this checks the timeout path only.)
  await $.session.start(START)
  const pending = run($, 'main.tex')
  await clock.advance(20000)
  const r = await pending
  expect(r.text).toContain('timed out')
  expect(closed.length).toBe(1)
  await clock.settle()
  await new Promise((resolve) => setTimeout(resolve, 10))
})

const TOOL_OPEN = 'mcp__interactex__open'
const TOOL_STOP = 'mcp__interactex__stop'

test('Claude opens and stops a viewer with the tools', async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex'])
  await $.session.start(START)
  const r = await $.tool.call({ tool: TOOL_OPEN, file: 'main.tex' } as never)
  expect(JSON.stringify(r)).toContain('showing main.tex in the Browser pane')
  expect(f.opened.length).toBe(1)
  expect(f.previews).toEqual(['http://127.0.0.1:40001/open?t=tok'])
  const s = await $.tool.call({ tool: TOOL_STOP, file: '/work/my paper/main.tex' } as never)
  expect(JSON.stringify(s)).toContain('stopped the viewer for main.tex')
  expect(f.ended.length).toBe(1)
})

test('the open tool refuses a file that is not .tex or is missing', async ($, on) => {
  const f = fakeEngine(on, [])
  await $.session.start(START)
  expect(JSON.stringify(await $.tool.call({ tool: TOOL_OPEN, file: 'notes.txt' } as never))).toContain('expected a .tex file')
  expect(JSON.stringify(await $.tool.call({ tool: TOOL_OPEN, file: 'gone.tex' } as never))).toContain('File not found')
  expect(f.opened.length).toBe(0)
})

test('two documents get two viewers; stop without a file closes both', async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex', '/work/thesis/thesis.tex'])
  await $.session.start(START)
  await run($, 'main.tex')
  await run($, '/work/thesis/thesis.tex')
  expect(f.opened.length).toBe(2)
  const s = await $.tool.call({ tool: TOOL_STOP } as never)
  expect(JSON.stringify(s)).toContain('stopped 2 viewers')
})

test('with no Browser pane (a terminal) it hands out the viewer link', async ($, on) => {
  const f = fakeEngine(on, ['/work/my paper/main.tex'], undefined, false, undefined, true)
  const posts: string[] = []
  on('http.fetch', (_, e) => {
    posts.push(e.url)
    const text = '{}'
    return { value: { status: 200, ok: true, headers: {}, text } as never }
  })
  await $.session.start({ cwd: '/work/my paper', surface: 'terminal', isInteractive: true })
  const r = await run($, 'main.tex')
  expect(r.text).toContain('Open this link in any browser')
  expect(r.text).toContain('http://127.0.0.1:40001/open?t=tok') // the viewer's own, reusable link
  expect(posts).toEqual([]) // no browser launched unasked
  expect(f.previews).toEqual([])
})

test('where=browser opens the default browser through the helper', async ($, on) => {
  fakeEngine(on, ['/work/my paper/main.tex'])
  const posts: string[] = []
  on('http.fetch', (_, e) => {
    posts.push(e.url)
    return { value: { status: 200, ok: true, headers: {}, text: JSON.stringify({ url: 'http://127.0.0.1:40001/open?t=b' }) } as never }
  })
  await $.session.start(START)
  const r = await $.tool.call({ tool: TOOL_OPEN, file: 'main.tex', where: 'browser' } as never)
  expect(JSON.stringify(r)).toContain('in your default browser')
  expect(posts).toEqual(['http://127.0.0.1:40001/browser'])
})

