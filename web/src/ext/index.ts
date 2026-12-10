import { inject, markRaw, provide, shallowReactive, type Component, type InjectionKey } from 'vue'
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
  return list
    .map((v, i) => [v, i] as const)
    .sort((a, b) => (a[0].order ?? 0) - (b[0].order ?? 0) || a[1] - b[1])
    .map(([v]) => v)
}

function remover<T>(list: T[], entry: T): Unregister {
  return () => {
    const i = list.indexOf(entry)
    if (i >= 0) list.splice(i, 1)
  }
}

// ---- tool cards ----

/** Props every tool card and tool detail component receives. */
export interface ToolCardProps {
  item: Item
  /** The tab whose transcript shows the card; null in read-only recordings. */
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

/**
 * registerToolCard renders tool items named `name` (Item.toolName) with
 * `card`. The name "*" is the fallback for every other tool.
 */
export function registerToolCard(name: string, spec: ToolCardSpec): Unregister {
  const entry: ToolEntry = { name, ...spec, card: markRaw(spec.card), detail: spec.detail ? markRaw(spec.detail) : undefined }
  toolCards.push(entry)
  return remover(toolCards, entry)
}

/** resolveToolCard picks the card for an item: matchers, then the name, then "*". */
export function resolveToolCard(item: Item): ToolCardSpec | undefined {
  const named = ordered(toolCards.filter((e) => e.name === item.toolName || e.name === '*'))
  const withMatch = named.filter((e) => e.match && e.name !== '*')
  for (let i = withMatch.length - 1; i >= 0; i--) if (withMatch[i].match!(item)) return withMatch[i]
  const exact = named.filter((e) => !e.match && e.name === item.toolName)
  if (exact.length) return exact[exact.length - 1]
  const fallback = named.filter((e) => e.name === '*' && (!e.match || e.match(item)))
  return fallback[fallback.length - 1]
}

// ---- message actions ----

export interface MessageActionContext {
  item: Item
  /** Index of the item in the transcript. */
  index: number
  tab: Tab | null
  session: string
  readonly: boolean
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

/** registerMessageAction adds a hover action to messages of `role` ("*" for all). */
export function registerMessageAction(role: string, action: MessageAction): Unregister {
  const entry = { role, action, order: action.order }
  messageActionList.push(entry)
  return remover(messageActionList, entry)
}

/** messageActions lists the actions that apply to ctx, in order. */
export function messageActions(ctx: MessageActionContext): MessageAction[] {
  return ordered(messageActionList.filter((e) => e.role === ctx.item.role || e.role === '*'))
    .map((e) => e.action)
    .filter((a) => !a.when || a.when(ctx))
}

// ---- regions ----

/**
 * Named places in the app shell. Single regions show the last registered
 * component (a feature may replace a default); list regions show all.
 *
 *   sidebar          single  the sidebar (drawer on narrow screens)
 *   main.empty       single  shown instead of the transcript for empty tabs
 *   main.header      list    above the transcript
 *   transcript       single  TranscriptView (props: TranscriptProps)
 *   transcript.after list    end of the transcript's scrolling column, after
 *                            the messages (props: TranscriptAfterProps); not
 *                            shown in read-only recordings
 *   composer         single  the input area of the active tab
 *   composer.above   list    between transcript and composer (queues, widgets)
 *   composer.footer  list    inside the composer footer (model, context, git)
 *   overlay          list    always mounted: dialogs, listeners, global keys
 *   inspector        single  frame of the details pane (ui.inspector pages)
 *   toasts           single  notification stack
 *   sidebar.daemon   single  the daemon switcher at the left of the sidebar footer
 *   connect          single  the connect screen's card (no daemon connected)
 */
export type RegionId =
  | 'sidebar'
  | 'main.empty'
  | 'main.header'
  | 'transcript'
  | 'transcript.after'
  | 'composer'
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

export function registerRegion(id: RegionId, component: Component, opts: { order?: number; when?: () => boolean } = {}): Unregister {
  const entry: RegionEntry = { id, component: markRaw(component), order: opts.order, when: opts.when }
  regionList.push(entry)
  return remover(regionList, entry)
}

/** regionComponents lists a region's visible components, in order. */
export function regionComponents(id: RegionId): Component[] {
  return ordered(regionList.filter((e) => e.id === id && (!e.when || e.when()))).map((e) => e.component)
}

/** Props of the 'transcript' region (TranscriptView). Frozen. */
export interface TranscriptProps {
  items: Item[]
  /** Hide actions that change anything (Worker recordings, read-only sessions). */
  readonly?: boolean
  /** Session handle of the items ('' for recordings without one). */
  session?: string
}

/**
 * The main column shared by the transcript and everything under it (the
 * composer and composer.above): the same width and side padding, so their
 * edges line up. Put content inside an element with this class.
 */
export const COLUMN_CLASS = 'mx-auto w-full max-w-3xl px-4 sm:px-6'

/**
 * CSS variable with the width the transcript's scroll bar takes on the right
 * ("0px" without a transcript). The shell pads the area under the transcript
 * by it, so that area is centred on the same width as the messages.
 */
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

/** registerCommand adds a client command ("/name"). Later registrations win. */
export function registerCommand(spec: CommandSpec): Unregister {
  commandList.push(spec)
  return remover(commandList, spec)
}

export function commands(): CommandSpec[] {
  const byName = new Map<string, CommandSpec>()
  for (const c of commandList) byName.set(c.name, c)
  return ordered([...byName.values()])
}

export function findCommand(name: string): CommandSpec | undefined {
  return commands().find((c) => c.name === name)
}

/**
 * parseCommand splits "/name args". It returns null for text that is not a
 * registered client command; such text goes to Pi as a prompt.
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

export function registerSettingsSection(section: SettingsSection): Unregister {
  const entry = { ...section, component: markRaw(section.component) }
  settingsList.push(entry)
  return remover(settingsList, entry)
}

export function settingsSections(): SettingsSection[] {
  const byId = new Map<string, SettingsSection>()
  for (const s of settingsList) byId.set(s.id, s)
  return ordered([...byId.values()])
}

/**
 * The settings dialog previews every change at once. A section that keeps
 * its own preferences registers how to restore them: Cancel runs every
 * restore step (newest first); Done drops them.
 */
export interface SettingsPreviewContext {
  onCancel(restore: () => void): void
}

const settingsPreviewKey: InjectionKey<SettingsPreviewContext> = Symbol('mogu.settingsPreview')

/** provideSettingsPreview is called by the settings dialog. */
export function provideSettingsPreview(ctx: SettingsPreviewContext): void {
  provide(settingsPreviewKey, ctx)
}

/** useSettingsPreview returns the open dialog's context, or null outside it. */
export function useSettingsPreview(): SettingsPreviewContext | null {
  return inject(settingsPreviewKey, null)
}
