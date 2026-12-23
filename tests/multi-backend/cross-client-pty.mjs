import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { createInterface } from 'node:readline'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as pause } from 'node:timers/promises'
const root = process.env.MOGU_E2E
assert.match(root, /^\/tmp\/mogu-e2e\.[\w]+$/)
assert.equal(process.env.HOME, join(root, 'home'))
export async function until(read, predicate, description) {
  const end = Date.now() + 15000
  let last
  do {
    last = await read();
    if (predicate(last)) return last;
    await pause(75)
  } while (Date.now() < end)
  throw new Error(`timed out: ${description}\n${typeof last === 'string'? last : JSON.stringify(last)}`)
}
// PTY actions go to the actual client, not the daemon. Screen polling reads
// rendered terminal cells including the model dropdown and inline dialogs.
export function terminal() {
  // Let the local TUI discover the sandbox daemon. The browser harness's
  // MOGU_URL/TOKEN pair is not a remotely paired TUI credential.
  const childEnv = {
    ...process.env,
    LANG: 'C.UTF-8'
  };
  for (const key of ['MOGU_URL', 'MOGU_TOKEN', 'MOGU_SOCKET']) delete childEnv[key]
  const child = spawn(join(root, 'terminal'), {
    env: childEnv,
    stdio: ['pipe', 'pipe', 'inherit']
  })
  const done = once(child, 'exit')
  const lines = createInterface({
    input: child.stdout
  })[Symbol.asyncIterator]()
  async function cmd(req) {
    child.stdin.write(JSON.stringify(req) + '\n');
    const {
      value,
      done
    } = await lines.next();
    assert.ok(!done, 'PTY exited');
    return JSON.parse(value)
  }
  const keys = keys => cmd({
      keys
    }),
    screen = () => cmd({
      screen: true
    })
  return {
    close: async () => {
      child.stdin.end();
      await done
    },
    keys,
    screen,
    wait: (pattern, name) => until(screen, s => pattern.test(s), name || pattern),
    save: async name => writeFileSync(join(root, `${name}.pty.txt`), await screen()),
    async resume(logicalId) {
      assert.ok(logicalId)
      await keys('/resume\r')
      const tabs = /project.*all.*archived/i
      await until(screen, s => tabs.test(s) && !s.includes('Loading…'), 'resume list')
      const prefix = logicalId.slice(0, 16)
      await keys(prefix)
      // The search box updates before the debounced daemon query completes.
      await until(screen, s => s.includes(prefix) && !/Searching…|Loading…|No matches/.test(s), 'filter by native session index ID')
      await keys('\r')
      await until(screen, s => !tabs.test(s), 'resume picker dismissed')
    },
    async handoff(backendId) {
      await keys('/handoff\r')
      await until(screen, s => /Handoff to another backend|交接到其他后端/.test(s), 'handoff picker')
      await keys(backendId + '\r')
      await until(screen, s => s.includes('# Conversation Handoff'), 'handoff draft ready')
    },
    selectCodex() { return this.select('cx · codex-fixture') },
    async select(label) {
      await keys('\x0c')
      // Model IDs alone are ambiguous. The selected backend tab is shown only
      // by color, so use the All tab, where every model row sits under its
      // backend heading, and select the row under the wanted heading.
      const hint = 'tab/←→ backend'
      const cells = s => s.split('\n').map(r => r.match(/│([^│]*)│\s*$/)?.[1]?.trim() ?? '')
      const grouped = s => ['cx', 'pi'].every(b => cells(s).includes(b))
      // The cursor row starts with the ▎ gutter; ✓ marks the chosen route.
      const routes = s => {
        let heading = ''
        return cells(s).map(row => {
          if (row === 'cx' || row === 'pi') heading = row
          const model = row.replace(/^▎\s*/, '').replace(/\s+✓$/, '')
          return { label: heading + ' · ' + model, cursor: row.startsWith('▎') }
        })
      }
      const active = s => routes(s).find(row => row.cursor)?.label
      let menu = await until(screen, s => s.includes(hint), 'TUI backend filters')
      for (let i = 0; !grouped(menu) && i < 3; i++) {
        const before = menu
        await keys('\t')
        menu = await until(screen, s => s.includes(hint) && s !== before, 'filter changed')
      }
      assert.ok(grouped(menu), 'All backends tab not reached')
      // Both fixture groups fit on screen. Move toward the requested model:
      // stepping past the last model would focus Thinking, not wrap around.
      const rows = routes(menu)
      const target = rows.findIndex(row => row.label === label)
      const cursor = rows.findIndex(row => row.cursor)
      assert.ok(target >= 0 && cursor >= 0, 'missing model or cursor: ' + label)
      const key = target < cursor ? '\x1b[A' : '\x1b[B'
      for (let i = 0; active(menu) !== label && i < Math.abs(target - cursor); i++) {
        const before = active(menu)
        await keys(key)
        menu = await until(screen, s => active(s) && active(s) !== before, 'next model row')
      }
      assert.equal(active(menu), label)
      // Enter, unlike a pointer click, applies the row and closes the panel.
      await keys('\r')
      await until(screen, s => !s.includes(hint), 'model picker dismissed')
    }
  }
}
