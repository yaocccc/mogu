import { ref } from 'vue'
import hljs from 'highlight.js/lib/core'
import type { LanguageFn } from 'highlight.js'

/**
 * Code highlighting languages. src/lib/markdown.ts registers the common set
 * of highlight.js; rarer languages, named by a file path (tool cards) or a
 * Markdown fence (```elixir), are loaded on demand, one small chunk each.
 * languageVersion changes when one arrives so views render again in color.
 * The output still goes through renderCode / renderMarkdown (sanitized).
 */

type Loader = () => Promise<{ default: LanguageFn }>

const LAZY: Record<string, Loader> = {
  c: () => import('highlight.js/lib/languages/c'),
  cpp: () => import('highlight.js/lib/languages/cpp'),
  csharp: () => import('highlight.js/lib/languages/csharp'),
  graphql: () => import('highlight.js/lib/languages/graphql'),
  java: () => import('highlight.js/lib/languages/java'),
  kotlin: () => import('highlight.js/lib/languages/kotlin'),
  less: () => import('highlight.js/lib/languages/less'),
  lua: () => import('highlight.js/lib/languages/lua'),
  makefile: () => import('highlight.js/lib/languages/makefile'),
  objectivec: () => import('highlight.js/lib/languages/objectivec'),
  perl: () => import('highlight.js/lib/languages/perl'),
  php: () => import('highlight.js/lib/languages/php'),
  'php-template': () => import('highlight.js/lib/languages/php-template'),
  'python-repl': () => import('highlight.js/lib/languages/python-repl'),
  r: () => import('highlight.js/lib/languages/r'),
  ruby: () => import('highlight.js/lib/languages/ruby'),
  rust: () => import('highlight.js/lib/languages/rust'),
  scss: () => import('highlight.js/lib/languages/scss'),
  sql: () => import('highlight.js/lib/languages/sql'),
  swift: () => import('highlight.js/lib/languages/swift'),
  vbnet: () => import('highlight.js/lib/languages/vbnet'),
  wasm: () => import('highlight.js/lib/languages/wasm'),
  dockerfile: () => import('highlight.js/lib/languages/dockerfile'),
  elixir: () => import('highlight.js/lib/languages/elixir'),
  erlang: () => import('highlight.js/lib/languages/erlang'),
  haskell: () => import('highlight.js/lib/languages/haskell'),
  scala: () => import('highlight.js/lib/languages/scala'),
  dart: () => import('highlight.js/lib/languages/dart'),
  protobuf: () => import('highlight.js/lib/languages/protobuf'),
  powershell: () => import('highlight.js/lib/languages/powershell'),
  latex: () => import('highlight.js/lib/languages/latex'),
  vim: () => import('highlight.js/lib/languages/vim'),
  clojure: () => import('highlight.js/lib/languages/clojure'),
  ocaml: () => import('highlight.js/lib/languages/ocaml'),
  nix: () => import('highlight.js/lib/languages/nix'),
  nginx: () => import('highlight.js/lib/languages/nginx'),
  cmake: () => import('highlight.js/lib/languages/cmake'),
  groovy: () => import('highlight.js/lib/languages/groovy'),
  julia: () => import('highlight.js/lib/languages/julia'),
  properties: () => import('highlight.js/lib/languages/properties'),
}

const EXT: Record<string, string> = {
  ts: 'typescript', tsx: 'typescript', mts: 'typescript', cts: 'typescript',
  js: 'javascript', jsx: 'javascript', mjs: 'javascript', cjs: 'javascript',
  json: 'json', jsonc: 'json', json5: 'json',
  py: 'python', pyi: 'python', go: 'go', rs: 'rust', rb: 'ruby', java: 'java',
  kt: 'kotlin', kts: 'kotlin', swift: 'swift', c: 'c', h: 'c',
  cc: 'cpp', cpp: 'cpp', cxx: 'cpp', hpp: 'cpp', hh: 'cpp', cs: 'csharp', php: 'php',
  sh: 'bash', bash: 'bash', zsh: 'bash', fish: 'bash',
  css: 'css', scss: 'scss', less: 'less',
  html: 'xml', htm: 'xml', xml: 'xml', svg: 'xml', vue: 'xml', svelte: 'xml',
  md: 'markdown', markdown: 'markdown', yml: 'yaml', yaml: 'yaml',
  toml: 'ini', ini: 'ini', cfg: 'ini', conf: 'ini', sql: 'sql', lua: 'lua',
  pl: 'perl', pm: 'perl', r: 'r', diff: 'diff', patch: 'diff', graphql: 'graphql', gql: 'graphql',
  mk: 'makefile', ex: 'elixir', exs: 'elixir', erl: 'erlang', hs: 'haskell',
  scala: 'scala', sc: 'scala', dart: 'dart', proto: 'protobuf', ps1: 'powershell',
  tex: 'latex', vim: 'vim', clj: 'clojure', cljs: 'clojure', edn: 'clojure',
  ml: 'ocaml', mli: 'ocaml', nix: 'nix', cmake: 'cmake', groovy: 'groovy', gradle: 'groovy',
  jl: 'julia', properties: 'properties',
}

