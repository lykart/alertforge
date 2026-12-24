import { AlertTriangle, ChevronDown, ChevronLeft, ChevronRight, ExternalLink, LoaderCircle, Pause, Play } from 'lucide-react'
import { useQuery } from '@tanstack/react-query'
import { useEffectEvent, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { api, errorText, unwrap } from '../api'
import { ActivePolicy } from '../components/ActivePolicy'
import type { components } from '../generated/schema'
import { useT, type Translate } from '../i18n'
import { DateTimeField, useZoneLabel } from '../time'
import { button, panel, Timestamp } from './shared'

type Result = components['schemas']['Correlation']
type Group = Result['groups'][number]

function Page<T>({ items, label, children }: {
  items: T[]
  label: 'groups' | 'members'
  children: (item: T) => ReactNode
}) {
  const t = useT()
  const title = label === 'groups' ? t('groups', 'группы') : t('members', 'участники')
  const [page, setPage] = useState(0)
  const size = 10
  const current = Math.min(page, Math.max(0, Math.ceil(items.length / size) - 1))
  const start = current * size
  const end = Math.min(start + size, items.length)
  return <>
    {items.length > size && (
      <nav aria-label={title} className="flex flex-wrap items-center justify-end gap-2 border-b px-2 py-1 text-xs">
        <button className={button} aria-label={t(`Previous ${label}`, `Предыдущие ${title}`)} disabled={!start}
          onClick={() => setPage(current - 1)}><ChevronLeft size={15} /></button>
        {start + 1}–{end} {t('of', 'из')} {items.length}
        <button className={button} aria-label={t(`Next ${label}`, `Следующие ${title}`)} disabled={end === items.length}
          onClick={() => setPage(current + 1)}><ChevronRight size={15} /></button>
      </nav>
    )}
    <ul className="divide-y">{items.slice(start, end).map(children)}</ul>
  </>
}

const plurals = new Intl.PluralRules('ru')

function memberLabel(count: number, t: Translate) {
  const form = plurals.select(count)
  return t(count === 1 ? 'member' : 'members', form === 'one' ? 'участник' : form === 'few' ? 'участника' : 'участников')
}

function OpenIncidents({ groupId }: { groupId: string }) {
  const t = useT()
  const links = useQuery({
    queryKey: ['correlation-incidents'], staleTime: 10_000, refetchInterval: 15_000,
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/correlation/incidents', { signal })),
  })
  if (links.error) return <p className="p-2 text-xs text-destructive">{errorText(links.error, t)}</p>
  return links.data?.[groupId]?.map(id => <Link key={id} to={`/incidents/${encodeURIComponent(id)}`}
    className="block border-b px-3 py-2 text-xs font-medium text-primary hover:underline">
    {t('Open incident', 'Открыть инцидент')} · {id}
  </Link>)
}

function GroupRow({ group, live }: { group: Group; live: boolean }) {
  const t = useT()
  const [open, setOpen] = useState(false)
  return (
    <li>
      <button aria-expanded={open} onClick={() => setOpen(!open)}
        className="flex w-full items-start gap-2 p-3 text-left hover:bg-muted/50 focus-visible:-outline-offset-2">
        <ChevronDown size={16} className={`mt-0.5 shrink-0 text-muted-foreground ${open ? '' : '-rotate-90'}`} />
        <span className="min-w-0 flex-1 space-y-1">
          <span className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <strong className="font-semibold">{group.rule}</strong>
            <span className="text-xs text-muted-foreground">
              {group.sourceId === undefined ? t('Cross-source', 'По всем источникам') : t(`Source: ${group.sourceId}`, `Источник: ${group.sourceId}`)} · {group.window}
            </span>
            {group.isolated && <span className="text-xs font-medium text-accent-foreground">{t('Isolated', 'Изолирована')}</span>}
          </span>
          <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
            {Object.entries(group.labels).map(([name, value]) => (
              <code key={name} className="rounded bg-muted px-1.5 py-0.5">{name}={value}</code>
            ))}
            {Object.entries(group.aggregates).map(([name, value]) => (
              <span key={name}>{name}: <b className="font-semibold">{value}</b></span>
            ))}
          </span>
        </span>
        <span className="text-right text-xs text-muted-foreground">
          <b className="block text-base leading-5 font-semibold text-foreground">{group.count}</b>
          {memberLabel(group.count, t)}
        </span>
      </button>
      {open && (
        <div className="mx-3 mb-3 border-l-2 border-primary bg-muted/40">
          <div className="border-b px-3 py-1.5 text-xs text-muted-foreground">{t('Group ID:', 'ID группы:')} <code>{group.id}</code></div>
          {live && <OpenIncidents groupId={group.id} />}
          <Page items={group.members} label="members">
            {member => (
              <li key={member.occurrenceId} className="flex flex-wrap items-center justify-between gap-1 px-3 py-2 text-xs">
                <div className="min-w-0">
                  <Link to={`/alerts/${encodeURIComponent(member.occurrenceId)}`} target="_blank" rel="noopener noreferrer"
                    className="text-[13px] font-semibold hover:underline">
                    {member.alertName || member.occurrenceId} {member.instance && `· ${member.instance}`}{' '}
                    <ExternalLink size={12} className="inline text-muted-foreground" />
                    <span className="sr-only">{t(' timeline (opens in a new tab)', ' — история (откроется в новой вкладке)')}</span>
                  </Link>
                  <p className="font-mono text-muted-foreground">{member.sourceId} · #{member.sequence}</p>
                </div>
                <span className="text-muted-foreground"><Timestamp value={member.observedAt} /></span>
              </li>
            )}
          </Page>
        </div>
      )}
    </li>
  )
}

function Groups({ result, freeze }: { result: Result; freeze?: () => void }) {
  const t = useT()
  const zone = useZoneLabel()
  const { groups, warnings, skipped, asOf, version } = result
  return (
    <section className={`${panel} min-w-0 self-start`}>
      <header className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/50 p-3">
        <div className="min-w-0">
          <h2 className="font-semibold">{t('Groups', 'Группы')} ({groups.length})</h2>
          <p className="text-xs text-muted-foreground">{t('As of', 'На')} <Timestamp value={asOf} /> {zone}</p>
        </div>
        {freeze && <button className={`${button} max-w-full`} onClick={freeze}><Pause size={14} /> {t('Freeze for replay', 'Зафиксировать для повтора')}</button>}
      </header>
      <div className="flex flex-wrap justify-between gap-2 border-b px-3 py-2 text-xs text-muted-foreground">
        <span>{t('Memberships:', 'Вхождений в группы:')} {groups.reduce((sum, group) => sum + group.count, 0)} · {t('Skipped:', 'Пропущено:')} {skipped}</span>
        <span>{t('Policy:', 'Политика:')} <code title={version}>{version.slice(0, 12)}</code></span>
      </div>
      {warnings.length > 0 && (
        <aside role="alert" className="flex gap-2 bg-amber-500/10 p-3 text-amber-900 dark:text-amber-200">
          <AlertTriangle className="mt-0.5 shrink-0" size={16} />
          <ul>{warnings.map((warning, index) => <li key={index}>{warning}</li>)}</ul>
        </aside>
      )}
      {!groups.length && <p className="p-3 text-muted-foreground">{t('No matching groups. Check the match expression, window or replay time.', 'Подходящих групп нет. Проверьте условие match, окно или время воспроизведения.')}</p>}
      <Page items={groups} label="groups">{group => <GroupRow key={group.id} group={group} live={!!freeze} />}</Page>
    </section>
  )
}

export default function Correlation() {
  return <ActivePolicy kind="correlation">{(document, overview) =>
    <CorrelationView document={document}>{overview}</CorrelationView>}
  </ActivePolicy>
}

function CorrelationView({ document, children }: { document: string; children: ReactNode }) {
  const t = useT()
  const zone = useZoneLabel()
  const [at, setAt] = useState<string>()
  const [result, setResult] = useState<Result>()
  const [error, setError] = useState<Error | 'limit' | 'failed'>()
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController | null>(null)
  const live = at === undefined

  const start = useEffectEvent(run)
  useLayoutEffect(() => {
    if (live) start()
    return () => active.current?.abort()
  }, [live])

  function stop(keepResult = false) {
    active.current?.abort()
    setBusy(false)
    setError(undefined)
    if (!keepResult) setResult(undefined)
  }

  function run() {
    stop(true)
    const controller = new AbortController()
    active.current = controller
    const { signal } = controller
    let timer: number
    signal.addEventListener('abort', () => window.clearTimeout(timer), { once: true })

    async function evaluate() {
      setBusy(true)
      try {
        const response = await api.POST('/api/v1/correlation', {
          params: { query: { at } }, body: { document }, signal,
        })
        if (signal.aborted) return
        if (response.response.status === 422 && response.error) {
          throw new Error(typeof response.error === 'string' ? response.error : response.error.error)
        }
        if (response.response.status === 413) {
          setResult(undefined)
          setError('limit')
          return
        }
        setResult(unwrap<Result>(response))
        if (live) timer = window.setTimeout(evaluate, 15_000)
      } catch (reason) {
        if (signal.aborted) return
        setResult(undefined)
        setError(reason instanceof Error ? reason : 'failed')
      } finally {
        if (!signal.aborted) setBusy(false)
      }
    }
    void evaluate()
  }

  function replay() {
    stop(true)
    setAt(result?.asOf ?? new Date().toISOString().slice(0, 19) + 'Z')
  }

  return (
      <div className="grid grid-cols-1 items-start gap-3 xl:grid-cols-[minmax(24rem,2fr)_minmax(0,3fr)]">
        <form className={`${panel} min-w-0`} onSubmit={event => {
          event.preventDefault()
          run()
        }}>
          <header className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/50 px-3 py-2">
            <h2 className="font-semibold">{t('Active rules', 'Действующие правила')}</h2>
            <div role="group" aria-label={t('Correlation mode', 'Режим корреляции')} className="flex flex-wrap rounded-md border bg-card p-0.5">
              {['Live', 'Replay'].map(mode => (
                <button key={mode} type="button" aria-pressed={live === (mode === 'Live')}
                  className="min-h-8 rounded px-3 text-[13px] font-medium hover:bg-muted aria-pressed:bg-accent aria-pressed:text-accent-foreground"
                  onClick={() => {
                    if (mode === 'Replay' && live) replay()
                    if (mode === 'Live' && !live) {
                      stop()
                      setAt(undefined)
                    }
                  }}>{mode === 'Live' ? t('Live', 'Онлайн') : t('Replay', 'Воспроизведение')}</button>
              ))}
            </div>
          </header>
          {children}
          <div className="space-y-2 border-t p-3">
            {!live && (
              <label className="block text-xs font-medium">{t('As of', 'На момент')} ({zone})
                <DateTimeField name="at" required value={at}
                  className="mt-1 block min-h-9 w-full min-w-0 rounded-md border border-input bg-background px-2 text-[13px]"
                  onValueChange={value => {
                    stop()
                    setAt(value)
                  }} />
              </label>
            )}
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span role="status" className="text-xs text-muted-foreground">
                {busy ? t('Running…', 'Выполняется…') : !live ? t('Single run', 'Разовый запуск')
                  : result ? t('Live · refreshes every 15s', 'Онлайн · каждые 15 с') : t('Refresh paused', 'Обновление приостановлено')}
              </span>
              <button type="submit" disabled={busy || !document.trim()}
                className="inline-flex min-h-9 items-center justify-center gap-2 rounded-md bg-primary px-3 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-60">
                {busy ? <LoaderCircle size={15} className="motion-safe:animate-spin" /> : <Play size={15} />}
                {live ? t('Refresh groups', 'Обновить группы') : t('Run correlation', 'Запустить корреляцию')}
              </button>
            </div>
            {error && <p role="alert" className="whitespace-pre-wrap wrap-anywhere text-destructive">
              {error === 'limit' ? t('Correlation limit exceeded. Shorten the windows or reduce the number of rules.', 'Превышен лимит корреляции. Сократите окна или уменьшите число правил.')
                : error === 'failed' ? t('Correlation failed. Try again.', 'Не удалось выполнить корреляцию. Повторите попытку.')
                : errorText(error, t)}
            </p>}
          </div>
        </form>
        <div className="min-w-0 space-y-3 wrap-anywhere">
          {result ? <Groups result={result} freeze={live ? replay : undefined} /> : (
            <section className={`${panel} p-3`}>
              <h2 className="font-semibold">{t('Groups', 'Группы')}</h2>
              <p className="mt-1 text-muted-foreground">
                {busy ? t('Reading the journal…', 'Чтение журнала…') : t('Run correlation to inspect group labels, aggregates and member timelines.', 'Запустите корреляцию, чтобы увидеть метки групп, агрегаты и историю участников.')}
              </p>
            </section>
          )}
          <p className="text-xs leading-5 text-muted-foreground">
            {t('Each rule checks the latest journal snapshot per occurrence in', 'Для каждого срабатывания правило проверяет последний снимок в журнале за интервал')} <code>[asOf − window, asOf)</code>.
            {' '}{t('Only firing snapshots qualify. Heartbeat renewals are not recorded.', 'Учитываются только активные алерты. Продления по heartbeat не записываются.')}
          </p>
        </div>
      </div>
  )
}
