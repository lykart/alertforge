import { AlertTriangle, ChevronDown, ChevronLeft, ChevronRight, ExternalLink, LoaderCircle, Play } from 'lucide-react'
import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { Dropdown } from '../components/ui/select'
import { api, errorText, unwrap } from '../api'
import { ActivePolicy } from '../components/ActivePolicy'
import type { components } from '../generated/schema'
import { useT, type Translate } from '../i18n'
import { DateTimeField, useZoneLabel } from '../time'
import { button, panel, Timestamp } from './shared'

type Trace = components['schemas']['RoutingTrace']
type Decision = Trace['decisions'][number]

const planned = new Set(['open', 'update', 'repeat', 'escalate', 'resolved'])
const pageSize = 10
const input = 'min-h-9 min-w-0 rounded-md border border-input bg-background px-2 text-[13px]'

function lastDay() {
  const now = new Date().setUTCMilliseconds(0)
  return {
    from: new Date(now - 86_400_000).toISOString(),
    to: new Date(now).toISOString(),
  }
}

function actionLabel(action: Decision['action'], t: Translate) {
  switch (action) {
    case 'selected': return t('selected', 'выбрано')
    case 'suppressed': return t('suppressed', 'подавлено')
    case 'open': return t('open', 'открытие')
    case 'update': return t('update', 'обновление')
    case 'repeat': return t('repeat', 'повтор')
    case 'escalate': return t('escalate', 'эскалация')
    case 'resolved': return t('resolved', 'устранено')
    default: return action
  }
}

const reasons: Record<string, string> = {
  'Earlier match stopped traversal': 'Поиск остановлен после предыдущего совпадения',
  'Covered by a routed incident': 'Алерт уже учтён в маршруте инцидента',
  'Not selected by Alertmanager tree': 'Дерево Alertmanager выбрало другой маршрут',
  'Alertmanager tree matched': 'Маршрут выбран деревом Alertmanager',
  'Predicate did not match': 'Условие маршрута не выполнено',
  'Predicate matched': 'Условие маршрута выполнено',
  'Matched with incident bypass': 'Условие выполнено, маршрут действует в обход инцидента',
  'Route muted or outside active time intervals': 'Маршрут заглушён или вне активного периода',
  'No subjects remain on this route': 'В группе маршрута не осталось активных объектов',
  'Resolved notifications disabled': 'Уведомления о закрытии отключены',
  'Group wait elapsed': 'Завершилось ожидание первого уведомления',
  'Group changed and group interval elapsed': 'Состав группы изменился, интервал обновления истёк',
  'Repeat interval elapsed': 'Истёк интервал повтора',
  'group cancelled before opening': 'группа распалась до первой отправки',
}

function reasonLabel(reason: string, t: Translate) {
  const translated = reason.split('; ').map(part => reasons[part] ?? part
    .replace(/^State is /, 'Состояние: ')
    .replace(/^Group still open after /, 'Группа всё ещё открыта спустя ')).join('; ')
  return t(reason, translated)
}

function DecisionRow({ decision }: { decision: Decision }) {
  const t = useT()
  const [open, setOpen] = useState(false)
  const { at, action, reason, route, receiver, target, groupId, dueAt, subjects } = decision
  const color = planned.has(action) ? 'bg-accent text-accent-foreground'
    : action === 'suppressed' ? 'bg-amber-500/10 text-amber-900 dark:text-amber-200'
    : 'bg-muted text-muted-foreground'

  return (
    <li>
      <button aria-expanded={open} onClick={() => setOpen(!open)}
        className="flex w-full items-start gap-2 p-3 text-left hover:bg-muted/50 focus-visible:-outline-offset-2">
        <ChevronDown size={16} className={`mt-0.5 shrink-0 text-muted-foreground ${open ? '' : '-rotate-90'}`} />
        <span className="min-w-0 flex-1 space-y-1">
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className={`rounded px-1.5 py-0.5 text-xs font-semibold ${color}`}>{actionLabel(action, t)}</span>
            <strong className="font-semibold">{route || t('No route', 'Нет маршрута')}</strong>
            {receiver && <span>→ {receiver}</span>}
            <span className="ml-auto text-xs text-muted-foreground"><Timestamp value={at} /></span>
          </span>
          <span className="block text-[13px]">{reasonLabel(reason, t)}</span>
          <span className="flex flex-wrap justify-between gap-1 text-xs text-muted-foreground">
            <span>{t(`${subjects.length} ${target}${subjects.length === 1 ? '' : 's'}`, `${target === 'alert' ? 'Алертов' : 'Инцидентов'}: ${subjects.length}`)}</span>
            {dueAt && <span>{t('Due', 'Срок:')} <Timestamp value={dueAt} /></span>}
          </span>
        </span>
      </button>
      {open && (
        <div className="mx-3 mb-3 border-l-2 border-primary bg-muted/40 text-xs">
          {groupId && <p className="border-b px-3 py-2 text-muted-foreground">{t('Group ID:', 'ID группы:')} <code>{groupId}</code></p>}
          {!subjects.length && <p className="px-3 py-2">{t('No subjects recorded.', 'Объекты не зафиксированы.')}</p>}
          <ul className="max-h-64 divide-y overflow-y-auto">
            {subjects.map(({ id, name, sequence, sourceId }) => (
              <li key={`${id}:${sequence}`} className="px-3 py-2">
                {target === 'alert' ? (
                  <Link to={`/alerts/${encodeURIComponent(id)}`} target="_blank" rel="noopener noreferrer"
                    className="text-[13px] font-semibold hover:underline">
                    {name || id} <ExternalLink size={12} className="inline text-muted-foreground" />
                    <span className="sr-only">{t(' timeline (opens in a new tab)', ' — история (откроется в новой вкладке)')}</span>
                  </Link>
                ) : <Link to={`/incidents/${encodeURIComponent(id)}`} className="text-[13px] font-semibold hover:underline">{name || id}</Link>}
                <p className="font-mono text-muted-foreground">
                  {sourceId && `${sourceId} · `}#{sequence}{name && ` · ${id}`}
                </p>
              </li>
            ))}
          </ul>
        </div>
      )}
    </li>
  )
}

