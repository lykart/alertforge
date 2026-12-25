import { useMutation } from '@tanstack/react-query'
import { AlertTriangle, ChevronLeft, ChevronRight, Clock3, ExternalLink, LoaderCircle, Play } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { api, errorText, unwrap, type Change } from '../api'
import { useT, type Translate } from '../i18n'
import { DateTimeField, useZoneLabel } from '../time'
import { alertName, button, panel, Status, Timestamp } from './shared'

const field = 'mt-1 block min-h-9 w-full min-w-0 rounded-md border border-input bg-background px-2 py-1.5 text-[13px] text-foreground'
const pageSize = 10

function transition(kind: Change['kind'], t: Translate) {
  switch (kind) {
    case 'opened': return t('opened', 'открытие')
    case 'updated': return t('updated', 'обновление')
    case 'closed': return t('closed', 'закрытие')
    case 'restored': return t('restored', 'восстановление')
    case 'corrected': return t('corrected', 'исправление')
    case 'expired': return t('expired', 'истечение срока')
    case 'superseded': return t('superseded', 'замена')
    case 'inferred_end': return t('inferred_end', 'расчётный конец')
    default: return kind
  }
}

export function replayError(message: string, t: Translate) {
  switch (message) {
    case 'The start of the range must be earlier than the end.':
      return t(message, 'Начало интервала должно быть раньше конца.')
    case 'Use one key=value per line, with up to 16 distinct keys.':
      return t(message, 'Укажите по одной паре key=value в строке. Допустимо до 16 разных ключей.')
    default: return message
  }
}

export function replayQuery(form: FormData) {
  const value = (key: string) => String(form.get(key) ?? '')
  const from = value('from')
  const to = value('to')
  if (!(Date.parse(from) < Date.parse(to))) throw new Error('The start of the range must be earlier than the end.')

  const labels = value('label').split('\n').filter(Boolean)
  const keys = labels.map(label => label.split('=')[0])
  if (labels.some(label => label.indexOf('=') < 1) || labels.length > 16 || new Set(keys).size !== labels.length) {
    throw new Error('Use one key=value per line, with up to 16 distinct keys.')
  }
  return { from, to, source: value('source') || undefined, label: labels.length ? labels : undefined }
}

async function simulate(form: FormData) {
  const query = replayQuery(form)
  return unwrap(await api.GET('/api/v1/replay', { params: { query } }))
}

function Entries({ items, step, onStep }: {
  items: Change[]
  step?: number
  onStep?: (step: number) => void
}) {
  const t = useT()
  const [offset, setOffset] = useState(0)
  const start = step === undefined ? offset : Math.floor(Math.max(0, step - 1) / pageSize) * pageSize
  const end = Math.min(start + pageSize, items.length)
  const title = onStep ? t('Transitions', 'Переходы') : t('Initial snapshots', 'Начальные снимки')
  function move(next: number) {
    if (onStep) onStep(next + 1)
    else setOffset(next)
  }
  return (
    <section className="text-sm">
      <header className="flex flex-wrap items-center justify-between gap-2 py-2">
        <h2 className="font-semibold">{title}</h2>
        {items.length > pageSize && (
          <nav aria-label={title} className="flex items-center gap-2 text-xs tabular-nums">
            <button className={button} aria-label={t(`Previous ${title.toLowerCase()}`, `Предыдущие ${title.toLowerCase()}`)} disabled={!start}
              onClick={() => move(start - pageSize)}><ChevronLeft size={15} /></button>
            {start + 1}–{end} {t('of', 'из')} {items.length}
            <button className={button} aria-label={t(`Next ${title.toLowerCase()}`, `Следующие ${title.toLowerCase()}`)} disabled={end === items.length}
              onClick={() => move(end)}><ChevronRight size={15} /></button>
          </nav>
        )}
      </header>
      {!items.length && <p className="border-t py-2 text-muted-foreground">
        {onStep ? t('No transitions recorded in this interval.', 'За этот интервал переходов нет.') : t('No initial snapshots recorded.', 'Начальных снимков нет.')}
      </p>}
      <ol start={start + 1}>
        {items.slice(start, end).map(({ alert, observedAt, kind, sequence }, index) => {
          const number = start + index + 1
          const selected = number === step
          return (
            <li key={number} className={`flex flex-wrap items-center gap-x-3 gap-y-1 border-t px-2 py-2 ${selected ? 'bg-accent' : ''}`}>
              {onStep && (
                <button aria-current={selected ? 'step' : undefined} onClick={() => onStep(number)}
                  className={`min-h-9 rounded-md px-2 text-left text-[13px] font-medium hover:underline sm:w-44 ${selected ? 'bg-primary text-primary-foreground' : 'bg-muted'}`}>
                  <span className="mr-2 text-xs tabular-nums">{number}</span>
                  <span className="inline-block first-letter:uppercase">{transition(kind, t)}</span>
                </button>
              )}
              <Status status={alert.status} />
              <div className="min-w-0 basis-full wrap-anywhere sm:min-w-40 sm:flex-1">
                <Link to={`/alerts/${encodeURIComponent(alert.id)}`} target="_blank" rel="noopener noreferrer"
                  className="font-semibold hover:underline">
                  {alertName(alert)} <ExternalLink size={13} className="inline text-muted-foreground" />
                  <span className="sr-only">{t(' timeline (opens in a new tab)', ' — история (откроется в новой вкладке)')}</span>
                </Link>
                <p className="font-mono text-xs text-muted-foreground">{alert.sourceId} · {t('Rev.', 'Вер.')} {alert.revision} · #{sequence}</p>
              </div>
              <span className="text-xs text-muted-foreground"><Timestamp value={observedAt} /></span>
            </li>
          )
        })}
      </ol>
    </section>
  )
}

