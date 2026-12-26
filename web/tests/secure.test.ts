// @vitest-environment node
// @vitest-environment node
import { afterEach, expect, it, vi } from 'vitest'
import {
  createCipheriv, createDecipheriv, createHash, createHmac, createPublicKey,
  diffieHellman, generateKeyPairSync, hkdfSync, randomFillSync,
} from 'node:crypto'
import { ristretto255_hasher } from '@noble/curves/ed25519.js'
import { secureSocket } from '../src/protocol/secure.mjs'

const credential = 'mogu_dev_localTestCredential0000001'
const pin = '0123456'
const protocol = 'mogu.noise.v1'
const empty = Buffer.alloc(0)
const digest = (value: string | Buffer) => createHash('sha256').update(value).digest()
const mac = (key: Buffer, value: Buffer) => createHmac('sha256', key).update(value).digest()

class Wire {
  static latest: Wire
  readyState = 1
  protocol = protocol
  sent: Buffer[] = []
  onopen?: () => void
  onmessage?: (ev: { data: unknown }) => void
  onclose?: (ev: { code: number }) => void
  constructor(readonly url: string, readonly protocols: string[]) { Wire.latest = this }
  send(data: Uint8Array) { this.sent.push(Buffer.from(data)) }
  receive(bytes: Uint8Array) { this.onmessage?.({ data: Uint8Array.from(bytes).buffer }) }
  close() { this.readyState = 3 }
}

function setup(pair = false) {
  // Simulate an insecure browser context: a CSPRNG but no crypto.subtle.
  vi.stubGlobal('crypto', { getRandomValues: randomFillSync })
  vi.stubGlobal('WebSocket', Wire)
  const url = pair ? 'ws://localhost/pair' : 'ws://localhost/ws'
  const ws = secureSocket(url, pair ? pin : credential, pair)
  const wire = Wire.latest
  expect([wire.url, wire.protocols]).toEqual([url, pair ? [protocol] : [protocol, 'mogu.rpc.v10']])
  const open = ws.onopen = vi.fn()
  const message = ws.onmessage = vi.fn()
  const error = ws.onerror = vi.fn()
  const closed = ws.onclose = vi.fn()
  return { wire, ws, open, message, error, closed }
}

