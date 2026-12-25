import { computed, markRaw, shallowReactive, type Component } from 'vue'
import { t } from '@/lib/i18n'
import type { Item } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'

/**
 * Extension points. Features (src/features/<name>/index.ts) plug into the
 * app only through these registries, so they can be developed in parallel
 * without importing each other's files. Every register* returns a function
 * that removes the registration (used by tests and hot reload).
 *
 * The signatures in this file are frozen: change them only together with
 * every feature that uses them.
 */

export type Unregister = () => void

function ordered<T extends { order?: number }>(list: T[]): T[] {
  // Stable sort preserves registration order for equal priorities.
  return list.sort((a, b) => (a.order ?? 0) - (b.order ?? 0))
}

function register<T>(list: T[], entry: T): Unregister {
  list.push(entry)
  return () => {
    const i = list.indexOf(entry)
    if (i >= 0) list.splice(i, 1)
  }
}

// ---- tool cards ----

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
  /** Card shown in the transcript. */
  card: Component
  /** Optional full view opened in the details pane ("View ↗"). */
  detail?: Component
  /** Optional finer match, e.g. on item.details.kind; checked before plain name matches. */
  match?: (item: Item) => boolean
  order?: number
}

interface ToolEntry extends ToolCardSpec {
  name: string
}

const toolCards = shallowReactive<ToolEntry[]>([])
const orderedTools = computed(() => ordered(toolCards.slice()))

/**
 * registerToolCard renders tool items named `name` (Item.toolName) with
 * `card`. The name "*" is the fallback for every other tool.
 */
export function registerToolCard(name: string, spec: ToolCardSpec): Unregister {
  const entry: ToolEntry = { name, ...spec, card: markRaw(spec.card), detail: spec.detail ? markRaw(spec.detail) : undefined }
  return register(toolCards, entry)
}

/** Prefer a resolved tool display; otherwise matchers, then the name, then "*". */
export function resolveToolCard(item: Item): ToolCardSpec | undefined {
  if (item.display?.plugin && (item.role === 'tool' || item.role === 'toolResult')) {
    const card = regionComponents('tool.display.card').at(-1)
    if (card) return { card, detail: regionComponents('tool.generic.detail').at(-1) }
  }
  const named = orderedTools.value.filter((e) => e.name === item.toolName || e.name === '*')
  const withMatch = named.filter((e) => e.match && e.name !== '*')
  for (let i = withMatch.length - 1; i >= 0; i--) if (withMatch[i].match!(item)) return withMatch[i]
  const exact = named.filter((e) => !e.match && e.name === item.toolName)
  if (exact.length) return exact[exact.length - 1]
  const fallback = named.filter((e) => e.name === '*' && (!e.match || e.match(item)))
  return fallback[fallback.length - 1]
}

// ---- message actions ----

export interface MessageActionContext extends ToolCardProps {
  /** Index of the item in the transcript. */
  index: number
}

export interface MessageAction {
  id: string
  /** Button text (call t() inside so it follows the language). */
  label: () => string
  /** Icon name of src/ui/Icon.vue. */
  icon?: string
  when?: (ctx: MessageActionContext) => boolean
  run: (ctx: MessageActionContext) => void | Promise<void>
  order?: number
}

const messageActionList = shallowReactive<{ role: string; action: MessageAction; order?: number }[]>([])
const orderedMessageActions = computed(() => ordered(messageActionList.slice()))

/** registerMessageAction adds a hover action to messages of `role` ("*" for all). */
export function registerMessageAction(role: string, action: MessageAction): Unregister {
  const entry = { role, action, order: action.order }
  return register(messageActionList, entry)
}

/** messageActions lists the actions that apply to ctx, in order. */
export function messageActions(ctx: MessageActionContext): MessageAction[] {
  return orderedMessageActions.value
    .filter((e) => (e.role === ctx.item.role || e.role === '*') && (!e.action.when || e.action.when(ctx)))
    .map((e) => e.action)
}

// ---- regions ----

