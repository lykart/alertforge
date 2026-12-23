import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { ChevronDown } from 'lucide-react'
import { useState } from 'react'
import { api, unwrap } from '../api'
import type { components } from '../generated/schema'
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

function JobDetails({ job }: { job: Job }) {
  return (
    <div className="mx-3 mb-3 border-l-2 border-primary bg-muted/40">
      <div className="space-y-1 border-b px-3 py-2">
        <p>Reason: {job.reason}</p>
        <div className="flex flex-wrap gap-x-4 gap-y-1 text-muted-foreground">
          <span>Job ID: <code>{job.id}</code></span>
          <span>Group ID: <code>{job.groupId}</code></span>
          <span>Version: <code>{job.version}</code></span>
          <span>Created <Timestamp value={job.createdAt} /></span>
        </div>
      </div>
      <div className="grid gap-4 p-3 @2xl:grid-cols-2">
        <section className="min-w-0">
          <h3 className="mb-1 text-sm font-semibold">Evidence ({job.subjects.length})</h3>
          {!job.subjects.length && <p className="text-muted-foreground">No subjects recorded.</p>}
          <ul className="max-h-96 divide-y overflow-y-auto">
            {job.subjects.map(subject => (
              <li key={`${subject.id}:${subject.sequence}`} className="space-y-1 py-2">
                <p className="text-[13px] font-semibold">{subject.name || subject.id}</p>
                <p>Source: {subject.sourceId} · Sequence #{subject.sequence}</p>
                {subject.name && <code className="text-muted-foreground">{subject.id}</code>}
              </li>
            ))}
          </ul>
        </section>
        <section className="min-w-0">
          <h3 className="mb-1 text-sm font-semibold">Attempt history</h3>
          {!job.history.length && <p className="text-muted-foreground">No attempts recorded.</p>}
          <ol className="max-h-96 divide-y overflow-y-auto">
            {job.history.map(attempt => (
              <li key={`${attempt.number}-${attempt.outcome}`} className="flex flex-wrap items-baseline gap-x-2 gap-y-1 py-2">
                <span className="font-medium">#{attempt.number}</span>
                <span>{attempt.outcome}</span>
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
            <span className={`rounded-md px-2 py-0.5 font-medium capitalize ${colors[job.status]}`}>
              {job.status}
            </span>
            <span>{job.mode === 'test' ? 'Test · local sink only' : job.mode === 'shadow' ? 'Never sent' : job.mode}</span>
          </span>
          <span className="flex flex-wrap gap-x-3 gap-y-1 text-muted-foreground @2xl:col-start-1">
            <span className="font-medium text-foreground">{job.action}</span>
            <span>Route: {job.route}</span>
            <span>Target: {job.target}</span>
          </span>
          <span className="flex flex-wrap gap-x-3 gap-y-1 text-muted-foreground @2xl:col-start-2 @2xl:row-span-2 @2xl:row-start-1 @2xl:flex-col @2xl:text-right">
            <span>Updated <Timestamp value={job.updatedAt} /></span>
            {job.dueAt && <span className="font-medium text-foreground">Due <Timestamp value={job.dueAt} /></span>}
          </span>
        </span>
        <span className="text-right text-muted-foreground @2xl:w-16">
          <b className="block text-base leading-5 font-semibold text-foreground">{job.attempts}</b>
          {job.attempts === 1 ? 'attempt' : 'attempts'}
        </span>
      </button>
      {open && <JobDetails job={job} />}
    </li>
  )
}

export default function Notifications() {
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
      <Heading title="Notifications" request={{
        isFetching: request.isFetching || gateway.isFetching,
        error: request.error ?? gateway.error,
        refetch: () => Promise.all([request.refetch(), gateway.refetch()]),
      }}
        description="Live jobs contact configured receivers. Test jobs go to a local sink. Shadow jobs are never sent." />
      {gateway.data?.enabled && <section aria-label="Alertmanager Gateway" className={`${panel} space-y-2 p-3 text-xs`}>
        <h2 className="text-sm font-semibold">Alertmanager Gateway</h2>
        <p className="text-muted-foreground">Publishes alert state independently of native delivery. Counts since startup include renewals.</p>
        <div className="flex flex-wrap gap-x-5 gap-y-1 tabular-nums">
          <span>Cycles: {gateway.data.ticks}</span>
          <span>Firing: {gateway.data.firing}</span>
          <span>Resolved: {gateway.data.resolved}</span>
          <span className={gateway.data.failures ? 'text-destructive' : ''}>Failed cycles: {gateway.data.failures}</span>
        </div>
      </section>}
      <section aria-label="Notification outbox" className={`${panel} @container text-xs wrap-anywhere`}>
        <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/50 px-3 py-2">
          <label className="flex items-center gap-2 text-sm font-medium">
            Status
            <select className="h-9 rounded-md border border-input bg-card px-2" value={status ?? ''}
              onChange={event => setStatus(event.target.value as Status || undefined)}>
              <option value="">All statuses</option>
              {Object.keys(colors).map(value => (
                <option key={value} value={value}>{value[0].toUpperCase() + value.slice(1)}</option>
              ))}
            </select>
          </label>
          <span className="text-muted-foreground">Newest first · Times in UTC</span>
        </div>
        <ul className="divide-y">
          {jobs.map(job => <JobRow key={job.id} job={job} />)}
        </ul>
      </section>
      {request.error || !jobs.length ? (
        <Feedback request={request.isFetchNextPageError ? { ...request, refetch: request.fetchNextPage } : request}
          empty={status ? `No ${status} jobs. Select All statuses to see other jobs.` : 'No notifications in the outbox yet.'} />
      ) : request.hasNextPage && (
        <button className={`${button} w-full`} disabled={request.isFetching} onClick={() => request.fetchNextPage()}>
          {request.isFetchingNextPage ? 'Loading…' : 'Load more notifications'}
        </button>
      )}
    </div>
  )
}
