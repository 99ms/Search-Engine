import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import type { FormEvent, ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Activity, ArrowDown, ArrowLeft, ArrowRight, BookOpen, ChevronDown, Database, FileText, Layers3, LogOut, Moon, Search, Settings2, SlidersHorizontal, Sun, Upload, X } from 'lucide-react'
import { APIError, api, date, indexRoute, number } from './api'
import type { Analytics, DocumentRecord, Hit, Index, Job, SearchResult, Segment, Suggestion, UploadReport } from './api'

type View = 'Search' | 'Indexes' | 'Documents' | 'Ingestion' | 'Search settings' | 'Jobs' | 'Analytics' | 'System settings'
type Theme = 'dark' | 'light' | 'amoled'
const AnalyticsChart = lazy(() => import('./AnalyticsChart'))
const navigation = [
  { title: 'Search', icon: Search }, { title: 'Indexes', icon: Layers3 },
  { title: 'Documents', icon: FileText }, { title: 'Ingestion', icon: Upload },
  { title: 'Jobs', icon: Activity }, { title: 'Analytics', icon: ArrowDown },
  { title: 'Search settings', icon: SlidersHorizontal }, { title: 'System settings', icon: Settings2 },
] as const

export function ErrorMessage({ error }: { error: unknown }) {
  return error instanceof Error ? <p className="error" role="alert">{error.message}</p> : null
}

function Dialog({ title, children, close }: { title: string; children: ReactNode; close: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => { ref.current?.showModal() }, [])
  return <dialog ref={ref} onCancel={close}>
    <div className="dialog-heading"><h2>{title}</h2><button className="icon" aria-label="Close dialog" onClick={close}><X size={19} /></button></div>
    {children}
  </dialog>
}

function Confirm({ title, text, action, onClose }: { title: string; text: string; action: () => Promise<unknown>; onClose: () => void }) {
  const mutation = useMutation({ mutationFn: action, onSuccess: onClose })
  return <Dialog title={title} close={onClose}>
    <p>{text}</p><ErrorMessage error={mutation.error} />
    <div className="actions"><button onClick={onClose}>Cancel</button><button className="danger" disabled={mutation.isPending} onClick={() => mutation.mutate()}>Confirm</button></div>
  </Dialog>
}

export function Highlight({ segments }: { segments: Segment[] }) {
  return <>{segments.map((segment, index) => segment.match ? <mark key={index}>{segment.text}</mark> : <span key={index}>{segment.text}</span>)}</>
}

export function App() {
  const [key, setKey] = useState('')
  const [theme, setTheme] = useState<Theme>(() => {
    const stored = localStorage.getItem('search-theme')
    return stored === 'light' || stored === 'amoled' ? stored : 'dark'
  })
  const client = useQueryClient()
  useEffect(() => {
    document.documentElement.dataset.theme = theme
    localStorage.setItem('search-theme', theme)
  }, [theme])
  const logout = () => { client.clear(); setKey('') }
  if (!key) return <Connect onConnect={setKey} theme={theme} setTheme={setTheme} />
  return <Workspace token={key} logout={logout} theme={theme} setTheme={setTheme} />
}

function Brand() {
  return <div className="brand"><span className="brand-icon"><Layers3 size={19} strokeWidth={2.4} /></span><span>Search Engine<small>SELF-HOSTED SEARCH</small></span></div>
}
function ThemeButton({ theme, setTheme }: { theme: Theme; setTheme: (theme: Theme) => void }) {
  const next = theme === 'dark' ? 'light' : theme === 'light' ? 'amoled' : 'dark'
  return <button className="icon" aria-label={`Switch to ${next} theme`} title={`Switch to ${next} theme`} onClick={() => setTheme(next)}>{theme === 'light' ? <Sun size={17} /> : <Moon size={17} />}</button>
}

function Connect({ onConnect, theme, setTheme }: { onConnect: (key: string) => void; theme: Theme; setTheme: (theme: Theme) => void }) {
  const [token, setToken] = useState('')
  const connect = useMutation({ mutationFn: (value: string) => api<Index[]>(value, '/indexes'), onSuccess: (_, value) => onConnect(value) })
  function submit(event: FormEvent) { event.preventDefault(); connect.mutate(token.trim()) }
  return <main className="connect">
    <div className="connect-top"><Brand /><ThemeButton theme={theme} setTheme={setTheme} /></div>
    <section className="connect-card">
      <div className="connect-symbol"><Database size={26} /></div>
      <h1>Connect to Search Engine</h1><p>Enter an administrator key for this instance.</p>
      <form onSubmit={submit}><label>Administrator key<input autoFocus type="password" autoComplete="off" value={token} onChange={e => setToken(e.target.value)} required /></label>
      <ErrorMessage error={connect.error} />
      <button className="primary" disabled={connect.isPending}>{connect.isPending ? 'Connecting…' : 'Connect'} <ArrowRight size={16} /></button></form>
      <p className="key-tip">Create a key with <code>search-engine auth create local</code></p>
    </section>
  </main>
}

