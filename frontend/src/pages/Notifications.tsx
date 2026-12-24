import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { ChevronDown } from 'lucide-react'
import { Dropdown } from '../components/ui/select'
import { useState } from 'react'
import { api, unwrap } from '../api'
import type { components } from '../generated/schema'
import { useT, type Translate } from '../i18n'
import { useZoneLabel } from '../time'
import { button, Feedback, Heading, panel, Timestamp } from './shared'

type NotificationPage = components['schemas']['NotificationPage']
type Job = NotificationPage['data'][number]
type Status = Job['status']

const colors = {
  shadow: 'bg-muted text-muted-foreground',
  pending: 'bg-amber-500/10 text-amber-800 dark:text-amber-300',
  sending: 'bg-blue-500/10 text-blue-700 dark:text-blue-300',
  retry: 'bg-orange-500/10 text-orange-800 dark:text-orange-300',
  delivered: 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300',
  failed: 'bg-rose-500/10 text-rose-700 dark:text-rose-300',
  obsolete: 'bg-muted text-muted-foreground',
} satisfies Record<Status, string>

function statusLabel(status: string, t: Translate) {
  switch (status) {
    case 'shadow': return t('shadow', 'Теневой режим')
    case 'pending': return t('pending', 'В очереди')
    case 'sending': return t('sending', 'Отправка')
    case 'retry': return t('retry', 'Повторная попытка')
    case 'delivered': return t('delivered', 'Доставлено')
    case 'failed': return t('failed', 'Ошибка')
    case 'obsolete': return t('obsolete', 'Устарело')
    case 'lease_expired': return t('lease_expired', 'Срок аренды истёк')
    default: return status
  }
}

function reasonLabel(reason: string, t: Translate) {
  switch (reason) {
    case 'No subjects remain on this route': return t(reason, 'На маршруте не осталось объектов')
    case 'Group wait elapsed': return t(reason, 'Время ожидания группы истекло')
    case 'Group changed and group interval elapsed': return t(reason, 'Группа изменилась, интервал отправки истёк')
    case 'Repeat interval elapsed': return t(reason, 'Интервал повтора истёк')
  }
  const prefix = 'Group still open after '
  return reason.startsWith(prefix) ? t(reason, `Группа всё ещё открыта спустя ${reason.slice(prefix.length)}`) : reason
}

function actionLabel(action: string, t: Translate) {
  switch (action) {
    case 'open': return t('open', 'Открытие')
    case 'update': return t('update', 'Обновление')
    case 'repeat': return t('repeat', 'Повтор')
    case 'escalate': return t('escalate', 'Эскалация')
    case 'resolved': return t('resolved', 'Закрытие')
    default: return action
  }
}

const plurals = new Intl.PluralRules('ru')

