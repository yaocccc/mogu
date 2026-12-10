// Extension dialogs, the questionnaire, time limits, notices, statuses and
// widgets against the fake Pi fixtures (/mogu-select, /mogu-input,
// /mogu-editor, /mogu-questions, /ask, /mogu-ui, /mogu-timeout). Dialogs are
// cards at the end of the transcript, never pop-ups over the page.
// Replies are checked in the fake Pi's wire log, i.e. exactly what Pi got.
import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { launch, open, serve, shot } from './helpers.mjs'

const WIRE = join(process.env.MOGU_TEST_DIR ?? '', 'wire.jsonl')
// What the TUI sends for the same answers (internal/tui/questionnaire.go).
const TUI_VECTOR =
  '{"answers":[{"answers":["blue"],"wasCustom":false,"completed":true},{"answers":["cat","hamster"],"customAnswers":["hamster"],"wasCustom":false,"completed":true}],"cancelled":false}'

let server
let browser

before(async () => {
  server = await serve()
  browser = await launch()
})

after(async () => {
  await browser?.close()
  await server?.close()
})

/** responses lists the extension_ui_response commands the fake Pi received with this id. */
async function responses(id) {
  const text = await readFile(WIRE, 'utf8').catch(() => '')
  return text
    .split('\n')
    .filter(Boolean)
    .map((l) => JSON.parse(l))
    .filter((r) => r.kind === 'command' && r.command?.type === 'extension_ui_response' && r.command.id === id)
    .map((r) => r.command)
}

/** answered runs an action and returns the next reply Pi got for dialog id (other specs may share the log). */
async function answered(id, action) {
  const before = (await responses(id)).length
  await action()
  for (let i = 0; i < 100; i++) {
    const list = await responses(id)
    if (list.length > before) return list[before]
    await new Promise((r) => setTimeout(r, 100))
  }
  throw new Error('no response ' + id)
}

/** run sends a slash command to Pi (a second Enter if a completion took the first). */
async function run(page, text) {
  const input = page.getByTestId('composer-input')
  await input.click()
  await input.fill(text)
  await input.press('Enter')
  await page.waitForTimeout(150)
  if ((await input.inputValue()).trim() === text) await input.press('Enter')
}

/** newSession opens a new tab with the /new command (independent of the sidebar). */
async function newSession(page) {
  await run(page, '/new')
  await page.getByTestId('home').waitFor({ timeout: 10000 })
}

const dialog = (page) => page.getByTestId('extension-dialog')

/** inline asserts that the cards are in the transcript and nothing covers the page. */
async function inline(page, card) {
  assert.equal(await page.getByTestId('transcript').locator('[data-testid="inline-dialogs"]').count(), 1, 'the card is not in the transcript')
  assert.ok(await card.evaluate((el) => !!el.closest('[data-testid="transcript"]')), 'the card is outside the transcript')
  assert.equal(await page.locator('[aria-modal="true"]').count(), 0, 'a modal dialog is open')
}

