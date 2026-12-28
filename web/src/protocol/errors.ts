import { Codes, type Error as WireError } from './types'

/** Client-side codes that never come from the daemon. */
export const LocalCodes = {
  /** The request was not sent: there is no open connection. Safe to retry. */
  NotConnected: 'not_connected',
  /** The daemon speaks another protocol version. */
  Incompatible: 'incompatible',
  /**
   * The daemon closed the connection with 4401: it did not accept the device
   * credential. Unauthenticated, so only a hint: never delete or replace the
   * saved credential because of it.
   */
  Unauthorized: 'unauthorized',
  /** The connection could not be opened (wrong URL, failed handshake or daemon down). */
  ConnectFailed: 'connect_failed',
  /** The reply could not be decoded. */
  BadReply: 'bad_reply',
  /** Not attempted: an https:// page needs wss:// (ws:// only to this computer). */
  Insecure: 'insecure',
  /** Not attempted: this browser has no device credential for the daemon. */
  NotPaired: 'not_paired',
} as const

/**
 * MoguError is every failure of a call: a daemon error (`code`, `reason`
 * from the wire) or a local one (`local` is true). Messages never contain
 * the credential.
 */
export class MoguError extends Error {
  readonly code: string
  readonly reason: string
  readonly local: boolean
  readonly notDelivered: boolean
  readonly deleteSubagents?: string
  readonly subagentCount?: number
  readonly subagentWorktreeCount?: number

  constructor(code: string, message: string, opts: Omit<WireError, 'code' | 'message'> & { local?: boolean } = {}) {
    super(message)
    this.name = 'MoguError'
    this.code = code
    this.reason = opts.reason ?? ''
    this.local = opts.local ?? false
    this.notDelivered = opts.notDelivered === true
    this.deleteSubagents = opts.deleteSubagents
    this.subagentCount = opts.subagentCount
    this.subagentWorktreeCount = opts.subagentWorktreeCount
  }

  static fromWire(e: WireError): MoguError {
    return new MoguError(String(e.code ?? Codes.Internal), String(e.message ?? ''), {
      reason: e.reason, notDelivered: e.notDelivered, deleteSubagents: e.deleteSubagents, subagentCount: e.subagentCount,
      subagentWorktreeCount: e.subagentWorktreeCount,
    })
  }
}

export const localError = (code: string, message: string) => new MoguError(code, message, { local: true })

export function isMoguError(e: unknown): e is MoguError {
  return e instanceof MoguError
}

export function errorCode(e: unknown): string {
  return isMoguError(e) ? e.code : ''
}

/** The action may or may not have happened: never retry it automatically. */
export function isUnknownOutcome(e: unknown): boolean {
  return errorCode(e) === Codes.Unknown
}


export function errorMessage(e: unknown): string {
  if (isMoguError(e)) return e.message || e.code
  if (e instanceof Error) return e.message
  return String(e)
}
