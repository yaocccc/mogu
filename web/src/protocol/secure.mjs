// @ts-check
// Browser and Node initiator for Mogu's single, non-negotiable Noise profile.
// No WebCrypto.subtle: crypto.getRandomValues is available on LAN HTTP too.
import { chacha20poly1305 } from '@noble/ciphers/chacha.js'
import { ristretto255, ristretto255_hasher, x25519 } from '@noble/curves/ed25519.js'
import { bytesToNumberLE } from '@noble/curves/utils.js'
import { hkdf } from '@noble/hashes/hkdf.js'
import { hmac } from '@noble/hashes/hmac.js'
import { sha256 } from '@noble/hashes/sha2.js'
import { concatBytes, randomBytes, utf8ToBytes } from '@noble/hashes/utils.js'

const protocol = 'mogu.noise.v1'
const pairContext = utf8ToBytes(protocol + '/pair')
const noiseName = utf8ToBytes('Noise_NNpsk0_25519_ChaChaPoly_SHA256')
const empty = new Uint8Array()
const zeroNonce = new Uint8Array(12)
const maxRecord = 65535
const maxFragment = maxRecord - 16 - 1 // Poly1305 tag and encrypted continuation flag

/** @param {boolean} ok */
function check(ok) {
  if (!ok) throw new Error('Invalid secure channel')
}

// filippo.io/cpace (24d601e2e469): ristretto255, SHA-256, uint16 BE fields.
// The PIN is never used directly as a Noise PSK (offline dictionary attack).
/** @param {Uint8Array} password */
function startPair(password) {
  const fields = ['cpace-r255', 'client', 'daemon'].map(utf8ToBytes).concat([pairContext])
  const info = concatBytes(...fields.flatMap(b => [Uint8Array.of(0, b.length), b]))
  const salt = randomBytes(16)
  const derive = ristretto255_hasher.deriveToCurve
  if (!derive) throw new Error('Missing Ristretto255 map')
  const generator = derive(hkdf(sha256, password, salt, info, 64))
  const scalar = ristretto255.Point.Fn.create(bytesToNumberLE(randomBytes(64)))
  check(scalar !== 0n && !generator.is0())
  const hello = concatBytes(salt, generator.multiply(scalar).toBytes())
  return {
    hello,
    /** @param {Uint8Array} reply */
    finish(reply) {
      check(reply.length === 32)
      const shared = ristretto255.Point.fromBytes(reply).multiply(scalar)
      check(!shared.is0())
      const transcript = concatBytes(hello, reply)
      const psk = hmac(sha256, transcript, shared.toBytes())
      return startNoise(psk, concatBytes(pairContext, transcript))
    },
  }
}

/** @param {Uint8Array} verifier */
function startDevice(verifier) {
  const nonce = randomBytes(32)
  const tag = hmac(sha256, verifier, concatBytes(utf8ToBytes(protocol + '/lookup'), nonce))
  const psk = hmac(sha256, verifier, concatBytes(utf8ToBytes(protocol + '/key'), nonce))
  const noise = startNoise(psk, concatBytes(utf8ToBytes(protocol + '/ws'), nonce, tag))
  return { hello: concatBytes(nonce, tag, noise.hello), finish: noise.finish }
}

// Noise spec §§5, 9: -> psk, e; <- e, ee. Empty handshake payloads still
// have authentication tags. Every e in a PSK pattern also calls MixKey(e).
/** @param {Uint8Array} psk @param {Uint8Array} prologue */
function startNoise(psk, prologue) {
  const initial = sha256(noiseName)
  const mixed = hkdf(sha256, psk, initial, empty, 96) // MixKeyAndHash(psk)
  psk.fill(0)
  const secret = randomBytes(32)
  const e = x25519.getPublicKey(secret)
  const h = sha256(concatBytes(sha256(concatBytes(initial, prologue)), mixed.subarray(32, 64)))
  const ck = hkdf(sha256, e, mixed.subarray(0, 32), empty, 64)
  mixed.fill(0)
  const aad = sha256(concatBytes(h, e))
  const tag = chacha20poly1305(ck.subarray(32), zeroNonce, aad).encrypt(empty)
  const sentHash = sha256(concatBytes(aad, tag))
  return {
    hello: concatBytes(e, tag),
    /** @param {Uint8Array} reply */
    finish(reply) {
      check(reply.length === 48)
      const remote = reply.subarray(0, 32)
      const ee = x25519.getSharedSecret(secret, remote) // rejects low-order points
      const afterE = hkdf(sha256, remote, ck.subarray(0, 32), empty, 32)
      const afterEE = hkdf(sha256, ee, afterE, empty, 64)
      secret.fill(0)
      ee.fill(0)
      ck.fill(0)
      afterE.fill(0)
      const hash = sha256(concatBytes(sentHash, remote))
      chacha20poly1305(afterEE.subarray(32), zeroNonce, hash).decrypt(reply.subarray(32))
      const keys = hkdf(sha256, empty, afterEE.subarray(0, 32), empty, 64) // Split
      afterEE.fill(0)
      return { send: cipher(keys.subarray(0, 32)), receive: cipher(keys.subarray(32)), keys }
    },
  }
}

