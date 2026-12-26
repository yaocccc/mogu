// Shared headless Chromium server for multi-spec E2E runs (started by scripts/e2e.sh).
import { writeSync } from 'node:fs'
import { chromium } from 'playwright-core'

const server = await chromium.launchServer({
  headless: true,
  executablePath: process.env.MOGU_CHROMIUM || undefined,
})

let closing = false
async function close(code = 0) {
  if (closing) return
  closing = true
  try {
    await server.close()
  } catch {
    /* already closed */
  } finally {
    process.exit(code)
  }
}

process.once('SIGTERM', () => void close(0))
process.once('SIGINT', () => void close(0))
server.process().once('exit', () => {
  if (!closing) process.exit(1)
})
writeSync(1, server.wsEndpoint() + '\n')
