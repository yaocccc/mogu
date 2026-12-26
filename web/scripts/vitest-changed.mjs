// One changed source, plus tests that read files rather than importing them.
import { resolve } from 'node:path'
import { createVitest } from 'vitest/node'

const [source, ...guards] = process.argv.slice(2)
const vitest = await createVitest('test', { watch: false, related: [resolve(source)] })
try {
  await vitest.standalone()
  const related = await vitest.getRelevantTestSpecifications()
  const all = await vitest.globTestSpecifications()
  const selected = new Set([...related.map(s => s.moduleId), ...guards.map(file => resolve(file))])
  const specs = related.length ? all.filter(s => selected.has(s.moduleId)) : all
  if (!related.length) console.log('No related tests; running the full Web suite')
  if (!specs.length || [...selected].some(id => !specs.some(s => s.moduleId === id))) {
    throw new Error('Missing Web test or static guard')
  }
  const { testModules, unhandledErrors } = await vitest.runTestSpecifications(specs, !related.length)
  if (unhandledErrors.length || testModules.length !== specs.length || testModules.some(m => !m.ok())) {
    process.exitCode = 1
  }
} finally {
  await vitest.close()
}