function Workspace({ token, logout, theme, setTheme }: { token: string; logout: () => void; theme: Theme; setTheme: (theme: Theme) => void }) {
  const [view, setView] = useState<View>('Search')
  const [selected, setSelected] = useState('')
  const [documentID, setDocument] = useState('')
  const indexes = useQuery({ queryKey: ['indexes'], queryFn: ({ signal }) => api<Index[]>(token, '/indexes', 'GET', undefined, signal) })
  const index = indexes.data?.find(i => i.id === selected) ?? indexes.data?.[0]
  const chooseIndex = (id: string) => { setSelected(id); setDocument('') }

  return <div className="shell">
    <aside className="sidebar">
      <Brand />
      <nav aria-label="Workspace">
        {navigation.map(({ title, icon: Icon }) => <button key={title} aria-current={view === title ? 'page' : undefined} className={view === title ? 'nav-active' : ''} onClick={() => setView(title)}><Icon size={17} /><span>{title}</span></button>)}
      </nav>
      <div className="sidebar-bottom"><span className="status-dot" /><span>Local workspace</span><ThemeButton theme={theme} setTheme={setTheme} /></div>
    </aside>
    <div className="workspace">
      <header className="topbar"><div className="breadcrumb"><span>Workspace</span><span aria-hidden="true">/</span><strong>{view}</strong></div>
        <div className="top-actions">{index && <div className="index-select"><Database size={15} /><select aria-label="Active index" value={index.id} onChange={e => chooseIndex(e.target.value)}>{indexes.data?.map(i => <option key={i.id} value={i.id}>{i.name}</option>)}</select><ChevronDown size={14} /></div>}
        <button className="icon" title="Disconnect" aria-label="Disconnect" onClick={logout}><LogOut size={17} /></button></div>
      </header>
      <main className="main">
        <ErrorMessage error={indexes.error} />
        {indexes.error instanceof APIError && indexes.error.status === 401 && <button onClick={logout}>Reconnect</button>}
        {indexes.isPending ? <p role="status">Loading indexes…</p> :
          view === 'Indexes' ? <Indexes token={token} indexes={indexes.data ?? []} chooseIndex={chooseIndex} /> :
          view === 'Jobs' ? <Jobs token={token} /> :
          view === 'Analytics' ? <AnalyticsView token={token} /> :
          view === 'System settings' ? <System token={token} theme={theme} setTheme={setTheme} /> :
          !index ? <section className="empty"><Layers3 size={28} /><h1>Create your first index</h1><p>Each index holds an independent collection of documents.</p><button className="primary" onClick={() => setView('Indexes')}>Manage indexes <ArrowRight size={16} /></button></section> :
          view === 'Search' ? <SearchView key={index.id} token={token} index={index} openDocument={setDocument} /> :
          view === 'Documents' ? <Documents key={index.id} token={token} index={index} openDocument={setDocument} /> :
          view === 'Ingestion' ? <Ingestion key={index.id} token={token} index={index} showJobs={() => setView('Jobs')} /> :
          <Ranking key={index.id + JSON.stringify(index.ranking)} token={token} index={index} />}
      </main>
    </div>
    {documentID && index && <DocumentView token={token} index={index} id={documentID} close={() => setDocument('')} />}
  </div>
}

type Filter = { field: string; equals?: string; min?: number; max?: number }
type Submitted = { query: string; sort: string; explain: boolean; all: boolean; filters: Filter[]; limit: number; offset: number }