test('desktop: every dialog kind, notices, statuses, widgets and time limits', async () => {
  const { context, page, errors } = await open(browser, server.base)
  const shots = []

  // select
  await run(page, '/mogu-select')
  await dialog(page).getByText('Pick a fruit').waitFor({ timeout: 15000 })
  assert.equal(await dialog(page).getAttribute('data-method'), 'select')
  await inline(page, dialog(page))
  // The sidebar and the composer stay usable while a dialog waits.
  await page.getByTestId('composer-input').fill('typing while it waits')
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'typing while it waits')
  await page.getByTestId('composer-input').fill('')
  shots.push(await shot(page, 'dialogs-select'))
  const banana = await answered('mogu-fixture-select', () => dialog(page).getByRole('option', { name: 'banana' }).click())
  assert.deepEqual(banana, { type: 'extension_ui_response', id: 'mogu-fixture-select', value: 'banana' })
  await dialog(page).waitFor({ state: 'detached' })
  await page.getByText('ANSWER {"value": "banana"}').first().waitFor({ timeout: 10000 })

  // input: Enter submits
  await run(page, '/mogu-input')
  await dialog(page).getByText('Your name?').waitFor({ timeout: 15000 })
  const field = page.getByTestId('dialog-input')
  assert.equal(await field.getAttribute('placeholder'), 'type here')
  await field.fill('Ada Lovelace')
  shots.push(await shot(page, 'dialogs-input'))
  assert.equal((await answered('mogu-fixture-input', () => field.press('Enter'))).value, 'Ada Lovelace')

  // editor: prefilled, Enter is a new line, Ctrl+Enter submits
  await run(page, '/mogu-editor')
  const editor = page.getByTestId('dialog-editor')
  await editor.waitFor({ timeout: 15000 })
  assert.equal(await editor.inputValue(), 'line one')
  await editor.press('End')
  await editor.press('Enter')
  await editor.pressSequentially('line two')
  shots.push(await shot(page, 'dialogs-editor'))
  assert.equal((await answered('mogu-fixture-editor', () => editor.press('Control+Enter'))).value, 'line one\nline two')

  // questionnaire: single choice, multiple choice with a custom answer, review;
  // half answered, it waits while another session is used, then is finished.
  await run(page, '/mogu-questions')
  const quest = page.getByTestId('questionnaire')
  await quest.getByText('Favourite colour?').waitFor({ timeout: 15000 })
  await inline(page, quest)
  shots.push(await shot(page, 'dialogs-questions-1'))
  await quest.getByRole('option', { name: 'blue' }).click()
  await quest.getByText('Which pets?').waitFor()
  await quest.getByRole('option', { name: 'cat' }).click()
  await newSession(page)
  assert.equal(await quest.count(), 0, 'the questionnaire followed to another tab')
  await run(page, 'hi from another session')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  const waiting = page.getByTestId('dialog-waiting')
  await waiting.waitFor()
  shots.push(await shot(page, 'dialogs-questions-elsewhere'))
  await waiting.getByRole('button').first().click()
  await quest.getByText('Which pets?').waitFor({ timeout: 10000 })
  assert.equal(await quest.getByRole('option', { name: 'cat' }).getAttribute('aria-selected'), 'true', 'the choice was lost')
  shots.push(await shot(page, 'dialogs-questions-back'))
  await quest.getByRole('option', { name: /Type your own|自己输入/ }).click()
  await page.getByTestId('quest-input').fill('hamster')
  await page.getByTestId('quest-input').press('Enter')
  shots.push(await shot(page, 'dialogs-questions-2'))
  await page.getByTestId('quest-submit').click()
  await quest.getByText(/cat、hamster|cat, hamster/).waitFor()
  shots.push(await shot(page, 'dialogs-questions-review'))
  const reply = await answered('mogu-fixture-questions', () => page.getByTestId('quest-submit').click())
  await quest.waitFor({ state: 'detached' })
  // Byte for byte what the TUI sends.
  assert.equal(reply.value, TUI_VECTOR)

  // /ask: a confirm that completes the prompt
  await run(page, '/ask')
  await dialog(page).getByText('Continue?').waitFor({ timeout: 15000 })
  shots.push(await shot(page, 'dialogs-confirm'))
  assert.equal((await answered('fixture-dialog', () => page.getByTestId('dialog-yes').click())).confirmed, true)
  await dialog(page).waitFor({ state: 'detached' })

  // /mogu-ui: status, widget and a warning notice, all as plain text
  await run(page, '/mogu-ui')
  await page.getByTestId('extension-statuses').getByText('FIXTURE_STATUS').waitFor({ timeout: 15000 })
  await page.getByTestId('extension-widgets').getByText('FIXTURE_WIDGET_LINE').waitFor()
  const notice = page.getByTestId('toasts').locator('[data-level="warning"]', { hasText: 'FIXTURE_NOTICE' })
  await notice.waitFor()
  shots.push(await shot(page, 'dialogs-ui'))

  // A dialog of another tab never shows here; the hint switches to it.
  await run(page, '/mogu-select')
  await dialog(page).getByText('Pick a fruit').waitFor({ timeout: 15000 })
  const hint = page.getByTestId('dialog-waiting')
  await newSession(page)
  await hint.getByRole('button').first().waitFor()
  assert.equal(await dialog(page).count(), 0, 'a dialog of another tab showed up')
  shots.push(await shot(page, 'dialogs-waiting-hint'))
  await hint.getByRole('button').first().click()
  await dialog(page).getByText('Pick a fruit').waitFor()
  await hint.waitFor({ state: 'detached' })
  // Esc inside the card cancels.
  const apple = dialog(page).getByRole('option', { name: 'apple' })
  assert.equal((await answered('mogu-fixture-select', () => apple.press('Escape'))).cancelled, true)
  await dialog(page).waitFor({ state: 'detached' })

  // A time limit: the countdown runs on the daemon clock and the dialog closes.
  await newSession(page)
  const timeouts = (await responses('mogu-fixture-timeout')).length
  await run(page, '/mogu-timeout')
  await dialog(page).getByText('Quick?').waitFor({ timeout: 15000 })
  const countdown = page.getByTestId('dialog-countdown')
  assert.match(await countdown.innerText(), /^[123]s/)
  shots.push(await shot(page, 'dialogs-timeout'))
  await dialog(page).waitFor({ state: 'detached', timeout: 6000 })
  assert.equal((await responses('mogu-fixture-timeout')).length, timeouts, 'an expired dialog was answered')

  assert.deepEqual(errors, [])
  console.log('screenshots', shots.join(' '))
  await context.close()
})

