import { useState, type FormEvent } from 'react'
import { useInfiniteQuery } from '@tanstack/react-query'
import { ChevronDown } from 'lucide-react'
import { useSearchParams } from 'react-router-dom'
import { api, unwrap } from '../api'
import type { components } from '../generated/schema'
import { button, Feedback, Heading, HistoryNotice, panel, Timestamp } from './shared'

type Report = components['schemas']['EventReport']
const day = 86_400_000
const field = 'mt-1 block min-h-9 w-full min-w-0 rounded-md border border-input bg-card px-2 py-1.5 text-sm text-foreground'
const hint = 'text-xs text-muted-foreground'
const disclosure = 'cursor-pointer px-3 py-2 text-sm font-semibold hover:text-primary'
const format = new Intl.NumberFormat('en', { maximumSignificantDigits: 16 })

function Filters({ filters }: { filters: Record<string, string> }) {
  const [, setParams] = useSearchParams()
  const [error, setError] = useState('')

  function apply(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const params = new URLSearchParams()
    for (const [name, value] of new FormData(event.currentTarget)) {
      if (String(value).trim()) params.set(name, String(value).trim())
    }
    const days = (Date.parse(params.get('to')!) - Date.parse(params.get('from')!)) / day
    if (!(days > 0 && days <= 90)) {
      setError('Choose a range of 1 to 90 UTC days. The end date is excluded.')
      return
    }
    setError('')
    setParams(params)
  }

  return (
    <form aria-label="Event filters" className={`${panel} @container p-3`} onSubmit={apply}
      onReset={() => { setError(''); setParams({}) }}>
      <div className="grid items-end gap-2 text-xs font-medium @sm:grid-cols-2 @4xl:grid-cols-[1fr_1fr_10rem_10rem_auto]">
        <label>Source<input className={field} name="source" placeholder="All sources" defaultValue={filters.source} /></label>
        <label>Type<input className={field} name="type" placeholder="All types" defaultValue={filters.type} /></label>
        <label>From (UTC)<input className={field} name="from" type="date" required defaultValue={filters.from} /></label>
        <label>Before (UTC)<input className={field} name="to" type="date" required defaultValue={filters.to} /></label>
        <div className="flex gap-2 @sm:col-span-2 @4xl:col-span-1">
          <button type="submit" className="min-h-9 rounded-md bg-primary px-3 text-sm text-primary-foreground hover:opacity-90">Apply filters</button>
          <button type="reset" className={button}>Reset</button>
        </div>
      </div>
      {error && <p role="alert" className="mt-2 text-sm text-destructive">{error}</p>}
    </form>
  )
}

function Freshness({ report }: { report: Report }) {
  const { staleAfterSeconds: seconds, sourcesTruncated } = report
  const sources = report.sources ?? []
  const fresh = sources.filter(source => source.status === 'fresh').length
  const threshold = seconds % 60 ? `${seconds}s` : `${seconds / 60} min`
  return (
    <details open className={panel}>
      <summary className={disclosure}>
        Source freshness <span className={`ml-2 font-normal ${hint}`}>{fresh} fresh · {sources.length - fresh} stale{sourcesTruncated && ' (shown)'}</span>
      </summary>
      <p className={`px-3 pb-2 ${hint}`}>
        Stale after {threshold} without traffic. Freshness does not indicate recovery. Only the source filter applies.
        {sourcesTruncated && ' Showing 200 sources. Filter by source to narrow the list.'}
      </p>
      {sources.length ? (
        <ul aria-label="Source freshness" tabIndex={0} className="max-h-48 divide-y overflow-y-auto border-t text-xs">
          {sources.map(source => (
            <li key={source.sourceId} className="grid grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 px-3 py-2 wrap-anywhere md:grid-cols-[1fr_5rem_1fr_1fr]">
              <span className="font-mono">{source.sourceId}</span>
              <span className={`font-medium capitalize ${source.status === 'fresh' ? 'text-emerald-700 dark:text-emerald-300' : 'text-amber-800 dark:text-amber-300'}`}>{source.status}</span>
              <span className="col-span-2 md:col-span-1"><span className={hint}>Last seen </span><Timestamp value={source.lastSeenAt} /> UTC</span>
              <span className="col-span-2 md:col-span-1"><span className={hint}>Last event </span>{source.lastEventAt ? <><Timestamp value={source.lastEventAt} /> UTC</> : '—'}</span>
            </li>
          ))}
        </ul>
      ) : <p className="border-t p-3 text-sm">No matching sources.</p>}
    </details>
  )
}