function SearchView({ token, index, openDocument }: { token: string; index: Index; openDocument: (id: string) => void }) {
  const [input, setInput] = useState('')
  const [debounced, setDebounced] = useState('')
  const [submitted, setSubmitted] = useState<Submitted | null>(null)
  const [sort, setSort] = useState('relevance')
  const [explain, setExplain] = useState(false)
  const [all, setAll] = useState(false)
  const [source, setSource] = useState('')
  const [tag, setTag] = useState('')
  const [language, setLanguage] = useState('')
  const [mime, setMime] = useState('')
  const [showFilters, setShowFilters] = useState(false)
  const [showHelp, setShowHelp] = useState(false)
  const [active, setActive] = useState(-1)
  const [focused, setFocused] = useState(false)
  const inputRef = useRef<HTMLInputElement>(null)
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(input), 220)
    return () => clearTimeout(timer)
  }, [input])
  const indexPath = indexRoute(index.id)
  const autocomplete = useQuery({
    queryKey: ['suggest', index.id, debounced],
    queryFn: ({ signal }) => api<Suggestion[]>(token, `${indexPath}/suggestions?q=${encodeURIComponent(debounced)}`, 'GET', undefined, signal),
    enabled: focused && debounced.length >= 2 && !/[*~"():]\s*$/.test(debounced),
  })
  const search = useQuery({
    queryKey: ['search', index.id, submitted],
    queryFn: ({ signal }) => api<SearchResult>(token, indexPath + '/search', 'POST', submitted, signal),
    enabled: submitted !== null,
  })
  const typo = useQuery({
    queryKey: ['typo', index.id, submitted?.query],
    queryFn: ({ signal }) => api<Suggestion[]>(token, `${indexPath}/suggestions?typo=true&q=${encodeURIComponent(submitted?.query ?? '')}`, 'GET', undefined, signal),
    enabled: search.data?.total === 0 && !!submitted && /^[\p{L}\p{N}_-]+$/u.test(submitted.query),
  })
  const suggestions = focused && debounced === input ? autocomplete.data ?? [] : []
  const filterCount = [source, tag, language, mime].filter(Boolean).length
  function run(query: string, next = { sort, explain, all }) {
    if (!query.trim()) return
    const filters: Filter[] = []
    for (const [field, equals] of [['source_type', source], ['tag', tag], ['language', language], ['content_type', mime]]) {
      if (equals.trim()) filters.push({ field, equals: equals.trim() })
    }
    setInput(query)
    setFocused(false)
    setActive(-1)
    const request = { query: query.trim(), ...next, filters, limit: 10, offset: 0 }
    if (JSON.stringify(request) === JSON.stringify(submitted)) {
      void search.refetch()
    } else {
      setSubmitted(request)
    }
  }
  function complete(term: string) {
    setInput(input.replace(/\S+$/, term))
    setFocused(false)
    setActive(-1)
  }
  return <section className="search-view">
    <div className="page-title"><div><h1>Search</h1><p>Find documents in {index.name}.</p></div><button className="subtle" onClick={() => setShowHelp(true)}><BookOpen size={16} /> Query syntax</button></div>
    <form className="search-form" aria-label="Search query" onSubmit={e => { e.preventDefault(); if (active >= 0 && suggestions[active]) complete(suggestions[active].term); else run(input) }}>
      <div className="search-control">
        <Search size={20} />
        <input ref={inputRef} aria-label="Search documents" placeholder='Search terms, phrases, or fields…' value={input}
          role="combobox" aria-expanded={suggestions.length > 0} aria-autocomplete="list" aria-controls="suggestions"
          aria-activedescendant={active >= 0 && suggestions[active] ? `suggestion-${active}` : undefined}
          onFocus={() => setFocused(true)} onBlur={() => { setFocused(false); setActive(-1) }}
          onChange={e => { setInput(e.target.value); setActive(-1); setFocused(true) }} onKeyDown={e => {
            if (e.key === 'Escape') { setFocused(false); setActive(-1) }
            if (suggestions.length && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
              e.preventDefault(); setActive(i => (i < 0 ? e.key === 'ArrowDown' ? 0 : suggestions.length - 1 : (i + (e.key === 'ArrowDown' ? 1 : -1) + suggestions.length) % suggestions.length))
            }
          }} />
        {input && <button type="button" className="icon" aria-label="Clear search" onClick={() => { setInput(''); setSubmitted(null); inputRef.current?.focus() }}><X size={16} /></button>}
        <button className="primary" type="submit">Search <ArrowRight size={16} /></button>
        {suggestions.length > 0 && <ul className="suggestions" id="suggestions" role="listbox" aria-label="Suggestions">{suggestions.map((s, i) =>
          <li key={s.term} id={`suggestion-${i}`} role="option" aria-selected={active === i} onMouseDown={event => event.preventDefault()} onClick={() => complete(s.term)}><span>{s.term}</span><small>{s.frequency} docs</small></li>)}</ul>}
      </div>
      <div className="toolbar">
        <button type="button" className={showFilters ? 'selected' : ''} aria-expanded={showFilters} onClick={() => setShowFilters(value => !value)}><SlidersHorizontal size={15} /> Filters{filterCount > 0 && ` (${filterCount})`}</button>
        <label className="inline-check"><input type="checkbox" checked={all} onChange={e => { setAll(e.target.checked); if (submitted) run(submitted.query, { sort, explain, all: e.target.checked }) }} /> Match all</label>
        <label className="inline-check"><input type="checkbox" checked={explain} onChange={e => { setExplain(e.target.checked); if (submitted) run(submitted.query, { sort, all, explain: e.target.checked }) }} /> Explain scores</label>
        <label className="sort"><span>Sort</span><select value={sort} onChange={e => { setSort(e.target.value); if (submitted) run(submitted.query, { sort: e.target.value, all, explain }) }}><option value="relevance">Relevance</option><option value="title">Title</option><option value="modified">Recently modified</option><option value="indexed">Recently indexed</option></select></label>
      </div>
      {showFilters && <div className="filters card"><label>Source type<select value={source} onChange={e => setSource(e.target.value)}><option value="">Any source</option>{['demo', 'upload', 'directory', 'file', 'json', 'website'].map(v => <option key={v}>{v}</option>)}</select></label>
        <label>Tag<input value={tag} onChange={e => setTag(e.target.value)} placeholder="database" /></label><label>Language<input value={language} onChange={e => setLanguage(e.target.value)} placeholder="en" /></label><label>Content type<input value={mime} onChange={e => setMime(e.target.value)} placeholder="text/plain" /></label><button className="subtle">Apply filters</button></div>}
    </form>
    <ErrorMessage error={search.error} />
    {submitted && search.isFetching && <p className="loading" role="status">Searching…</p>}
    {search.data && <section aria-label="Search results" className="results">
      <div className="results-meta" aria-live="polite"><strong>{number.format(search.data.total)} {search.data.total === 1 ? 'result' : 'results'}</strong><span>{search.data.duration_ms.toFixed(2)} ms</span></div>
      {search.data.expression !== undefined && <details className="query-plan"><summary>Query plan · {search.data.candidates ?? 0} candidates</summary><pre>{JSON.stringify({ expression: search.data.expression, normalized: search.data.normalized, expansions: search.data.expansions }, null, 2)}</pre></details>}
      {search.data.total === 0 && <div className="empty"><Search size={26} /><h2>No matching documents</h2><p>Check the spelling or adjust your filters.</p>
        {(typo.data?.length ?? 0) > 0 && <div className="actions">Did you mean {typo.data?.slice(0, 3).map(s => <button className="subtle" key={s.term} onClick={() => run(s.term)}>{s.term}</button>)}</div>}
      </div>}
      <ol className="result-list">{search.data.hits.map(hit => <li key={hit.document.id}><ResultCard hit={hit} onOpen={() => openDocument(hit.document.id)} /></li>)}</ol>
      {search.data.total > search.data.limit && <div className="pagination"><button disabled={search.data.offset === 0} onClick={() => setSubmitted(current => current && { ...current, offset: current.offset - current.limit })}><ArrowLeft size={15} /> Previous</button><span>{search.data.offset + 1}–{search.data.offset + search.data.hits.length} of {number.format(search.data.total)}</span><button disabled={search.data.offset + search.data.limit >= Math.min(search.data.total, 1000)} onClick={() => setSubmitted(current => current && { ...current, offset: current.offset + current.limit })}>Next <ArrowRight size={15} /></button></div>}
    </section>}
    {!submitted && <div className="search-starter">
      <div className="starter-head"><span className="index-icon"><Database size={19} /></span><div><h2>{index.name}</h2><span>{number.format(index.documents)} documents · {number.format(index.terms)} unique terms</span></div></div>
      <p>{index.description || 'Search the active collection or use field qualifiers to narrow results.'}</p>
      {index.id === 'software' && <div className="example-queries">{['database', '"database migration"', 'micro*', 'databse~1'].map(value => <button key={value} onClick={() => run(value)}><Search size={14} /> {value}</button>)}</div>}
    </div>}
    {showHelp && <Dialog title="Query syntax" close={() => setShowHelp(false)}><dl className="syntax">{[
      ['database migration', 'Either term by default. Enable Match all to require both.'],
      ['"database migration"', 'Adjacent analyzed words in the same field.'],
      ['database AND (index OR migration)', 'Explicit Boolean grouping. NOT binds first, then AND, then OR.'],
      ['database NOT mysql', 'Exclude matches to mysql from database results.'],
      ['title:database', 'Search only the title. Other fields are content and tags.'],
      ['micro*', 'Expand a prefix of at least two characters.'],
      ['databse~1', 'Find terms within one edit. Use ~2 for two edits.'],
    ].map(([example, text]) => <div key={example}><dt><code>{example}</code></dt><dd>{text}</dd></div>)}</dl></Dialog>}
  </section>
}

