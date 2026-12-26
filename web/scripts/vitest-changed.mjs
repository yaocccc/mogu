#!/usr/bin/env node
// Single-boot incremental Vitest runner.
// Usage: node scripts/vitest-changed.mjs [--related <file> ...] [--extra <testfile> ...]
//
// Runs ONE Vitest boot combining tests matching `--related` with `--extra`.
// If `--related` is passed and matches 0 test files, falls back to running ALL tests.
import { resolve } from 'node:path'
import { createVitest } from 'vitest/node'

function parseArgs(argv) {
  const related = []
  const extra = []
  let mode = null
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    if (arg === '--related') {
      mode = 'related'
      continue
    }
    if (arg === '--extra') {
      mode = 'extra'
      continue
    }
    if (arg.startsWith('--related=')) {
      const v = arg.slice('--related='.length)
      if (v) related.push(v)
      mode = null
      continue
    }
    if (arg.startsWith('--extra=')) {
      const v = arg.slice('--extra='.length)
      if (v) extra.push(v)
      mode = null
      continue
    }
    if (mode === 'related') related.push(arg)
    else if (mode === 'extra') extra.push(arg)
    else {
      console.error(`vitest-changed: unexpected argument ${arg}`)
      process.exit(2)
    }
  }
  return { related, extra }
}

const { related, extra } = parseArgs(process.argv.slice(2))
const root = process.cwd()
const resolvedRelated = related.map(file => resolve(root, file))

const vitest = await createVitest('test', {
  watch: false,
  related: resolvedRelated.length ? resolvedRelated : undefined,
})

try {
  await vitest.standalone()
  let specs
  let allTestsRun = !resolvedRelated.length && !extra.length
  if (resolvedRelated.length) {
    const allSpecs = await vitest.globTestSpecifications()
    const relatedSpecs = await vitest.specifications.filterTestsBySource(allSpecs)
    if (!relatedSpecs.length) {
      specs = allSpecs
      allTestsRun = true
    } else if (extra.length) {
      const extraSpecs = await vitest.globTestSpecifications(extra)
      const seen = new Set()
      specs = []
      for (const spec of [...relatedSpecs, ...extraSpecs]) {
        const key = `${spec.project.name}\0${spec.moduleId}`
        if (seen.has(key)) continue
        seen.add(key)
        specs.push(spec)
      }
    } else {
      specs = relatedSpecs
    }
  } else if (extra.length) {
    specs = await vitest.globTestSpecifications(extra)
  } else {
    specs = await vitest.globTestSpecifications()
  }

  if (!specs.length) {
    console.error('vitest-changed: no matching test files found')
    process.exitCode = 1
  } else {
    const { testModules, unhandledErrors } = await vitest.runTestSpecifications(specs, allTestsRun)
    const failed = unhandledErrors.length > 0 || testModules.some(m => !m.ok())
    if (failed) process.exitCode = 1
  }
} finally {
  await vitest.close()
}