function Daily({ report }: { report: Report }) {
  const { dailyTruncated } = report
  const daily = report.daily ?? []
  const count = daily.reduce((sum, group) => sum + group.count, 0)
  const weight = daily.reduce((sum, group) => sum + group.weight, 0)
  const peak = Math.max(1, ...daily.map(group => group.count))
  return (
    <details open className={panel}>
      <summary className={disclosure}>
        Daily activity <span className={`ml-2 font-normal wrap-anywhere ${hint}`}>
          {format.format(count)} events · Weight {format.format(weight)}{dailyTruncated && ' (shown groups only)'}
        </span>
      </summary>
      {dailyTruncated && <p className="px-3 pb-2 text-xs text-amber-800 dark:text-amber-300">Showing the 500 most recent groups. Narrow the date range or filter by source or type.</p>}
      {daily.some(group => group.capped) && <p className={`px-3 pb-2 ${hint}`}>≥256 is a lower bound for that UTC day, source and type.</p>}
      {daily.length ? (
        <ul aria-label="Daily activity" tabIndex={0} className="max-h-64 divide-y overflow-y-auto border-t text-xs">
          {daily.map(group => (
            <li key={JSON.stringify([group.day, group.sourceId, group.type])}
              className="grid items-center gap-x-3 gap-y-1 px-3 py-2 wrap-anywhere md:grid-cols-[6rem_1fr_1fr_2fr]">
              <time dateTime={group.day} className={hint}>{group.day} UTC</time>
              <span className="font-mono">{group.sourceId}</span>
              <span className="font-medium">{group.type}</span>
              <dl className="grid grid-cols-3 gap-2 text-right">
                <div>
                  <dt className={hint}>Count</dt>
                  <dd className="relative font-semibold">
                    <span aria-hidden className="absolute inset-y-0 right-0 rounded-sm bg-primary/15" style={{ width: `${100 * group.count / peak}%` }} />
                    {format.format(group.count)}
                  </dd>
                </div>
                <div><dt className={hint}>Weight</dt><dd>{format.format(group.weight)}</dd></div>
                <div><dt className={hint}>Distinct</dt><dd>{group.capped && '≥'}{format.format(group.distinct)}</dd></div>
              </dl>
            </li>
          ))}
        </ul>
      ) : <p className="border-t p-3 text-sm">No activity for these filters.</p>}
    </details>
  )
}

function EventRow({ event }: { event: Report['data'][number] }) {
  const labels = Object.entries(event.labels ?? {})
  return (
    <li>
      <details className="group">
        <summary className="flex cursor-pointer list-none items-center gap-2 px-3 py-2 hover:bg-muted">
          <span className="grid min-w-0 flex-1 items-center gap-x-3 gap-y-1 text-xs wrap-anywhere md:grid-cols-[12rem_1fr_1fr_1fr_9rem]">
            <span className={hint}><span className="sr-only">Observed </span><Timestamp value={event.observedAt} /> UTC</span>
            <span className="text-sm font-semibold">{event.type}</span>
            <span className="font-mono">{event.sourceId}</span>
            <span className="font-mono text-muted-foreground">{event.id}</span>
            <span>Weight {format.format(event.weight)}</span>
          </span>
          <ChevronDown aria-hidden size={16} className="shrink-0 group-open:rotate-180" />
        </summary>
        <div className="space-y-2 bg-muted/50 px-3 py-2 text-xs">
          <p>Occurred <Timestamp value={event.occurredAt} /> UTC · Sequence #{event.sequence}</p>
          {labels.length ? (
            <>
              <h3 className="font-semibold">Labels</h3>
              <dl className="space-y-1">
                {labels.map(([key, value]) => (
                  <div key={key} className="grid grid-cols-[1fr_2fr] gap-2 wrap-anywhere">
                    <dt className="font-mono text-muted-foreground">{key}</dt>
                    <dd className="whitespace-pre-wrap">{value || '""'}</dd>
                  </div>
                ))}
              </dl>
            </>
          ) : <p>No labels recorded.</p>}
        </div>
      </details>
    </li>
  )
}

export default function Events() {
  const [params] = useSearchParams()
  const [today] = useState(Date.now)
  const date = (offset: number) => new Date(today + offset * day).toISOString().slice(0, 10)
  const filters = {
    source: params.get('source') ?? '',
    type: params.get('type') ?? '',
    from: params.get('from') || date(-6),
    to: params.get('to') || date(1),
  }
  const request = useInfiniteQuery({
    queryKey: ['events', filters],
    initialPageParam: undefined as number | undefined,
    queryFn: async ({ pageParam, signal }) => unwrap(await api.GET('/api/v1/events', {
      params: { query: { ...filters, source: filters.source || undefined, type: filters.type || undefined, before: pageParam, limit: 20 } },
      signal,
    })),
    getNextPageParam: page => page.history.available ? page.next : undefined,
  })
  const report = request.data?.pages.at(-1)
  const events = request.data?.pages.flatMap(page => page.data) ?? []
  return (
    <div className="space-y-3">
      <Heading title="Events" description="Source traffic and discrete events over up to 90 UTC days." request={request} />
      <Filters key={params.toString()} filters={filters} />
      {(!report || (request.error && !request.isFetchNextPageError)) && <Feedback request={request} />}
      {report && <>
        <HistoryNotice history={report.history} />
        <Freshness report={report} />
        {report.history.available && <>
          <Daily report={report} />
          <section className="space-y-2">
            <h2 className="font-semibold">Event log</h2>
            <p role="status" className={hint}>{events.length} loaded. Latest observed first. Expand an event to inspect its labels.</p>
            {events.length ? (
              <ol aria-label="Events" className={`${panel} divide-y`}>
                {events.map(event => <EventRow key={event.sequence} event={event} />)}
              </ol>
            ) : !request.error && <Feedback request={request} empty="No matching events. Try a wider date range or reset the filters." />}
            {request.isFetchNextPageError ? (
              <Feedback request={{ ...request, refetch: () => request.fetchNextPage() }} />
            ) : request.hasNextPage && (
              <button className={`${button} w-full`} disabled={request.isFetching} onClick={() => request.fetchNextPage()}>
                {request.isFetchingNextPage ? 'Loading…' : 'Load more'}
              </button>
            )}
          </section>
        </>}
      </>}
    </div>
  )
}
