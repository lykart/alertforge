import { useState, type FormEvent } from 'react'
import { useInfiniteQuery } from '@tanstack/react-query'
import { ChevronDown } from 'lucide-react'
import { useLocation, useSearchParams } from 'react-router-dom'
import { api, unwrap } from '../api'
import type { components } from '../generated/schema'
import { useLanguage, useT } from '../i18n'
import { DateField, useZoneLabel } from '../time'
import { button, Feedback, Heading, HistoryNotice, panel, Timestamp } from './shared'

type Report = components['schemas']['EventReport']
const day = 86_400_000
const field = 'mt-1 block min-h-9 w-full min-w-0 rounded-md border border-input bg-card px-2 py-1.5 text-sm text-foreground'
const hint = 'text-xs text-muted-foreground'
const disclosure = 'cursor-pointer px-3 py-2 text-sm font-semibold hover:text-primary'
const formats = {
  en: new Intl.NumberFormat('en', { maximumSignificantDigits: 16 }),
  ru: new Intl.NumberFormat('ru', { maximumSignificantDigits: 16 }),
}

function Filters({ filters }: { filters: Record<string, string> }) {
  const t = useT()
  const [, setParams] = useSearchParams()
  const [invalidRange, setInvalidRange] = useState(false)

  function apply(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const params = new URLSearchParams()
    for (const [name, value] of new FormData(event.currentTarget)) {
      if (String(value).trim()) params.set(name, String(value).trim())
    }
    const days = (Date.parse(params.get('to')!) - Date.parse(params.get('from')!)) / day
    if (!(days > 0 && days <= 90)) {
      setInvalidRange(true)
      return
    }
    setInvalidRange(false)
    setParams(params)
  }

  return (
    <form aria-label={t('Event filters', 'Фильтры событий')} className={`${panel} @container p-3`} onSubmit={apply}
      onReset={() => { setInvalidRange(false); setParams({}) }}>
      <div className="grid items-end gap-2 text-xs font-medium @sm:grid-cols-2 @4xl:grid-cols-[1fr_1fr_10rem_10rem_auto]">
        <label>{t('Source', 'Источник')}<input className={field} name="source" placeholder={t('All sources', 'Все источники')} defaultValue={filters.source} /></label>
        <label>{t('Type', 'Тип')}<input className={field} name="type" placeholder={t('All types', 'Все типы')} defaultValue={filters.type} /></label>
        <label>{t('From (UTC)', 'С (UTC)')}<DateField className={field} name="from" defaultValue={filters.from} /></label>
        <label>{t('Before (UTC)', 'До (UTC)')}<DateField className={field} name="to" defaultValue={filters.to} /></label>
        <div className="flex gap-2 @sm:col-span-2 @4xl:col-span-1">
          <button type="submit" className="min-h-9 rounded-md bg-primary px-3 text-sm text-primary-foreground hover:opacity-90">{t('Apply filters', 'Применить')}</button>
          <button type="reset" className={button}>{t('Reset', 'Сбросить')}</button>
        </div>
      </div>
      {invalidRange && <p role="alert" className="mt-2 text-sm text-destructive">{t('Choose a range of 1 to 90 UTC days. The end date is excluded.', 'Выберите период от 1 до 90 дней по UTC. Конечная дата не включается.')}</p>}
    </form>
  )
}