function ResultCard({ hit, onOpen }: { hit: Hit; onOpen: () => void }) {
  const d = hit.document
  return <article className="result-card">
    <div className="result-source"><span className="file-icon"><FileText size={15} /></span><span>{d.source ?? d.source_type ?? 'Document'}</span><span className="score"><Activity size={13} /> {hit.score.toFixed(3)}</span></div>
    <h2><button className="result-title" onClick={onOpen}>{d.title || d.id}</button></h2>
    <p className="snippet">{hit.snippet_field !== 'content' && <span className="field-label">{hit.snippet_field} </span>}<Highlight segments={hit.snippet ?? []} /></p>
    {!!d.tags?.length && <div className="tags">{d.tags.map((tag, i) => <span key={i}>{tag}</span>)}</div>}
    {hit.explanation && <details className="explanation"><summary>Score explanation</summary><ul>{hit.explanation.map(c => <li key={c.field + c.term}><code>{c.field}:{c.term}</code> · tf {c.frequency} · df {c.document_frequency} · {c.score.toFixed(4)}</li>)}</ul></details>}
  </article>
}

function PageTitle({ title, children }: { title: string; children?: ReactNode }) {
  return <div className="page-title"><h1>{title}</h1>{children}</div>
}

function Indexes({ token, indexes, chooseIndex }: { token: string; indexes: Index[]; chooseIndex: (id: string) => void }) {
  const [showForm, setShowForm] = useState(false)
  const [rename, setRename] = useState<Index | null>(null)
  const [details, setDetails] = useState('')
  const [confirmation, setConfirmation] = useState<{ index: Index; action: 'delete' | 'rebuild' } | null>(null)
  const [notice, setNotice] = useState('')
  const client = useQueryClient()
  const verify = useMutation({ mutationFn: (id: string) => api(token, indexRoute(id) + '/verify', 'POST'), onSuccess: (_, id) => setNotice(`Verified ${id}.`) })
  const stats = useQuery({
    queryKey: ['index-stats', details],
    queryFn: ({ signal }) => api<Index & { storage_bytes: number; field_lengths: number[] }>(token, indexRoute(details) + '/stats', 'GET', undefined, signal),
    enabled: !!details,
  })
  async function confirmed() {
    if (!confirmation) return
    const { index, action } = confirmation
    await api(token, indexRoute(index.id) + (action === 'rebuild' ? '/rebuild' : '') + '?confirm=true', action === 'delete' ? 'DELETE' : 'POST')
    setNotice(action === 'delete' ? `Deleted ${index.name}.` : `Rebuilt ${index.name}.`)
    await client.invalidateQueries()
  }
  return <section><PageTitle title="Indexes"><button className="primary" onClick={() => setShowForm(true)}>Create index</button></PageTitle>
    <ErrorMessage error={verify.error} />{notice && <p role="status">{notice}</p>}
    <div className="index-grid">{indexes.map(i => <article key={i.id} className="card index-card">
      <div className="starter-head"><span className="index-icon"><Database size={18} /></span><div><h2>{i.name}</h2><code>{i.id}</code></div></div>
      {i.description && <p>{i.description}</p>}
      <dl className="stats"><div><dt>Documents</dt><dd>{number.format(i.documents)}</dd></div><div><dt>Unique terms</dt><dd>{number.format(i.terms)}</dd></div></dl>
      <p className="muted">Updated {date(i.updated)} · {i.searchable.join(', ')}</p>
      <div className="actions"><button onClick={() => { chooseIndex(i.id); setNotice(`Selected ${i.name}.`) }}>Select</button><button onClick={() => setDetails(i.id)}>Statistics</button><button onClick={() => setRename(i)}>Rename</button><button disabled={verify.isPending} onClick={() => verify.mutate(i.id)}>Verify</button><button onClick={() => setConfirmation({ index: i, action: 'rebuild' })}>Rebuild</button><button className="danger-outline" onClick={() => setConfirmation({ index: i, action: 'delete' })}>Delete</button></div>
    </article>)}</div>
    {!indexes.length && <p className="empty">There are no indexes yet.</p>}
    {details && <Dialog title={stats.data?.name ?? 'Index statistics'} close={() => setDetails('')}>
      <ErrorMessage error={stats.error} />
      {stats.isPending && <p role="status">Reading statistics…</p>}
      {stats.data && <dl className="stats">{[
        ['Documents', stats.data.documents], ['Unique terms', stats.data.terms], ['In-use bytes', stats.data.storage_bytes],
        ['Title tokens', stats.data.field_lengths[0]], ['Content tokens', stats.data.field_lengths[1]], ['Tag tokens', stats.data.field_lengths[2]],
      ].map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{number.format(Number(value))}</dd></div>)}</dl>}
    </Dialog>}
    {(showForm || rename) && <IndexForm token={token} index={rename} close={() => { setShowForm(false); setRename(null) }} created={chooseIndex} />}
    {confirmation && <Confirm title={confirmation.action === 'delete' ? 'Delete index' : 'Rebuild index'} text={confirmation.action === 'delete' ? `Permanently remove ${confirmation.index.name} and its indexed documents from this database?` : `Regenerate postings and statistics for ${confirmation.index.name} from its stored documents?`} action={confirmed} onClose={() => setConfirmation(null)} />}
  </section>
}
function IndexForm({ token, index, close, created }: { token: string; index: Index | null; close: () => void; created: (id: string) => void }) {
  const client = useQueryClient()
  const mutation = useMutation({
    mutationFn: (body: unknown) => api<Index>(token, index ? indexRoute(index.id) : '/indexes', index ? 'PATCH' : 'POST', body),
    onSuccess: async i => { await client.invalidateQueries({ queryKey: ['indexes'] }); created(i.id); close() },
  })
  return <Dialog title={index ? 'Rename index' : 'Create index'} close={close}><form onSubmit={e => {
    e.preventDefault()
    const form = new FormData(e.currentTarget)
    const description = String(form.get('description') ?? '')
    const name = String(form.get('name') ?? '')
    const body = index ? { name, description } : {
      id: form.get('id'), name, description,
      analysis: { stemming: form.has('stemming'), stop_words: form.has('stop_words'), min_length: Number(form.get('min_length')) },
    }
    mutation.mutate(body)
  }}>
    {!index && <label>Index ID<input name="id" required pattern="[a-z0-9][a-z0-9_\-]{0,63}" placeholder="technical-docs" /></label>}
    <label>Name<input name="name" required defaultValue={index?.name} maxLength={160} /></label>
    <label>Description<textarea name="description" defaultValue={index?.description} rows={3} /></label>
    {!index && <><label>Minimum token length<input name="min_length" type="number" min={1} max={64} defaultValue={1} /></label><label className="inline-check"><input name="stemming" type="checkbox" /> English stemming</label><label className="inline-check"><input name="stop_words" type="checkbox" /> Remove stop words from ordinary searches</label></>}
    <ErrorMessage error={mutation.error} /><div className="actions"><button className="primary" disabled={mutation.isPending}>{index ? 'Save name' : 'Create index'}</button></div>
  </form></Dialog>
}

