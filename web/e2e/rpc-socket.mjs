// Imported ONLY by the sandbox's RPC fixture build. Wrap the *application*
// side: pairing, authentication and all on-wire records use real secure.mjs.
import { secureSocket as connect } from '../src/protocol/secure.mjs'

export function secureSocket(url, secret, pairing) {
  const socket = connect(url, secret, pairing)
  const { __observeRPC: observe, __routeRPC: route } = globalThis
  if (pairing || (!observe && !route)) return socket
  const id = crypto.randomUUID()
  const filter = globalThis.__observeRPCFilter
  const forward = (event, data) => {
    if (!observe) return
    if (filter) {
      const allow = filter[event]
      if (allow === false) return
      if (Array.isArray(allow) && !allow.some(needle => data.includes(needle))) return
    }
    observe(id, event, data)
  }
  const app = {
    get readyState() { return socket.readyState },
    close: () => socket.close(),
    send(data) {
      forward('framesent', data)
      if (!route) return socket.send(data)
      route(id, 'request', data).then(reply => {
        if (socket.readyState !== 1) return
        if (reply) app.onmessage?.({ data: reply })
        else socket.send(data)
      })
    },
  }
  // Deliver fixture events in the same browser task as a simulated input.
  globalThis.__onRPCSocket?.(frame => app.onmessage?.({ data: JSON.stringify(frame) }))
  socket.onopen = ev => app.onopen?.(ev)
  socket.onclose = ev => app.onclose?.(ev)
  socket.onerror = ev => app.onerror?.(ev)
  socket.onmessage = ({ data }) => {
    forward('framereceived', data)
    if (!route) return app.onmessage?.({ data })
    route(id, 'response', data).then(replacement => {
      if (socket.readyState === 1) app.onmessage?.({ data: replacement ?? data })
    })
  }
  return app
}
