import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { access, api, unwrap, type History } from '../api'
import { useLanguage, useT, type Translate } from '../i18n'
import { useZoneLabel } from '../time'
import { button, bytes, Feedback, Heading, panel, Timestamp } from './shared'

const drivers = { sqlite: 'SQLite', postgres: 'PostgreSQL', memory: 'RAM' }

function Health({ ok, label }: { ok: boolean; label: string }) {
  return (
    <span className={`inline-flex items-center gap-2 font-semibold ${ok ? 'text-emerald-700 dark:text-emerald-300' : 'text-rose-700 dark:text-rose-300'}`}>
      <span className="size-2 rounded-full bg-current" />{label}
    </span>
  )
}

function Gaps({ history }: { history: History }) {
  const t = useT()
  const zoneLabel = useZoneLabel()
  return (
    <div className="mt-2 text-xs">
      {history.dropped ? (
        <div className="space-y-1">
          <p className="font-medium text-amber-800 dark:text-amber-300">{t('History is incomplete. Some changes were dropped before export.', 'История неполная. Часть изменений потеряна до экспорта.')}</p>
          <dl className="flex flex-wrap gap-x-8 gap-y-1 text-muted-foreground">
            <div><dt className="inline">{t('First affected:', 'Первый пропуск:')} </dt><dd className="inline">{history.firstGapAt ? <Timestamp value={history.firstGapAt} /> : t('Unknown', 'Неизвестно')}</dd></div>
            <div><dt className="inline">{t('Last affected:', 'Последний пропуск:')} </dt><dd className="inline">{history.lastGapAt ? <Timestamp value={history.lastGapAt} /> : t('Unknown', 'Неизвестно')}</dd></div>
            <div><dt className="inline">{t('Time zone:', 'Часовой пояс:')} </dt><dd className="inline">{zoneLabel}</dd></div>
          </dl>
        </div>
      ) : <p className="text-muted-foreground">{t('No export gaps reported.', 'Пропусков при экспорте не обнаружено.')}</p>}
    </div>
  )
}

function days(value: number, t: Translate) {
  const form = new Intl.PluralRules('ru').select(value)
  return t(`${value} ${value === 1 ? 'day' : 'days'}`, `${value} ${form === 'one' ? 'день' : form === 'few' ? 'дня' : 'дней'}`)
}

function Audit() {
  const t = useT()
  const request = useInfiniteQuery({
    queryKey: ['audit'],
    initialPageParam: undefined as number | undefined,
    queryFn: async ({pageParam: before, signal}) => unwrap(await api.GET('/api/v1/audit/events', {params: {query: {before}}, signal})),
    getNextPageParam: page => page.next,
  })
  const actions = {
    'silence.create': t('Silence created', 'Заглушение создано'),
    'silence.update': t('Silence updated', 'Заглушение изменено'),
    'silence.expire': t('Silence expired', 'Заглушение завершено'),
    'access.denied': t('Access denied', 'Доступ запрещён'),
    'config.reload': t('Configuration reloaded', 'Конфигурация перезагружена'),
  }
  const rows = request.data?.pages.flatMap(page => page.data) ?? []
  return <section className={`${panel} space-y-3 p-3`}>
    <Heading title={t('Audit log', 'Журнал аудита')} description={t('Administrative actions and access denials', 'Действия администраторов и отказы в доступе')} request={request} />
    {(!rows.length || request.error) && <Feedback request={request} empty={t('No changes recorded.', 'Изменений пока нет.')} />}
    <ol className="divide-y text-xs">
      {rows.map(row => <li key={row.sequence} className="flex flex-wrap gap-x-4 gap-y-1 py-2 wrap-anywhere">
        <Timestamp value={row.at} /><b>{actions[row.action]}</b><span>{row.actor}</span>
        <code className="text-muted-foreground">{row.resource}{row.revision > 0 && ` · #${row.revision}`}</code>
      </li>)}
    </ol>
    {request.hasNextPage && <button className={button} disabled={request.isFetching} onClick={() => request.fetchNextPage()}>{t('Load more', 'Загрузить ещё')}</button>}
  </section>
}