/** @param {Uint8Array} key */
function cipher(key) {
  let counter = 0n
  return () => {
    check(counter < 0xffffffffffffffffn)
    const nonce = new Uint8Array(12)
    new DataView(nonce.buffer).setBigUint64(4, counter++, true)
    return chacha20poly1305(key, nonce)
  }
}

/**
 * Like a text WebSocket, but open means authenticated in both directions.
 * All frame processing is synchronous, including across UTF-8 boundaries.
 * @param {string} url @param {string} secret @param {boolean} [pairing]
 * @returns {import('./client').SocketLike}
 */
export function secureSocket(url, secret, pairing = false) {
  check(pairing ? /^\d{7}$/.test(secret) : /^mogu_dev_[A-Za-z0-9_-]{16,240}$/.test(secret))
  const raw = new WebSocket(url, pairing ? [protocol] : [protocol, 'mogu.rpc.v10'])
  raw.binaryType = 'arraybuffer'
  const writeLimit = pairing ? 1024 : 16 << 20
  const readLimit = pairing ? 4096 : 128 << 20
  const decoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true })
  /** @type {string[]} */
  const fragments = []
  let size = 0
  let state = 0
  /** @type {ReturnType<typeof startPair> | undefined} */
  let pair
  /** @type {ReturnType<typeof startNoise> | undefined} */
  let handshake
  /** @type {ReturnType<ReturnType<typeof startNoise>['finish']> | undefined} */
  let transport
  const timer = setTimeout(() => stop(true), 10_000)

  function stop(failed = false, code = 1006) {
    if (state >= 2) return
    state = 2
    clearTimeout(timer)
    secret = ''
    transport?.keys.fill(0)
    transport = handshake = pair = undefined
    fragments.length = 0
    raw.onmessage = raw.onopen = raw.onclose = raw.onerror = null
    // Neither close reasons nor peer-controlled exceptions cross this boundary.
    try { raw.close() } catch { /* already closed */ }
    queueMicrotask(() => {
      state = 3
      try { if (failed) socket.onerror?.({}) } finally { socket.onclose?.({ code }) }
    })
  }

  /** @param {Uint8Array} bytes */
  function write(bytes) {
    if (!transport || raw.readyState !== 1) throw new Error('Socket not open')
    for (let i = 0; i < bytes.length; i += maxFragment) {
      const end = Math.min(i + maxFragment, bytes.length)
      const piece = concatBytes(Uint8Array.of(end < bytes.length ? 1 : 0), bytes.subarray(i, end))
      raw.send(transport.send().encrypt(piece))
    }
  }

  /** @type {import('./client').SocketLike} */
  const socket = {
    onopen: null, onmessage: null, onerror: null, onclose: null,
    get readyState() { return state },
    close() { stop(false, 1000) },
    send(text) {
      check(state === 1 && typeof text === 'string' && text.length > 0)
      if (text.length > writeLimit) throw new RangeError('Message exceeds maximum size')
      const bytes = utf8ToBytes(text)
      if (bytes.length > writeLimit) throw new RangeError('Message exceeds maximum size')
      try { write(bytes) } catch {
        stop(true) // never resume a partially written message or reuse a nonce
        throw new Error('Secure write failed')
      }
    },
  }

  raw.onopen = () => {
    try {
      check(raw.protocol === protocol)
      const verifier = sha256(utf8ToBytes(secret))
      if (pairing) {
        pair = startPair(verifier)
        secret = ''
        raw.send(pair.hello)
      } else {
        handshake = startDevice(verifier)
        raw.send(handshake.hello)
      }
      verifier.fill(0)
    } catch { stop(true) }
  }

  /** @param {Uint8Array} packet */
  function receive(packet) {
    if (pair) {
      handshake = pair.finish(packet)
      pair = undefined
      raw.send(handshake.hello)
      return
    }
    if (handshake) {
      transport = handshake.finish(packet)
      handshake = undefined
      if (pairing) return true
      // Prove possession of the actual credential only after checking msg 2.
      write(utf8ToBytes(secret))
      secret = ''
      return
    }
    if (!transport || packet.length < 18 || packet.length > maxRecord) throw new Error('Invalid record')
    if (!state) check(packet.length === 19) // encrypted final flag and 'ok'
    const plain = transport.receive().decrypt(packet)
    if (!state) {
      check(plain[0] === 0 && plain[1] === 111 && plain[2] === 107)
      return true
    }
    const more = plain[0] === 1
    check(more ? packet.length === maxRecord : plain[0] === 0)
    size += plain.length - 1
    check(size <= readLimit && (!more || size < readLimit))
    const text = decoder.decode(plain.subarray(1), { stream: more })
    if (more) {
      fragments.push(text)
      return
    }
    size = 0
    if (!fragments.length) return text
    fragments.push(text)
    const message = fragments.join('')
    fragments.length = 0
    return message
  }

  raw.onmessage = ev => {
    let message
    try {
      if (!(ev.data instanceof ArrayBuffer)) throw new Error('Binary frame required')
      message = receive(new Uint8Array(ev.data))
    } catch { return stop(true) }
    if (message === true) {
      clearTimeout(timer)
      state = 1
      socket.onopen?.({})
    } else if (message !== undefined) socket.onmessage?.({ data: message })
  }
  raw.onerror = () => stop(true)
  raw.onclose = ev => stop(state === 0 || ev.code !== 1000, ev.code)
  return socket
}
