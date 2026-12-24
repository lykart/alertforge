import { useInfiniteQuery } from '@tanstack/react-query'
import { Activity, ArrowLeft, ChevronDown, ExternalLink, Link2 } from 'lucide-react'
import { Dropdown } from '../components/ui/select'
import { useState } from 'react'
import { Muted } from '../components/Suppression'
import { Link, useHref, useParams } from 'react-router-dom'
import { api, unwrap } from '../api'
import type { components } from '../generated/schema'
import { useT, type Translate } from '../i18n'
import { useZoneLabel } from '../time'
import { button, Feedback, Heading, panel, Severity, Timestamp } from './shared'

type IncidentPage = components['schemas']['IncidentPage']
type Decision = IncidentPage['data'][number]
type Incident = Decision['incident']
type State = Incident['state']

const colors = {
  pending: 'bg-amber-500/10 text-amber-800 dark:text-amber-300',
  active: 'bg-rose-500/10 text-rose-700 dark:text-rose-300',
  recovering: 'bg-blue-500/10 text-blue-700 dark:text-blue-300',
  resolved: 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300',
}

function stateName(t: Translate, state: State, option = false) {
  switch (state) {
    case 'pending': return t(option ? 'Pending' : 'pending', 'Ожидание')
    case 'active': return t(option ? 'Active' : 'active', 'Активен')
    case 'recovering': return t(option ? 'Recovering' : 'recovering', 'Восстановление')
    case 'resolved': return t(option ? 'Resolved' : 'resolved', 'Закрыт')
  }
}

const plural = new Intl.PluralRules('ru')

function memberLabel(t: Translate, count: number) {
  const form = plural.select(count)
  return t(count === 1 ? 'member' : 'members', form === 'one' ? 'алерт' : form === 'few' ? 'алерта' : 'алертов')
}

function useIncidents({ state, id }: { state?: State; id?: string }) {
  return useInfiniteQuery({
    queryKey: ['incidents', { state, id }],
    initialPageParam: undefined as number | undefined,
    queryFn: async ({ pageParam: after, signal }): Promise<IncidentPage | { data: []; next?: never; notificationMode?: never }> => {
      if (id !== undefined) {
        const result = await api.GET('/api/v1/incidents/{id}', {
          params: { path: { id }, query: { after, limit: 10 } }, signal,
        })
        if (after === undefined && result.response.status === 404) return { data: [] }
        return unwrap(result)
      }
      return unwrap(await api.GET('/api/v1/incidents', {
        params: { query: { state, after, limit: 20 } }, signal,
      }))
    },
    getNextPageParam: page => page.next,
  })
}

function PageControls({ request, empty, label }: {
  request: ReturnType<typeof useIncidents>
  empty: string
  label: string
}) {
  const t = useT()
  if (request.error || !request.data?.pages[0].data.length) {
    return <Feedback empty={empty} request={request.isFetchNextPageError
      ? { ...request, refetch: request.fetchNextPage }
      : request} />
  }
  return request.hasNextPage && (
    <button className={`${button} w-full`} disabled={request.isFetching} onClick={() => request.fetchNextPage()}>
      {request.isFetchingNextPage ? t('Loading…', 'Загрузка…') : label}
    </button>
  )
}

function Indicators({ incident }: { incident: Incident }) {
  const t = useT()
  return (
    <>
      <span className={`rounded-md px-2 py-0.5 font-medium capitalize ${colors[incident.state]}`}>
        {stateName(t, incident.state)}
      </span>
      <Severity value={incident.severity} />
      {incident.flapping && (
        <span className="inline-flex items-center gap-1 font-medium text-accent-foreground">
          <Activity size={14} /> {t('Flapping', 'Частая смена статуса')}
        </span>
      )}
    </>
  )
}

function Members({ members }: { members: Incident['members'] }) {
  const t = useT()
  return (
    <section className="min-w-0">
      <h3 className="mb-1 text-sm font-semibold">{t('Members', 'Алерты инцидента')}</h3>
      {!members.length && <p className="text-muted-foreground">{t('No members in this snapshot.', 'В этом снимке нет алертов.')}</p>}
      <ul className="max-h-96 divide-y overflow-y-auto">
        {members.map(member => (
          <li key={member.occurrenceId} className="space-y-1 py-2">
            <div className="flex flex-wrap items-center justify-between gap-1">
              <Link to={`/alerts/${encodeURIComponent(member.occurrenceId)}`} target="_blank" rel="noopener noreferrer"
                className="text-[13px] font-semibold hover:underline focus-visible:-outline-offset-2">
                {member.alertName || member.occurrenceId} {member.instance && `· ${member.instance}`}{' '}
                <ExternalLink size={12} className="inline text-muted-foreground" />
                <span className="sr-only">{t(' timeline (opens in a new tab)', ' — хронология (откроется в новой вкладке)')}</span>
              </Link>
              <Severity value={member.severity} />
            </div>
            <p>{member.sourceId} · {t('Journal #', 'Запись журнала №')}{member.sequence}</p>
            <p className="text-muted-foreground">{t('Observed', 'Зафиксировано')} <Timestamp value={member.observedAt} /></p>
          </li>
        ))}
      </ul>
    </section>
  )
}

