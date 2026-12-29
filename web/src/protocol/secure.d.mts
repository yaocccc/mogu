import type { SocketLike } from './client'

export const PIN_RE: RegExp

/** Authenticate with a device credential or a single-use pairing invite. */
export function secureSocket(url: string, secret: string, pairing?: boolean): SocketLike
