import { test } from 'node:test'
import assert from 'node:assert/strict'
import { browserFixture, send } from './helpers.mjs'
import { configure, journal } from './codex-fixture.mjs'

const site = browserFixture()

test('Codex native questionnaire supports single-question direct submit and multi-question review', async t => {
  const { page, context, errors } = await site.open()
  t.after(() => context.close())
  page.setDefaultTimeout(10000)
  await page.getByTestId('model-button').click()
  await page.locator('[data-filter="cx"]').click()
  await page.locator('[data-backend="cx"][data-model="codex-fixture"]').click()
  for (const expectedInput of ['two', 'something else']) {
    configure({
      requests: ['input'], choiceOptions: true, isOther: true, expectedInput,
    })
    const before = journal().length
    await send(page, 'ask me')
    const card = page.getByTestId('questionnaire')
    await card.waitFor()
    if (expectedInput === 'two') {
      await card.getByTestId('quest-row-1').click()
    } else {
      await card.getByTestId('quest-row-2').click()
      const field = card.getByTestId('quest-input')
      await field.waitFor()
      await field.fill(expectedInput)
      await field.press('Enter')
    }
    await card.waitFor({ state: 'hidden' })
    await page.getByTestId('stop').waitFor({ state: 'hidden' })
    assert.equal(journal().slice(before).filter(x => x.action === 'input-accepted').length, 1)
  }

  // Multi-question questionnaire with option descriptions, strict enum, custom text, and review.
  configure({
    requests: ['input'],
    inputBlocking: false,
    inputQuestions: [
      {
        id: 'db',
        header: 'Database',
        question: 'Pick a database',
        isOther: false,
        options: [
          { label: 'Postgres', description: 'Relational SQL' },
          { label: 'SQLite', description: 'Embedded file' },
        ],
      },
      {
        id: 'notes',
        header: 'Notes',
        question: 'Any constraints?',
      },
    ],
    expectedAnswers: { db: ['Postgres'], notes: ['low latency'] },
  })
  const beforeMulti = journal().length
  await send(page, 'ask multi')
  const card = page.getByTestId('questionnaire')
  await card.waitFor()
  await card.getByText('Relational SQL').waitFor()
  await card.getByTestId('quest-row-0').click()
  const field = card.getByTestId('quest-input')
  await field.waitFor()
  await field.fill('low latency')
  await field.press('Enter')
  const submit = card.getByTestId('quest-submit')
  await submit.waitFor()
  await submit.click()
  await card.waitFor({ state: 'hidden' })
  await page.getByTestId('stop').waitFor({ state: 'hidden' })
  assert.equal(journal().slice(beforeMulti).filter(x => x.action === 'input-accepted').length, 1)
  assert.deepEqual(errors, [])
})
