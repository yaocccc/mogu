// The sandbox ACP peer keeps the first session/prompt open until a second
// prompt arrives on the same session. Waiting for idle would deadlock here.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { browserFixture, observeSubmissions, send } from './helpers.mjs'

const site = browserFixture()

test('busy Enter overlaps an agy prompt without cancelling or starting another session', async t => {
  const { calls, onSocket } = observeSubmissions()
  const { page, context, errors } = await site.open(undefined, { onSocket })
  t.after(() => context.close())
  await page.getByTestId('model-button').click()
  await page.locator('[data-backend="agy"][data-model="gemini-4-neon"]').click()
  await send(page, 'overlap:start')
  const transcript = page.getByTestId('transcript')
  await transcript.getByText('awaiting another prompt').waitFor({ timeout: 15000 })
  const stop = page.getByTestId('stop')
  assert.ok(await stop.isVisible())
  await send(page, 'continue now')
  await transcript.getByText(/reply:gemini-4-neon:.*:continue now/).waitFor({ timeout: 15000 })
  await stop.waitFor({ state: 'hidden' })
  assert.equal(await page.getByTestId('composer-input').inputValue(), '')
  assert.deepEqual(calls.map(p => p.text), ['overlap:start', 'continue now'])
  assert.ok(calls.every(p => !('intent' in p)))
  assert.equal(calls[0].session, calls[1].session)
  assert.notEqual(calls[0].operationId, calls[1].operationId)
  const trace = readFileSync(process.env.FAKE_AGY_TRACE_FILE, 'utf8').split('\n').filter(Boolean).map(JSON.parse)
  const prompts = trace.filter(row => row.event === 'session/prompt').map(row => row.params)
  assert.deepEqual(prompts.map(p => p.prompt[0].text), ['overlap:start', 'continue now'])
  assert.equal(prompts[0].sessionId, prompts[1].sessionId)
  assert.ok(!trace.some(row => row.event === 'session/cancel'))
  assert.deepEqual(errors, [])
})
