export interface Index {
  id: string
  name: string
  description: string
  documents: number
  terms: number
  updated: string
  searchable: string[]
  analysis: { stop_words: boolean; stemming: boolean; min_length: number }
  ranking: { k1: number; b: number; weights: [number, number, number] }
}

export interface DocumentRecord {
  id: string
  title: string
  content: string
  source?: string
  source_type?: string
  content_type?: string
  language?: string
  tags?: string[]
  metadata?: Record<string, unknown>
  checksum: string
  modified: string
  indexed: string
}

export interface Segment { text: string; match?: boolean }
export interface Contribution {
  term: string; field: string; frequency: number; document_frequency: number; score: number
}
export interface Hit {
  document: DocumentRecord
  score: number
  snippet: Segment[]
  snippet_field: string
  explanation?: Contribution[]
}
export interface SearchResult {
  hits: Hit[]; total: number; duration_ms: number; offset: number; limit: number
  expression?: unknown; candidates?: number; normalized?: string[]; expansions?: string[]
}
export interface Suggestion { term: string; frequency: number; distance: number }
export interface Job {
  id: string; index: string
  options: { seed: string; pages: number; depth: number }
  created: string
  status: string
  error?: string
  progress: { discovered: number; processed: number; indexed: number; skipped: number; errors?: string[] }
}
export interface UploadReport {
  accepted: number; added: number; updated: number; unchanged: number; duplicates: number
  failures: { source: string; error: string }[]
}
export interface Analytics {
  enabled: boolean; total_queries: number; samples: number; average_ms: number
  median_ms: number; p95_ms: number; zero_results: number; indexes: Record<string, number>
}

export class APIError extends Error {
  constructor(message: string, public readonly status: number) { super(message) }
}

export async function api<T>(
  key: string, path: string, method = 'GET', body?: unknown, signal?: AbortSignal,
): Promise<T> {
  const headers: Record<string, string> = { Authorization: `Bearer ${key}` }
  if (body !== undefined && !(body instanceof FormData)) headers['Content-Type'] = 'application/json'
  const response = await fetch('/api/v1' + path, {
    method, headers, signal,
    body: body === undefined ? undefined : body instanceof FormData ? body : JSON.stringify(body),
  })
  if (!response.ok) {
    const data = await response.json().catch(() => null)
    throw new APIError(data?.error?.message ?? `Request failed (HTTP ${response.status})`, response.status)
  }
  if (response.status === 204) return undefined as T
  return response.json() as Promise<T>
}

export const indexRoute = (id: string) => '/indexes/' + encodeURIComponent(id)
export const date = (value: string) => new Date(value).toLocaleString()
export const number = new Intl.NumberFormat()
