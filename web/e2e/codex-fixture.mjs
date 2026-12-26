import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { existsSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

export const home = process.env.CODEX_HOME
assert.match(home, /^\/tmp\/mogu-e2e\.\w+\/codex$/)
const log = join(home, 'fixture-counts.jsonl')
export const journal = () => existsSync(log) ? readFileSync(log, 'utf8').trim().split('\n').map(JSON.parse) : []

export function configure(options) {
  const fixture = join(home, 'fixture.json')
  // Active fake writers must never observe a partially written config.
  const tmp = fixture + '.' + randomUUID()
  writeFileSync(tmp, JSON.stringify(options), { flag: 'wx', mode: 0o600 })
  try {
    renameSync(tmp, fixture)
  } catch (err) {
    rmSync(tmp, { force: true })
    throw err
  }
}