function JobDetails({ job }: { job: Job }) {
  const t = useT()
  return (
    <div className="mx-3 mb-3 border-l-2 border-primary bg-muted/40">
      <div className="space-y-1 border-b px-3 py-2">
        <p>{t('Reason:', 'Причина:')} {reasonLabel(job.reason, t)}</p>
        <div className="flex flex-wrap gap-x-4 gap-y-1 text-muted-foreground">
          <span>{t('Job ID:', 'ID задания:')} <code>{job.id}</code></span>
          <span>{t('Group ID:', 'ID группы:')} <code>{job.groupId}</code></span>
          <span>{t('Version:', 'Версия:')} <code>{job.version}</code></span>
          <span>{t('Created', 'Создано')} <Timestamp value={job.createdAt} /></span>
        </div>
      </div>
      <div className="grid gap-4 p-3 @2xl:grid-cols-2">
        <section className="min-w-0">
          <h3 className="mb-1 text-sm font-semibold">{t('Evidence', 'Основания')} ({job.subjects.length})</h3>
          {!job.subjects.length && <p className="text-muted-foreground">{t('No subjects recorded.', 'Объекты не зафиксированы.')}</p>}
          <ul className="max-h-96 divide-y overflow-y-auto">
            {job.subjects.map(subject => (
              <li key={`${subject.id}:${subject.sequence}`} className="space-y-1 py-2">
                <p className="text-[13px] font-semibold">{subject.name || subject.id}</p>
                <p>{t('Source:', 'Источник:')} {subject.sourceId} · {t(`Sequence #${subject.sequence}`, `Порядковый №${subject.sequence}`)}</p>
                {subject.name && <code className="text-muted-foreground">{subject.id}</code>}
              </li>
            ))}
          </ul>
        </section>
        <section className="min-w-0">
          <h3 className="mb-1 text-sm font-semibold">{t('Attempt history', 'История попыток')}</h3>
          {!job.history.length && <p className="text-muted-foreground">{t('No attempts recorded.', 'Попыток пока не было.')}</p>}
          <ol className="max-h-96 divide-y overflow-y-auto">
            {job.history.map(attempt => (
              <li key={`${attempt.number}-${attempt.outcome}`} className="flex flex-wrap items-baseline gap-x-2 gap-y-1 py-2">
                <span className="font-medium">#{attempt.number}</span>
                <span>{statusLabel(attempt.outcome, t)}</span>
                <span className="text-muted-foreground"><Timestamp value={attempt.at} /></span>
              </li>
            ))}
          </ol>
        </section>
      </div>
    </div>
  )
}

function JobRow({ job }: { job: Job }) {
  const t = useT()
  const form = plurals.select(job.attempts)
  const [open, setOpen] = useState(false)
  return (
    <li>
      <button aria-expanded={open} onClick={() => setOpen(!open)}
        className="flex w-full items-start gap-2 p-3 text-left hover:bg-muted/50 focus-visible:-outline-offset-2">
        <ChevronDown size={16} className={`mt-0.5 shrink-0 text-muted-foreground ${open ? '' : '-rotate-90'}`} />
        <span className="grid min-w-0 flex-1 gap-1.5 @2xl:grid-cols-[1fr_auto] @2xl:gap-x-4">
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="text-muted-foreground">#{job.sequence}</span>
            <strong className="text-sm font-semibold">{job.receiver}</strong>
            {job.integration && <code>{job.integration}</code>}
            <span className={`rounded-md px-2 py-0.5 font-medium first-letter:uppercase ${colors[job.status]}`}>
              {statusLabel(job.status, t)}
            </span>
            <span>{job.mode === 'test' ? t('Test · local sink only', 'Тест · только локально')
              : job.mode === 'shadow' ? t('Never sent', 'Без отправки')
              : job.mode === 'live' ? t('live', 'Реальная отправка') : job.mode}</span>
          </span>
          <span className="flex flex-wrap gap-x-3 gap-y-1 text-muted-foreground @2xl:col-start-1">
            <span className="font-medium text-foreground">{actionLabel(job.action, t)}</span>
            <span>{t('Route:', 'Маршрут:')} {job.route}</span>
            <span>{t('Target:', 'Назначение:')} {job.target}</span>
          </span>
          <span className="flex flex-wrap gap-x-3 gap-y-1 text-muted-foreground @2xl:col-start-2 @2xl:row-span-2 @2xl:row-start-1 @2xl:flex-col @2xl:text-right">
            <span>{t('Updated', 'Обновлено')} <Timestamp value={job.updatedAt} /></span>
            {job.dueAt && <span className="font-medium text-foreground">{t('Due', 'Срок')} <Timestamp value={job.dueAt} /></span>}
          </span>
        </span>
        <span className="shrink-0 text-right text-muted-foreground @2xl:w-16">
          <b className="block text-base leading-5 font-semibold text-foreground">{job.attempts}</b>
          {t(job.attempts === 1 ? 'attempt' : 'attempts', form === 'one' ? 'попытка' : form === 'few' ? 'попытки' : 'попыток')}
        </span>
      </button>
      {open && <JobDetails job={job} />}
    </li>
  )
}

