import { useQuery } from '@tanstack/react-query'
import { ArrowUpRight, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { api, unwrap } from '../api'
import type { components } from '../generated/schema'
import { alertName, button, Feedback, HistoryNotice, panel, Severity, Timestamp } from './shared'

type Summary = components['schemas']['Overview']
type Recording = NonNullable<Summary['recording']>
const ranges = ['1h', '6h', '24h', '7d'] as const
type Range = typeof ranges[number]
const number = new Intl.NumberFormat('en')
const heading = 'text-sm font-semibold'

function Activity({ activity, asOf, range }: { activity: Recording['activity']; asOf: string; range: Range }) {
  const [selected, select] = useState<number | null>(null)
  const peak = Math.max(...activity.map(item => item.count))
  const total = activity.reduce((sum, item) => sum + item.count, 0)
  const end = (index: number) => activity[index + 1]?.from ?? asOf
  const time = (date: string) => date.slice(range === '7d' ? 5 : 11, 16).replace('T', ' ')
  const detail = (i: number) => `${time(activity[i].from)} – ${time(end(i))} UTC: ${number.format(activity[i].count)}`
  const focus = selected ?? activity.findIndex(item => item.count === peak)
  return (
    <section className="min-w-0 p-4 sm:p-5">
      <div className="flex flex-wrap items-baseline justify-between gap-1">
        <h2 className={heading}>Alert openings</h2>
        <span className="text-sm font-semibold tabular-nums">{number.format(total)} in {range}</span>
      </div>
      <p className="mt-1 text-xs text-muted-foreground tabular-nums">
        {peak ? <>{selected === null && 'Peak · '}{detail(focus)}</> : 'No openings recorded in this window.'}
      </p>
      <div className="mt-5 grid grid-cols-[auto_1fr] gap-x-3 text-xs text-muted-foreground tabular-nums">
        <div className="flex flex-col justify-between text-right"><span>{number.format(peak || 1)}</span><span>0</span></div>
        <div className="relative flex h-32 items-end border-y border-border" onMouseLeave={() => select(null)}
          role="group" aria-label="Alert openings per interval">
          {[25, 50, 75].map(y => <div key={y} className="absolute inset-x-0 border-t border-dashed" style={{ top: `${y}%` }} />)}
          {activity.map(({ from, count }, i) => (
            <div key={from} aria-hidden="true" className="relative flex h-full flex-1 items-end px-px sm:px-0.5"
              onMouseEnter={() => select(i)} onPointerDown={() => select(i)}>
              <span className={`w-full rounded-t-sm ${count ? 'min-h-1 bg-primary' : 'bg-muted-foreground/30'} ${selected !== null && selected !== i ? 'opacity-50' : ''}`}
                style={{ height: count ? `${100 * count / peak}%` : '2px' }} />
            </div>
          ))}
          <input type="range" min={0} max={activity.length - 1} value={focus} aria-label="Inspect opening counts"
            aria-valuetext={detail(focus)} onChange={event => select(event.target.valueAsNumber)}
            onFocus={() => select(focus)} onBlur={() => select(null)} className="sr-only peer" />
          <span className="pointer-events-none absolute inset-0 peer-focus-visible:outline-2 peer-focus-visible:outline-ring" />
        </div>
        <div className="col-start-2 mt-2 flex justify-between">
          {(range === '7d' ? [0, 12, 24] : [0, 6, 12, 18, 24]).map(i => <span key={i}>{time(activity[i]?.from ?? asOf).slice(0, 5)}</span>)}
        </div>
      </div>
    </section>
  )
}

function Distribution({ summary }: { summary: Summary }) {
  return (
    <section className="min-w-0 border-t p-4 sm:p-5 lg:border-t-0 lg:border-l">
      <h2 className={heading}>Active by severity</h2>
      <p className="mt-1 text-xs text-muted-foreground">Current state across all sources</p>
      {summary.active === 0 && <p className="mt-6 text-sm text-muted-foreground">No active alerts.</p>}
      <ul className="mt-4 max-h-44 space-y-3 overflow-y-auto">
        {summary.severity.map(({ name, count }) => (
          <li key={name} className="grid grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)_auto] items-center gap-3 text-sm">
            <div className="min-w-0 wrap-anywhere"><Severity value={name} /></div>
            <div className="h-1.5 overflow-hidden rounded-sm bg-muted">
              <div className="h-full bg-muted-foreground" style={{ width: `${count / summary.active * 100}%` }} />
            </div>
            <span className="text-right font-medium tabular-nums">{number.format(count)}</span>
          </li>
        ))}
      </ul>
    </section>
  )
}

function Recent({ recording }: { recording: Recording }) {
  return (
    <div className={`${panel} grid min-w-0 lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]`}>
      <section className="min-w-0">
        <h2 className={`${heading} px-4 py-3`}>Recent transitions</h2>
        {!recording.recent.length && <p className="px-4 pb-5 text-sm text-muted-foreground">No changes in this window. Try a longer range.</p>}
        {recording.recent.map(({ sequence, observedAt, kind, alert }) => (
          <Link to={`/alerts/${alert.id}`} key={sequence}
            className="grid grid-cols-[minmax(0,1fr)_minmax(0,6rem)] items-center gap-x-3 gap-y-1 border-t px-4 py-2 text-sm hover:bg-muted focus-visible:-outline-offset-2 sm:grid-cols-[6rem_minmax(0,1fr)_6rem_5rem]">
            <span className="row-start-2 text-xs text-muted-foreground capitalize sm:row-start-1">{kind.replaceAll('_', ' ')}</span>
            <div className="row-start-1 min-w-0 sm:col-start-2">
              <div className="truncate font-medium" title={alertName(alert)}>{alertName(alert)}</div>
              <div className="truncate text-xs text-muted-foreground">{[alert.sourceId, alert.labels.instance].filter(Boolean).join(' / ')}</div>
            </div>
            <Severity value={alert.labels.severity} />
            <time className="text-right text-xs text-muted-foreground tabular-nums" dateTime={observedAt} title={observedAt}>
              {observedAt.slice(11, 19)}<span className="block">{observedAt.slice(5, 10)} UTC</span>
            </time>
          </Link>
        ))}
      </section>
      <section className="min-w-0 border-t p-4 lg:border-t-0 lg:border-l">
        <h2 className={heading}>Most frequent alerts</h2>
        <p className="mt-1 text-xs text-muted-foreground">Ranked by openings in this window</p>
        {!recording.top.length && <p className="mt-5 text-sm text-muted-foreground">No openings recorded.</p>}
        {recording.top.map(({ name, count }) => (
          <Link key={name} className="group mt-5 block text-sm hover:text-primary" to={`/alerts?label=${encodeURIComponent(`alertname=${name}`)}`}>
            <div className="flex items-center gap-2">
              <span className="truncate font-medium" title={name}>{name}</span>
              <ArrowUpRight size={14} className="shrink-0 text-muted-foreground" />
              <span className="ml-auto tabular-nums">{number.format(count)}</span>
            </div>
            <div className="mt-2 h-1 bg-muted"><div className="h-full bg-muted-foreground group-hover:bg-primary" style={{ width: `${count / recording.top[0].count * 100}%` }} /></div>
          </Link>
        ))}
      </section>
    </div>
  )
}

export function Overview() {
  const [range, setRange] = useState<Range>('24h')
  const request = useQuery({
    queryKey: ['overview', range],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/overview', { params: { query: { window: range } }, signal })),
  })
  const data = request.data
  return (
    <div className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Overview</h1>
          {data && <p className="mt-1 text-xs text-muted-foreground">Updated <Timestamp value={data.asOf} /> UTC</p>}
        </div>
        <div className="flex gap-2">
          <div className="flex rounded-md border bg-card p-0.5" role="group" aria-label="Activity window">
            {ranges.map(value => <button key={value} aria-pressed={range === value} onClick={() => setRange(value)}
              className="min-w-10 rounded px-2 text-sm font-medium hover:bg-muted aria-pressed:bg-accent aria-pressed:text-accent-foreground">{value}</button>)}
          </div>
          <button className={button} aria-label="Refresh" disabled={request.isFetching} onClick={() => request.refetch()}><RefreshCw size={15} /></button>
        </div>
      </header>
      {!data || request.error ? <Feedback request={request} /> : <>
        <HistoryNotice history={data.history} />
        {data.recording?.outsideRetention && <p role="status" className="text-sm text-amber-800 dark:text-amber-300">This window exceeds journal retention. Recorded counts may be incomplete.</p>}
        <div className={`${panel} grid grid-cols-3 divide-x`}>
          {[
            { label: 'Active alerts', count: data.active, path: '/alerts?status=firing' },
            { label: 'Critical', count: data.critical, path: '/alerts?status=firing&label=severity%3Dcritical' },
            { label: 'Sources', count: data.sources, path: '/sources' },
          ].map(({ label, count, path }) => (
            <Link to={path} key={label} className="px-2.5 py-3 hover:bg-muted sm:px-5">
              <span className="flex items-center gap-2 text-xs text-muted-foreground sm:text-sm">{label}<ArrowUpRight className="hidden sm:block" size={14} /></span>
              <strong className={`mt-1 block text-2xl font-semibold tabular-nums sm:text-3xl ${label === 'Critical' && count ? 'text-destructive' : ''}`}>{number.format(count)}</strong>
            </Link>
          ))}
        </div>
        <div className={`${panel} grid lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]`}>
          {data.recording ? <Activity key={range} activity={data.recording.activity} range={range} asOf={data.asOf} /> :
            <p className="p-5 text-sm">Recorded activity is unavailable. Current state is shown above.</p>}
          <Distribution summary={data} />
        </div>
        {data.recording && <Recent recording={data.recording} />}
      </>}
    </div>
  )
}
