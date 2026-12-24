import { AlertTriangle, Bug, ChevronLeft, ChevronRight, CircleHelp, Info, OctagonAlert, RefreshCw } from 'lucide-react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { errorText, type Alert, type History } from '../api'
import type { components } from '../generated/schema'
import { useLanguage, useT } from '../i18n'
import { offset, useZone, wallTime } from '../time'

export const panel = 'rounded-md border border-border bg-card tabular-nums'
export const button = 'inline-flex min-h-9 shrink-0 items-center justify-center gap-1.5 rounded-md border border-border bg-card px-2.5 text-sm font-medium text-foreground hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50'

type RequestState = {
  isFetching: boolean
  refetch: () => unknown
  error: Error | null
}

type Mode = components['schemas']['NotificationMode']

function DeliveryBadge({ mode }: { mode: Mode }) {
  const t = useT()
  const labels = {
    disabled: t('Off', 'Отключена'),
    shadow: t('Shadow', 'Теневой режим'),
    test: t('Test', 'Тестовый режим'),
    live: t('Live', 'Рабочий режим'),
  }
  const colors = {
    disabled: 'bg-muted text-muted-foreground',
    shadow: 'bg-blue-500/10 text-blue-700 dark:text-blue-300',
    test: 'bg-amber-500/10 text-amber-800 dark:text-amber-300',
    live: 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300',
  }
  return <span className={`inline-flex items-center gap-1.5 rounded-md px-2 py-0.5 text-xs font-medium ${colors[mode]}`}>
    <span className="size-1.5 rounded-full bg-current" />
    {t('Native delivery', 'Встроенная доставка')}: {labels[mode]}
  </span>
}

export function Heading({ title, description, request, notificationMode }: {
  title: string
  description: string
  request: RequestState
  notificationMode?: Mode
}) {
  const refresh = useT()('Refresh', 'Обновить')
  return (
    <header className="flex items-center justify-between gap-3">
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <h1 className="text-xl font-semibold tracking-tight wrap-anywhere">{title}</h1>
          {notificationMode && <DeliveryBadge mode={notificationMode} />}
        </div>
        <p className="text-[13px] leading-5 text-muted-foreground">{description}</p>
      </div>
      <button className={button} aria-label={refresh} disabled={request.isFetching} onClick={() => request.refetch()}>
        <RefreshCw size={15} className={request.isFetching ? 'motion-safe:animate-spin' : ''} />
        <span className="hidden sm:inline">{refresh}</span>
      </button>
    </header>
  )
}

export function Feedback({ request, empty }: { request: RequestState; empty?: string }) {
  const t = useT()
  if (request.error) {
    return (
      <div role="alert" className={`${panel} flex flex-wrap items-center gap-2 p-3 text-sm`}>
        <AlertTriangle size={16} className="text-destructive" />
        <span className="min-w-40 flex-1 wrap-anywhere">{errorText(request.error, t)}</span>
        <button className={button} disabled={request.isFetching} onClick={() => request.refetch()}>{t('Retry', 'Повторить')}</button>
      </div>
    )
  }
  return (
    <div role="status" className={`${panel} px-3 py-5 text-center text-sm text-muted-foreground`}>
      {request.isFetching ? t('Loading…', 'Загрузка…') : empty}
    </div>
  )
}

export function usePaging() {
  const location = useLocation()
  const navigate = useNavigate()
  const cursors: string[] = location.state?.cursors ?? []
  return {
    cursors,
    query: { limit: 20, cursor: cursors.at(-1) },
    go: (stack: string[]) => navigate(location.pathname + location.search, {
      state: { ...location.state, cursors: stack },
    }),
  }
}

export function Pager({ paging, next }: { paging: ReturnType<typeof usePaging>; next?: string | undefined }) {
  const t = useT()
  const { cursors, go } = paging
  if (!next && !cursors.length) return null
  return (
    <nav aria-label={t('Pagination', 'Навигация по страницам')} className="flex items-center justify-between gap-2 text-xs tabular-nums">
      <button className={button} disabled={!cursors.length} onClick={() => go(cursors.slice(0, -1))}>
        <ChevronLeft size={15} /> {t('Previous', 'Назад')}
      </button>
      <span className="text-muted-foreground">{t('Page', 'Стр.')} {cursors.length + 1}</span>
      <button className={button} disabled={!next} onClick={() => next && go([...cursors, next])}>
        {t('Next', 'Далее')} <ChevronRight size={15} />
      </button>
    </nav>
  )
}

export function bytes(value: number, language = 'en') {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  return `${value.toLocaleString(language, { maximumFractionDigits: 1 })} ${units[unit]}`
}

export function HistoryNotice({ history }: { history: History }) {
  const t = useT()
  const language = useLanguage()
  if (history.available && !history.pendingBytes && !history.dropped) return null
  return (
    <aside className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-sm text-amber-900 dark:text-amber-200">
      <AlertTriangle size={16} />
      {!history.available && <span>{t('History unavailable.', 'История недоступна.')}</span>}
      {history.pendingBytes > 0 && <span>{bytes(history.pendingBytes, language)} {t('awaiting export.', 'ожидает экспорта.')}</span>}
      {history.dropped > 0 && <span>{t('Dropped changes:', 'Пропущено изменений:')} {history.dropped.toLocaleString(language)}.</span>}
      <Link to="/system" className="underline underline-offset-2">{t('System details', 'О системе')}</Link>
    </aside>
  )
}

export function Timestamp({ value }: { value: string }) {
  const zone = useZone()
  const [date, time] = wallTime(value, zone).split('T')
  const title = zone === 'local' ? `${offset(new Date(value))} · ${value}` : value
  return <time dateTime={value} title={title} className="tabular-nums">{date} <span className="whitespace-nowrap">{time}</span></time>
}

export function alertName(alert: Alert) {
  return alert.labels['alertname'] || alert.labels['name'] || alert.id
}

const colors = {
  firing: 'bg-rose-500/10 text-rose-700 dark:text-rose-300',
  resolved: 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300',
  expired: 'bg-amber-500/10 text-amber-800 dark:text-amber-300',
  superseded: 'bg-muted text-muted-foreground',
}

export function Status({ status }: { status: Alert['status'] }) {
  const t = useT()
  const names = { firing: 'Активен', resolved: 'Завершён', expired: 'Истёк', superseded: 'Заменён' }
  return (
    <span className={`inline-flex items-center gap-1.5 rounded-md px-2 py-0.5 text-xs font-medium capitalize ${colors[status]}`}>
      <span className="size-1.5 rounded-full bg-current" />{t(status, names[status])}
    </span>
  )
}

const severities = new Map([
  ['critical', { Icon: OctagonAlert, color: 'text-red-700 dark:text-red-400' }],
  ['warning', { Icon: AlertTriangle, color: 'text-amber-800 dark:text-amber-300' }],
  ['info', { Icon: Info, color: 'text-blue-700 dark:text-blue-400' }],
  ['debug', { Icon: Bug, color: 'text-muted-foreground' }],
])

export function Severity({ value }: { value: string | undefined }) {
  const t = useT()
  const level = value?.trim() || t('Unknown', 'Не указан')
  const { Icon, color } = severities.get(level.toLowerCase()) ?? { Icon: CircleHelp, color: 'text-muted-foreground' }
  return (
    <span className={`inline-flex max-w-full items-center gap-1.5 text-xs font-medium capitalize ${color}`}>
      <Icon aria-hidden="true" size={14} className="shrink-0" />
      <span className="wrap-anywhere">{level}</span>
    </span>
  )
}
