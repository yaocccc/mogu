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
      await until(screen, s => /Resume session/.test(s) && !s.includes('Loading…'), 'resume list')
      const prefix = logicalId.slice(0, 16)
      await keys(prefix)
      await until(screen, s => s.includes(prefix), 'filter by native session index ID')
      await keys('\r')
      await until(screen, s => !/Resume session/.test(s), 'resume picker dismissed')
    },
    selectCodex() { return this.select('cx · codex-fixture') },
    async select(label) {
      const [backend, model] = label.split(' · ')
      await keys('\x0c')
      // Filter by the fixture backend first: model IDs alone are ambiguous.
      const hint = 'Tab/Shift+Tab'
      let menu = await until(screen, s => s.includes(hint), 'TUI backend filters')
      for (let i = 0; !menu.includes('[' + backend + ']') && i < 3; i++) {
        const before = menu.split('\n').find(r => /\[(?:All|pi|cx)\]/.test(r))
        await keys('\t')
        menu = await until(screen, s => s.includes(hint) && !s.split('\n').includes(before), 'filter changed')
      }
      assert.ok(menu.includes('[' + backend + ']'), 'wrong backend filter')
      // Enter, unlike a pointer click, applies the row and closes the panel.
      const active = s => s.split('\n').map(r => r.match(/│\s*>\s*(?:✓\s*)?([^│]+?)\s*│\s*$/)?.[1]?.trim()).find(Boolean)
      for (let i = 0; active(menu) !== model && i < 4; i++) {
        const before = active(menu)
        await keys('\x1b[B')
        menu = await until(screen, s => active(s) && active(s) !== before, 'next model row')
      }
      assert.equal(active(menu), model)
      await keys('\r')
      await until(screen, s => !s.includes(hint), 'model picker dismissed')
    }
  }
}
