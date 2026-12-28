import { test, expect } from '@playwright/test'
import type { APIRequestContext, Page } from '@playwright/test'
import { createServer } from 'node:http'
import { execFileSync, spawn } from 'node:child_process'
import type { ChildProcess } from 'node:child_process'
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises'
import { once } from 'node:events'
import { tmpdir } from 'node:os'
import { resolve, join } from 'node:path'

async function connect(page: Page, base: string, key: string) {
  await page.goto(base)
  await page.getByLabel('Administrator key').fill(key)
  await page.getByRole('button', { name: 'Connect' }).click()
  await expect(page.getByRole('heading', { name: 'Search', exact: true })).toBeVisible()
}

async function search(page: Page, query: string) {
  const result = page.waitForResponse(r => r.url().endsWith('/search') && r.request().method() === 'POST')
  await page.getByRole('combobox', { name: 'Search documents' }).fill(query)
  await page.getByRole('form', { name: 'Search query' }).getByRole('button', { name: 'Search', exact: true }).click()
  expect((await result).ok()).toBeTruthy()
}

let root: string
let data: string
let config: string
let token: string
let base: string
let child: ChildProcess | undefined
let fixture: ReturnType<typeof createServer>
let fixtureURL: string
const executable = resolve(process.env.SEARCH_E2E_BINARY ?? `../search-engine${process.platform === 'win32' ? '.exe' : ''}`)
const environment = { ...process.env, SEARCH_SERVER: '', SEARCH_CONFIG: '', SEARCH_ADDRESS: '', SEARCH_DATA_DIR: '' }

function cli(...args: string[]) {
  return execFileSync(executable, ['--config', config, '--data-dir', data, ...args], { encoding: 'utf8', env: { ...environment, SEARCH_ADDRESS: base.slice(7), SEARCH_DATA_DIR: data } }).trim()
}

async function start(request: APIRequestContext) {
  child = spawn(executable, ['--config', config, '--data-dir', data, 'serve', '--address', base.slice(7)], {
    env: { ...environment, SEARCH_ADDRESS: base.slice(7), SEARCH_DATA_DIR: data }, stdio: ['ignore', 'ignore', 'pipe'],
  })
  let logs = ''
  child.stderr?.on('data', (data: Buffer) => { logs += data.toString() })
  await expect.poll(async () => {
    if (child?.exitCode !== null) throw new Error(logs || 'Go server stopped')
    try { return (await request.get(base + '/ready', { timeout: 1000 })).status() } catch { return 0 }
  }, { timeout: 12_000 }).toBe(200)
}

async function stop() {
  if (child && child.exitCode === null && child.signalCode === null) {
    const exited = once(child, 'exit')
    child.kill()
    await exited
  }
  child = undefined
}

test.describe.configure({ mode: 'serial' })
test.beforeAll(async ({ request }) => {
  root = await mkdtemp(join(process.env.SEARCH_E2E_TEMP ?? tmpdir(), 'search-e2e-'))
  data = join(root, 'data')
  fixture = createServer((req, res) => {
    if (req.url === '/robots.txt') { res.setHeader('Content-Type', 'text/plain'); res.end('User-agent: *\nDisallow: /private\n'); return }
    res.setHeader('Content-Type', 'text/html')
    res.end('<title>Local crawl manual</title><main>Heliotrope networking documentation.</main>')
  })
  fixture.listen(0, '127.0.0.1')
  await once(fixture, 'listening')
  const bound = fixture.address()
  if (!bound || typeof bound === 'string') throw new Error('No fixture port')
  fixtureURL = `http://127.0.0.1:${bound.port}`
  const probe = createServer()
  probe.listen(0, '127.0.0.1')
  await once(probe, 'listening')
  const binding = probe.address()
  if (!binding || typeof binding === 'string') throw new Error('No application port')
  base = `http://127.0.0.1:${binding.port}`
  await new Promise<void>(resolveClose => probe.close(() => resolveClose()))
  config = join(root, 'config.json')
  await writeFile(config, JSON.stringify({ internal_crawl_origins: [fixtureURL], requests_per_second: 200, analytics: true }))
  token = cli('auth', 'create', 'browser test')
  cli('demo')
  await start(request)
})
test.afterAll(async () => {
  await stop()
  if (fixture) await new Promise<void>(resolveClose => fixture.close(() => resolveClose()))
  if (root) await rm(root, { recursive: true, force: true })
})

