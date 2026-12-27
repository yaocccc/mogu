// Two independent sandbox daemons. Exercise the real projection and preview
// connection: no RPC overrides and no foreground session on the observer.
import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import { randomBytes } from 'node:crypto'
import { join } from 'node:path'
import { rmSync, writeFileSync } from 'node:fs'
import { browserFixture, env, pairForm, send, setupProject, startDaemon, startDraft, waitBeforeDeadline } from './helpers.mjs'

let remote
const site = browserFixture(async () => { remote = await startDaemon('inbox') })
after(() => remote?.stop())

test('Inbox previews and answers another host, synchronizes reads, and retains offline tasks', async t => {
  const { page, context, errors } = await site.open(undefined, { daemons: [remote.url] })
  t.after(() => context.close())
  page.setDefaultTimeout(10000)
  const by = id => page.getByTestId(id)
  async function checkHeader() {
    const header = by('inbox-detail').locator(':scope > header')
    const metrics = await header.evaluate(el => {
      const box = el.getBoundingClientRect()
      const style = getComputedStyle(el)
      const title = el.querySelector('h2')
      const parts = [title, title.nextElementSibling, ...el.querySelectorAll('button')]
      return {
        borders: [style.borderTopWidth, style.borderBottomWidth],
        fits: el.scrollWidth <= el.clientWidth,
        row: parts.map(part => {
          const r = part.getBoundingClientRect()
          if (part === title.nextElementSibling && !r.width) return true
          return r.width > 0 && r.left >= box.left && r.right <= box.right && Math.abs(r.y + r.height / 2 - box.y - box.height / 2) < 1
        }),
      }
    })
    assert.deepEqual(metrics.borders, ['0px', '0px'])
    assert.ok(metrics.fits && metrics.row.every(Boolean), 'preview title and actions share a single line')
  }
  await setupProject(page)
  const primary = 'localhost:' + new URL(env.url).port
  await by('composer-input').fill('draft on A')
  await by('daemon-button').click()
  await by('daemon-add').click()
  await by('connect-url').fill(remote.url)
  await pairForm(page, remote)
  await by('home').waitFor()
  await startDraft(page)
  await setupProject(page, 'Beta')
  await send(page, '/mogu-select')
  await by('inline-dialogs').waitFor()
  await by('new-session').click()
  const id = randomBytes(16).toString('hex')
  const gate = join(remote.root, 'hold-slow-' + id)
  writeFileSync(gate, '', { flag: 'wx' })
  t.after(() => rmSync(gate, { force: true }))
  await send(page, '/mogu-gated-slow ' + id)
  await page.getByText(`slow0 (hold-slow-${id})`).waitFor()
  await by('daemon-button').click()
  await by('daemon-row').filter({ hasText: primary }).locator('[data-daemon-row]').click()
  await waitBeforeDeadline(async () => (await by('daemon-name').innerText()).trim() === primary, 10000, 'back to A')
  await by('composer-input').waitFor()
  assert.equal(await by('composer-input').inputValue(), 'draft on A')
  await by('open-inbox').click()
  const task = kind => page.locator(`[data-testid="inbox-task"][data-kind="${kind}"]`)
  await task('waiting').filter({ hasText: 'Pick a fruit' }).waitFor()
  await task('working').waitFor()
  assert.equal(await by('inbox-count').innerText(), '1')
  await by('inbox-dialogs').getByText('banana').click()
  await task('waiting').waitFor({ state: 'hidden' })
  const answer = task('unread').filter({ hasText: 'ANSWER {"value": "banana"}' })
  await answer.waitFor()
  assert.equal((await by('daemon-name').innerText()).trim(), primary)

  // The other browser observes the same daemon without ever visiting a chat.
  const peer = await site.open(undefined, { home: true, daemons: [remote.url] })
  t.after(() => peer.context.close())
  const other = id => peer.page.getByTestId(id)
  await other('daemon-button').click()
  await other('daemon-add').click()
  await other('connect-url').fill(remote.url)
  await pairForm(peer.page, remote)
  await other('home').waitFor()
  await other('open-inbox').click()
  const result = task('unread').filter({ hasText: 'SLOW_DONE' })
  const mirrored = other('inbox-task').filter({ hasText: 'SLOW_DONE' })
  await peer.page.locator('[data-testid="inbox-task"][data-kind="working"]').waitFor()
  rmSync(gate)
  await result.waitFor()
  await mirrored.waitFor()
  await result.click()
  await by('inbox-conversation').getByText('SLOW_DONE').waitFor()
  await checkHeader()
  assert.equal(await mirrored.getAttribute('data-kind'), 'unread')
  await by('inbox-mark').click()
  await mirrored.waitFor({ state: 'hidden' })
  await by('inbox-mark').click()
  await mirrored.waitFor()
  await answer.click()
  await by('inbox-conversation').getByText('ANSWER {"value": "banana"}').first().waitFor()
  await by('inbox-input').fill('Follow up on B')
  await by('inbox-send').click()
  await other('inbox-task').filter({ hasText: 'Fixture prompt completed' }).waitFor()
  assert.equal((await by('daemon-name').innerText()).trim(), primary)
  await page.setViewportSize({ width: 360, height: 720 })
  await result.click()
  await by('inbox-back').waitFor()
  await checkHeader()
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  await by('inbox-back').click()
  await remote.stop()
  await result.filter({ hasText: 'Offline' }).waitFor()
  await result.click()
  assert.ok(await by('inbox-open').isDisabled())
  assert.deepEqual([...errors, ...peer.errors], [])
})