function Documents({ token, index, openDocument }: { token: string; index: Index; openDocument: (id: string) => void }) {
  const [offset, setOffset] = useState(0)
  const [source, setSource] = useState('')
  const documents = useQuery({ queryKey: ['documents', index.id, offset, source], queryFn: ({ signal }) => api<DocumentRecord[]>(token, `${indexRoute(index.id)}/documents?offset=${offset}&limit=25&source=${encodeURIComponent(source)}`, 'GET', undefined, signal) })
  return <section><PageTitle title="Documents" />
    <form className="actions source-filter" onSubmit={e => { e.preventDefault(); setSource(String(new FormData(e.currentTarget).get('source') ?? '')); setOffset(0) }}><label>Source prefix<input name="source" placeholder="Filter by source" /></label><button>Apply</button></form>
    <ErrorMessage error={documents.error} />
    <div className="table-wrap"><table><thead><tr><th>Title</th><th>Source</th><th>Indexed</th></tr></thead><tbody>
      {documents.data?.map(d => <tr key={d.id}><td><button className="link" onClick={() => openDocument(d.id)}>{d.title || d.id}</button></td><td>{d.source ?? '—'}</td><td>{date(d.indexed)}</td></tr>)}
    </tbody></table></div>{(documents.data?.length === 0) && <p>No documents match this source.</p>}
    <div className="pagination"><button disabled={offset === 0} onClick={() => setOffset(o => o - 25)}>Previous</button><span>Page {offset / 25 + 1}</span><button disabled={documents.data?.length !== 25 || (!source && offset + 25 >= index.documents)} onClick={() => setOffset(o => o + 25)}>Next</button></div>
  </section>
}
function DocumentView({ token, index, id, close }: { token: string; index: Index; id: string; close: () => void }) {
  const client = useQueryClient()
  const [editing, setEditing] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const path = indexRoute(index.id) + '/documents/' + encodeURIComponent(id)
  const query = useQuery({ queryKey: ['document', index.id, id], queryFn: ({ signal }) => api<DocumentRecord>(token, path, 'GET', undefined, signal) })
  const update = useMutation({ mutationFn: (body: unknown) => api(token, path, 'PUT', body), onSuccess: async () => { await client.invalidateQueries(); setEditing(false) } })
  const d = query.data
  if (deleting) return <Confirm title="Delete document" text={`Remove ${d?.title ?? id} from the index?`} action={async () => { await api(token, path + '?confirm=true', 'DELETE'); await client.invalidateQueries(); close() }} onClose={() => setDeleting(false)} />
  return <Dialog title={d?.title || 'Document'} close={close}>
    <ErrorMessage error={query.error ?? update.error} />
    {d && (editing ? <form onSubmit={e => {
      e.preventDefault()
      const form = new FormData(e.currentTarget)
      update.mutate({ title: form.get('title'), content: form.get('content'), tags: String(form.get('tags') ?? '').split(',').map(tag => tag.trim()).filter(Boolean), language: d.language, content_type: d.content_type, metadata: d.metadata })
    }}><label>Title<input name="title" defaultValue={d.title} required /></label><label>Text<textarea name="content" rows={10} defaultValue={d.content} /></label>
    <label>Tags<input name="tags" defaultValue={d.tags?.join(', ')} /></label><div className="actions"><button type="button" onClick={() => setEditing(false)}>Cancel</button><button className="primary" disabled={update.isPending}>Save document</button></div></form> :
      <><p className="muted">{d.source ?? 'Stored document'}</p><pre className="document-text">{d.content}</pre><details><summary>Metadata</summary><pre>{JSON.stringify({ tags: d.tags, metadata: d.metadata, indexed: d.indexed, modified: d.modified, checksum: d.checksum }, null, 2)}</pre></details><div className="actions"><button onClick={() => setEditing(true)}>Edit</button><button className="danger-outline" onClick={() => setDeleting(true)}>Delete</button></div></>)}
  </Dialog>
}

