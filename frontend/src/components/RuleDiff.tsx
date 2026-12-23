import { AlertTriangle, ChevronLeft, ChevronRight, ExternalLink } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import type { components } from '../generated/schema'
import { button, panel, Timestamp } from '../pages/shared'

type Report = components['schemas']['RuleComparison']
type Simulation = Report['rows'][number]['simulation']
const pageSize = 10

function Matches({ title, items, sign }: {
  title: string
  items: Simulation['baseline']
  sign?: '+' | '−'
}) {
  const [limit, setLimit] = useState(10)
  const tone = sign === '+' ? 'text-emerald-700 dark:text-emerald-300' : sign ? 'text-destructive' : ''
  return (
    <div className={`min-w-0 ${tone}`}>
      <h4 className="font-medium">{title} ({items.length})</h4>
      {!items.length && <p className="text-muted-foreground">No matches</p>}
      <ol className="mt-1 space-y-0.5 font-mono">
        {items.slice(0, limit).map(({ name, receiver }, index) => (
          <li key={index} className="flex gap-2">
            <span aria-hidden="true">{sign ?? `${index + 1}.`}</span>
            <span>{name}{receiver && <span className="text-muted-foreground"> → {receiver}</span>}</span>
          </li>
        ))}
      </ol>
      {items.length > limit && (
        <button type="button" className="py-2 text-primary hover:underline" onClick={() => setLimit(limit + 25)}>
          Show {Math.min(25, items.length - limit)} more
        </button>
      )}
    </div>
  )
}

function Changes({ simulation }: { simulation: Simulation }) {
  const { baseline, candidate, added, removed, changed } = simulation
  if (!changed) return baseline.length
    ? <Matches title="Unchanged" items={baseline} />
    : <p className="text-muted-foreground">No matches in either rule set.</p>

  const reordered = !added.length && !removed.length
  const columns = 'grid gap-3 @md:grid-cols-2'
  return (
    <div className="space-y-2">
      {reordered ? <p className="font-medium text-accent-foreground">Reordered</p> : (
        <div className={columns}>
          {!!removed.length && <Matches title="Removed" items={removed} sign="−" />}
          {!!added.length && <Matches title="Added" items={added} sign="+" />}
        </div>
      )}
      <details open={reordered}>
        <summary className="cursor-pointer text-muted-foreground hover:text-foreground">
          Baseline ({baseline.length}) → Candidate ({candidate.length})
        </summary>
        <div className={`${columns} mt-2 rounded-md bg-muted p-2`}>
          <Matches title="Baseline" items={baseline} />
          <Matches title="Candidate" items={candidate} />
        </div>
      </details>
    </div>
  )
}

export function RuleDiff({ report }: { report: Report }) {
  const region = useRef<HTMLElement>(null)
  useEffect(() => {
    const node = region.current
    if (node && node.getBoundingClientRect().top > window.innerHeight - 200) {
      node.scrollIntoView({ block: 'start' })
    }
  }, [report])
  const [onlyChanged, setOnlyChanged] = useState(true)
  const [page, setPage] = useState({ report, offset: 0 })
  const rows = useMemo(() => onlyChanged
    ? report.rows.filter(row => row.simulation.changed)
    : report.rows, [report, onlyChanged])
  const start = page.report === report ? page.offset : 0
  const end = Math.min(start + pageSize, rows.length)

  return (
    <section ref={region} aria-label="Rule comparison" className={`${panel} @container min-w-0 scroll-mt-3 text-xs wrap-anywhere`}>
      <header className="flex flex-wrap items-center justify-between gap-2 p-3">
        <div>
          <h2 className="text-sm font-semibold">Simulated matches</h2>
          <p className="mt-1 text-muted-foreground">
            <Timestamp value={report.from} /> – <Timestamp value={report.to} /> UTC
          </p>
        </div>
        <strong className="text-sm">{report.changedRows} of {report.rows.length} rows changed</strong>
      </header>
      {!!report.warnings.length && (
        <div role="alert" className="flex gap-2 border-t bg-accent p-3 text-accent-foreground">
          <AlertTriangle size={16} className="shrink-0" />
          <ul className="space-y-1">{report.warnings.map((warning, i) => <li key={i}>{warning}</li>)}</ul>
        </div>
      )}
      {!!report.rows.length && (
        <div className="flex flex-wrap items-center justify-between gap-2 border-t bg-background px-3 py-1">
          <label className="flex min-h-9 cursor-pointer items-center gap-2 font-medium">
            <input type="checkbox" className="size-4 accent-primary" checked={onlyChanged}
              onChange={event => {
                setOnlyChanged(event.target.checked)
                setPage({ report, offset: 0 })
              }} />
            Only changed
          </label>
          {rows.length > pageSize && (
            <nav aria-label="Comparison pages" className="flex items-center gap-2">
              <button type="button" className={button} aria-label="Previous comparison page" disabled={!start}
                onClick={() => setPage({ report, offset: start - pageSize })}><ChevronLeft size={15} /></button>
              <span aria-live="polite">{start + 1}–{end} of {rows.length}</span>
              <button type="button" className={button} aria-label="Next comparison page" disabled={end === rows.length}
                onClick={() => setPage({ report, offset: end })}><ChevronRight size={15} /></button>
            </nav>
          )}
        </div>
      )}
      {!rows.length && (
        <p role="status" className="border-t p-4 text-muted-foreground">
          {report.rows.length ? 'No changes. Clear “Only changed” to inspect all rows.' : 'No replay rows in this interval.'}
        </p>
      )}
      <ol start={start + 1}>
        {rows.slice(start, end).map(({ occurrenceId, alertName, sourceId, sequence, observedAt, initial, kind, status, simulation }) => (
          <li key={`${occurrenceId}:${sequence}`} className="grid gap-3 border-t p-3 @2xl:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]">
            <div className="space-y-1">
              <h3 className="flex flex-wrap items-center gap-x-2 font-medium">
                <span className="text-sm font-semibold">{alertName || sourceId}</span>
                <span className="font-mono">#{sequence}</span>
                {initial && <span className="rounded bg-muted px-1.5 py-0.5">Initial</span>}
                <span className="capitalize">{kind}</span>
                <span className="text-muted-foreground">{status}</span>
              </h3>
              <Link to={`/alerts/${encodeURIComponent(occurrenceId)}`} target="_blank" rel="noopener noreferrer"
                className="block font-mono text-primary hover:underline">
                {sourceId} / {occurrenceId.slice(0, 8)} <ExternalLink size={12} className="inline" />
                <span className="sr-only"> timeline (opens in a new tab)</span>
              </Link>
              <p className="text-muted-foreground"><Timestamp value={observedAt} /> UTC</p>
            </div>
            <Changes simulation={simulation} />
          </li>
        ))}
      </ol>
    </section>
  )
}
