// Real cold Pi session, pairing and fs.preview. Observe the RPCs but never replace them.
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { after, test } from 'node:test'
import { browserFixture, pairDevice, startDaemon } from './helpers.mjs'

const remote = 'https://preview.invalid'
const drawing = '../../../proj/.drawing.svg'
const reply = report => `![Chart](chart.png) and \`${drawing}\` and [Report](${report})

missing.png and denied.png and [External](${remote}/outside.png)

\`\`\`text
fenced.png
\`\`\``

// postMessage also signals execution when the frame cannot access the parent DOM.
const probe = `parent.postMessage('preview-ran', '*'); parent.document.body.dataset.previewRan = 'yes'`
const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="31" height="19">
  <rect width="31" height="19" fill="blue"/><script>${probe}</script>
  <image href="${remote}/svg.png" width="5" height="5"/></svg>`
const html = `<!doctype html><html><head>
  <meta http-equiv="refresh" content="0;url=${remote}/refresh">
  <link rel="stylesheet" href="${remote}/style.css">
  <style>@import '${remote}/import.css'; h1 { color: rgb(17, 38, 59); background-image: url(${remote}/bg.png) }</style>
  <script>${probe}</script></head><body>
  <h1>预览 café 🌱</h1><img src="${remote}/pixel.png" onerror="${probe}">
  <a href="${remote}/go" target="_top">Leave preview</a></body></html>`

function seed(name) {
  assert.ok(process.env.MOGU_E2E, 'run through scripts/e2e.sh')
  const root = join(process.env.MOGU_E2E, 'daemon-' + name)
  const cwd = join(root, 'state', 'worktrees', '.topic')
  const report = join(root, 'proj', 'report.html')
  mkdirSync(join(root, 'proj'), { recursive: true })
  const dir = join(root, 'agent', 'sessions', 'preview')
  mkdirSync(cwd, { recursive: true })
  mkdirSync(dir, { recursive: true })
  const entries = [
    { type: 'session', version: 3, id: randomUUID(), cwd },
    { type: 'message', id: 'u1', parentId: null, message: { role: 'user', content: [{ type: 'text', text: 'Preview samples' }] } },
    { type: 'message', id: 'a1', parentId: 'u1', message: { role: 'assistant', content: [{ type: 'text', text: reply(report) }], stopReason: 'stop' } },
  ]
  writeFileSync(join(dir, 'samples.jsonl'), entries.map(e => JSON.stringify(e)).join('\n') + '\n', { flag: 'wx', mode: 0o600 })
  writeFileSync(join(cwd, drawing), svg)
  writeFileSync(report, html)
  symlinkSync('chart.png', join(cwd, 'denied.png'))
  return cwd
}

let cwd, daemon, paired
const site = browserFixture(async () => {
  cwd = seed('preview') // before the daemon's discovery scan
  daemon = await startDaemon('preview')
  const { credential, deviceId } = await pairDevice('e2e', daemon)
  paired = { url: daemon.url, credential, deviceId }
})
after(() => daemon?.stop())

for (const mobile of [false, true]) {
  const device = mobile ? 'phone' : 'desktop'
  test(`${device}: assistant files load on demand across projects and render inertly`, async t => {
    const viewport = mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 }
    const activate = locator => mobile ? locator.tap() : locator.click()
    const requests = []
    const reads = []
    const { context, page } = await site.open(viewport, {
      isMobile: mobile,
      hasTouch: mobile,
      paired,
      daemons: [daemon.url],
      onSocket: socket => {
        socket.on('framesent', ({ payload }) => {
          const { method, params } = JSON.parse(payload)
          if (method === 'fs.preview') reads.push(params.path)
        })
      },
    })
    t.after(async () => {
      rmSync(join(cwd, 'chart.png'), { force: true })
      await context.close()
    })
    page.setDefaultTimeout(8000)
    await context.route(remote + '/**', route => {
      requests.push(route.request().url())
      return route.abort()
    })
    if (mobile) await page.getByTestId('show-sidebar').tap()
    await activate(page.getByTestId('open-resume'))
    await activate(page.getByTestId('resume-all'))
    await activate(page.getByRole('option').filter({ hasText: 'Preview samples' }))
    const turn = page.locator('[data-role="reply"]')
    const button = name => turn.getByRole('button', { name, exact: true })
    await button('Chart').waitFor()
    const external = turn.getByRole('link', { name: 'External' })
    assert.equal(await external.getAttribute('href'), remote + '/outside.png')
    assert.equal(await external.getAttribute('target'), '_blank')
    assert.equal((await turn.locator('pre code').innerText()).trim(), 'fenced.png')
    // The fence toolbar has its own Copy button; the path itself is plain code.
    assert.equal(await turn.locator('pre code button, pre button code').count(), 0)
    assert.deepEqual(reads, [])

    // There was no PNG at render time. Generate one locally before activation.
    const png = await page.evaluate(() => {
      window.addEventListener('message', e => {
        if (e.data === 'preview-ran') document.body.dataset.previewRan = 'message'
      })
      const canvas = document.createElement('canvas')
      canvas.width = 23
      canvas.height = 17
      canvas.getContext('2d').fillRect(0, 0, 23, 17)
      return canvas.toDataURL().split(',')[1]
    })
    writeFileSync(join(cwd, 'chart.png'), Buffer.from(png, 'base64'))
    const back = page.getByTestId('file-preview-back')
    async function dismiss(escape = false) {
      if (escape) await page.keyboard.press('Escape')
      else await activate(back)
      await page.getByTestId('file-preview').waitFor({ state: 'detached' })
    }
    const preview = page.getByTestId('file-preview')
    const dialog = page.getByRole('dialog').filter({ has: preview })
    let firstBox
    async function watchLoading(label) {
      // A real local RPC can finish before Playwright returns from the click.
      const sample = await page.evaluateHandle(() => {
        const state = {}
        const observer = new MutationObserver(() => {
          const loading = document.querySelector('[data-testid="file-preview-loading"][role="status"]')
          if (!loading) return
          observer.disconnect()
          if (loading.checkVisibility()) state.box = loading.closest('[role="dialog"]').getBoundingClientRect().toJSON()
        })
        observer.observe(document.body, { childList: true, subtree: true })
        return state
      })
      return async () => {
        await page.getByTestId('file-preview-loading').waitFor({ state: 'detached' })
        const { box } = await sample.jsonValue()
        await sample.dispose()
        assert.ok(box?.width && box.height, `${label}: missing visible loading status`)
        const finalBox = await dialog.boundingBox()
        assert.ok(finalBox, `${label}: missing preview dialog`)
        firstBox ??= box
        for (const key of ['x', 'y', 'width', 'height']) {
          const values = [firstBox[key], box[key], finalBox[key]]
          assert.ok(Math.max(...values) - Math.min(...values) <= 1, `${label}: ${key} (first, loading, settled): ${values}`)
        }
      }
    }
    const image = page.getByTestId('file-preview-image')
    for (const [label, size] of [['Chart', [23, 17]], [drawing, [31, 19]]]) {
      const assertStable = await watchLoading(label)
      if (!mobile && label === 'Chart') await button(label).press('Enter')
      else await activate(button(label))
      assert.deepEqual(await image.evaluate(async img => {
        await img.decode()
        return [img.naturalWidth, img.naturalHeight]
      }), size)
      await assertStable()
      await dismiss(!mobile && label === 'Chart')
    }

    const assertReportStable = await watchLoading('Report')
    const url = page.url()
    await activate(button('Report'))
    const iframe = page.getByTestId('file-preview-html')
    assert.equal(await iframe.getAttribute('sandbox'), '')
    const frame = iframe.contentFrame()
    const heading = frame.getByRole('heading')
    assert.equal(await heading.innerText(), '预览 café 🌱')
    assert.equal(await heading.evaluate(el => getComputedStyle(el).color), 'rgb(17, 38, 59)')
    assert.equal(await frame.locator('script, [onerror], meta[http-equiv="refresh" i], a[href]').count(), 0)
    await assertReportStable()
    for (const control of [back, iframe]) {
      const box = await control.boundingBox()
      assert.ok(box.x >= 0 && box.y >= 0 && box.x + box.width <= viewport.width && box.y + box.height <= viewport.height, JSON.stringify(box))
    }
    await activate(frame.getByText('Leave preview'))
    assert.equal(await heading.evaluate(el => el.ownerDocument.URL), 'about:srcdoc')
    assert.equal(page.url(), url)
    await dismiss()

    for (const path of ['missing.png', 'denied.png']) {
      const assertStable = await watchLoading(path)
      await activate(button(path))
      assert.equal(await page.getByRole('alert').innerText(), 'File not found.')
      await assertStable()
      await dismiss(!mobile)
    }
    assert.deepEqual(reads, ['chart.png', drawing, join(cwd, '../../../proj/report.html'), 'missing.png', 'denied.png'])
    assert.deepEqual(requests, [])
    assert.equal(await page.locator('body').getAttribute('data-preview-ran'), null)
  })
}
