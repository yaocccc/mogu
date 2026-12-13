// Production JS against the sandboxed Go server, without a JSON fixture.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { secureSocket } from '../src/protocol/secure.mjs'
import { control, env, pairDevice } from './helpers.mjs'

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
  assert.deepEqual(reply, [[1, 1], [2, 1]])
  const closed = new Promise(resolve => { socket.onclose = resolve })
  await control('/pairing/revoke', { id: deviceId })
  await closed
  const refusal = await refused(secureSocket(env.url, credential))
  assert.equal(refusal.code, 4401)
})