export default function Notifications() {
  const t = useT()
  const zoneLabel = useZoneLabel()
  const gatewayTitle = t('Alertmanager Gateway', 'Шлюз Alertmanager')
  const [status, setStatus] = useState<Status>()
  const gateway = useQuery({
    queryKey: ['gateway'],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/gateway', { signal })),
  })
  const request = useInfiniteQuery({
    queryKey: ['notifications', { status }],
    initialPageParam: undefined as number | undefined,
    queryFn: async ({ pageParam: after, signal }): Promise<NotificationPage> =>
      unwrap(await api.GET('/api/v1/notifications', {
        params: { query: { status, after, limit: 20 } }, signal,
      })),
    getNextPageParam: page => page.next,
  })
  const jobs = request.data?.pages.flatMap(page => page.data) ?? []
  return (
    <div className="space-y-4">
      <Heading title={t('Notifications', 'Уведомления')} request={{
        isFetching: request.isFetching || gateway.isFetching,
        error: request.error ?? gateway.error,
        refetch: () => Promise.all([request.refetch(), gateway.refetch()]),
      }}
        description={t('Live jobs contact configured receivers. Test jobs go to a local sink. Shadow jobs are never sent.',
          'В рабочем режиме уведомления отправляются настроенным получателям, в тестовом — только локально. В теневом режиме отправки нет.')} />
      {gateway.data?.enabled && <section aria-label={gatewayTitle} className={`${panel} space-y-2 p-3 text-xs`}>
        <h2 className="text-sm font-semibold">{gatewayTitle}</h2>
        <p className="text-muted-foreground">{t('Publishes alert state independently of native delivery. Counts since startup include renewals.',
          'Шлюз передаёт состояние алертов независимо от встроенной доставки. Счётчики с момента запуска учитывают продления.')}</p>
        <div className="flex flex-wrap gap-x-5 gap-y-1 tabular-nums">
          <span>{t('Cycles:', 'Циклов:')} {gateway.data.ticks}</span>
          <span>{t('Firing:', 'Активных:')} {gateway.data.firing}</span>
          <span>{t('Resolved:', 'Закрытых:')} {gateway.data.resolved}</span>
          <span className={gateway.data.failures ? 'text-destructive' : ''}>{t('Failed cycles:', 'Циклов с ошибками:')} {gateway.data.failures}</span>
        </div>
      </section>}
      <section aria-label={t('Notification outbox', 'Исходящие уведомления')} className={`${panel} @container text-xs wrap-anywhere`}>
        <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/50 px-3 py-2">
          <label className="flex min-w-0 flex-wrap items-center gap-2 text-sm font-medium">
            {t('Status', 'Статус')}
            <Dropdown label={t('Status', 'Статус')} value={status ?? ''}
              onChange={value => setStatus(value as Status || undefined)}
              options={[['', t('All statuses', 'Все статусы')], ...Object.keys(colors).map(value => {
                const label = statusLabel(value, t)
                return [value, label[0].toUpperCase() + label.slice(1)] as const
              })]} />
          </label>
          <span className="text-muted-foreground">{t('Newest first', 'Сначала новые')} · {zoneLabel}</span>
        </div>
        <ul className="divide-y">
          {jobs.map(job => <JobRow key={job.id} job={job} />)}
        </ul>
      </section>
      {request.error || !jobs.length ? (
        <Feedback request={request.isFetchNextPageError ? { ...request, refetch: request.fetchNextPage } : request}
          empty={status ? t(`No ${status} jobs. Select All statuses to see other jobs.`,
            `Нет заданий со статусом «${statusLabel(status, t)}». Выберите «Все статусы», чтобы увидеть остальные.`)
            : t('No notifications in the outbox yet.', 'Исходящих уведомлений пока нет.')} />
      ) : request.hasNextPage && (
        <button className={`${button} w-full`} disabled={request.isFetching} onClick={() => request.fetchNextPage()}>
          {request.isFetchingNextPage ? t('Loading…', 'Загрузка…') : t('Load more notifications', 'Загрузить ещё уведомления')}
        </button>
      )}
    </div>
  )
}
