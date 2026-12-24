// Production JS against the sandboxed Go server, without a JSON fixture.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { chromium, devices } from 'playwright-core'
import { secureSocket } from '../src/protocol/secure.mjs'
import { control, env, pairDevice, serve, startDaemon } from './helpers.mjs'

test('remembered Web pairing reconnects on mobile HTTP without a secure context', { timeout: 30000 }, async t => {
  const server = await serve()
  t.after(() => server.close())
  // Loopback would be a secure context. Keep the sandbox on loopback but
  // give both servers the same non-localhost name, like a LAN deployment.
  const origin = server.base.replace('127.0.0.1', 'mogu.test')
  const url = env.url.replace('127.0.0.1', 'mogu.test')
  const browser = await chromium.launch({
    executablePath: process.env.MOGU_CHROMIUM || undefined,
    args: ['--host-resolver-rules=MAP mogu.test 127.0.0.1', '--no-proxy-server'],
  })
  t.after(() => browser.close())
  const { credential, deviceId } = await pairDevice('remembered mobile')
  t.after(() => control('/pairing/revoke', { id: deviceId }))
  // Before auth v2 a remembered profile already stored {url, credential}.
  const profile = { id: 'phone', url, deviceId, remember: true }
  const context = await browser.newContext({
    ...devices['Pixel 7'],
    storageState: { cookies: [], origins: [{ origin, localStorage: [
      { name: 'mogu.web.v1:daemons', value: JSON.stringify({ v: 1, current: profile.id, profiles: [profile] }) },
      { name: 'mogu.web.v1:daemon-credential:phone', value: JSON.stringify({ url, credential }) },
    ] }] },
  })
  const page = await context.newPage()
  const sockets = []
  page.on('websocket', socket => {
    const wire = { path: new URL(socket.url()).pathname, replies: [] }
    sockets.push(wire)
    socket.on('framereceived', ({ payload }) => {
      if (wire.replies.length < 2) wire.replies.push(payload.length)
    })
  })
  await page.goto(origin)
  assert.equal(await page.evaluate(() => window.isSecureContext), false)
  await page.getByTestId('home').waitFor({ timeout: 10000 })
  await page.reload()
  await page.getByTestId('home').waitFor({ timeout: 10000 })
  // Noise msg2, sealed ok; no pairing window or additional PIN entry.
  assert.deepEqual(sockets, Array(2).fill({ path: '/ws', replies: [48, 19] }))
})

async function refused(socket) {
  try {
    return await new Promise((resolve, reject) => {
      socket.onopen = () => reject(new Error('unexpected authenticated connection'))
      socket.onclose = resolve
    })
  } finally { socket.close() }
}

test('a wrong PIN never opens the channel and each CPace attempt counts', { timeout: 20000 }, async () => {
  const { invite, windowId } = await control('/pairing/open', {})
  const wrong = invite === '0000000' ? '0000001' : '0000000'
  const url = new URL('pair', env.url).href
  try {
    for (let i = 0; i < 5; i++) {
      assert.equal((await control('/pairing/status')).state, 'open')
      await refused(secureSocket(url, wrong, true))
    }
    // The last close can reach us before the server releases its reservation.
    for (let i = 0; i < 50; i++) {
      if ((await control('/pairing/status')).state === 'idle') return
      await new Promise(resolve => setTimeout(resolve, 20))
    }
    assert.fail('pairing window still open after five wrong PINs')
  } finally {
    if ((await control('/pairing/status')).windowId === windowId) await control('/pairing/cancel', { windowId })
  }
})

test('encrypted RPC spans records; revocation closes live and new connections', { timeout: 20000 }, async t => {
  const { credential, deviceId } = await pairDevice('large RPC')
  const socket = secureSocket(env.url, credential)
  t.after(() => socket.close())
  const reply = await new Promise((resolve, reject) => {
    socket.onclose = () => reject(new Error('closed before RPC reply'))
    // The extra parameter is ignored, but it takes three records to parse
    // this request. Also verify the next message uses the right nonce.
    socket.onopen = () => {
      socket.send(JSON.stringify({ id: 1, method: 'daemon.info', params: { text: '中文'.repeat(24000) } }))
      socket.send(JSON.stringify({ id: 2, method: 'daemon.info' }))
    }
    const replies = []
    socket.onmessage = e => {
      const f = JSON.parse(e.data)
      if (f.id) replies.push([f.id, f.result?.protocol])
      if (replies.length === 2) resolve(replies)
    }
  })
  assert.deepEqual(reply, [[1, 8], [2, 8]])
  const closed = new Promise(resolve => { socket.onclose = resolve })
  await control('/pairing/revoke', { id: deviceId })
  await closed
  const refusal = await refused(secureSocket(env.url, credential))
  assert.equal(refusal.code, 4401)
})

test('mogud --web-dir hosts static WebUI (same-port #pin= and dedicated --web-listen)', { timeout: 30000 }, async t => {
  const browser = await chromium.launch({ executablePath: process.env.MOGU_CHROMIUM || undefined })
  t.after(() => browser.close())

  const pairViaLink = async (d, link) => {
    const ctx = await browser.newContext({ locale: 'en-US' })
    t.after(() => ctx.close())
    const page = await ctx.newPage()
    await page.goto(link)
    await page.getByTestId('daemon-pair').waitFor({ timeout: 10000 })
    assert.equal(new URL(page.url()).hash, '', 'PIN fragment stayed in address bar')
    assert.equal(await page.getByTestId('connect-url').inputValue(), d.url)
    await page.getByTestId('connect-submit').click()
    const check = (await page.getByTestId('pair-check').textContent()).trim()
    await control('/pairing/approve', { check }, d.socket)
    await page.getByTestId('home').waitFor({ timeout: 10000 })
    await ctx.close()
  }

  // 1. Same-port mode: WebUI + /ws share one port, paired via compact #pin= link.
  const same = await startDaemon('web-same', ['--web-dir', env.dist])
  t.after(() => same.stop())
  assert.equal(same.webUrls.length, 1)
  const w1 = await control('/pairing/open', {}, same.socket)
  await pairViaLink(same, `${same.webUrls[0]}#pin=${w1.invite}`)

  // 2. Dedicated-port mode: --web-listen serves only WebUI; --listen serves only WS/healthz.
  const ded = await startDaemon('web-port', ['--web-dir', env.dist, '--web-listen', '127.0.0.1:0'])
  t.after(() => ded.stop())
  assert.equal(ded.webUrls.length, 1)
  assert.notEqual(new URL(ded.webUrls[0]).port, new URL(ded.url).port)
  const daemonBase = ded.url.replace(/^ws/, 'http').replace(/\/ws$/, '/')
  assert.equal((await fetch(daemonBase)).status, 404)
  assert.equal((await fetch(ded.webUrls[0] + 'healthz')).status, 404)
  const w2 = await control('/pairing/open', {}, ded.socket)
  await pairViaLink(ded, `${ded.webUrls[0]}#daemon=${encodeURIComponent(ded.url)}&pin=${w2.invite}`)
})