const NAMES: Record<string, string> = {
  makefile: 'makefile', gnumakefile: 'makefile', dockerfile: 'dockerfile', containerfile: 'dockerfile',
  'cmakelists.txt': 'cmake', 'nginx.conf': 'nginx', '.bashrc': 'bash', '.zshrc': 'bash', '.profile': 'bash',
}

/** languageForPath guesses the highlight.js language of a file path ('' if unknown). */
export function languageForPath(path: string): string {
  const base = (path.split(/[\\/]/).pop() ?? '').toLowerCase()
  if (NAMES[base]) return NAMES[base]
  if (base.startsWith('dockerfile')) return 'dockerfile'
  const dot = base.lastIndexOf('.')
  return dot > 0 || (dot === 0 && base.length > 1) ? (EXT[base.slice(dot + 1)] ?? '') : ''
}

/** Fence names that select a lazy language before it is registered. */
const ALIASES: Record<string, string> = {
  h: 'c', cc: 'cpp', 'c++': 'cpp', hpp: 'cpp', cxx: 'cpp', 'h++': 'cpp', hxx: 'cpp',
  cs: 'csharp', 'c#': 'csharp', gql: 'graphql', jsp: 'java', kt: 'kotlin', kts: 'kotlin',
  mk: 'makefile', mak: 'makefile', make: 'makefile', mm: 'objectivec', objc: 'objectivec', 'obj-c': 'objectivec',
  pl: 'perl', pm: 'perl', pycon: 'python-repl', rb: 'ruby', gemspec: 'ruby', podspec: 'ruby', thor: 'ruby', irb: 'ruby',
  rs: 'rust', vb: 'vbnet',
  docker: 'dockerfile', ex: 'elixir', exs: 'elixir', erl: 'erlang', hs: 'haskell', sc: 'scala',
  proto: 'protobuf', ps: 'powershell', ps1: 'powershell', pwsh: 'powershell', tex: 'latex',
  clj: 'clojure', cljs: 'clojure', ml: 'ocaml', jl: 'julia', gradle: 'groovy', nginxconf: 'nginx',
}

/** Bumped whenever a lazily loaded language becomes available. */
export const languageVersion = ref(0)
const loading = new Map<string, Promise<void>>()

function load(name: string): void {
  const loader = LAZY[name]
  if (!loader || loading.has(name)) return
  loading.set(
    name,
    loader()
      .then((m) => {
        if (!hljs.getLanguage(name)) hljs.registerLanguage(name, m.default)
        const names = Object.entries(ALIASES)
          .filter(([, v]) => v === name)
          .map(([k]) => k)
        if (names.length) hljs.registerAliases(names, { languageName: name })
        languageVersion.value++
      })
      .catch(() => {
        loading.delete(name)
        /* stays plain; allow retry on next render */
      }),
  )
}

/**
 * ensureLanguage reports whether `name` can be highlighted now. A known lazy
 * language starts loading and false is returned until it is registered.
 */
export function ensureLanguage(name: string): boolean {
  if (!name) return false
  if (hljs.getLanguage(name)) return true
  load(ALIASES[name] ?? name)
  return false
}

const FENCE = /^[ \t]{0,3}(?:```+|~~~+)[ \t]*([\w+#.-]+)/gm

/** fenceLanguages lists the language names of fenced code blocks in Markdown. */
export function fenceLanguages(src: string): string[] {
  const out = new Set<string>()
  for (const m of src.matchAll(FENCE)) out.add(m[1].toLowerCase())
  return [...out]
}

/**
 * ensureFenceLanguages starts loading the lazy languages `src` needs. It
 * returns true when every named language is already available.
 */
export function ensureFenceLanguages(src: string): boolean {
  let ready = true
  for (const raw of fenceLanguages(src)) {
    if (hljs.getLanguage(raw)) continue
    const name = ALIASES[raw] ?? raw
    if (!LAZY[name]) continue
    ready = false
    load(name)
  }
  return ready
}

/** Test hook: wait for every pending language load. */
export function _languagesSettled(): Promise<unknown> {
  return Promise.all(loading.values())
}