/**
 * Named places in the app shell. Single regions show the last registered
 * component (a feature may replace a default); list regions show all.
 *
 *   sidebar          single  the sidebar (drawer on narrow screens)
 *   main.empty       single  empty draft or conversation
 *   main.home        single  project dashboard without an active tab
 *   main.header      list    above the transcript
 *   header.context   single  context usage, plus Git on desktop
 *   transcript       single  TranscriptView (props: TranscriptProps)
 *   transcript.after list    end of the transcript's scrolling column, after
 *                            the messages (props: TranscriptAfterProps); not
 *                            shown in read-only views
 *   transcript.overlay list  positioned over the active chat viewport,
 *                            outside its scrolling column (not in read-only views)
 *   composer         single  the input area of the active tab
 *   composer.metrics single  phone run statistics on a separate line
 *   composer.above   list    between transcript and composer (queues, widgets)
 *   composer.footer  list    extension widgets below the editor
 *   overlay          list    always mounted: dialogs, listeners, global keys
 *   inspector        single  frame of the details pane (ui.inspector pages)
 *   toasts           single  notification stack
 *   sidebar.daemon   single  the daemon switcher at the left of the sidebar footer
 *   connect          single  the connect screen's card (no daemon connected)
 */
export type RegionId =
  | 'sidebar'
  | 'main.home'
  | 'main.empty'
  | 'main.header'
  | 'header.context'
  | 'transcript'
  | 'transcript.after'
  | 'transcript.overlay'
  | 'composer'
  | 'composer.metrics'
  | 'composer.above'
  | 'composer.footer'
  | 'overlay'
  | 'inspector'
  | 'toasts'
  | 'sidebar.daemon'
  | 'connect'
  | (string & {})

export interface RegionEntry {
  id: string
  component: Component
  order?: number
  /** Hidden while it returns false. */
  when?: () => boolean
}

const regionList = shallowReactive<RegionEntry[]>([])
const orderedRegions = computed(() => ordered(regionList.slice()))

export function registerRegion(id: RegionId, component: Component, opts: { order?: number; when?: () => boolean } = {}): Unregister {
  const entry: RegionEntry = { id, component: markRaw(component), order: opts.order, when: opts.when }
  return register(regionList, entry)
}

/** regionComponents lists a region's visible components, in order. */
export function regionComponents(id: RegionId): Component[] {
  return orderedRegions.value.filter((e) => e.id === id && (!e.when || e.when())).map((e) => e.component)
}

/** Props of the 'transcript' region (TranscriptView). Frozen. */
export interface TranscriptProps {
  items: Item[]
  /** Hide actions that change anything (read-only sessions). */
  readonly?: boolean
  /** Session handle of the items ('' when none). */
  session?: string
}

/**
 * The main column shared by the transcript and everything under it (the
 * composer and composer.above): the same width and side padding, so their
 * edges line up. Put content inside an element with this class. Its text is
 * at most --mg-column wide (760, 900 or 1200px; the user's width setting, set on
 * <html> by src/stores/ui.ts), and it narrows with the window or when the
 * details pane takes room.
 */
export const COLUMN_CLASS = 'mx-auto w-full max-w-[calc(var(--mg-column,900px)+3rem)] px-4 sm:px-6'

/** Kept for extensions. Overlay scroll indicators always leave this at 0px. */
export const GUTTER_VAR = '--mg-transcript-gutter'

/** Props of the 'transcript.after' region (inline extension dialogs). */
export interface TranscriptAfterProps {
  tab: Tab | null
  session: string
  readonly: boolean
}

// ---- commands ----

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

// ---- settings sections ----

export interface SettingsSection {
  id: string
  title: () => string
  component: Component
  order?: number
}

const settingsList = shallowReactive<SettingsSection[]>([])
const orderedSettings = computed(() => ordered([...new Map(settingsList.map(s => [s.id, s])).values()]))

export function registerSettingsSection(section: SettingsSection): Unregister {
  const entry = { ...section, component: markRaw(section.component) }
  return register(settingsList, entry)
}

export function settingsSections(): SettingsSection[] {
  return orderedSettings.value.slice()
}
