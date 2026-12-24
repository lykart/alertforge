import { useQuery } from '@tanstack/react-query'
import { ArrowLeft, ChevronDown } from 'lucide-react'
import { Link, useLocation, useParams } from 'react-router-dom'
import { Muted } from '../components/Suppression'
import { api, unwrap, type Alert, type Change } from '../api'
import { useT, type Translate } from '../i18n'
import { useZoneLabel } from '../time'
import { alertName, Feedback, Heading, HistoryNotice, Pager, panel, Severity, Status, Timestamp, usePaging } from './shared'

export function changeName(t: Translate, kind: string, english = kind) {
  switch (kind) {
    case 'opened': return t(english, 'Открытие')
    case 'updated': return t(english, 'Обновление')
    case 'closed': return t(english, 'Закрытие')
    case 'restored': return t(english, 'Восстановление')
    case 'corrected': return t(english, 'Исправление')
    case 'expired': return t(english, 'Истечение срока')
    case 'superseded': return t(english, 'Замена')
    case 'inferred_end': return t(english, 'Расчётное завершение')
    default: return english
  }
}

function Properties({ title, values }: { title: string; values: Record<string, string> }) {
  const t = useT()
  const entries = Object.entries(values)
  return (
    <div className="min-w-0">
      <h3 className="mb-1 font-semibold">{title}</h3>
      {entries.length ? (
        <dl className="space-y-1 text-[13px]">
          {entries.map(([key, value]) => (
            <div key={key} className="grid grid-cols-[minmax(0,1fr)_minmax(0,2fr)] gap-2 wrap-anywhere">
              <dt className="font-mono text-xs leading-5 text-muted-foreground">{key}</dt>
              <dd className="whitespace-pre-wrap">{value || '""'}</dd>
            </div>
          ))}
        </dl>
      ) : <p className="text-muted-foreground">{t('None recorded', 'Нет записей')}</p>}
    </div>
  )
}

function Snapshot({ alert }: { alert: Alert }) {
  const t = useT()
  const dates = [
    ['startsAt', t('Started', 'Начало')],
    ['firstSeenAt', t('First seen', 'Впервые')],
    ['lastSeenAt', t('Last seen', 'Последний раз')],
    ['validUntil', t('Valid until', 'Действует до')],
    ['endsAt', t('Ended', 'Конец')],
  ] as const
  return (
    <div className="space-y-3 text-sm">
      <dl className="grid gap-x-3 gap-y-1 border-y py-2 text-xs tabular-nums sm:grid-cols-[repeat(auto-fit,minmax(9rem,1fr))]">
        {dates.map(([key, name]) => (
          <div key={key} className="flex flex-wrap justify-between gap-x-2 sm:block">
            <dt className="text-muted-foreground">{name}</dt>
            <dd>{alert[key] ? <Timestamp value={alert[key]} /> : '—'}</dd>
          </div>
        ))}
      </dl>
      <div className="grid gap-y-3 lg:grid-cols-2 lg:gap-x-6">
        <Properties title={t('Labels', 'Метки')} values={alert.labels} />
        <Properties title={t('Annotations', 'Аннотации')} values={alert.annotations} />
      </div>
    </div>
  )
}

function Event({ change }: { change: Change }) {
  const t = useT()
  return (
    <li className="relative before:absolute before:inset-y-0 before:left-2 before:border-l first:before:top-5 last:before:h-5 only:before:hidden sm:before:left-48">
      <details className="group">
        <summary className="relative flex cursor-pointer list-none items-center gap-2 rounded-md py-2.5 pr-1 pl-6 text-sm hover:text-primary sm:pl-52">
          <span aria-hidden className="absolute top-4 left-2 size-2.5 -translate-x-1/2 rounded-full border-2 border-primary bg-background group-open:bg-primary sm:left-48" />
          <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1">
            <span className="basis-full text-xs text-muted-foreground sm:absolute sm:top-3 sm:left-1"><Timestamp value={change.observedAt} /></span>
            <span className="font-semibold first-letter:uppercase">{changeName(t, change.kind)}</span>
            <Status status={change.alert.status} />
            <span className="font-mono text-xs wrap-anywhere text-muted-foreground sm:ml-auto">{t('Rev.', 'Вер.')} {change.alert.revision} · #{change.sequence}</span>
          </span>
          <ChevronDown size={16} className="shrink-0 group-open:rotate-180" />
        </summary>
        <div className="pb-3 pl-6 sm:pl-52"><Snapshot alert={change.alert} /></div>
      </details>
    </li>
  )
}