function DecisionHistory({ request }: { request: ReturnType<typeof useIncidents> }) {
  const t = useT()
  return (
    <section className="min-w-0">
      <h3 className="mb-1 text-sm font-semibold">{t('Decision history', 'История решений')}</h3>
      <ol className="ml-1.5 border-l">
        {request.data?.pages.flatMap(page => page.data).map(({ sequence, reason, incident }) => (
          <li key={sequence} className="relative space-y-1 py-2 pl-4 before:absolute before:top-3 before:-left-1 before:size-2 before:rounded-full before:bg-muted-foreground">
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
              <span className="font-medium">#{sequence}</span>
              <Indicators incident={incident} />
              <span className="text-muted-foreground"><Timestamp value={incident.updatedAt} /></span>
            </div>
            <p className="text-[13px]">{reason}</p>
            <p className="text-muted-foreground">{t('Policy version:', 'Версия политики:')} <code>{incident.version}</code></p>
            {incident.deadline && <p>{t('Deadline', 'Срок')} <Timestamp value={incident.deadline} /></p>}
            <details>
              <summary className="cursor-pointer">{t('Evidence', 'Основания')} ({incident.members.length})</summary>
              <Members members={incident.members} />
            </details>
          </li>
        ))}
      </ol>
      <PageControls request={request} empty={t('Incident not found.', 'Инцидент не найден.')} label={t('Load older decisions', 'Загрузить предыдущие решения')} />
    </section>
  )
}

function InlineHistory({ id }: { id: string }) {
  const request = useIncidents({ id })
  return <DecisionHistory request={request} />
}

function IncidentLinks({ id, detail }: { id: string; detail: boolean }) {
  const t = useT()
  const path = `/incidents/${encodeURIComponent(id)}`
  const href = useHref(path)
  const url = new URL(href, window.location.href).href
  const [copied, setCopied] = useState<boolean>()

  async function copy() {
    try {
      await navigator.clipboard.writeText(url)
      setCopied(true)
    } catch {
      setCopied(false)
    }
  }

  return (
    <div className="flex flex-wrap items-center gap-2 px-3 pt-2">
      {!detail && <Link className={button} to={path}>{t('Open incident', 'Открыть инцидент')}</Link>}
      <button className={button} onClick={copy}><Link2 size={15} /> {t('Copy link', 'Скопировать ссылку')}</button>
      {copied && <span role="status">{t('Link copied', 'Ссылка скопирована')}</span>}
      {copied === false && <p role="alert">{t('Copy the link manually:', 'Скопируйте ссылку вручную:')} <code className="select-all">{url}</code></p>}
    </div>
  )
}

