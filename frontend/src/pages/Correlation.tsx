import { AlertTriangle, ChevronDown, ChevronLeft, ChevronRight, ExternalLink, LoaderCircle, Pause, Play } from 'lucide-react'
import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { api, unwrap } from '../api'
import { RuleEditor } from '../components/RuleEditor'
import type { components } from '../generated/schema'
import { button, panel, Timestamp } from './shared'

type Result = components['schemas']['Correlation']
type Group = Result['groups'][number]

const example = `apiVersion: alertforge.io/v1alpha1
kind: CorrelationPolicy
rules:
  - name: by-alert
    match: 'status == "firing"'
    group_by: [alertname]
    window: 24h
    aggregates:
      - name: instances
        function: count_distinct
        label: instance
`

function Page<T>({ items, label, children }: {
  items: T[]
  label: string
  children: (item: T) => ReactNode
}) {
  const [page, setPage] = useState(0)
  const size = 10
  const current = Math.min(page, Math.max(0, Math.ceil(items.length / size) - 1))
  const start = current * size
  const end = Math.min(start + size, items.length)
  return <>
    {items.length > size && (
      <nav aria-label={label} className="flex flex-wrap items-center justify-end gap-2 border-b px-2 py-1 text-xs">
        <button className={button} aria-label={`Previous ${label}`} disabled={!start}
          onClick={() => setPage(current - 1)}><ChevronLeft size={15} /></button>
        {start + 1}–{end} of {items.length}
        <button className={button} aria-label={`Next ${label}`} disabled={end === items.length}
          onClick={() => setPage(current + 1)}><ChevronRight size={15} /></button>
      </nav>
    )}
    <ul className="divide-y">{items.slice(start, end).map(children)}</ul>
  </>
}

function GroupRow({ group }: { group: Group }) {
  const [open, setOpen] = useState(false)
  return (
    <li>
      <button aria-expanded={open} onClick={() => setOpen(!open)}
        className="flex w-full items-start gap-2 p-3 text-left hover:bg-muted/50 focus-visible:-outline-offset-2">
        <ChevronDown size={16} className={`mt-0.5 shrink-0 text-muted-foreground ${open ? '' : '-rotate-90'}`} />
        <span className="min-w-0 flex-1 space-y-1">
          <span className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <strong className="font-semibold">{group.rule}</strong>
            <span className="text-xs text-muted-foreground">
              {group.sourceId === undefined ? 'Cross-source' : `Source: ${group.sourceId}`} · {group.window}
            </span>
            {group.isolated && <span className="text-xs font-medium text-accent-foreground">Isolated</span>}
          </span>
          <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
            {Object.entries(group.labels).map(([name, value]) => (
              <code key={name} className="rounded bg-muted px-1.5 py-0.5">{name}={value}</code>
            ))}
            {Object.entries(group.aggregates).map(([name, value]) => (
              <span key={name}>{name}: <b className="font-semibold">{value}</b></span>
            ))}
          </span>
        </span>
        <span className="text-right text-xs text-muted-foreground">
          <b className="block text-base leading-5 font-semibold text-foreground">{group.count}</b>
          {group.count === 1 ? 'member' : 'members'}
        </span>
      </button>
      {open && (
        <div className="mx-3 mb-3 border-l-2 border-primary bg-muted/40">
          <div className="border-b px-3 py-1.5 text-xs text-muted-foreground">Group ID: <code>{group.id}</code></div>
          <Page items={group.members} label="members">
            {member => (
              <li key={member.occurrenceId} className="flex flex-wrap items-center justify-between gap-1 px-3 py-2 text-xs">
                <div className="min-w-0">
                  <Link to={`/alerts/${encodeURIComponent(member.occurrenceId)}`} target="_blank" rel="noopener noreferrer"
                    className="text-[13px] font-semibold hover:underline">
                    {member.alertName || member.occurrenceId} {member.instance && `· ${member.instance}`}{' '}
                    <ExternalLink size={12} className="inline text-muted-foreground" />
                    <span className="sr-only"> timeline (opens in a new tab)</span>
                  </Link>
                  <p className="font-mono text-muted-foreground">{member.sourceId} · #{member.sequence}</p>
                </div>
                <span className="text-muted-foreground"><Timestamp value={member.observedAt} /> UTC</span>
              </li>
            )}
          </Page>
        </div>
      )}
    </li>
  )
}

function Groups({ result, freeze }: { result: Result; freeze?: () => void }) {
  const { groups, warnings, skipped, asOf, version } = result
  return (
    <section className={`${panel} min-w-0 self-start`}>
      <header className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/50 p-3">
        <div className="min-w-0">
          <h2 className="font-semibold">Groups ({groups.length})</h2>
          <p className="text-xs text-muted-foreground">As of <Timestamp value={asOf} /> UTC</p>
        </div>
        {freeze && <button className={button} onClick={freeze}><Pause size={14} /> Freeze for replay</button>}
      </header>
      <div className="flex flex-wrap justify-between gap-2 border-b px-3 py-2 text-xs text-muted-foreground">
        <span>Memberships: {groups.reduce((sum, group) => sum + group.count, 0)} · Skipped: {skipped}</span>
        <span>Policy: <code title={version}>{version.slice(0, 12)}</code></span>
      </div>
      {warnings.length > 0 && (
        <aside role="alert" className="flex gap-2 bg-amber-500/10 p-3 text-amber-900 dark:text-amber-200">
          <AlertTriangle className="mt-0.5 shrink-0" size={16} />
          <ul>{warnings.map((warning, index) => <li key={index}>{warning}</li>)}</ul>
        </aside>
      )}
      {!groups.length && <p className="p-3 text-muted-foreground">No matching groups. Check the match expression, window or replay time.</p>}
      <Page items={groups} label="groups">{group => <GroupRow key={group.id} group={group} />}</Page>
    </section>
  )
}