function Ingestion({ token, index, showJobs }: { token: string; index: Index; showJobs: () => void }) {
  const client = useQueryClient()
  const [mode, setMode] = useState<'files' | 'json' | 'crawl'>('files')
  const [inputError, setInputError] = useState<Error | null>(null)
  const [files, setFiles] = useState<File[]>([])
  const base = indexRoute(index.id)
  const upload = useMutation({ mutationFn: (form: FormData) => api<UploadReport>(token, base + '/uploads', 'POST', form), onSuccess: () => client.invalidateQueries() })
  const json = useMutation({ mutationFn: (body: unknown) => api<{ status: string }[]>(token, base + '/documents', 'POST', body), onSuccess: () => client.invalidateQueries() })
  const crawl = useMutation({ mutationFn: (body: unknown) => api<Job>(token, base + '/crawl', 'POST', body), onSuccess: () => client.invalidateQueries({ queryKey: ['jobs'] }) })
  return <section><PageTitle title="Ingestion" />
    <div className="tabs" aria-label="Ingestion method">{(['files', 'json', 'crawl'] as const).map((name, i) => <button key={name} aria-pressed={mode === name} onClick={() => { setMode(name); setInputError(null) }}>{['Upload files', 'JSON documents', 'Website crawl'][i]}</button>)}</div>
    {mode === 'files' && <form className="card form-panel" onSubmit={e => {
      e.preventDefault()
      const fields = new FormData(e.currentTarget)
      const data = new FormData()
      for (const file of files) data.append('files', file)
      if (fields.get('mapping')) data.append('mapping', String(fields.get('mapping')))
      upload.mutate(data)
    }}>
      <label>Files<input name="files" type="file" multiple accept=".txt,.md,.markdown,.html,.htm,.json,.pdf" onChange={e => setFiles(Array.from(e.currentTarget.files ?? []))} /></label><p className="muted">TXT, Markdown, HTML, JSON and PDFs with extractable text</p>
      <details><summary>JSON field mapping</summary><label>Mapping JSON<textarea name="mapping" rows={4} placeholder='{"title":"name","content":["description"],"metadata":["price"]}' /></label></details>
      <button className="primary" disabled={upload.isPending || !files.length}><Upload size={16} /> {upload.isPending ? 'Extracting and indexing…' : 'Upload and index'}</button>
      <ErrorMessage error={upload.error} />{upload.data && <div role="status"><p>{upload.data.accepted} accepted · {upload.data.added} indexed · {upload.data.updated} updated · {upload.data.unchanged} unchanged · {upload.data.duplicates} duplicate content · {upload.data.failures.length} failures</p><ul>{upload.data.failures.map((f, i) => <li key={i}>{f.source}: {f.error}</li>)}</ul></div>}
    </form>}
    {mode === 'json' && <form className="card form-panel" onSubmit={e => {
      e.preventDefault()
      try { setInputError(null); json.mutate(JSON.parse(String(new FormData(e.currentTarget).get('json')))) }
      catch { setInputError(new Error('Enter a valid JSON document or array.')) }
    }}><label>Document JSON<textarea name="json" rows={9} required placeholder='{"title":"Notes","content":"Searchable text","external_id":"notes-1"}' /></label><button className="primary" disabled={json.isPending}>Index JSON</button><ErrorMessage error={inputError ?? json.error} />
      {json.data && <p role="status">{json.data.map(item => item.status).join(', ')}</p>}</form>}
    {mode === 'crawl' && <form className="card form-panel" onSubmit={e => {
      e.preventDefault()
      const form = new FormData(e.currentTarget)
      const paths = (name: string) => String(form.get(name)).split(',').map(s => s.trim()).filter(Boolean)
      crawl.mutate({ seed: form.get('seed'), depth: Number(form.get('depth')), pages: Number(form.get('pages')), delay_ms: Number(form.get('delay')), include: paths('include'), exclude: paths('exclude') })
    }}><label>Seed URL<input name="seed" type="url" placeholder="https://docs.example.org/" required /></label>
      <div className="form-grid"><label>Maximum depth<input name="depth" type="number" min={0} max={8} defaultValue={1} required /></label><label>Maximum pages<input name="pages" type="number" min={1} max={500} defaultValue={25} required /></label><label>Delay (ms)<input name="delay" type="number" min={100} max={60000} defaultValue={500} required /></label></div>
      <label>Include path patterns<input name="include" placeholder="/guides/*" /></label><label>Exclude path patterns<input name="exclude" placeholder="/archive/*" /></label>
      <div className="actions"><button className="primary" disabled={crawl.isPending}>Queue crawl</button>{crawl.data && <button type="button" onClick={showJobs}>View job progress <ArrowRight size={16} /></button>}</div>
      <ErrorMessage error={crawl.error} />{crawl.data && <p role="status">Crawl queued for {index.name}.</p>}
    </form>}
  </section>
}