function Decisions({ trace }: { trace: Trace }) {
  const t = useT()
  const zone = useZoneLabel()
  const [route, setRoute] = useState('')
  const [filter, setFilter] = useState('all')
  const [page, setPage] = useState(0)
  const { decisions, warnings, from, to, version } = trace
  const routes = [...new Set(decisions.map(item => item.route).filter(Boolean))].sort()
  const all = route ? decisions.filter(item => item.route === route) : decisions
  const views = [
    { id: 'all', label: t('All', 'Все'), items: all },
    { id: 'planned', label: t('Planned notifications', 'План уведомлений'), items: all.filter(item => planned.has(item.action)) },
    { id: 'suppressed', label: t('Suppressed', 'Подавленные'), items: all.filter(item => item.action === 'suppressed') },
  ]
  const items = views.find(view => view.id === filter)!.items
  const start = page * pageSize
  const end = Math.min(start + pageSize, items.length)

  return (
    <section className={`${panel} min-w-0 wrap-anywhere`}>
      <header className="flex flex-wrap items-baseline justify-between gap-x-2 border-b bg-muted/50 p-3">
        <h2 className="font-semibold">{t('Routing trace', 'Трассировка маршрутов')}</h2>
        <span className="text-xs text-muted-foreground">{t('Policy:', 'Политика:')} <code title={version}>{version.slice(0, 12)}</code></span>
        <p className="mt-1 w-full text-xs text-muted-foreground">
          <Timestamp value={from} /> – <Timestamp value={to} /> {zone}
        </p>
      </header>
      {warnings.length > 0 && (
        <aside role="alert" className="flex gap-2 bg-amber-500/10 p-3 text-amber-900 dark:text-amber-200">
          <AlertTriangle size={16} className="mt-0.5 shrink-0" />
          <ul>{warnings.map((warning, index) => <li key={index}>{warning}</li>)}</ul>
        </aside>
      )}
      {decisions.length === 0 ? (
        <p className="p-3 text-muted-foreground">{t('No decisions in this interval. Check the policy or widen the time range.', 'За этот интервал решений нет. Проверьте политику или расширьте интервал.')}</p>
      ) : (
        <>
          <div className="flex flex-wrap items-center justify-between gap-2 border-b p-2">
            <div role="group" aria-label={t('Decision filter', 'Фильтр решений')} className="flex flex-wrap gap-1">
              {views.map(view => (
                <button key={view.id} aria-pressed={filter === view.id}
                  className="min-h-9 rounded px-2 text-[13px] font-medium hover:bg-muted aria-pressed:bg-accent aria-pressed:text-accent-foreground"
                  onClick={() => {
                    setFilter(view.id)
                    setPage(0)
                  }}>{view.label} ({view.items.length})</button>
              ))}
            </div>
            <Dropdown label={t('Route', 'Маршрут')} className={input} value={route}
              onChange={value => { setRoute(value); setPage(0) }}
              options={[['', t('All routes', 'Все маршруты')], ...routes.map(name => [name, name] as const)]} />
          </div>
          {items.length > pageSize && (
            <nav aria-label={t('Trace pagination', 'Страницы трассировки')} className="flex flex-wrap items-center justify-end gap-2 border-b px-2 py-1 text-xs">
              <button className={button} aria-label={t('Previous decisions', 'Предыдущие решения')} disabled={!page}
                onClick={() => setPage(page - 1)}><ChevronLeft size={15} /></button>
              {start + 1}–{end} {t('of', 'из')} {items.length}
              <button className={button} aria-label={t('Next decisions', 'Следующие решения')} disabled={end === items.length}
                onClick={() => setPage(page + 1)}><ChevronRight size={15} /></button>
            </nav>
          )}
          {!items.length && <p className="p-3 text-muted-foreground">{t('No decisions match these filters.', 'Нет решений по заданным фильтрам.')}</p>}
          <ol key={JSON.stringify([route, filter, page])} className="divide-y">
            {items.slice(start, end).map((decision, index) => <DecisionRow key={index} decision={decision} />)}
          </ol>
        </>
      )}
    </section>
  )
}

