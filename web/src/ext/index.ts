import { computed, shallowReactive, type Component } from 'vue'
import { t } from '@/lib/i18n'
import type { Item } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'

export type Unregister = () => void

function ordered<T extends { order?: number }>(list: T[]): T[] {
  return list.sort((a, b) => (a.order ?? 0) - (b.order ?? 0))
}

function register<T>(list: T[], entry: T): Unregister {
  list.push(entry)
  return () => {
    const i = list.indexOf(entry)
    if (i >= 0) list.splice(i, 1)
  }
}

// ---- shared layout & view prop contracts ----

/** Props every tool card and tool detail component receives. */
export interface ToolCardProps {
  item: Item
  /** The tab whose transcript shows the card; null in read-only views. */
  tab: Tab | null
  /** The session handle the item belongs to ('' when unknown). */
  session: string
  readonly: boolean
}

export interface ToolCardSpec {
  card: Component
  detail?: Component
}

export interface MessageActionContext extends ToolCardProps {
  /** Index of the item in the transcript. */
  index: number
}

export interface MessageAction {
  id: string
  label: () => string
  icon?: string
  when?: (ctx: MessageActionContext) => boolean
  run: (ctx: MessageActionContext) => void | Promise<void>
  order?: number
}

export interface TranscriptProps {
  items: Item[]
  readonly?: boolean
  session?: string
}

/**
 * The main column shared by the transcript and everything under it (the
 * composer and its header rows): the same width and side padding, so their
 * edges line up. Put content inside an element with this class.
 */
export const COLUMN_CLASS = 'mx-auto w-full max-w-[calc(var(--mg-column,900px)+3rem)] px-4 sm:px-6'

export interface TranscriptAfterProps {
  tab: Tab | null
  session: string
  readonly: boolean
}

// ---- client /slash commands ----

export interface CommandContext {
  tab: Tab | null
  /** Text after the command name, trimmed. */
  args: string
}

export interface CommandSpec {
  /** Name without the slash, e.g. "new". */
  name: string
  description: () => string
  /** Hint for arguments, shown in completion (e.g. "[name]"). */
  args?: string
  available?: (ctx: CommandContext) => boolean
  run: (ctx: CommandContext) => void | Promise<void>
  order?: number
}

const commandList = shallowReactive<CommandSpec[]>([])
const commandMap = computed(() => new Map(commandList.map(c => [c.name, c])))
const orderedCommands = computed(() => ordered([...commandMap.value.values()]))

/** registerCommand adds a client command ("/name"). Later registrations win. */
export function registerCommand(spec: CommandSpec): Unregister {
  return register(commandList, spec)
}

/** Built-in command descriptions follow the UI language even after registration. */
export function registerBuiltin(
  name: string, title: [en: string, zh: string], run: CommandSpec['run'],
  options: Pick<CommandSpec, 'args' | 'available' | 'order'> = {},
): Unregister {
  return registerCommand({ name, description: () => t(...title), run, ...options })
}

export function commands(): CommandSpec[] {
  return orderedCommands.value.slice()
}

export function findCommand(name: string): CommandSpec | undefined {
  return commandMap.value.get(name)
}

/**
 * parseCommand splits "/name args". It returns null for text that is not a
 * registered client command; such text goes to the backend as a prompt.
 */
export function parseCommand(text: string): { spec: CommandSpec; args: string } | null {
  const m = /^\/([A-Za-z][\w:.-]*)(?:\s+([\s\S]*))?$/.exec(text.trim())
  if (!m) return null
  const spec = findCommand(m[1])
  return spec ? { spec, args: (m[2] ?? '').trim() } : null
}

/** runCommand runs a client command; false when the text is not one. */
export function runCommand(text: string, tab: Tab | null): boolean {
  const parsed = parseCommand(text)
  if (!parsed) return false
  const ctx = { tab, args: parsed.args }
  if (parsed.spec.available && !parsed.spec.available(ctx)) return false
  void parsed.spec.run(ctx)
  return true
}
