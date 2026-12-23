import { AlertTriangle, ChevronDown, ChevronLeft, ChevronRight, ExternalLink, LoaderCircle, Play } from 'lucide-react'
import { useLayoutEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { api, unwrap } from '../api'
import { RuleEditor } from '../components/RuleEditor'
import type { components } from '../generated/schema'
import example from '../routing-example.yaml?raw'
import { button, panel, Timestamp } from './shared'

type Trace = components['schemas']['RoutingTrace']
type Decision = Trace['decisions'][number]

const planned = new Set(['open', 'update', 'repeat', 'escalate', 'resolved'])
const pageSize = 10
const input = 'min-h-9 min-w-0 rounded-md border border-input bg-background px-2 text-[13px]'

function lastDay() {
  const now = Date.now()
  return {
    from: new Date(now - 86_400_000).toISOString().slice(0, 19),
    to: new Date(now).toISOString().slice(0, 19),
  }
}

function DecisionRow({ decision }: { decision: Decision }) {
  const [open, setOpen] = useState(false)
  const { at, action, reason, route, receiver, target, groupId, dueAt, subjects } = decision
  const color = planned.has(action) ? 'bg-accent text-accent-foreground'
    : action === 'suppressed' ? 'bg-amber-500/10 text-amber-900 dark:text-amber-200'
    : 'bg-muted text-muted-foreground'

  return (
    <li>
      <button aria-expanded={open} onClick={() => setOpen(!open)}
        className="flex w-full items-start gap-2 p-3 text-left hover:bg-muted/50 focus-visible:-outline-offset-2">
        <ChevronDown size={16} className={`mt-0.5 shrink-0 text-muted-foreground ${open ? '' : '-rotate-90'}`} />
        <span className="min-w-0 flex-1 space-y-1">
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className={`rounded px-1.5 py-0.5 text-xs font-semibold ${color}`}>{action}</span>
            <strong className="font-semibold">{route || 'No route'}</strong>
            {receiver && <span>→ {receiver}</span>}
            <span className="ml-auto text-xs text-muted-foreground"><Timestamp value={at} /> UTC</span>
          </span>
          <span className="block text-[13px]">{reason}</span>
          <span className="flex flex-wrap justify-between gap-1 text-xs text-muted-foreground">
            <span>{subjects.length} {target}{subjects.length === 1 ? '' : 's'}</span>
            {dueAt && <span>Due <Timestamp value={dueAt} /> UTC</span>}
          </span>
        </span>
      </button>
      {open && (
        <div className="mx-3 mb-3 border-l-2 border-primary bg-muted/40 text-xs">
          {groupId && <p className="border-b px-3 py-2 text-muted-foreground">Group ID: <code>{groupId}</code></p>}
          {!subjects.length && <p className="px-3 py-2">No subjects recorded.</p>}
          <ul className="max-h-64 divide-y overflow-y-auto">
            {subjects.map(({ id, name, sequence, sourceId }) => (
              <li key={`${id}:${sequence}`} className="px-3 py-2">
                {target === 'alert' ? (
                  <Link to={`/alerts/${encodeURIComponent(id)}`} target="_blank" rel="noopener noreferrer"
                    className="text-[13px] font-semibold hover:underline">
                    {name || id} <ExternalLink size={12} className="inline text-muted-foreground" />
                    <span className="sr-only"> timeline (opens in a new tab)</span>
                  </Link>
                ) : <strong className="text-[13px] font-semibold">{name || id}</strong>}
                <p className="font-mono text-muted-foreground">
                  {sourceId && `${sourceId} · `}#{sequence}{name && ` · ${id}`}
                </p>
              </li>
            ))}
          </ul>
        </div>
      )}
    </li>
  )
}

function Decisions({ trace }: { trace: Trace }) {
  const [route, setRoute] = useState('')
  const [filter, setFilter] = useState('All')
  const [page, setPage] = useState(0)
  const { decisions, warnings, from, to, version } = trace
  const routes = [...new Set(decisions.map(item => item.route).filter(Boolean))].sort()
  const all = route ? decisions.filter(item => item.route === route) : decisions
  const views = [
    { label: 'All', items: all },
    { label: 'Planned notifications', items: all.filter(item => planned.has(item.action)) },
    { label: 'Suppressed', items: all.filter(item => item.action === 'suppressed') },
  ]
  const items = views.find(view => view.label === filter)!.items
  const start = page * pageSize
  const end = Math.min(start + pageSize, items.length)

  return (
    <section className={`${panel} min-w-0 wrap-anywhere`}>
      <header className="flex flex-wrap items-baseline justify-between gap-x-2 border-b bg-muted/50 p-3">
        <h2 className="font-semibold">Routing trace</h2>
        <span className="text-xs text-muted-foreground">Policy: <code title={version}>{version.slice(0, 12)}</code></span>
        <p className="mt-1 w-full text-xs text-muted-foreground">
          <Timestamp value={from} /> – <Timestamp value={to} /> UTC
        </p>
      </header>
      {warnings.length > 0 && (
        <aside role="alert" className="flex gap-2 bg-amber-500/10 p-3 text-amber-900 dark:text-amber-200">
          <AlertTriangle size={16} className="mt-0.5 shrink-0" />
          <ul>{warnings.map((warning, index) => <li key={index}>{warning}</li>)}</ul>
        </aside>
      )}
      {decisions.length === 0 ? (
        <p className="p-3 text-muted-foreground">No decisions in this interval. Check the policy or widen the time range.</p>
      ) : (
        <>
          <div className="flex flex-wrap items-center justify-between gap-2 border-b p-2">
            <div role="group" aria-label="Decision filter" className="flex flex-wrap gap-1">
              {views.map(view => (
                <button key={view.label} aria-pressed={filter === view.label}
                  className="min-h-9 rounded px-2 text-[13px] font-medium hover:bg-muted aria-pressed:bg-accent aria-pressed:text-accent-foreground"
                  onClick={() => {
                    setFilter(view.label)
                    setPage(0)
                  }}>{view.label} ({view.items.length})</button>
              ))}
            </div>
            <select aria-label="Route" className={`${input} max-w-full`} value={route} onChange={event => {
              setRoute(event.target.value)
              setPage(0)
            }}>
              <option value="">All routes</option>
              {routes.map(name => <option key={name} value={name}>{name}</option>)}
            </select>
          </div>
          {items.length > pageSize && (
            <nav aria-label="Trace pagination" className="flex items-center justify-end gap-2 border-b px-2 py-1 text-xs">
              <button className={button} aria-label="Previous decisions" disabled={!page}
                onClick={() => setPage(page - 1)}><ChevronLeft size={15} /></button>
              {start + 1}–{end} of {items.length}
              <button className={button} aria-label="Next decisions" disabled={end === items.length}
                onClick={() => setPage(page + 1)}><ChevronRight size={15} /></button>
            </nav>
          )}
          {!items.length && <p className="p-3 text-muted-foreground">No decisions match these filters.</p>}
          <ol key={JSON.stringify([route, filter, page])} className="divide-y">
            {items.slice(start, end).map((decision, index) => <DecisionRow key={index} decision={decision} />)}
          </ol>
        </>
      )}
    </section>
  )
}

export default function Routing() {
  const [document, setDocument] = useState(example)
  const [range, setRange] = useState(lastDay)
  const [result, setResult] = useState<Trace>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController | null>(null)

  useLayoutEffect(() => () => active.current?.abort(), [])

  function reset() {
    active.current?.abort()
    setBusy(false)
    setResult(undefined)
    setError('')
  }

  async function run() {
    reset()
    const controller = new AbortController()
    active.current = controller
    const { signal } = controller
    setBusy(true)
    try {
      const from = new Date(`${range.from}Z`).toISOString()
      const to = new Date(`${range.to}Z`).toISOString()
      if (from >= to) throw new Error('Choose a start time before the end time.')
      const response = await api.POST('/api/v1/routing/trace', {
        params: { query: { from, to } }, body: { document }, signal,
      })
      if (signal.aborted) return
      if (response.response.status === 422 && response.error) {
        throw new Error(typeof response.error === 'string' ? response.error : response.error.error)
      }
      if (response.response.status === 413) throw new Error('Routing trace limit exceeded. Shorten the interval or simplify the policy.')
      setResult(unwrap<Trace>(response))
    } catch (reason) {
      if (!signal.aborted) setError(reason instanceof Error ? reason.message : 'Routing trace failed. Try again.')
    } finally {
      if (!signal.aborted) setBusy(false)
    }
  }

  return (
    <div className="space-y-3 text-sm">
      <header>
        <h1 className="text-xl font-semibold tracking-tight">Routing</h1>
        <p className="text-muted-foreground">Simulate routing decisions for alerts and incidents. No notifications are sent.</p>
      </header>
      <div className="grid grid-cols-1 items-start gap-3 xl:grid-cols-[minmax(24rem,2fr)_minmax(0,3fr)]">
        <form className={`${panel} min-w-0`} onSubmit={event => {
          event.preventDefault()
          void run()
        }}>
          <h2 className="border-b bg-muted/50 p-3 font-semibold">Policy · YAML</h2>
          <RuleEditor label="Routing policy YAML" value={document} onChange={value => {
            reset()
            setDocument(value)
          }} />
          <div className="space-y-3 border-t p-3">
            <div className="flex flex-wrap gap-2">
              {(['from', 'to'] as const).map(field => (
                <label key={field} className="min-w-0 flex-[1_1_13rem] text-xs font-medium">
                  {field === 'from' ? 'From' : 'To'} (UTC)
                  <input type="datetime-local" step="1" required className={`${input} mt-1 block w-full`}
                    value={range[field]} onChange={event => {
                      reset()
                      setRange({ ...range, [field]: event.target.value })
                    }} />
                </label>
              ))}
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs text-muted-foreground">Timers start at the “From” time.</span>
              <button type="submit" disabled={busy || !document.trim()}
                className="inline-flex min-h-9 items-center justify-center gap-2 rounded-md bg-primary px-3 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-60">
                {busy ? <LoaderCircle size={15} className="motion-safe:animate-spin" /> : <Play size={15} />}
                Trace routes
              </button>
            </div>
            {error && <p role="alert" className="whitespace-pre-wrap wrap-anywhere text-destructive">{error}</p>}
          </div>
        </form>
        {result ? <Decisions trace={result} /> : (
          <section className={`${panel} p-3`}>
            <h2 className="font-semibold">Routing trace</h2>
            <p role="status" className="mt-1 text-muted-foreground">
              {busy ? 'Tracing routes…' : 'Run the simulation to see which routes matched, what was suppressed and when notifications would be due.'}
            </p>
          </section>
        )}
      </div>
    </div>
  )
}