function Recording({ data }: { data: Awaited<ReturnType<typeof simulate>> }) {
  const t = useT()
  const zone = useZoneLabel()
  const [step, setStep] = useState(0)
  const { from, to, initial, changes, activeAtEnd, warnings } = data
  const current = changes[step - 1]
  const clock = current?.observedAt ?? from
  const counts = [
    { id: 'initial', name: t('Initial snapshots', 'Начальные снимки'), count: initial.length },
    { id: 'changes', name: t('Transitions', 'Переходы'), count: changes.length },
    { id: 'active', name: t('Active at end', 'Активны в конце'), count: activeAtEnd },
  ]
  return (
    <>
      {warnings.length > 0 && (
        <aside role="alert" className="flex gap-2 rounded-md bg-amber-500/10 px-3 py-2 text-sm text-amber-900 dark:text-amber-200">
          <AlertTriangle size={17} className="mt-0.5 shrink-0" />
          <div className="wrap-anywhere">
            <h2 className="font-semibold">{t('History may contain gaps', 'В истории возможны пробелы')}</h2>
            <ul>{warnings.map((warning, index) => <li key={index}>{warning}</li>)}</ul>
          </div>
        </aside>
      )}
      <section className={panel}>
        <dl className="flex flex-wrap gap-x-5 gap-y-1 border-b bg-muted/50 px-3 py-2">
          {counts.map(({ id, name, count }) => (
            <div key={id} className="flex items-baseline gap-2">
              <dt className="text-xs text-muted-foreground">{name}</dt>
              <dd className="text-sm font-semibold tabular-nums">{count.toLocaleString(t('en', 'ru'))}</dd>
            </div>
          ))}
        </dl>
        <div className="p-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div aria-live="polite" className="min-w-0 flex-1 basis-64">
              <h2 className="mb-1 flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                <Clock3 size={15} /> {t('Virtual clock', 'Виртуальное время')} · {zone}
              </h2>
              <div className="font-mono text-lg font-semibold tracking-tight">
                <Timestamp value={clock} />
              </div>
              <p className="text-sm wrap-anywhere">
                {current ? <><span className="inline-block first-letter:uppercase">{transition(current.kind, t)}</span> · {alertName(current.alert)} · <span className="font-mono text-xs">{current.alert.sourceId}</span></> : t('Initial state', 'Начальное состояние')}
              </p>
            </div>
            <div className="flex w-full items-center justify-between gap-2 text-sm tabular-nums sm:w-auto">
              <button className={button} aria-label={t('Previous step', 'Предыдущий шаг')} disabled={!step} onClick={() => setStep(step - 1)}>
                <ChevronLeft size={16} />
              </button>
              <span aria-live="polite">{t(`Step ${step} of ${changes.length}`, `Шаг ${step} из ${changes.length}`)}</span>
              <button className={button} aria-label={t('Next step', 'Следующий шаг')} disabled={step === changes.length} onClick={() => setStep(step + 1)}>
                <ChevronRight size={16} />
              </button>
            </div>
          </div>
          <input type="range" aria-label={t('Replay step', 'Шаг воспроизведения')} min={0} max={changes.length} value={step} disabled={!changes.length}
            onChange={event => setStep(event.target.valueAsNumber)} className="block h-8 w-full min-w-0 cursor-pointer accent-primary disabled:cursor-default" />
          <div className="flex flex-wrap justify-between gap-1 text-xs text-muted-foreground">
            <span>{t('From', 'С')} <Timestamp value={from} /></span>
            <span>{t('To', 'До')} <Timestamp value={to} /></span>
          </div>
        </div>
      </section>
      <Entries items={changes} step={step} onStep={setStep} />
      <Entries items={initial} />
    </>
  )
}