function Freshness({ report }: { report: Report }) {
  const t = useT()
  const zoneLabel = useZoneLabel()
  const title = t('Source freshness', 'Актуальность данных')
  const { staleAfterSeconds: seconds, sourcesTruncated } = report
  const sources = report.sources ?? []
  const fresh = sources.filter(source => source.status === 'fresh').length
  const threshold = seconds % 60 ? t(`${seconds}s`, `${seconds} с`) : t(`${seconds / 60} min`, `${seconds / 60} мин`)
  return (
    <details open className={panel}>
      <summary className={disclosure}>
        {title} <span className={`ml-2 font-normal ${hint}`}>
          {t(`${fresh} fresh · ${sources.length - fresh} stale`, `Актуальных: ${fresh} · Устаревших: ${sources.length - fresh}`)}
          {sourcesTruncated && t(' (shown)', ' (среди показанных)')}
          {' · '}{zoneLabel}
        </span>
      </summary>
      <p className={`px-3 pb-2 ${hint}`}>
        {t(`Stale after ${threshold} without traffic. Freshness does not indicate recovery. Only the source filter applies.`,
          `Данные устаревают, если не обновляются ${threshold}. Новые данные не означают, что работа восстановлена. Учитывается только фильтр по источнику.`)}
        {sourcesTruncated && t(' Showing 200 sources. Filter by source to narrow the list.', ' Показано 200 источников. Уточните фильтр по источнику.')}
      </p>
      {sources.length ? (
        <ul aria-label={title} tabIndex={0} className="max-h-48 divide-y overflow-y-auto border-t text-xs">
          {sources.map(source => (
            <li key={source.sourceId} className="grid grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 px-3 py-2 wrap-anywhere md:grid-cols-[1fr_5rem_1fr_1fr]">
              <span className="font-mono">{source.sourceId}</span>
              <span className={`font-medium capitalize ${source.status === 'fresh' ? 'text-emerald-700 dark:text-emerald-300' : 'text-amber-800 dark:text-amber-300'}`}>
                {source.status === 'fresh' ? t('fresh', 'актуальны') : t('stale', 'устарели')}
              </span>
              <span className="col-span-2 md:col-span-1"><span className={hint}>{t('Last seen', 'Последняя активность')} </span><Timestamp value={source.lastSeenAt} /></span>
              <span className="col-span-2 md:col-span-1"><span className={hint}>{t('Last event', 'Последнее событие')} </span>{source.lastEventAt ? <Timestamp value={source.lastEventAt} /> : '—'}</span>
            </li>
          ))}
        </ul>
      ) : <p className="border-t p-3 text-sm">{t('No matching sources.', 'Подходящих источников нет.')}</p>}
    </details>
  )
}

function Daily({ report }: { report: Report }) {
  const t = useT()
  const title = t('Daily activity', 'Активность по дням')
  const format = formats[useLanguage()]
  const { dailyTruncated } = report
  const daily = report.daily ?? []
  const count = daily.reduce((sum, group) => sum + group.count, 0)
  const weight = daily.reduce((sum, group) => sum + group.weight, 0)
  const peak = Math.max(1, ...daily.map(group => group.count))
  return (
    <details open className={panel}>
      <summary className={disclosure}>
        {title} <span className={`ml-2 font-normal wrap-anywhere ${hint}`}>
          {t(`${format.format(count)} events · Weight ${format.format(weight)}`, `Событий: ${format.format(count)} · Вес: ${format.format(weight)}`)}
          {dailyTruncated && t(' (shown groups only)', ' (только показанные группы)')}
        </span>
      </summary>
      {dailyTruncated && <p className="px-3 pb-2 text-xs text-amber-800 dark:text-amber-300">{t('Showing the 500 most recent groups. Narrow the date range or filter by source or type.', 'Показаны последние 500 групп. Сократите период или выберите источник либо тип.')}</p>}
      {daily.some(group => group.capped) && <p className={`px-3 pb-2 ${hint}`}>{t('≥256 is a lower bound for that UTC day, source and type.', '≥256 — нижняя граница для данного дня по UTC, источника и типа.')}</p>}
      {daily.length ? (
        <ul aria-label={title} tabIndex={0} className="max-h-64 divide-y overflow-y-auto border-t text-xs">
          {daily.map(group => (
            <li key={JSON.stringify([group.day, group.sourceId, group.type])}
              className="grid items-center gap-x-3 gap-y-1 px-3 py-2 wrap-anywhere md:grid-cols-[6rem_1fr_1fr_2fr]">
              <time dateTime={group.day} className={hint}>{group.day} UTC</time>
              <span className="font-mono">{group.sourceId}</span>
              <span className="font-medium">{group.type}</span>
              <dl className="grid grid-cols-[1fr_1fr_minmax(5rem,1fr)] gap-2 text-right">
                <div>
                  <dt className={hint}>{t('Count', 'Число')}</dt>
                  <dd className="relative font-semibold">
                    <span aria-hidden className="absolute inset-y-0 right-0 rounded-sm bg-primary/15" style={{ width: `${100 * group.count / peak}%` }} />
                    {format.format(group.count)}
                  </dd>
                </div>
                <div><dt className={hint}>{t('Weight', 'Вес')}</dt><dd>{format.format(group.weight)}</dd></div>
                <div><dt className={hint}>{t('Distinct', 'Уникальных')}</dt><dd>{group.capped && '≥'}{format.format(group.distinct)}</dd></div>
              </dl>
            </li>
          ))}
        </ul>
      ) : <p className="border-t p-3 text-sm">{t('No activity for these filters.', 'По заданным фильтрам активности нет.')}</p>}
    </details>
  )
}

