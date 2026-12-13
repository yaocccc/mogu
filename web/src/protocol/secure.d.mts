import type { SocketLike } from './client'

/** Authenticate a paired device, or use a seven-digit PIN when pairing. */
export function secureSocket(url: string, secret: string, pairing?: boolean): SocketLike