test('authentication, create index, upload, highlight, edit and delete', async ({ page, request }) => {
  expect((await request.get(base + '/api/v1/indexes')).status()).toBe(401)
  await page.goto(base)
  await page.getByLabel('Administrator key').fill('wrong-key')
  await page.getByRole('button', { name: 'Connect' }).click()
  await expect(page.getByRole('alert')).toContainText('valid administrator key')
  await connect(page, base, token)
  await page.getByRole('button', { name: 'Indexes', exact: true }).click()
  await page.getByRole('button', { name: 'Create index', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Index ID').fill('browser')
  await dialog.getByLabel('Name', { exact: true }).fill('Browser collection')
  await dialog.getByRole('button', { name: 'Create index' }).click()
  await expect(page.getByRole('heading', { name: 'Browser collection' })).toBeVisible()
  await page.getByRole('button', { name: 'Ingestion', exact: true }).click()
  await page.getByLabel('Files').setInputFiles([
    { name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('Ordinal database migration guide.') },
    { name: 'manual.txt', mimeType: 'text/plain', buffer: Buffer.from('Manual for storage.') },
  ])
  await page.getByRole('button', { name: 'Upload and index' }).click()
  await expect(page.getByRole('status')).toContainText('2 indexed')
  await page.getByRole('navigation', { name: 'Workspace' }).getByRole('button', { name: 'Search', exact: true }).click()
  await search(page, 'ordinal')
  await expect(page.locator('mark')).toHaveText('Ordinal')
  await page.getByRole('button', { name: 'notes', exact: true }).click()
  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  await dialog.getByRole('textbox', { name: 'Text', exact: true }).fill('Cardinal deployment guide.')
  await page.getByRole('button', { name: 'Save document' }).click()
  await expect(dialog.getByText('Cardinal deployment guide.')).toBeVisible()
  await dialog.getByRole('button', { name: 'Close dialog' }).click()
  await search(page, 'ordinal')
  await expect(page.getByText('No matching documents')).toBeVisible()
  await search(page, 'cardinal')
  await page.getByRole('button', { name: 'notes', exact: true }).click()
  await dialog.getByRole('button', { name: 'Delete', exact: true }).click()
  await dialog.getByRole('button', { name: 'Confirm' }).click()
  await expect(page.getByText('No matching documents')).toBeVisible()
})

test('Boolean and phrase queries, metadata filters, typo and fuzzy search', async ({ page }) => {
  await connect(page, base, token)
  await page.getByLabel('Active index').selectOption('software')
  await search(page, 'database AND "connection pool"')
  await expect(page.getByRole('button', { name: 'Connection pooling' })).toBeVisible()
  await search(page, '"database migration"')
  await expect(page.getByRole('button', { name: 'Database migration and rollback' })).toBeVisible()
  await page.getByRole('button', { name: 'Filters' }).click()
  await page.getByLabel('Tag', { exact: true }).fill('database')
  await search(page, 'database')
  await expect(page.getByText('2 results')).toBeVisible()
  await page.getByLabel('Tag', { exact: true }).clear()
  await search(page, 'databse')
  await expect(page.getByText('Did you mean')).toBeVisible()
  await search(page, 'databse~1')
  await expect(page.getByRole('button', { name: 'Database migration and rollback' })).toBeVisible()
})

test('controlled crawl job, searchability and persistence after restart', async ({ page, request }) => {
  await connect(page, base, token)
  await page.getByLabel('Active index').selectOption('browser')
  await page.getByRole('button', { name: 'Ingestion', exact: true }).click()
  await page.getByRole('button', { name: 'Website crawl' }).click()
  await page.getByLabel('Seed URL').fill(fixtureURL)
  await page.getByRole('button', { name: 'Queue crawl' }).click()
  await page.getByRole('button', { name: 'View job progress' }).click()
  await expect(page.getByText('completed', { exact: true })).toBeVisible()
  await expect(page.getByText(/1 indexed/)).toBeVisible()
  await page.getByRole('navigation', { name: 'Workspace' }).getByRole('button', { name: 'Search', exact: true }).click()
  await search(page, 'heliotrope')
  await expect(page.getByRole('button', { name: 'Local crawl manual' })).toBeVisible()
  await stop()
  await start(request)
  await connect(page, base, token)
  await page.getByLabel('Active index').selectOption('browser')
  await search(page, 'heliotrope')
  await expect(page.getByRole('button', { name: 'Local crawl manual' })).toBeVisible()
})

test('capture real desktop and mobile search views when requested', async ({ page }) => {
  const destination = process.env.SEARCH_SCREENSHOT_DIR
  await connect(page, base, token)
  await page.getByLabel('Active index').selectOption('software')
  await search(page, 'database')
  await expect(page.getByRole('button', { name: 'Database migration and rollback' })).toBeVisible()
  if (destination) {
    await mkdir(destination, { recursive: true })
    await page.setViewportSize({ width: 1440, height: 1000 })
    await page.screenshot({ path: join(destination, 'search-desktop.png'), fullPage: true })
    await page.setViewportSize({ width: 412, height: 915 })
    await page.screenshot({ path: join(destination, 'search-mobile.png'), fullPage: true })
  }
  await page.setViewportSize({ width: 412, height: 915 })
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
})