function IncidentRow({ decision, history }: { decision: Decision; history?: ReturnType<typeof useIncidents> }) {
  const t = useT()
  const [expanded, setExpanded] = useState(false)
  const open = !!history || expanded
  const Summary = history ? 'div' : 'button'
  const { incident, reason } = decision
  const { id, rule, labels, members, deadline } = incident
  return (
    <li>
      <Summary aria-expanded={history ? undefined : open} onClick={history ? undefined : () => setExpanded(!open)}
        className={`flex w-full items-start gap-2 p-3 text-left ${history ? '' : 'hover:bg-muted/50 focus-visible:-outline-offset-2'}`}>
        {!history && <ChevronDown size={16} className={`mt-0.5 shrink-0 text-muted-foreground ${open ? '' : '-rotate-90'}`} />}
        <span className="grid min-w-0 flex-1 gap-1.5 sm:grid-cols-[1fr_auto] sm:gap-x-4">
          <span className="min-w-0 space-y-1.5">
            <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
              <strong className="text-sm font-semibold">{rule}</strong>
              <Indicators incident={incident} />
              <Muted id={id} detail={open} />
            </span>
            <span className="flex flex-wrap items-center gap-1.5">
              {Object.entries(labels).map(([name, value]) => (
                <code key={name} className="rounded bg-muted px-1.5 py-0.5">{name}={value || '""'}</code>
              ))}
              <span className="text-muted-foreground">{reason}</span>
            </span>
          </span>
          <span className="flex flex-wrap gap-x-3 gap-y-1 text-muted-foreground sm:flex-col sm:text-right">
            <span>{t('Updated', 'Обновлено')} <Timestamp value={incident.updatedAt} /></span>
            {deadline && <span className="font-medium text-foreground">{t('Deadline', 'Срок')} <Timestamp value={deadline} /></span>}
          </span>
        </span>
        <span className="text-right text-muted-foreground sm:w-16">
          <b className="block text-base leading-5 font-semibold text-foreground">{members.length}</b>
          {memberLabel(t, members.length)}
        </span>
      </Summary>
      {open && (
        <div className="mx-3 mb-3 border-l-2 border-primary bg-muted/40">
          <div className="flex flex-wrap gap-x-4 gap-y-1 border-b px-3 py-2 text-muted-foreground">
            <span>{t('Incident ID:', 'ID инцидента:')} <code>{id}</code></span>
            <span>{t('Group ID:', 'ID группы:')} <code>{incident.groupId}</code></span>
            <span>{t('Policy version:', 'Версия политики:')} <code>{incident.version}</code></span>
            <span>{t('Created', 'Создан')} <Timestamp value={incident.createdAt} /></span>
          </div>
          <IncidentLinks id={id} detail={!!history} />
          <div className="grid gap-4 p-3 md:grid-cols-2">
            <div className="min-w-0">
              {(incident.state === 'recovering' || incident.state === 'resolved') &&
                <p className="mb-1 text-muted-foreground">{t('Last qualifying snapshot', 'Последний снимок, соответствующий правилу')}</p>}
              <Members members={members} />
            </div>
            {history ? <DecisionHistory request={history} /> : <InlineHistory id={id} />}
          </div>
        </div>
      )}
    </li>
  )
}

export default function Incidents() {
  const t = useT()
  const zoneLabel = useZoneLabel()
  const { id } = useParams()
  const [state, setState] = useState<State>()
  const request = useIncidents(id ? { id } : { state })
  if (id) {
    const latest = request.data?.pages[0].data[0]
    return (
      <div className="space-y-3">
        <Link to="/incidents" className="inline-flex items-center gap-2 text-sm text-muted-foreground hover:text-foreground">
          <ArrowLeft size={15} /> {t('Back to incidents', 'К списку инцидентов')}
        </Link>
        <Heading title={t('Incident details', 'Об инциденте')} request={request}
          notificationMode={request.data?.pages[0]?.notificationMode}
          description={`${t('Latest recorded snapshot', 'Последний сохранённый снимок')} · ${zoneLabel}`} />
        {latest ? (
          <ul className={`${panel} text-xs wrap-anywhere`}>
            <IncidentRow key={id} decision={latest} history={request} />
          </ul>
        ) : <Feedback request={request} empty={t('Incident not found.', 'Инцидент не найден.')} />}
      </div>
    )
  }
  const decisions = request.data?.pages.flatMap(page => page.data) ?? []
  return (
    <div className="space-y-4">
      <Heading title={t('Incidents', 'Инциденты')} request={request}
        notificationMode={request.data?.pages[0]?.notificationMode}
        description={t('Incident history, grouped alerts and changes in status.', 'История инцидентов, объединённые алерты и изменения статуса.')} />
      <section className={`${panel} text-xs wrap-anywhere`}>
        <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/50 px-3 py-2">
          <label className="flex min-w-0 flex-wrap items-center gap-2 text-sm font-medium">
            {t('Status', 'Статус')}
            <Dropdown label={t('Status', 'Статус')} value={state ?? ''}
              onChange={value => setState(value as State || undefined)}
              options={[['', t('All statuses', 'Все статусы')],
                ...(Object.keys(colors) as State[]).map(value => [value, stateName(t, value, true)] as const)]} />
          </label>
          <span className="text-muted-foreground">{t('Newest first', 'Сначала новые')} · {zoneLabel}</span>
        </div>
        <ul className="divide-y">
          {decisions.map(decision => <IncidentRow key={decision.incident.id} decision={decision} />)}
        </ul>
      </section>
      <PageControls request={request} label={t('Load more incidents', 'Загрузить ещё инциденты')} empty={state
        ? t(`No ${state} incidents. Select All statuses to see other incidents.`, `Нет инцидентов со статусом «${stateName(t, state)}». Чтобы увидеть остальные, выберите «Все статусы».`)
        : t('No incidents yet. Set incidents.policy_file to a policy file and check that incoming alerts match its rules.', 'Инцидентов пока нет. Укажите файл политики в incidents.policy_file и проверьте, что входящие алерты соответствуют её правилам.')} />
    </div>
  )
}