function Jobs({ token }: { token: string }) {
  const client = useQueryClient()
  const query = useQuery({ queryKey: ['jobs'], queryFn: ({ signal }) => api<Job[]>(token, '/jobs', 'GET', undefined, signal),
    refetchInterval: query => query.state.data?.some(j => j.status === 'queued' || j.status === 'running') ? 1200 : 4000,
  })
  const cancel = useMutation({ mutationFn: (id: string) => api(token, `/jobs/${id}/cancel`, 'POST'), onSuccess: () => client.invalidateQueries({ queryKey: ['jobs'] }) })
  return <section><PageTitle title="Jobs"><button onClick={() => void query.refetch()}>Refresh</button></PageTitle>
    <ErrorMessage error={query.error ?? cancel.error} />{query.data?.length === 0 && <p className="empty">No crawl jobs yet.</p>}
    <div className="job-list">{query.data?.map(j => <article className="card job" key={j.id}>
      <div className="job-header"><div><h2>{j.options.seed}</h2><p>{j.index} · {date(j.created)}</p></div><strong className="job-status">{j.status}</strong></div>
      <p>{j.progress.processed} processed · {j.progress.discovered} discovered · {j.progress.indexed} indexed · {j.progress.skipped} skipped</p>
      {(j.status === 'queued' || j.status === 'running') && <><progress aria-label="Pages processed" value={j.progress.processed} max={Math.max(1, j.progress.discovered)} /><button disabled={cancel.isPending} onClick={() => cancel.mutate(j.id)}>Cancel crawl</button></>}
      {j.error && <p className="error">{j.error}</p>}
      {!!j.progress.errors?.length && <details><summary>View crawl errors</summary><ul>{j.progress.errors.map((error, i) => <li key={i}>{error}</li>)}</ul></details>}
    </article>)}</div>
  </section>
}