export function ReplayFields({ initial, onPick }: { initial: { from: string; to: string; source?: string; label?: string[] }; onPick: () => void }) {
  const t = useT()
  const zone = useZoneLabel()
  return <>
    {(['from', 'to'] as const).map(bound => (
      <label key={bound} className="min-w-0">
        {bound === 'from' ? t('From', 'С') : t('To', 'До')} ({zone})
        <DateTimeField required name={bound} className={field} defaultValue={initial[bound]} onPick={onPick} />
      </label>
    ))}
    <label className="min-w-0">{t('Source ID', 'ID источника')}
      <input name="source" maxLength={64} defaultValue={initial.source} placeholder={t('All sources', 'Все источники')} className={`${field} font-mono`} />
    </label>
    <label className="min-w-0">{t('Exact labels · one per line', 'Точные метки · по одной в строке')}
      <textarea name="label" rows={1} defaultValue={initial.label?.join('\n')} placeholder="key=value" className={`${field} font-mono`} />
    </label>
  </>
}

export function Replay() {
  const t = useT()
  const [now] = useState(() => new Date().setUTCMilliseconds(0))
  const run = useMutation({ mutationFn: simulate, gcTime: 0, networkMode: 'always' })
  return (
    <div className="space-y-3">
      <header>
        <h1 className="text-xl font-semibold tracking-tight">{t('Replay', 'Воспроизведение')}</h1>
        <p className="text-sm text-muted-foreground">{t('Review recorded changes without affecting live alerts or sending notifications.', 'Просмотрите историю изменений без влияния на текущие алерты и отправки уведомлений.')}</p>
      </header>
      <form className="border-y py-3" onChange={() => run.reset()} onSubmit={event => {
        event.preventDefault()
        run.mutate(new FormData(event.currentTarget))
      }}>
        <fieldset disabled={run.isPending} className="grid min-w-0 grid-cols-1 items-end gap-2 text-xs font-medium text-muted-foreground sm:grid-cols-2 xl:grid-cols-[14rem_14rem_1fr_1.3fr_auto]">
          <ReplayFields onPick={run.reset} initial={{ from: new Date(now - 3600000).toISOString(), to: new Date(now).toISOString() }} />
          <button type="submit" className="inline-flex min-h-9 items-center justify-center gap-2 rounded-md bg-primary px-3 text-sm text-primary-foreground hover:opacity-90 disabled:opacity-60 sm:col-span-full sm:justify-self-end xl:col-auto">
            {run.isPending ? <><LoaderCircle size={15} className="animate-spin" /> {t('Running…', 'Выполняется…')}</> : <><Play size={15} /> {t('Run simulation', 'Запустить симуляцию')}</>}
          </button>
          {run.error && <span role="alert" className="col-span-full text-sm wrap-anywhere text-destructive">{replayError(errorText(run.error, t), t)}</span>}
        </fieldset>
      </form>
      {run.data && run.variables && <>
        <Link className={`${button} max-w-full`} to="/rules" state={{ replay: replayQuery(run.variables) }}>{t('Compare rules on this window', 'Сравнить правила за этот период')}</Link>
        <Recording data={run.data} />
      </>}
    </div>
  )
}
