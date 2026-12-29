// @vitest-environment node
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { describe, expect, it } from 'vitest'

// Source guards: untrusted text (model replies, tool output, names, notices)
// reaches the DOM as HTML only through the sanitizing renderers of
// src/lib/markdown.ts. Everything else is interpolated as plain text.

const SRC = join(__dirname, '..', 'src')

function files(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) files(path, out)
    else if (/\.(vue|ts|mjs)$/.test(name) && !/\.test\.ts$/.test(name)) out.push(path)
  }
  return out
}

const sources = files(SRC).map((path) => ({ path: relative(SRC, path), text: readFileSync(path, 'utf8') }))

/**
 * Every v-html: the file and the expression it binds, and the sanitizing
 * renderers its `html` value may come from.
 */
const ALLOWED_V_HTML: Record<string, { expr: string; renderers: string[] }> = {
  'ui/Markdown.vue': { expr: 'html', renderers: ['renderMarkdown', 'cachedMarkdown'] },
  'features/tools/CodeView.vue': { expr: 'html', renderers: ['renderCode'] },
}

describe('HTML sinks', () => {
  it('uses v-html only in the allowed places, bound to sanitized output', () => {
    const found: Record<string, string[]> = {}
    for (const f of sources) {
      for (const m of f.text.matchAll(/v-html="([^"]*)"/g)) (found[f.path] ??= []).push(m[1])
    }
    expect(Object.keys(found).sort()).toEqual(Object.keys(ALLOWED_V_HTML).sort())
    for (const [path, exprs] of Object.entries(found)) {
      const rule = ALLOWED_V_HTML[path]
      expect(exprs, path).toEqual([rule.expr])
      const file = sources.find((f) => f.path === path)!.text
      const text = file.slice(0, file.indexOf('</script>')) // the script, not the template
      // Every value the bound name gets comes straight from an allowed renderer.
      const values: string[] = []
      for (const m of text.matchAll(/\bhtml(?:\.value)?\s*=(?!=)\s*([^\n]+)/g)) {
        const rhs = m[1].trim()
        if (rhs === "ref('')") continue
        if (rhs.startsWith('computed(')) {
          const body = text.slice(m.index!, text.indexOf('\n})', m.index!))
          const returns = [...body.matchAll(/return ([^\n]+)/g)].map((r) => r[1])
          values.push(...(returns.length ? returns : [rhs]))
        } else values.push(rhs)
      }
      expect(values.length, path + ': no assignment found').toBeGreaterThan(0)
      // A conditional value needs a renderer in each branch.
      const branches = values.flatMap((v) => (v.includes(' ? ') ? v.slice(v.indexOf(' ? ') + 3).split(' : ') : [v]))
      for (const v of branches) expect(rule.renderers.some((r) => v.includes(r + '(')), path + ': ' + v).toBe(true)
    }
  })

  it('never writes HTML strings into the DOM directly', () => {
    const bad: string[] = []
    for (const f of sources) {
      for (const re of [/\.innerHTML\s*=/, /\.outerHTML\s*=/, /insertAdjacentHTML\(/, /document\.write\(/, /\beval\(/, /new Function\(/]) {
        if (re.test(f.text)) bad.push(f.path + ' ' + re)
      }
    }
    expect(bad).toEqual([])
  })

  it('only contacts daemon sockets, /healthz and the same-origin loopback credential endpoint', () => {
    const bad: string[] = []
    for (const f of sources) {
      // Remove exactly the one allowed same-origin POST before looking for
      // unexpected requests. Do not exempt the rest of the store.
      const source = f.path === 'stores/connection.ts'
        ? f.text.replace("fetch('/web/local', { method: 'POST', mode: 'same-origin', redirect: 'error', signal: AbortSignal.timeout(5000) })", '')
        : f.text
      for (const re of [/\bfetch\b/, /XMLHttpRequest/, /navigator\.sendBeacon/, /new EventSource\(/, /new WebSocket\(/]) {
        // Only the protocol client asks /healthz; every WebSocket (main and
        // pairing) is opened by the encrypted transport, nowhere else.
        const allowed = (f.path === 'protocol/client.ts' && re.source === '\\bfetch\\b') || (f.path === 'protocol/secure.mjs' && re.source === 'new WebSocket\\(')
        if (re.test(source) && !allowed) bad.push(f.path + ' ' + re)
      }
    }
    expect(bad).toEqual([])
    // Daemon sockets offer only the encrypted subprotocol: no credential in
    // a subprotocol, header or URL, and no plaintext fallback.
    const secure = sources.find((f) => f.path === 'protocol/secure.mjs')!.text
    expect(secure).toContain("new WebSocket(url, pairing ? [protocol] : [protocol, 'mogu.rpc.v13'])")
    expect(sources.some((f) => /mogu\.auth\./.test(f.text))).toBe(false)
    for (const path of ['protocol/client.ts', 'lib/pairing.ts']) expect(sources.find((f) => f.path === path)!.text, path).toContain('secureSocket(')
    // The health probe: no credentials, no referrer, its answer never read.
    const client = sources.find((f) => f.path === 'protocol/client.ts')!.text
    const probe = client.slice(client.indexOf('export async function reachable'))
    const body = probe.slice(0, probe.indexOf('\n}\n'))
    expect(body).toMatch(/mode: 'no-cors'/)
    expect(body).toMatch(/credentials: 'omit'/)
    expect(body).toMatch(/referrerPolicy: 'no-referrer'/)
    expect(body).not.toMatch(/token/i)
    expect(client.match(/\bfetch\b/g)?.length ?? 0).toBeLessThanOrEqual(2) // the parameter type and its default
  })

  it('keeps every Markdown renderer behind the sanitizer', () => {
    const md = sources.find((f) => f.path === 'lib/markdown.ts')!.text
    expect(md).toMatch(/html:\s*false/)
    for (const fn of ['renderMarkdown', 'renderMarkdownStream', 'renderCode']) {
      const body = md.slice(md.indexOf('export function ' + fn))
      expect(body.slice(0, body.indexOf('\n}\n')), fn).toContain('sanitizeHTML(')
    }
  })
})