test('phone and dark theme: dialogs and the questionnaire fit a narrow screen', async () => {
  const { context, page, errors } = await open(browser, server.base, { width: 390, height: 844 }, { colorScheme: 'dark' })
  const shots = []
  await run(page, '/mogu-select')
  await dialog(page).getByText('Pick a fruit').waitFor({ timeout: 15000 })
  const box = await dialog(page).boundingBox()
  assert.ok(box && box.x >= 0 && box.x + box.width <= 390, 'dialog wider than the screen: ' + JSON.stringify(box))
  await inline(page, dialog(page))
  shots.push(await shot(page, 'dialogs-mobile-select'))
  assert.equal((await answered('mogu-fixture-select', () => dialog(page).getByRole('option', { name: 'cherry' }).click())).value, 'cherry')

  await run(page, '/mogu-questions')
  const quest = page.getByTestId('questionnaire')
  await quest.getByText('Favourite colour?').waitFor({ timeout: 15000 })
  shots.push(await shot(page, 'dialogs-mobile-questions'))
  await quest.getByRole('option', { name: 'red' }).click()
  await quest.getByRole('option', { name: 'dog' }).click()
  await page.getByTestId('quest-submit').click()
  await quest.getByText('Which pets?').waitFor()
  shots.push(await shot(page, 'dialogs-mobile-review'))
  const value = JSON.parse((await answered('mogu-fixture-questions', () => page.getByTestId('quest-submit').click())).value)
  assert.deepEqual(
    value.answers.map((a) => a.answers),
    [['red'], ['dog']],
  )

  await run(page, '/mogu-ui')
  await page.getByTestId('extension-statuses').getByText('FIXTURE_STATUS').waitFor({ timeout: 15000 })
  shots.push(await shot(page, 'dialogs-mobile-ui'))

  await run(page, '/mogu-input')
  await dialog(page).getByText('Your name?').waitFor({ timeout: 15000 })
  shots.push(await shot(page, 'dialogs-mobile-input'))
  assert.equal((await answered('mogu-fixture-input', () => page.getByTestId('dialog-cancel').click())).cancelled, true)

  assert.deepEqual(errors, [])
  console.log('screenshots', shots.join(' '))
  await context.close()
})