export function Timeline() {
  const t = useT()
  const zoneLabel = useZoneLabel()
  const { id = '' } = useParams()
  const { state } = useLocation()
  const paging = usePaging()
  const detail = useQuery({
    queryKey: ['alert', id],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/alerts/{id}', { params: { path: { id } }, signal })),
  })
  const timeline = useQuery({
    queryKey: ['timeline', id, paging.query],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/alerts/{id}/timeline', {
      params: { path: { id }, query: paging.query }, signal,
    })),
  })
  const alert = detail.data?.data
  const history = timeline.data?.history ?? detail.data?.history
  return (
    <div className="space-y-3">
      <Link to={{ pathname: '/alerts', search: state?.search }} state={{ cursors: state?.listCursors }}
        className="inline-flex items-center gap-2 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft size={15} /> {t('Back to alerts', 'К списку алертов')}
      </Link>
      <Heading title={alert ? alertName(alert) : t('Alert details', 'Об алерте')} description={`${t('Latest recorded snapshot', 'Последний сохранённый снимок')} · ${zoneLabel}`} request={{
        isFetching: detail.isFetching || timeline.isFetching,
        error: detail.error ?? timeline.error,
        refetch: () => Promise.all([detail.refetch(), timeline.refetch()]),
      }} />
      {history && <HistoryNotice history={history} />}
      {alert && !detail.error ? (
        <section className={`${panel} space-y-3 p-3`}>
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <Status status={alert.status} />
            <Severity value={alert.labels['severity']} />
            {alert.status === 'firing' && <>
              <Muted id={alert.id} detail />
              {alert.labels.alertname && <Link className="text-xs font-medium text-primary underline" to={`/silences?alertname=${encodeURIComponent(alert.labels.alertname)}`}>{t('Silence by alert name', 'Отключить уведомления по имени алерта')}</Link>}
            </>}
            <Link to={`/alerts?source=${encodeURIComponent(alert.sourceId)}`} className="font-mono text-xs wrap-anywhere underline decoration-border underline-offset-4 hover:decoration-primary">{alert.sourceId}</Link>
            <span className="text-xs text-muted-foreground sm:ml-auto">{t('Revision', 'Версия')} {alert.revision}</span>
          </div>
          {alert.annotations['summary'] && <p className="text-sm wrap-anywhere">{alert.annotations['summary']}</p>}
          <details>
            <summary className="cursor-pointer text-sm font-medium">{t('Snapshot details', 'Данные снимка')}</summary>
            <div className="mt-2"><Snapshot alert={alert} /></div>
            <dl className="mt-2 space-y-1 border-t pt-2 text-xs text-muted-foreground">
              <div><dt className="inline">{t('Occurrence ID: ', 'ID срабатывания: ')}</dt><dd className="inline font-mono break-all">{alert.id}</dd></div>
              <div><dt className="inline">{t('Fingerprint: ', 'Отпечаток: ')}</dt><dd className="inline font-mono break-all">{alert.fingerprint}</dd></div>
            </dl>
          </details>
        </section>
      ) : <Feedback request={detail} empty={t('No snapshot available.', 'Снимок недоступен.')} />}
      <section className="space-y-2">
        <div>
          <h2 className="font-semibold">{t('Timeline', 'Хронология')}</h2>
          <p className="text-xs text-muted-foreground">{t('Expand a change to inspect its snapshot. Unchanged heartbeats are omitted.', 'Раскройте изменение, чтобы увидеть снимок. Повторные сигналы без изменений скрыты.')}</p>
        </div>
        {timeline.data?.data.length && !timeline.error ? (
          <ol>
            {timeline.data.data.map(change => <Event key={change.sequence} change={change} />)}
          </ol>
        ) : <Feedback request={timeline} empty={t('No significant changes recorded.', 'Значимых изменений нет.')} />}
        <Pager paging={paging} next={timeline.data?.nextCursor} />
      </section>
    </div>
  )
}