function EventRow({ event }: { event: Report['data'][number] }) {
  const t = useT()
  const format = formats[useLanguage()]
  const labels = Object.entries(event.labels ?? {})
  return (
    <li>
      <details className="group">
        <summary className="flex cursor-pointer list-none items-center gap-2 px-3 py-2 hover:bg-muted">
          <span className="grid min-w-0 flex-1 items-center gap-x-3 gap-y-1 text-xs wrap-anywhere md:grid-cols-[12rem_1fr_1fr_1fr_9rem]">
            <span className={hint}><span className="sr-only">{t('Observed', 'Зафиксировано')} </span><Timestamp value={event.observedAt} /></span>
            <span className="text-sm font-semibold">{event.type}</span>
            <span className="font-mono">{event.sourceId}</span>
            <span className="font-mono text-muted-foreground">{event.id}</span>
            <span>{t('Weight', 'Вес')} {format.format(event.weight)}</span>
          </span>
          <ChevronDown aria-hidden size={16} className="shrink-0 group-open:rotate-180" />
        </summary>
        <div className="space-y-2 bg-muted/50 px-3 py-2 text-xs">
          <p>{t('Occurred', 'Произошло')} <Timestamp value={event.occurredAt} /> · {t('Sequence #', 'Запись №')}{event.sequence}</p>
          {labels.length ? (
            <>
              <h3 className="font-semibold">{t('Labels', 'Метки')}</h3>
              <dl className="space-y-1">
                {labels.map(([key, value]) => (
                  <div key={key} className="grid grid-cols-[1fr_2fr] gap-2 wrap-anywhere">
                    <dt className="font-mono text-muted-foreground">{key}</dt>
                    <dd className="whitespace-pre-wrap">{value || '""'}</dd>
                  </div>
                ))}
              </dl>
            </>
          ) : <p>{t('No labels recorded.', 'Метки не записаны.')}</p>}
        </div>
      </details>
    </li>
  )
}

export default function Events() {
  const t = useT()
  const zoneLabel = useZoneLabel()
  const title = t('Events', 'События')
  const [params] = useSearchParams()
  const { key: locationKey } = useLocation()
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
      <Heading title={title} description={t('Source traffic and discrete events over up to 90 UTC days.', 'Активность источников и отдельные события за период до 90 дней по UTC.')} request={request} />
      <Filters key={locationKey} filters={filters} />
      {(!report || (request.error && !request.isFetchNextPageError)) && <Feedback request={request} />}
      {report && <>
        <HistoryNotice history={report.history} />
        <Freshness report={report} />
        {report.history.available && <>
          <Daily report={report} />
          <section className="space-y-2">
            <h2 className="font-semibold">{t('Event log', 'Журнал событий')} <span className={`font-normal ${hint}`}>· {zoneLabel}</span></h2>
            <p role="status" className={hint}>{t(`${events.length} loaded. Latest observed first. Expand an event to inspect its labels.`,
              `Загружено: ${events.length}. Сначала показаны последние зарегистрированные события. Разверните событие, чтобы посмотреть метки.`)}</p>
            {events.length ? (
              <ol aria-label={title} className={`${panel} divide-y`}>
                {events.map(event => <EventRow key={event.sequence} event={event} />)}
              </ol>
            ) : !request.error && <Feedback request={request} empty={t('No matching events. Try a wider date range or reset the filters.', 'Подходящих событий нет. Расширьте период или сбросьте фильтры.')} />}
            {request.isFetchNextPageError ? (
              <Feedback request={{ ...request, refetch: () => request.fetchNextPage() }} />
            ) : request.hasNextPage && (
              <button className={`${button} w-full`} disabled={request.isFetching} onClick={() => request.fetchNextPage()}>
                {request.isFetchingNextPage ? t('Loading…', 'Загрузка…') : t('Load more', 'Загрузить ещё')}
              </button>
            )}
          </section>
        </>}
      </>}
    </div>
  )
}