function Ranking({ token, index }: { token: string; index: Index }) {
  const client = useQueryClient()
  const update = useMutation({ mutationFn: (body: unknown) => api<Index>(token, indexRoute(index.id), 'PATCH', body), onSuccess: () => client.invalidateQueries() })
  return <section><PageTitle title="Search settings" />
    <form className="card form-panel" onSubmit={e => {
      e.preventDefault()
      const form = new FormData(e.currentTarget)
      update.mutate({ ranking: { k1: Number(form.get('k1')), b: Number(form.get('b')), weights: ['title', 'content', 'tags'].map(key => Number(form.get(key))) } })
    }}><h2>Ranking for {index.name}</h2><p>Ranking changes apply to the next search without rebuilding the index.</p>
      <div className="form-grid"><label>BM25 k1<input name="k1" type="number" min=".01" max="10" step="any" defaultValue={index.ranking.k1} required /></label><label>BM25 b<input name="b" type="number" min="0" max="1" step="any" defaultValue={index.ranking.b} required /></label></div>
      <div className="form-grid">{['Title', 'Content', 'Tags'].map((field, i) => <label key={field}>{field} weight<input name={field.toLowerCase()} type="number" min="0" max="100" step="any" defaultValue={index.ranking.weights[i]} required /></label>)}</div>
      <button className="primary" disabled={update.isPending}>Save ranking</button><ErrorMessage error={update.error} />{update.isSuccess && <p role="status">Ranking saved.</p>}
    </form><div className="card form-panel"><h2>Text analysis</h2><p>Fields: {index.searchable.join(', ')} · Stemming {index.analysis.stemming ? 'on' : 'off'} · Stop words {index.analysis.stop_words ? 'excluded' : 'retained'} · Minimum token length {index.analysis.min_length}</p></div>
  </section>
}

function AnalyticsView({ token }: { token: string }) {
  const [clear, setClear] = useState(false)
  const client = useQueryClient()
  const query = useQuery({ queryKey: ['analytics'], queryFn: ({ signal }) => api<Analytics>(token, '/analytics', 'GET', undefined, signal) })
  const data = query.data
  return <section><PageTitle title="Analytics">{data?.enabled && <button className="danger-outline" onClick={() => setClear(true)}>Clear history</button>}</PageTitle><ErrorMessage error={query.error} />
    {data && !data.enabled && <p className="empty">Analytics are disabled. Enable them in server configuration.</p>}
    {data?.enabled && <><dl className="metrics">{[
      ['Total queries', data.total_queries], ['Sample size', data.samples], ['Average', `${data.average_ms.toFixed(2)} ms`], ['Median', `${data.median_ms.toFixed(2)} ms`], ['P95', `${data.p95_ms.toFixed(2)} ms`], ['Zero results', data.zero_results],
    ].map(([label, value]) => <div className="card" key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
      {Object.keys(data.indexes).length > 0 && <Suspense fallback={<p role="status">Loading chart…</p>}><AnalyticsChart indexes={data.indexes} /></Suspense>}
    </>}
    {clear && <Confirm title="Clear analytics" text="Remove collected query statistics for this instance?" action={async () => { await api(token, '/analytics', 'DELETE'); await client.invalidateQueries({ queryKey: ['analytics'] }) }} onClose={() => setClear(false)} />}
  </section>
}
function System({ token, theme, setTheme }: { token: string; theme: Theme; setTheme: (theme: Theme) => void }) {
  const query = useQuery({ queryKey: ['system'], queryFn: ({ signal }) => api<Record<string, string | number | boolean>>(token, '/system', 'GET', undefined, signal), refetchInterval: 5000 })
  return <section><PageTitle title="System settings" /><div className="card form-panel">
    <label>Appearance<select value={theme} onChange={e => setTheme(e.target.value as Theme)}><option value="dark">Dark</option><option value="light">Light</option><option value="amoled">AMOLED</option></select></label>
  </div><ErrorMessage error={query.error} /><div className="card form-panel"><h2>Runtime</h2><dl className="runtime">{Object.entries(query.data ?? {}).map(([key, value]) =>
    <div key={key}><dt>{key.replaceAll('_', ' ')}</dt><dd>{typeof value === 'number' ? number.format(value) : String(value)}</dd></div>)}</dl></div></section>
}