afterEach(() => {
  Wire.latest.onclose?.({ code: 1000 })
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

// Independent responder using Node/OpenSSL, not the app's Noise/AEAD code.
function respond(wire: Wire, psk: Buffer, prologue: Buffer, first: Buffer) {
  const mix = (ck: Buffer, input: Buffer, length = 64) => Buffer.from(hkdfSync('sha256', input, ck, empty, length))
  const name = digest('Noise_NNpsk0_25519_ChaChaPoly_SHA256')
  const mixPSK = mix(name, psk, 96)
  const init = digest(Buffer.concat([digest(Buffer.concat([name, prologue])), mixPSK.subarray(32, 64)]))
  const peer = first.subarray(0, 32)
  const ck = mix(mixPSK.subarray(0, 32), peer)
  const hash = digest(Buffer.concat([init, peer]))
  decrypt(ck.subarray(32), 0, first.subarray(32), hash)
  const { publicKey, privateKey } = generateKeyPairSync('x25519')
  const ephemeral = Buffer.from(publicKey.export({ format: 'jwk' }).x!, 'base64url')
  const ee = diffieHellman({ privateKey, publicKey: createPublicKey({
    key: { kty: 'OKP', crv: 'X25519', x: peer.toString('base64url') }, format: 'jwk',
  }) })
  const afterEE = mix(mix(ck.subarray(0, 32), ephemeral).subarray(0, 32), ee)
  const aad = digest(Buffer.concat([digest(Buffer.concat([hash, first.subarray(32)])), ephemeral]))
  wire.receive(Buffer.concat([ephemeral, encrypt(afterEE.subarray(32), 0, empty, aad)]))
  const keys = mix(afterEE.subarray(0, 32), empty)
  let incoming = 0, outgoing = 0
  return {
    read: () => decrypt(keys.subarray(0, 32), incoming++, wire.sent.shift()!),
    record: (text: string | Buffer, flag = 0) => encrypt(keys.subarray(32), outgoing++, Buffer.concat([Buffer.of(flag), Buffer.from(text)])),
  }
}

function nonce(n: number) {
  const b = Buffer.alloc(12)
  b.writeBigUInt64LE(BigInt(n), 4)
  return b
}
function encrypt(key: Buffer, n: number, data: Buffer, aad = empty) {
  const c = createCipheriv('chacha20-poly1305', key, nonce(n), { authTagLength: 16 })
  c.setAAD(aad, { plaintextLength: data.length })
  return Buffer.concat([c.update(data), c.final(), c.getAuthTag()])
}
function decrypt(key: Buffer, n: number, data: Buffer, aad = empty) {
  const c = createDecipheriv('chacha20-poly1305', key, nonce(n), { authTagLength: 16 })
  c.setAAD(aad, { plaintextLength: data.length - 16 })
  c.setAuthTag(data.subarray(-16))
  return Buffer.concat([c.update(data.subarray(0, -16)), c.final()])
}

function device() {
  const client = setup()
  const { wire, ws, open } = client
  wire.onopen!()
  expect(ws.readyState).toBe(0)
  expect(() => ws.send('must not send')).toThrow()
  const first = wire.sent.shift()!
  expect(first.length).toBe(112)
  expect(first.includes(credential)).toBe(false)
  const derive = (use: string) => mac(digest(credential), Buffer.concat([Buffer.from(protocol + use), first.subarray(0, 32)]))
  expect(first.subarray(32, 64)).toEqual(derive('/lookup'))
  const server = respond(wire, derive('/key'), Buffer.concat([Buffer.from(protocol + '/ws'), first.subarray(0, 64)]), first.subarray(64))
  expect(open).not.toHaveBeenCalled()
  expect(wire.sent[0].includes(credential)).toBe(false)
  expect(server.read().toString()).toBe('\0' + credential)
  return { ...client, ...server }
}

it('opens after authenticated ok; fragments both ways, including mid-codepoint, with monotonic nonces', () => {
  const { wire, ws, open, message, read, record } = device()
  wire.receive(record('ok'))
  expect(open).toHaveBeenCalledOnce()
  expect(ws.readyState).toBe(1)
  const payload = 'a'.repeat(65517) + '🍄' + '文'.repeat(22000)
  ws.send(payload)
  expect(wire.sent.map(frame => frame.length)).toEqual([65535, 65535, 502])
  const pieces = [read(), read(), read()]
  expect(pieces.map(p => p[0])).toEqual([1, 1, 0])
  expect(Buffer.concat(pieces.map(p => p.subarray(1))).toString()).toBe(payload)
  for (const piece of pieces) {
    expect(message).not.toHaveBeenCalled()
    wire.receive(record(piece.subarray(1), piece[0]))
  }
  expect(message).toHaveBeenCalledWith({ data: payload })
  expect(() => ws.send('x'.repeat((16 << 20) + 1))).toThrow()
  expect(wire.sent).toHaveLength(0)
})

it('derives an authenticated pairing channel with the CPace transcript before sending the PIN', () => {
  const { ws, wire, open, message } = setup(true)
  wire.onopen!()
  const a = wire.sent.shift()!
  expect(a.length).toBe(48)
  expect(a.includes(pin)).toBe(false)
  // A responder scalar of one gives B = G(password), K = A's point.
  const context = Buffer.from(protocol + '/pair')
  const fields = ['cpace-r255', 'client', 'daemon', context.toString()]
  const info = Buffer.concat(fields.map(f => Buffer.concat([Buffer.of(0, f.length), Buffer.from(f)])))
  const uniform = hkdfSync('sha256', digest(pin), a.subarray(0, 16), info, 64)
  const b = Buffer.from(ristretto255_hasher.deriveToCurve!(new Uint8Array(uniform)).toBytes())
  wire.receive(b)
  const first = wire.sent.shift()!
  expect(first.length).toBe(48)
  expect(open).not.toHaveBeenCalled()
  const server = respond(wire, mac(Buffer.concat([a, b]), a.subarray(16)), Buffer.concat([context, a, b]), first)
  expect(open).toHaveBeenCalledOnce()
  expect(() => ws.send('文'.repeat(342))).toThrow()
  ws.send(pin)
  expect(wire.sent[0].includes(pin)).toBe(false)
  expect(server.read().toString()).toBe('\0' + pin)
  wire.receive(server.record('x'.repeat(4096)))
  expect(message).toHaveBeenCalledOnce()
  wire.receive(server.record('x'.repeat(4097)))
  expect(message).toHaveBeenCalledOnce()
  expect(wire.readyState).toBe(3)
})

it.each(['tag', 'replay', 'short continuation', 'bad flag', 'empty', 'bad utf8', 'oversize', 'plain', 'wrong ack'])('fails closed on %s', async kind => {
  const { wire, ws, record, error, closed, open, message } = device()
  const ack = record(kind === 'wrong ack' ? 'no' : 'ok')
  wire.receive(ack)
  switch (kind) {
    case 'tag': {
      wire.receive(record('x'.repeat(65518), 1))
      const end = record('last')
      end[1] ^= 1
      wire.receive(end)
      break
    }
    case 'replay': wire.receive(ack); break
    case 'short continuation': wire.receive(record('short', 1)); break
    case 'bad flag': wire.receive(record('data', 2)); break
    case 'empty': wire.receive(record('')); break
    case 'bad utf8': wire.receive(record(Buffer.of(0xff))); break
    case 'oversize': wire.receive(record('x'.repeat(65519))); break
    case 'plain': wire.onmessage!({ data: '{}' }); break
  }
  await Promise.resolve()
  expect(ws.readyState).toBe(3)
  expect(error).toHaveBeenCalledOnce()
  expect(closed).toHaveBeenCalledOnce()
  expect(open).toHaveBeenCalledTimes(kind === 'wrong ack' ? 0 : 1)
  expect(message).not.toHaveBeenCalled()
  expect(() => ws.send('after error')).toThrow()
})

it.each(['protocol', 'timeout', 'identity', 'low order', 'wrong key', 'length', 'cancel'])('does not expose credentials or downgrade on %s', async kind => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const { wire, ws, open, closed } = setup(kind === 'identity')
  if (kind === 'protocol') wire.protocol = 'mogu.v1'
  wire.onopen!()
  if (kind === 'timeout') vi.advanceTimersByTime(11_000)
  else if (kind === 'cancel') ws.close()
  else if (kind === 'identity') wire.receive(Buffer.alloc(32))
  else if (kind === 'wrong key') wire.receive(Buffer.alloc(48, 1))
  else if (kind === 'length') wire.receive(Buffer.alloc(49))
  else if (kind === 'low order') wire.receive(Buffer.alloc(48))
  await Promise.resolve()
  expect(wire.sent.length).toBe(kind === 'protocol' ? 0 : 1)
  expect(open).not.toHaveBeenCalled()
  expect(closed).toHaveBeenCalledOnce()
  expect(ws.readyState).toBe(3)
})
