import { useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import type { components } from '../generated/schema'
import { panel, Timestamp } from './shared'

type Status = components['schemas']['Companion']
const warning = 'text-amber-800 dark:text-amber-300'

function List<T extends { id: string }>({ title, items, children }: {
  title: string
  items: T[]
  children: (item: T) => ReactNode
}) {
  const [expanded, setExpanded] = useState(false)
  const limit = 3
  return (
    <div className="border-t">
      <h3 className="bg-muted/50 px-3 py-2 font-medium">{title} ({items.length})</h3>
      <ul className="divide-y">
        {(expanded ? items : items.slice(0, limit)).map(item => (
          <li key={item.id} className="space-y-1 px-3 py-2">{children(item)}</li>
        ))}
      </ul>
      {items.length > limit && (
        <button aria-expanded={expanded} className="px-3 py-2 text-primary hover:underline focus-visible:-outline-offset-2"
          onClick={() => setExpanded(!expanded)}>
          {expanded ? 'Show fewer' : `Show ${items.length - limit} more`}
        </button>
      )}
    </div>
  )
}

export function Companion({ status }: { status: Status }) {
  if (!status.enabled) return null
  const { lastSuccess, lastFailure, lastWebhook } = status
  const failed = lastFailure && (!lastSuccess || Date.parse(lastFailure) > Date.parse(lastSuccess))
  const alerts = status.alerts ?? []
  const missing = alerts.filter(alert => alert.missing > 0)
  const suppressed = alerts.filter(alert =>
    alert.state === 'suppressed' || alert.silencedBy?.length || alert.inhibitedBy?.length || alert.mutedBy?.length)

  return (
    <section aria-label="Alertmanager Companion" className={`${panel} overflow-hidden text-xs wrap-anywhere`}>
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-1 px-3 pt-3">
        <h2 className="text-sm font-semibold">Alertmanager Companion</h2>
        <code className="text-muted-foreground">{status.sourceId}</code>
        <span className={`font-medium sm:ml-auto ${failed ? 'text-destructive' : lastSuccess ? 'text-emerald-700 dark:text-emerald-300' : warning}`}>
          {failed ? 'Sync failed' : lastSuccess ? 'Sync succeeded' : 'Awaiting first sync'}
        </span>
      </header>
      <dl className="grid gap-2 p-3 sm:grid-cols-3">
        {([['Last successful sync', lastSuccess], ['Last failed sync', lastFailure], ['Last webhook', lastWebhook]] as const)
          .map(([label, value]) => (
            <div key={label}>
              <dt className="text-muted-foreground">{label} (UTC)</dt>
              <dd>{value ? <Timestamp value={value} /> : 'Never'}</dd>
            </div>
          ))}
      </dl>
      <div className="flex flex-wrap gap-x-4 gap-y-1 px-3 pb-3">
        <span>Failures: {status.failures ?? 0}</span>
        <span className={status.truncated ? warning : ''}>Truncated alerts: {status.truncated ?? 0}</span>
        <span>Ignored: {status.ignored ?? 0}</span>
        <span>Inferred resolutions: {status.inferred ?? 0}</span>
      </div>
      <List title="Missing alerts" items={missing}>
        {alert => (
          <div className="flex flex-wrap gap-x-3 gap-y-1">
            <Link className="font-mono text-primary hover:underline" to={`/alerts/${encodeURIComponent(alert.id)}`}>{alert.id}</Link>
            <span className={warning}>Missed syncs: {alert.missing}</span>
            {alert.missingSince && <span>Missing since <Timestamp value={alert.missingSince} /> UTC</span>}
          </div>
        )}
      </List>
      <List title="Suppressed alerts" items={suppressed}>
        {alert => (
          <>
            <Link className="font-mono text-primary hover:underline" to={`/alerts/${encodeURIComponent(alert.id)}`}>{alert.id}</Link>
            {!!alert.silencedBy?.length && <p>Silenced by: {alert.silencedBy.join(', ')}</p>}
            {!!alert.inhibitedBy?.length && <p>Inhibited by: {alert.inhibitedBy.join(', ')}</p>}
            {!!alert.mutedBy?.length && <p>Muted by: {alert.mutedBy.join(', ')}</p>}
          </>
        )}
      </List>
      <List title="Upstream silences · Read only" items={status.silences ?? []}>
        {silence => (
          <>
            <div className="flex flex-wrap gap-x-3 gap-y-1">
              <span className="font-medium capitalize">{silence.status}</span>
              <code>{silence.id}</code>
              <span className="text-muted-foreground"><Timestamp value={silence.startsAt} /> – <Timestamp value={silence.endsAt} /> UTC</span>
            </div>
            <code className="whitespace-pre-wrap">{silence.matchers.map(matcher => {
              const op = matcher.isRegex ? (matcher.isEqual ? '=~' : '!~') : (matcher.isEqual ? '=' : '!=')
              return `${matcher.name}${op}${JSON.stringify(matcher.value)}`
            }).join(', ')}</code>
            <p>{silence.createdBy}: {silence.comment}</p>
          </>
        )}
      </List>
    </section>
  )
}
