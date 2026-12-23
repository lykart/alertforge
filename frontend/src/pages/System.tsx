import { useQuery } from '@tanstack/react-query'
import { api, unwrap, type History } from '../api'
import { bytes, Feedback, Heading, panel, Timestamp } from './shared'

const drivers = { sqlite: 'SQLite', postgres: 'PostgreSQL' }

function Health({ ok, label }: { ok: boolean; label: string }) {
  return (
    <span className={`inline-flex items-center gap-2 font-semibold ${ok ? 'text-emerald-700 dark:text-emerald-300' : 'text-rose-700 dark:text-rose-300'}`}>
      <span className="size-2 rounded-full bg-current" />{label}
    </span>
  )
}

function Gaps({ history }: { history: History }) {
  return (
    <div className="mt-2 text-xs">
      {history.dropped ? (
        <div className="space-y-1">
          <p className="font-medium text-amber-800 dark:text-amber-300">History is incomplete. Some changes were dropped before export.</p>
          <dl className="flex flex-wrap gap-x-8 gap-y-1 text-muted-foreground">
            <div><dt className="inline">First affected: </dt><dd className="inline">{history.firstGapAt ? <><Timestamp value={history.firstGapAt} /> UTC</> : 'Unknown'}</dd></div>
            <div><dt className="inline">Last affected: </dt><dd className="inline">{history.lastGapAt ? <><Timestamp value={history.lastGapAt} /> UTC</> : 'Unknown'}</dd></div>
          </dl>
        </div>
      ) : <p className="text-muted-foreground">No export gaps reported.</p>}
    </div>
  )
}

function days(value: number) {
  return `${value} ${value === 1 ? 'day' : 'days'}`
}

export function System() {
  const request = useQuery({
    queryKey: ['system'],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/system', { signal })),
  })
  const system = request.data
  const history = system?.history
  return (
    <div className="space-y-3">
      <Heading title="System" description="Service readiness, history export and storage." request={request} />
      {system && history && !request.error ? (
        <div className={`${panel} divide-y text-sm wrap-anywhere`}>
          <section className="flex flex-wrap items-center justify-between gap-2 bg-muted/50 px-3 py-2">
            <div className="flex min-w-0 flex-wrap items-baseline gap-x-2">
              <h2 className="font-semibold">AlertForge</h2>
              <p className="font-mono text-xs text-muted-foreground">Version {system.version}</p>
            </div>
            <Health ok={system.ready} label={system.ready ? 'Ready' : 'Not ready'} />
          </section>
          <section className="p-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="font-semibold">History export</h2>
              <Health ok={history.available} label={history.available ? 'History available' : 'History unavailable'} />
            </div>
            <dl className="mt-2 grid gap-1 text-muted-foreground tabular-nums sm:grid-cols-3 sm:gap-3">
              <div className="flex justify-between gap-2 sm:block">
                <dt>Export lag</dt>
                <dd className="font-semibold text-foreground sm:text-lg">
                  {system.exportLagSeconds > 0 && system.exportLagSeconds < 0.001 ? '<0.001' : system.exportLagSeconds.toLocaleString('en')} s
                </dd>
              </div>
              <div className="flex justify-between gap-2 sm:block">
                <dt>Pending data</dt>
                <dd className="font-semibold text-foreground sm:text-lg" title={`${history.pendingBytes} bytes`}>{bytes(history.pendingBytes)}</dd>
              </div>
              <div className="flex justify-between gap-2 sm:block">
                <dt>Dropped changes</dt>
                <dd className={`font-semibold sm:text-lg ${history.dropped ? 'text-destructive' : 'text-foreground'}`}>{history.dropped.toLocaleString('en')}</dd>
              </div>
            </dl>
            <Gaps history={history} />
          </section>
          <div className="grid divide-y md:grid-cols-2 md:divide-x md:divide-y-0">
            <section className="p-3">
              <h2 className="font-semibold">Storage</h2>
              <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 tabular-nums">
                <dt className="text-muted-foreground">Layout</dt><dd className="text-right">{system.split ? 'Separate stores' : 'Shared store'}</dd>
                <dt className="text-muted-foreground">State</dt>
                <dd className="text-right">{drivers[system.stateDriver]}{system.stateBytes != null && ` · ${bytes(system.stateBytes)}`}</dd>
                <dt className="text-muted-foreground">History</dt>
                <dd className="text-right">{drivers[system.historyDriver]}{system.historyBytes != null && ` · ${bytes(system.historyBytes)}`}</dd>
              </dl>
            </section>
            <section className="p-3">
              <h2 className="font-semibold">Retention</h2>
              <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 tabular-nums">
                <dt className="text-muted-foreground">Occurrences</dt><dd className="text-right">{days(system.retention.occurrenceDays)}</dd>
                <dt className="text-muted-foreground">Change journal</dt><dd className="text-right">{days(system.retention.journalDays)}</dd>
              </dl>
              <p className="mt-2 text-xs text-muted-foreground">Active occurrences may outlive these windows.</p>
            </section>
          </div>
        </div>
      ) : <Feedback request={request} empty="No system status available." />}
    </div>
  )
}