export default function Routing() {
  return <ActivePolicy kind="routing">{(document, overview) =>
    <RoutingView document={document}>{overview}</RoutingView>}
  </ActivePolicy>
}

function RoutingView({ document, children }: { document: string; children: ReactNode }) {
  const t = useT()
  const zone = useZoneLabel()
  const [range, setRange] = useState(lastDay)
  const [result, setResult] = useState<Trace>()
  const [error, setError] = useState<Error | 'range' | 'limit' | 'failed'>()
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController | null>(null)

  useLayoutEffect(() => () => active.current?.abort(), [])

  function reset() {
    active.current?.abort()
    setBusy(false)
    setResult(undefined)
    setError(undefined)
  }

  async function run() {
    reset()
    const controller = new AbortController()
    active.current = controller
    const { signal } = controller
    setBusy(true)
    try {
      const { from, to } = range
      if (!(Date.parse(from) < Date.parse(to))) return setError('range')
      const response = await api.POST('/api/v1/routing/trace', {
        params: { query: { from, to } }, body: { document }, signal,
      })
      if (signal.aborted) return
      if (response.response.status === 422 && response.error) {
        throw new Error(typeof response.error === 'string' ? response.error : response.error.error)
      }
      if (response.response.status === 413) return setError('limit')
      setResult(unwrap<Trace>(response))
    } catch (reason) {
      if (!signal.aborted) setError(reason instanceof Error ? reason : 'failed')
    } finally {
      if (!signal.aborted) setBusy(false)
    }
  }

  return (
      <div className="grid grid-cols-1 items-start gap-3 xl:grid-cols-[minmax(24rem,2fr)_minmax(0,3fr)]">
        <section className={`${panel} min-w-0`}>
          <h2 className="border-b bg-muted/50 p-3 font-semibold">{t('Active routes', 'Действующие маршруты')}</h2>
          {children}
        </section>
        <div className="min-w-0 space-y-3">
          <form className={`${panel} space-y-3 p-3`} onSubmit={event => {
            event.preventDefault()
            void run()
          }}>
            <h2 className="font-semibold">{t('Trace window', 'Период проверки')}</h2>
            <p className="text-xs text-muted-foreground">{t('Replay the active routes without sending notifications.', 'Проверьте действующие маршруты на истории без отправки уведомлений.')}</p>
            <div className="flex flex-wrap gap-2">
              {(['from', 'to'] as const).map(field => (
                <label key={field} className="min-w-0 flex-[1_1_13rem] text-xs font-medium">
                  {field === 'from' ? t('From', 'С') : t('To', 'До')} ({zone})
                  <DateTimeField name={field} required className={`${input} mt-1 block w-full`}
                    value={range[field]} onValueChange={value => {
                      reset()
                      setRange({ ...range, [field]: value })
                    }} />
                </label>
              ))}
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs text-muted-foreground">{t('Timers start at the “From” time.', 'Таймеры отсчитывают время с начала интервала.')}</span>
              <button type="submit" disabled={busy || !document.trim()}
                className="inline-flex min-h-9 items-center justify-center gap-2 rounded-md bg-primary px-3 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-60">
                {busy ? <LoaderCircle size={15} className="motion-safe:animate-spin" /> : <Play size={15} />}
                {t('Trace routes', 'Проверить маршруты')}
              </button>
            </div>
            {error && <p role="alert" className="whitespace-pre-wrap wrap-anywhere text-destructive">
              {error === 'range' ? t('Choose a start time before the end time.', 'Укажите время начала раньше времени окончания.')
                : error === 'limit' ? t('Routing trace limit exceeded. Shorten the interval or simplify the policy.', 'Превышен лимит трассировки. Сократите интервал или упростите политику.')
                : error === 'failed' ? t('Routing trace failed. Try again.', 'Не удалось проверить маршруты. Повторите попытку.')
                : errorText(error, t)}
            </p>}
          </form>
          {result && <Decisions trace={result} />}
        </div>
      </div>
  )
}