export default function Correlation() {
  const [document, setDocument] = useState(example)
  const [at, setAt] = useState<string>()
  const [result, setResult] = useState<Result>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController | null>(null)
  const live = at === undefined

  useLayoutEffect(() => () => active.current?.abort(), [])

  function stop(keepResult = false) {
    active.current?.abort()
    setBusy(false)
    setError('')
    if (!keepResult) setResult(undefined)
  }

  function run() {
    stop(true)
    const controller = new AbortController()
    active.current = controller
    const { signal } = controller
    let timer: number
    signal.addEventListener('abort', () => window.clearTimeout(timer), { once: true })

    async function evaluate() {
      setBusy(true)
      try {
        const response = await api.POST('/api/v1/correlation', {
          params: { query: { at } }, body: { document }, signal,
        })
        if (signal.aborted) return
        if (response.response.status === 422 && response.error) {
          throw new Error(typeof response.error === 'string' ? response.error : response.error.error)
        }
        if (response.response.status === 413) throw new Error('Correlation limit exceeded. Shorten the windows or reduce the number of rules.')
        setResult(unwrap<Result>(response))
        if (live) timer = window.setTimeout(evaluate, 15_000)
      } catch (reason) {
        if (signal.aborted) return
        setResult(undefined)
        setError(reason instanceof Error ? reason.message : 'Correlation failed. Try again.')
      } finally {
        if (!signal.aborted) setBusy(false)
      }
    }
    void evaluate()
  }

  function replay() {
    stop(true)
    setAt(result?.asOf ?? new Date().toISOString().slice(0, 19) + 'Z')
  }

  return (
    <div className="space-y-3 text-sm">
      <header>
        <h1 className="text-xl font-semibold tracking-tight">Correlation</h1>
        <p className="text-muted-foreground">Group firing alerts from the journal. No notifications are sent.</p>
      </header>
      <div className="grid grid-cols-1 items-start gap-3 xl:grid-cols-[minmax(24rem,2fr)_minmax(0,3fr)]">
        <form className={`${panel} min-w-0`} onSubmit={event => {
          event.preventDefault()
          run()
        }}>
          <header className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/50 px-3 py-2">
            <h2 className="font-semibold">Policy · YAML</h2>
            <div role="group" aria-label="Correlation mode" className="flex rounded-md border bg-card p-0.5">
              {['Live', 'Replay'].map(mode => (
                <button key={mode} type="button" aria-pressed={live === (mode === 'Live')}
                  className="min-h-8 rounded px-3 text-[13px] font-medium hover:bg-muted aria-pressed:bg-accent aria-pressed:text-accent-foreground"
                  onClick={() => {
                    if (mode === 'Replay' && live) replay()
                    if (mode === 'Live' && !live) {
                      stop()
                      setAt(undefined)
                    }
                  }}>{mode}</button>
              ))}
            </div>
          </header>
          <RuleEditor label="Correlation policy YAML" value={document} onChange={value => {
            stop()
            setDocument(value)
          }} />
          <div className="space-y-2 border-t p-3">
            {!live && (
              <label className="block text-xs font-medium">As of (UTC)
                <input type="datetime-local" step="1" required value={at.slice(0, 19)}
                  className="mt-1 block min-h-9 w-full min-w-0 rounded-md border border-input bg-background px-2 text-[13px]"
                  onChange={event => {
                    stop()
                    const value = event.target.value
                    setAt(value ? new Date(`${value}Z`).toISOString() : '')
                  }} />
                {at && <span className="mt-1 block font-mono wrap-anywhere text-muted-foreground">{at}</span>}
              </label>
            )}
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span role="status" className="text-xs text-muted-foreground">
                {busy ? 'Running…' : !live ? 'Single run' : result ? 'Live · refreshes every 15s' : 'Refreshes every 15s after run'}
              </span>
              <button type="submit" disabled={busy || !document.trim()}
                className="inline-flex min-h-9 items-center justify-center gap-2 rounded-md bg-primary px-3 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-60">
                {busy ? <LoaderCircle size={15} className="motion-safe:animate-spin" /> : <Play size={15} />}
                Run correlation
              </button>
            </div>
            {error && <p role="alert" className="whitespace-pre-wrap wrap-anywhere text-destructive">{error}</p>}
          </div>
        </form>
        <div className="min-w-0 space-y-3 wrap-anywhere">
          {result ? <Groups result={result} freeze={live ? replay : undefined} /> : (
            <section className={`${panel} p-3`}>
              <h2 className="font-semibold">Groups</h2>
              <p className="mt-1 text-muted-foreground">
                {busy ? 'Reading the journal…' : 'Run correlation to inspect group labels, aggregates and member timelines.'}
              </p>
            </section>
          )}
          <p className="text-xs leading-5 text-muted-foreground">
            Each rule checks the latest journal snapshot per occurrence in <code>[asOf − window, asOf)</code>.
            Only firing snapshots qualify. Heartbeat renewals are not recorded.
          </p>
        </div>
      </div>
    </div>
  )
}
