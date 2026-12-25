import { useQuery } from '@tanstack/react-query'
import { ArrowUpRight, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { api, unwrap } from '../api'
import type { components } from '../generated/schema'
import { useLanguage, useT, type Translate } from '../i18n'
import { useZone, useZoneLabel, wallTime } from '../time'
import { changeName } from './Timeline'
import { alertName, button, Feedback, HistoryNotice, panel, Severity, Timestamp } from './shared'

type Summary = components['schemas']['Overview']
type Recording = NonNullable<Summary['recording']>
const ranges = ['1h', '6h', '24h', '7d'] as const
type Range = typeof ranges[number]
const numbers = { en: new Intl.NumberFormat('en'), ru: new Intl.NumberFormat('ru') }
const heading = 'text-sm font-semibold'

function rangeLabel(t: Translate, range: Range) {
  return t(range, range === '7d' ? '7 д' : `${range.slice(0, -1)} ч`)
}

function Activity({ activity, asOf, range }: { activity: Recording['activity']; asOf: string; range: Range }) {
  const t = useT()
  const number = numbers[useLanguage()]
  const [selected, select] = useState<number | null>(null)
  const zone = useZone()
  const zoneLabel = useZoneLabel()
  const peak = Math.max(...activity.map(item => item.count))
  const total = activity.reduce((sum, item) => sum + item.count, 0)
  const end = (index: number) => activity[index + 1]?.from ?? asOf
  const time = (date: string) => wallTime(date, zone).slice(range === '7d' ? 5 : 11, 16).replace('T', ' ') || '—'
  const detail = (i: number) => `${time(activity[i].from)} – ${time(end(i))} ${zoneLabel}: ${number.format(activity[i].count)}`
  const focus = selected ?? activity.findIndex(item => item.count === peak)
  return (
    <section className="min-w-0 p-4 sm:p-5">
      <div className="flex flex-wrap items-baseline justify-between gap-1">
        <h2 className={heading}>{t('Alert openings', 'Срабатывания алертов')}</h2>
        <span className="text-sm font-semibold tabular-nums">{number.format(total)} {t('in', 'за')} {rangeLabel(t, range)}</span>
      </div>
      <p className="mt-1 text-xs text-muted-foreground tabular-nums">
        {peak ? <>{selected === null && t('Peak · ', 'Пик · ')}{detail(focus)}</> : t('No openings recorded in this window.', 'За этот период срабатываний нет.')}
      </p>
      <div className="mt-5 grid grid-cols-[auto_1fr] gap-x-3 text-xs text-muted-foreground tabular-nums">
        <div className="flex flex-col justify-between text-right"><span>{number.format(peak || 1)}</span><span>0</span></div>
        <div className="relative flex h-32 items-end border-y border-border" onMouseLeave={() => select(null)}
          role="group" aria-label={t('Alert openings per interval', 'Срабатывания алертов по интервалам')}>
          {[25, 50, 75].map(y => <div key={y} className="absolute inset-x-0 border-t border-dashed" style={{ top: `${y}%` }} />)}
          {activity.map(({ from, count }, i) => (
            <div key={from} aria-hidden="true" className="relative flex h-full flex-1 items-end px-px sm:px-0.5"
              onMouseEnter={() => select(i)} onPointerDown={() => select(i)}>
              <span className={`w-full rounded-t-sm ${count ? 'min-h-1 bg-primary' : 'bg-muted-foreground/30'} ${selected !== null && selected !== i ? 'opacity-50' : ''}`}
                style={{ height: count ? `${100 * count / peak}%` : '2px' }} />
            </div>
          ))}
          <input type="range" min={0} max={activity.length - 1} value={focus} aria-label={t('Inspect opening counts', 'Посмотреть число срабатываний')}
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
  const t = useT()
  const number = numbers[useLanguage()]
  return (
    <section className="min-w-0 border-t p-4 sm:p-5 lg:border-t-0 lg:border-l">
      <h2 className={heading}>{t('Active by severity', 'Активные по важности')}</h2>
      <p className="mt-1 text-xs text-muted-foreground">{t('Current state across all sources', 'Сейчас по всем источникам')}</p>
      {summary.active === 0 && <p className="mt-6 text-sm text-muted-foreground">{t('No active alerts.', 'Нет активных алертов.')}</p>}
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

function RecentTime({ value }: { value: string }) {
  const time = wallTime(value, useZone())
  if (!time) return <span className="text-right">—</span>
  return (
    <time className="text-right text-xs text-muted-foreground tabular-nums" dateTime={value} title={value}>
      {time.slice(11)}<span className="block">{time.slice(5, 10)}</span>
    </time>
  )
}

function Recent({ recording }: { recording: Recording }) {
  const t = useT()
  const language = useLanguage()
  const number = numbers[language]
  return (
    <div className={`${panel} grid min-w-0 lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]`}>
      <section className="min-w-0">
        <h2 className={`${heading} px-4 py-3`}>{t('Recent transitions', 'Последние изменения')}</h2>
        {!recording.recent.length && <p className="px-4 pb-5 text-sm text-muted-foreground">{t('No changes in this window. Try a longer range.', 'За этот период изменений нет. Выберите более долгий период.')}</p>}
        {recording.recent.map(({ sequence, observedAt, kind, alert }) => (
          <Link to={`/alerts/${alert.id}`} key={sequence}
            className="grid grid-cols-[minmax(0,1fr)_minmax(0,6rem)] items-center gap-x-3 gap-y-1 border-t px-4 py-2 text-sm hover:bg-muted focus-visible:-outline-offset-2 sm:grid-cols-[6rem_minmax(0,1fr)_6rem_5rem]">
            <span className={`row-start-2 text-xs text-muted-foreground wrap-anywhere sm:row-start-1 ${language === 'en' ? 'capitalize' : ''}`}>{changeName(t, kind, kind.replaceAll('_', ' '))}</span>
            <div className="row-start-1 min-w-0 sm:col-start-2">
              <div className="truncate font-medium" title={alertName(alert)}>{alertName(alert)}</div>
              <div className="truncate text-xs text-muted-foreground">{[alert.sourceId, alert.labels.instance].filter(Boolean).join(' / ')}</div>
            </div>
            <Severity value={alert.labels.severity} />
            <RecentTime value={observedAt} />
          </Link>
        ))}
      </section>
      <section className="min-w-0 border-t p-4 lg:border-t-0 lg:border-l">
        <h2 className={heading}>{t('Most frequent alerts', 'Самые частые алерты')}</h2>
        <p className="mt-1 text-xs text-muted-foreground">{t('Ranked by openings in this window', 'По числу срабатываний за период')}</p>
        {!recording.top.length && <p className="mt-5 text-sm text-muted-foreground">{t('No openings recorded.', 'Срабатываний нет.')}</p>}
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
  const t = useT()
  const zoneLabel = useZoneLabel()
  const number = numbers[useLanguage()]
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
          <h1 className="text-2xl font-semibold tracking-tight">{t('Overview', 'Обзор')}</h1>
          {data && <p className="mt-1 text-xs text-muted-foreground">{t('Updated', 'Обновлено')} <Timestamp value={data.asOf} /> {zoneLabel}</p>}
        </div>
        <div className="flex gap-2">
          <div className="flex rounded-md border bg-card p-0.5" role="group" aria-label={t('Activity window', 'Период активности')}>
            {ranges.map(value => <button key={value} aria-pressed={range === value} onClick={() => setRange(value)}
              className="min-w-10 rounded px-2 text-sm font-medium hover:bg-muted aria-pressed:bg-accent aria-pressed:text-accent-foreground">{rangeLabel(t, value)}</button>)}
          </div>
          <button className={button} aria-label={t('Refresh', 'Обновить')} disabled={request.isFetching} onClick={() => request.refetch()}><RefreshCw size={15} /></button>
        </div>
      </header>
      {!data || request.error ? <Feedback request={request} /> : <>
        <HistoryNotice history={data.history} />
        {data.recording?.outsideRetention && <p role="status" className="text-sm text-amber-800 dark:text-amber-300">{t('This window exceeds journal retention. Recorded counts may be incomplete.', 'Выбранный период превышает срок хранения журнала. Данные могут быть неполными.')}</p>}
        <div className={`${panel} grid grid-cols-3 divide-x`}>
          {[
            { label: t('Active alerts', 'Активные'), count: data.active, path: '/alerts?status=firing' },
            { label: t('Critical', 'Критические'), count: data.critical, path: '/alerts?status=firing&label=severity%3Dcritical', critical: true },
            { label: t('Sources', 'Источники'), count: data.sources, path: '/sources' },
          ].map(({ label, count, path, critical }) => (
            <Link to={path} key={path} className="min-w-0 px-1.5 py-3 wrap-anywhere hover:bg-muted sm:px-5">
              <span className="flex items-center gap-2 text-xs text-muted-foreground sm:text-sm">{label}<ArrowUpRight className="hidden sm:block" size={14} /></span>
              <strong className={`mt-1 block text-2xl font-semibold tabular-nums sm:text-3xl ${critical && count ? 'text-destructive' : ''}`}>{number.format(count)}</strong>
            </Link>
          ))}
        </div>
        <div className={`${panel} grid lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]`}>
          {data.recording ? <Activity key={range} activity={data.recording.activity} range={range} asOf={data.asOf} /> :
            <p className="p-5 text-sm">{t('Recorded activity is unavailable. Current state is shown above.', 'История активности недоступна. Текущее состояние показано выше.')}</p>}
          <Distribution summary={data} />
        </div>
        {data.recording && <Recent recording={data.recording} />}
      </>}
    </div>
  )
}