export function System() {
  const t = useT()
  const language = useLanguage()
  const request = useQuery({
    queryKey: ['system'],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/system', { signal })),
  })
  const system = request.data
  const history = system?.history
  return (
    <div className="space-y-3">
      <Heading title={t('System', 'Система')} description={t('Service readiness, history export and storage.', 'Готовность сервиса, экспорт истории и хранение данных.')} request={request} />
      {system && history && !request.error ? (
        <div className={`${panel} divide-y text-sm wrap-anywhere`}>
          <section className="flex flex-wrap items-center justify-between gap-2 bg-muted/50 px-3 py-2">
            <div className="flex min-w-0 flex-wrap items-baseline gap-x-2">
              <h2 className="font-semibold">AlertForge</h2>
              <p className="font-mono text-xs text-muted-foreground">{t('Version', 'Версия')} {system.version}</p>
            </div>
            <Health ok={system.ready} label={system.ready ? t('Ready', 'Готов') : t('Not ready', 'Не готов')} />
          </section>
          <section className="p-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="font-semibold">{t('History export', 'Экспорт истории')}</h2>
              <Health ok={history.available} label={history.available ? t('History available', 'История доступна') : t('History unavailable', 'История недоступна')} />
            </div>
            <dl className="mt-2 grid gap-1 text-muted-foreground tabular-nums sm:grid-cols-3 sm:gap-3">
              <div className="flex justify-between gap-2 sm:block">
                <dt>{t('Export lag', 'Задержка экспорта')}</dt>
                <dd className="font-semibold text-foreground sm:text-lg">
                  {system.exportLagSeconds > 0 && system.exportLagSeconds < 0.001 ? t('<0.001', '<0,001') : system.exportLagSeconds.toLocaleString(language)} {t('s', 'с')}
                </dd>
              </div>
              <div className="flex justify-between gap-2 sm:block">
                <dt>{t('Pending data', 'В очереди')}</dt>
                <dd className="font-semibold text-foreground sm:text-lg" title={t(`${history.pendingBytes} bytes`, `Байт: ${history.pendingBytes}`)}>{bytes(history.pendingBytes, language)}</dd>
              </div>
              <div className="flex justify-between gap-2 sm:block">
                <dt>{t('Dropped changes', 'Потеряно изменений')}</dt>
                <dd className={`font-semibold sm:text-lg ${history.dropped ? 'text-destructive' : 'text-foreground'}`}>{history.dropped.toLocaleString(language)}</dd>
              </div>
            </dl>
            <Gaps history={history} />
          </section>
          <div className="grid divide-y md:grid-cols-2 md:divide-x md:divide-y-0">
            <section className="p-3">
              <h2 className="font-semibold">{t('Storage', 'Хранилище')}</h2>
              <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 tabular-nums">
                <dt className="text-muted-foreground">{t('Layout', 'Схема')}</dt><dd className="text-right">{system.split ? t('Separate stores', 'Раздельные хранилища') : t('Shared store', 'Общее хранилище')}</dd>
                <dt className="text-muted-foreground">{t('State', 'Состояние')}</dt>
                <dd className="text-right">{drivers[system.stateDriver]}{system.stateBytes != null && ` · ${bytes(system.stateBytes, language)}`}</dd>
                <dt className="text-muted-foreground">{t('History', 'История')}</dt>
                <dd className="text-right">{drivers[system.historyDriver]}{system.historyBytes != null && ` · ${bytes(system.historyBytes, language)}`}</dd>
              </dl>
            </section>
            <section className="p-3">
              <h2 className="font-semibold">{t('Retention', 'Сроки хранения')}</h2>
              <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 tabular-nums">
                <dt className="text-muted-foreground">{t('Occurrences', 'Срабатывания')}</dt><dd className="text-right">{days(system.retention.occurrenceDays, t)}</dd>
                <dt className="text-muted-foreground">{t('Change journal', 'Журнал изменений')}</dt><dd className="text-right">{days(system.retention.journalDays, t)}</dd>
              </dl>
              <p className="mt-2 text-xs text-muted-foreground">{t('Active occurrences may outlive these windows.', 'Активные срабатывания могут храниться дольше.')}</p>
            </section>
          </div>
        </div>
      ) : <Feedback request={request} empty={t('No system status available.', 'Нет данных о состоянии системы.')} />}
      {access.audit && <Audit />}
    </div>
  )
}
