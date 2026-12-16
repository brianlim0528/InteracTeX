import { expect, mock, test } from 'claude-code/testing'
import type { TestBody } from 'claude-code/testing'

type Engine = Parameters<TestBody>[0]
type OnFn = Parameters<TestBody>[1]

// Stand-ins for the engine beneath the mod: a fake helper child whose first
// read is its JSON line and whose next read waits until stdin is closed.
function fakeEngine(on: OnFn, files: string[]) {
  const opened: string[][] = []
  const ended: string[] = []
  const closed: string[] = []
  const previews: string[] = []
  const waiting = new Map<string, () => void>()
  const reads = new Map<string, number>()
  mock.clock(on)

  on('session.info', () => ({ value: { platform: 'linux' } as never }))
  on('session.cwd', () => ({ value: '/work/my paper' }))
  on('command.register', () => ({ value: { command: 'texview' } as never }))
  on('session.start', (_, e) => ({ cwd: e.cwd }))
  on('fs.exists', (_, e) => {
    const p = e.path.replace(/\\/g, '/')
    return { value: p.endsWith('/bin/texview-linux-amd64') || files.some((f) => p.endsWith(f)) }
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
      return { value: { stream: 'stdout', text: `{"url":"http://127.0.0.1:4000${k}/open?t=tok","token":"tok","port":4000${k}}\n` } as never }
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
  on('tool.call', (_, e) => {
    previews.push(String((e as { url?: string }).url))
    return { result: [{ type: 'text', text: '{"tabId":"seed","navOk":true}' }] as never }
  })
  return { opened, ended, closed, previews }
}

async function run($: Engine, args: string) {
  return $.command.run({ command: 'texview', args } as never)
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
  expect(argv[0]!.endsWith('/bin/texview-linux-amd64')).toBe(true)
  expect(argv.slice(1)).toEqual(['--main', '/work/my paper/main.tex', '--engine', 'pdflatex'])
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
  expect(f.opened[0]!.slice(-2)).toEqual(['--engine', 'lualatex'])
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
