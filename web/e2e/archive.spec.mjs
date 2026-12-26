// Exercise real sessions.hide and archivedId deletion against a sandbox mogud.
import test from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { existsSync, mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { launch, open, pairDevice, serve, startDaemon, Wire } from './helpers.mjs'

const stress = process.env.MOGU_STRESS === '1'
const sampleCount = stress ? 34 : 22

test(`clear the entire archive of ${sampleCount} native Pi sessions`, async t => {
  assert.ok(process.env.MOGU_E2E, 'run through scripts/e2e.sh')
  // Seed a dedicated daemon before its initial discovery scan. Its archive
  // cannot include sessions left behind by any other spec in this sandbox.
  const root = join(process.env.MOGU_E2E, 'daemon-archive')
  const dir = join(root, 'agent', 'sessions', 'archive')
  mkdirSync(dir, { recursive: true })
  const files = Array.from({ length: sampleCount }, (_, index) => {
    const file = join(dir, `${index}.jsonl`)
    const header = { type: 'session', version: 3, id: randomUUID(), cwd: join(root, 'proj') }
    const entry = { type: 'message', id: 'p1', parentId: null, message: { role: 'user', content: [{ type: 'text', text: `Archive sample ${index}` }] } }
    writeFileSync(file, `${JSON.stringify(header)}\n${JSON.stringify(entry)}\n`, { flag: 'wx', mode: 0o600 })
    return file
  })
  const [daemon, server, browser] = await Promise.all([
    startDaemon('archive'),
    serve(),
    launch(),
  ])
  t.after(() => daemon.stop())
  t.after(() => server.close())
  t.after(() => browser.close())
  const { credential, deviceId } = await pairDevice('e2e', daemon)
  const archived = new Set()
  const requests = new Map()
  const results = []
  const { context, page, errors } = await open(browser, server.base, undefined, {
    paired: { url: daemon.url, credential, deviceId },
    daemons: [daemon.url],
    onSocket(socket) {
      socket.on('framesent', ({ payload }) => {
        const { id, method, params } = JSON.parse(payload)
        if (method === 'sessions.hide') archived.add(params.logicalId)
        if (method === 'sessions.delete') requests.set(id, params)
      })
      socket.on('framereceived', ({ payload }) => {
        const { id, error } = JSON.parse(payload)
        if (requests.has(id)) results.push(error?.reason ?? error?.code ?? 'ok')
      })
    },
  })
  t.after(() => context.close())
  await page.getByTestId('open-resume').click()
  await page.getByTestId('resume-all').click()
  const rows = page.getByRole('option').filter({ hasText: 'Archive sample' })
  await rows.nth(19).waitFor({ state: 'attached' })
  assert.equal(await rows.count(), 20)
  await page.getByRole('listbox').evaluate(el => { el.scrollTop = el.scrollHeight })
  await rows.nth(files.length - 1).waitFor({ state: 'attached' })
  // Archive the first few via UI to exercise the menu, confirmation and cursor
  // refresh; hide the rest via RPC unless stress mode exercises every click.
  const uiArchives = stress ? files.length : 3
  for (let n = 0; n < uiArchives; n++) {
    // Hiding a row invalidates the cursor. A full page can still contain
    // 20 rows after the refresh, so wait for the specific title to leave.
    const title = (await rows.first().innerText()).match(/Archive sample \d+/)[0]
    await rows.first().getByTestId('resume-more').click()
    await page.getByTestId('menu-archive').click()
    await page.getByTestId('confirm-yes').click()
    await page.getByRole('listbox').getByText(title, { exact: true }).waitFor({ state: 'detached' })
  }
  if (uiArchives < files.length) {
    const wire = new Wire()
    t.after(() => wire.close())
    await wire.connect(undefined, daemon)
    let cursor
    do {
      const res = await wire.call('sessions.list', cursor ? { cursor } : {})
      for (const s of res.sessions ?? []) {
        if (!archived.has(s.logicalId)) {
          await wire.call('sessions.hide', { logicalId: s.logicalId, hidden: true })
          archived.add(s.logicalId)
        }
      }
      cursor = res.next
    } while (cursor)
  }
  await page.getByTestId('resume-archived').click()
  // Clear must include the unseen second page too.
  await rows.nth(19).waitFor({ state: 'attached' })
  assert.equal(await rows.count(), 20)
  assert.equal(archived.size, files.length)
  assert.ok(files.every(file => existsSync(file)))
  await page.getByTestId('resume-clear').click()
  await page.getByTestId('confirm-yes').click()
  await page.getByText('No archived sessions').waitFor()
  assert.deepEqual(results, files.map(() => 'ok'))
  assert.equal(requests.size, files.length)
  assert.deepEqual(new Set(requests.values()), new Set([...archived].map(archivedId => ({ archivedId }))))
  assert.ok(files.every(file => !existsSync(file)))
  assert.deepEqual(errors, [])
})
