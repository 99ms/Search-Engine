import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { App, Highlight } from './App'
import type { Index } from './api'

const base: Index = {
  id: 'software', name: 'Software Documentation', description: 'Local manuals', documents: 14, terms: 68,
  searchable: ['title', 'content', 'tags'], analysis: { min_length: 1, stemming: false, stop_words: false },
  ranking: { k1: 1.2, b: .75, weights: [3, 1, 2] }, updated: '2026-01-01T00:00:00Z',
}
const indices = [base, { ...base, id: 'other', name: 'Other Index' }]
const response = (data: unknown, status = 200) => new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } })

function fixture(fetcher: (path: string, init?: RequestInit) => Promise<Response> | Response) {
  const mock = vi.fn(async (path: string, init?: RequestInit) => fetcher(path, init))
  vi.stubGlobal('fetch', mock)
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } })
  render(<QueryClientProvider client={client}><App /></QueryClientProvider>)
  return mock
}

async function connect() {
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Administrator key'), 'test-key')
  await user.click(screen.getByRole('button', { name: 'Connect' }))
  await screen.findByRole('heading', { name: /^Search$/ })
  return user
}
afterEach(() => vi.unstubAllGlobals())

describe('search workspace', () => {
  it('renders matching snippets through text nodes', () => {
    const { container } = render(<Highlight segments={[{ text: '<img src=x>' }, { text: 'Café', match: true }]} />)
    expect(container.querySelector('img')).toBeNull()
    expect(container.querySelector('mark')).toHaveTextContent('Café')
    expect(screen.getByText('<img src=x>')).toBeInTheDocument()
  })

  it('selects an index, submits filters, explains scores and paginates', async () => {
    const fetch = fixture((path, init) => {
      if (path === '/api/v1/indexes') return response(indices)
      if (path.includes('/suggestions')) return response([])
      if (path.endsWith('/search')) {
        const body = JSON.parse(String(init?.body))
        return response({
          total: 14, duration_ms: 1.71, limit: 10, offset: body.offset,
          hits: [{ document: { id: String(body.offset), title: body.offset ? 'Second page' : 'Database guide' }, score: 1, snippet: [{ text: 'database', match: true }], snippet_field: 'content', explanation: body.explain ? [{ term: 'database', field: 'title', frequency: 1, document_frequency: 2, score: 1 }] : undefined }],
        })
      }
      return response({}, 404)
    })
    const user = await connect()
    await user.selectOptions(screen.getByLabelText('Active index'), 'other')
    await user.click(screen.getByRole('button', { name: 'Filters' }))
    await user.selectOptions(screen.getByLabelText('Source type'), 'demo')
    await user.click(screen.getByLabelText('Explain scores'))
    await user.type(screen.getByRole('combobox', { name: 'Search documents' }), 'database')
    await user.click(within(screen.getByRole('form', { name: 'Search query' })).getByRole('button', { name: /^Search$/ }))
    await screen.findByRole('button', { name: 'Database guide' })
    expect(screen.getByText('14 results')).toBeVisible()
    await user.click(screen.getByText('Score explanation'))
    expect(screen.getByText('title:database')).toBeVisible()
    expect(fetch.mock.calls.some(([path, init]) => path === '/api/v1/indexes/other/search' && String(init?.body).includes('"equals":"demo"'))).toBe(true)
    await user.click(within(screen.getByRole('form', { name: 'Search query' })).getByRole('button', { name: /^Search$/ }))
    await waitFor(() => expect(fetch.mock.calls.filter(([path]) => path.endsWith('/search'))).toHaveLength(2))
    await user.click(screen.getByRole('button', { name: 'Next' }))
    await screen.findByRole('button', { name: 'Second page' })
  })

  it('accepts a completion via the keyboard and reports query errors', async () => {
    fixture(path => {
      if (path === '/api/v1/indexes') return response([base])
      if (path.includes('/suggestions')) return response([{ term: 'database', frequency: 4, distance: 0 }])
      return response({ error: { message: 'Query is too broad' } }, 422)
    })
    const user = await connect()
    const input = screen.getByRole('combobox', { name: 'Search documents' })
    await user.type(input, 'dat')
    await screen.findByRole('option', { name: /database/ })
    await user.keyboard('{ArrowDown}{Enter}')
    expect(input).toHaveValue('database')
    await user.click(within(screen.getByRole('form', { name: 'Search query' })).getByRole('button', { name: /^Search$/ }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Query is too broad')
  })

  it('creates an index, uploads a document and displays crawl progress', async () => {
    let created = false
    fixture((path, init) => {
      if (path === '/api/v1/indexes' && init?.method === 'POST') { created = true; return response(base, 201) }
      if (path === '/api/v1/indexes') return response(created ? [base] : [])
      if (path.endsWith('/uploads')) return response({ accepted: 1, added: 1, updated: 0, unchanged: 0, duplicates: 0, failures: [] })
      if (path.endsWith('/jobs')) return response([{
        id: 'job1', index: 'software', options: { seed: 'https://docs.example.org/' }, status: 'running', created: base.updated,
        progress: { processed: 2, discovered: 5, indexed: 2, skipped: 0 },
      }])
      return response({}, 404)
    })
    const user = userEvent.setup()
    await user.type(screen.getByLabelText('Administrator key'), 'test-key')
    await user.click(screen.getByRole('button', { name: 'Connect' }))
    await user.click(await screen.findByRole('button', { name: 'Manage indexes' }))
    await user.click(screen.getByRole('button', { name: 'Create index' }))
    const dialog = screen.getByRole('dialog')
    await user.type(within(dialog).getByLabelText('Index ID'), 'software')
    await user.type(within(dialog).getByLabelText('Name', { exact: true }), base.name)
    await user.click(within(dialog).getByRole('button', { name: 'Create index' }))
    await screen.findByRole('heading', { name: base.name })
    await user.click(screen.getByRole('button', { name: /^Ingestion$/ }))
    await user.upload(screen.getByLabelText('Files'), new File(['database'], 'notes.txt', { type: 'text/plain' }))
    await user.click(screen.getByRole('button', { name: 'Upload and index' }))
    expect(await screen.findByRole('status')).toHaveTextContent('1 indexed')
    await user.click(screen.getByRole('button', { name: /^Jobs$/ }))
    expect(await screen.findByRole('progressbar', { name: 'Pages processed' })).toHaveAttribute('value', '2')
  })
})
