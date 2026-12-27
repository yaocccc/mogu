// Two sandbox daemons and two browser contexts; all navigation uses the UI.
import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import { randomBytes } from 'node:crypto'
import { join } from 'node:path'
import { rmSync, writeFileSync } from 'node:fs'
import { browserFixture, env, pairForm, send, sendSettled, setupProject, sidebarAction, startDaemon, startDraft, waitBeforeDeadline } from './helpers.mjs'

let remote
const site = browserFixture(async () => { remote = await startDaemon('inbox') })
after(() => remote?.stop())

async function addRemote(page) {
  await page.getByTestId('daemon-button').click()
  await page.getByTestId('daemon-add').click()
  await page.getByTestId('connect-url').fill(remote.url)
  await pairForm(page, remote)
  await page.getByTestId('home').waitFor()
}

test('Inbox opens the original remote chat, preserves drafts and shares read state', async t => {
  const { page, context, errors } = await site.open(undefined, { daemons: [remote.url] })
  t.after(() => context.close())
  page.setDefaultTimeout(10000)
  const by = id => page.getByTestId(id)
  const task = (kind, p = page) => p.locator(`[data-testid="inbox-task"][data-kind="${kind}"]`)
  await setupProject(page)
  const primary = new URL(env.url).host
  await by('composer-input').fill('draft on A')
  await addRemote(page)
  await startDraft(page)
  await setupProject(page, 'Beta')
  await send(page, '/mogu-select')
  await by('inline-dialogs').waitFor()
  await startDraft(page)
  const id = randomBytes(16).toString('hex')
  const gate = join(remote.root, 'hold-slow-' + id)
  writeFileSync(gate, '', { flag: 'wx' })
  t.after(() => rmSync(gate, { force: true }))
  await send(page, '/mogu-gated-slow ' + id)
  await page.getByText(`slow0 (hold-slow-${id})`).waitFor()
  await by('daemon-button').click()
  await by('daemon-row').filter({
    has: by('daemon-row-name').and(page.getByText(primary, { exact: true })),
  }).locator('[data-daemon-row]').click()
  await waitBeforeDeadline(async () => (await by('daemon-name').innerText()).trim() === primary, 10000, 'back to A')
  await by('open-inbox').click()
  await task('waiting').filter({ hasText: 'Pick a fruit' }).waitFor()
  await task('working').waitFor()
  assert.equal(await by('inbox-count').innerText(), '1')
  assert.equal(await by('transcript').count(), 0)
  assert.equal(await by('composer-input').count(), 0)
  assert.match(await task('waiting').innerText(), /Beta/)

  // The same feed changes layout with available space, without opening a task.
  const lanes = page.locator('[data-testid="inbox-lane"]:visible')
  const positions = () => lanes.evaluateAll(nodes => nodes.map(n => [n.dataset.kind, n.offsetLeft, n.offsetTop]))
  const wide = await positions()
  assert.deepEqual(wide.map(([kind]) => kind), ['waiting', 'error', 'unread', 'working'])
  assert.ok(wide.every(([, x, y], i) => y === wide[0][2] && (!i || x > wide[i - 1][1])))
  await task('waiting').press('ArrowRight')
  assert.ok(await task('working').evaluate(el => el === document.activeElement))
  const desktop = page.viewportSize()
  await page.setViewportSize({ width: 360, height: 720 })
  await page.locator('aside[aria-hidden="true"]').waitFor({ state: 'attached' })
  const stacked = await positions()
  assert.deepEqual(stacked.map(([kind]) => kind), ['waiting', 'working'])
  assert.ok(stacked[1][1] === stacked[0][1] && stacked[1][2] > stacked[0][2])
  assert.ok(await by('inbox-list').evaluate(el => el.scrollWidth <= el.clientWidth))
  await page.setViewportSize(desktop)
  await by('hide-sidebar').waitFor()

  // Leave the observer on its list: the new result must survive browsing on both clients.
  const peer = await site.open(undefined, { home: true, daemons: [remote.url] })
  t.after(() => peer.context.close())
  await addRemote(peer.page)
  await peer.page.getByTestId('open-inbox').click()
  await task('working', peer.page).waitFor()
  rmSync(gate)
  await task('unread').waitFor()
  await task('unread', peer.page).waitFor()
  assert.equal(await by('inbox-count').innerText(), '2')
  await by('inbox-mark').click()
  await task('unread', peer.page).waitFor({ state: 'detached' })
  await task('unread').waitFor({ state: 'detached' })
  assert.equal(await by('inbox-count').innerText(), '1')

  // A local unread action restores the exact same result on both lists.
  await by('inbox-unread').click()
  await task('unread').waitFor()
  await task('unread', peer.page).waitFor()
  assert.equal(await by('inbox-count').innerText(), '2')
  await peer.page.getByTestId('inbox-mark').click()
  await task('unread').waitFor({ state: 'detached' })
  await task('unread', peer.page).waitFor({ state: 'detached' })

  // Keyboard opens B's real chat without replacing A's workspace.
  await by('inbox-search').press('ArrowDown')
  await page.keyboard.press('Enter')
  await by('inline-dialogs').getByRole('option', { name: 'banana' }).click()
  await by('transcript').getByText('ANSWER {"value": "banana"}').first().waitFor()
  await sendSettled(page, 'Follow up on B')
  assert.equal((await by('daemon-name').innerText()).trim(), primary)
  await startDraft(page)
  await by('empty-session').waitFor() // the guest composer stays mounted during the switch
  assert.equal(await by('composer-input').inputValue(), 'draft on A')

  // A phone opens a pending question directly. Seeing the result clears it on the observer.
  await page.setViewportSize({ width: 360, height: 720 })
  await page.locator('aside[aria-hidden="true"]').waitFor({ state: 'attached' })
  await sidebarAction(page, 'open-inbox')
  await startDraft(peer.page)
  await send(peer.page, '/mogu-select')
  await peer.page.getByTestId('inline-dialogs').waitFor()
  await peer.page.getByTestId('open-inbox').click()
  await task('waiting', peer.page).waitFor()
  await task('waiting').click()
  await by('inline-dialogs').getByRole('option', { name: 'banana' }).click()
  await by('transcript').getByText('ANSWER {"value": "banana"}').first().waitFor()
  await task('waiting', peer.page).waitFor({ state: 'detached' })
  await sidebarAction(page, 'open-inbox')
  await task('working').waitFor({ state: 'detached' })
  await by('inbox-task').waitFor({ state: 'detached' })
  await peer.page.getByTestId('inbox-task').waitFor({ state: 'detached' })

  await startDraft(peer.page)
  await send(peer.page, '/mogu-select')
  await task('waiting').waitFor()
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  await startDraft(page)
  await sidebarAction(page, 'open-inbox')
  await task('waiting').waitFor()
  await remote.stop()
  await task('waiting').filter({ hasText: 'Offline' }).waitFor()
  assert.ok(await task('waiting').isDisabled())
  assert.deepEqual([...errors, ...peer.errors], [])
})
