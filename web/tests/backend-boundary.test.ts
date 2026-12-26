// @vitest-environment node
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { NodeTypes, parse, type ElementNode, type ExpressionNode, type TemplateChildNode } from '@vue/compiler-dom'
import ts from 'typescript'
import { expect, it } from 'vitest'

// Backend and provider names come from the daemon, not client logic or copy.
// Both guards use backend/<kind>.go; TestFactoryFiles checks linked kinds.
const factoryFiles = readdirSync('../internal/daemon/backend', { withFileTypes: true })
  .filter(file => file.isFile()).map(file => file.name)

function violations(path: string, source: string, files = factoryFiles): string[] {
  const kinds = files
    .filter(name => name.endsWith('.go') && name !== 'factory.go' && name !== 'index.go' && !name.endsWith('_test.go'))
    .map(name => name.slice(0, -3).replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
  const aliases = 'openai|claude|anthropic|gemini|openrouter|deepseek|mistral|gpt|google|antigravity'
  const names = new RegExp(`(?<![a-z0-9])(?:${[aliases, ...kinds].join('|')})(?![a-z0-9])`, 'gi')
  const hits: string[] = []
  function check(text: string, line: number) {
    for (const m of text.matchAll(names)) {
      const offset = text.slice(0, m.index).split('\n').length - 1
      hits.push(`${path}:${line + offset}: ${m[0]}`)
    }
  }

  function script(text: string, line: number, filename = path) {
    const file = ts.createSourceFile(filename, text, ts.ScriptTarget.Latest)
    const lineOf = (node: ts.Node) => line + file.getLineAndCharacterOfPosition(node.getStart(file)).line
    function visit(node: ts.Node) {
      if (ts.isRegularExpressionLiteral(node)) {
        // Consume escaped backslashes in pairs before treating \b as a separator.
        check(node.text.replace(/\\\\|\\b/g, ' '), lineOf(node))
      } else if (ts.isObjectLiteralExpression(node)) {
        for (const { name } of node.properties) {
          if (name && ts.isIdentifier(name)) check(name.text, lineOf(name))
        }
      } else if (ts.isStringLiteral(node) || ts.isTemplateLiteralToken(node) || ts.isJsxText(node)) {
        check(node.text, lineOf(node))
      }
      ts.forEachChild(node, visit)
    }
    visit(file)
  }

  function style(text: string, line: number) {
    check(text.replace(/\/\*[\s\S]*?\*\//g, comment => comment.replace(/[^\n]/g, ' ')), line)
  }

  function expression(expr?: ExpressionNode) {
    if (!expr) return
    const line = expr.loc.start.line
    if (expr.type !== NodeTypes.SIMPLE_EXPRESSION) script(expr.loc.source, line)
    else if (expr.isStatic) check(expr.content, line)
    else script(expr.content, line)
  }

  // Parse the uncompiled SFC: both scripts are raw text, while template text
  // and static attributes are already literals, not JavaScript expressions.
  function markup(nodes: TemplateChildNode[], parent?: ElementNode) {
    for (const node of nodes) {
      const line = node.loc.start.line
      if (node.type === NodeTypes.TEXT) {
        if (parent?.tag === 'script') {
          const lang = parent.props.find(p => p.name === 'lang')
          script(node.content, line, lang?.type === NodeTypes.ATTRIBUTE ? `script.${lang.value?.content}` : path)
        } else if (parent?.tag === 'style') style(node.content, line)
        else check(node.content, line)
      } else if (node.type === NodeTypes.INTERPOLATION) {
        expression(node.content)
      } else if (node.type === NodeTypes.ELEMENT) {
        for (const prop of node.props) {
          if (prop.type === NodeTypes.ATTRIBUTE) {
            check(prop.name, prop.loc.start.line)
            if (prop.value) check(prop.value.content, prop.value.loc.start.line)
          } else {
            expression(prop.arg)
            expression(prop.exp)
          }
        }
        markup(node.children, node)
      }
    }
  }

  if (/\.(vue|html|svg)$/i.test(path)) {
    const parseMode = /\.vue$/i.test(path) ? 'sfc' : 'html'
    markup(parse(source, { parseMode, whitespace: 'preserve' }).children)
  } else if (/\.css$/i.test(path)) style(source, 1)
  else script(source, 1)
  return hits
}

const SCANNABLE_EXT = /\.(vue|html|svg|css|[cm]?[jt]sx?)$/i

function isProductionWebFile(relPath: string): boolean {
  const norm = relPath.replace(/\\/g, '/').replace(/^\.\//, '')
  if (!norm || norm.startsWith('..') || norm.startsWith('/')) return false
  if (norm.startsWith('src/')) {
    if (norm.endsWith('.test.ts')) return false
    return SCANNABLE_EXT.test(norm) || /\.json$/i.test(norm)
  }
  if (norm.startsWith('public/')) {
    return SCANNABLE_EXT.test(norm) || /\.json$/i.test(norm)
  }
  return !norm.includes('/') && SCANNABLE_EXT.test(norm)
}

function productionWebFiles(override = process.env.MOGU_BOUNDARY_FILES): string[] {
  const raw = override?.trim()
  if (raw) {
    const out: string[] = []
    for (const line of raw.split(/\r?\n/)) {
      const p = line.trim().replace(/\\/g, '/').replace(/^\.\//, '')
      if (p && isProductionWebFile(p) && existsSync(p)) out.push(p)
    }
    return [...new Set(out)]
  }
  const paths: string[] = []
  for (const dir of ['.', 'src', 'public']) {
    for (const file of readdirSync(dir, { recursive: dir !== '.', withFileTypes: true })) {
      if (!file.isFile() || (dir === 'src' && file.name.endsWith('.test.ts'))) continue
      if (SCANNABLE_EXT.test(file.name) || (dir !== '.' && /\.json$/i.test(file.name))) {
        paths.push(join(file.parentPath, file.name))
      }
    }
  }
  return paths
}

it('keeps backend and provider names out of production Web sources', () => {
  const incremental = !!process.env.MOGU_BOUNDARY_FILES?.trim()
  const paths = productionWebFiles()
  if (!incremental) {
    expect(paths).toContain('index.html')
    expect(paths).toContain(join('src', 'main.ts'))
  }
  expect(paths.flatMap(path => violations(path, readFileSync(path, 'utf8')))).toEqual([])
})

it('filters incremental MOGU_BOUNDARY_FILES to existing production Web files', () => {
  expect(isProductionWebFile('index.html')).toBe(true)
  expect(isProductionWebFile('src/main.ts')).toBe(true)
  expect(isProductionWebFile('src/features/sidebar/Sidebar.vue')).toBe(true)
  expect(isProductionWebFile('src/features/sidebar/sidebar.test.ts')).toBe(false)
  expect(isProductionWebFile('tests/backend-boundary.test.ts')).toBe(false)
  expect(isProductionWebFile('package.json')).toBe(false)
  expect(productionWebFiles('src/main.ts\nsrc/features/sidebar/sidebar.test.ts\nmissing/file.ts\nindex.html\n')).toEqual([
    'src/main.ts',
    'index.html',
  ])
})

it('detects regexp word boundaries but not escaped backslashes or substrings', () => {
  expect(violations('client.ts', String.raw`/\bcodex\b/i.test(kind)`)).toEqual(['client.ts:1: codex'])
  expect(violations('client.ts', String.raw`/\\bcodex\b|\bping\b/i.test(kind)`)).toEqual([])
})

it('detects static object dispatch keys', () => {
  expect(violations('client.ts', 'Object.hasOwn({codex: true}, kind)')).toEqual(['client.ts:1: codex'])
})

it('detects comparisons against new factory kinds', () => {
  const files = ['quartz.go', 'factory.go', 'index.go', 'stub_test.go']
  expect(violations('client.ts', "kind === 'quartz'", files)).toEqual(['client.ts:1: quartz'])
  expect(violations('client.ts', "'factory index stub_test quartzite'", files)).toEqual([])
})

it('detects backend and provider literals without matching comments, substrings or Math.PI', () => {
  expect(violations('client.mjs', `// "Pi" (MIT)
    const names = [Math.PI, 'ping', 'copying', 'foo_pi', 'CODEX_HOME', '.pi']
    const route = \`openai-codex/\${id}\``)).toEqual([
    'client.mjs:2: pi', 'client.mjs:2: CODEX', 'client.mjs:2: pi', 'client.mjs:3: openai', 'client.mjs:3: codex',
  ])
  expect(violations('Card.vue', `<script>/* google */ const id = 'Claude'</script>
    <script setup lang="ts">const label: string = 'Anthropic'</script>
    <template><!-- Pi --><span title="Gemini" :class="ok && 'GPT'">
      使用OpenRouter！{{ Math.PI }} {{ \`DeepSeek-\${id}\` }} {{ &quot;Google&quot; }}
    </span></template>`)).toEqual([
    'Card.vue:1: Claude', 'Card.vue:2: Anthropic', 'Card.vue:3: Gemini', 'Card.vue:3: GPT',
    'Card.vue:4: OpenRouter', 'Card.vue:4: DeepSeek', 'Card.vue:4: Google',
  ])
  expect(violations('index.html', '<title>Mistral</title>')).toEqual(['index.html:1: Mistral'])
  expect(violations('client.ts', `const p = 'antigravity'`)).toEqual(['client.ts:1: antigravity'])
  expect(violations('View.vue', `<script lang="tsx">export default () => <p>Pi</p></script>
    <style>/* Claude */ .name::before { content: 'GPT' }</style>`)).toEqual(['View.vue:1: Pi', 'View.vue:2: GPT'])
})
