import { useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import type { components } from '../generated/schema'
import { useT } from '../i18n'
import { browserZone, useZoneLabel } from '../time'
import { panel, Timestamp } from './shared'

type Status = components['schemas']['Companion']
const warning = 'text-amber-800 dark:text-amber-300'

function List<T extends { id: string }>({ title, items, children }: {
  title: string
  items: T[]
  children: (item: T) => ReactNode
}) {
  const t = useT()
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
          {expanded ? t('Show fewer', 'Свернуть') : t(`Show ${items.length - limit} more`, `Показать ещё ${items.length - limit}`)}
        </button>
      )}
    </div>
  )
}

export function Companion({ status }: { status: Status }) {
  const t = useT()
  const zoneLabel = useZoneLabel()
  if (!status.enabled) return null
  const title = t('Alertmanager Companion', 'Интеграция с Alertmanager')
  const silenceStates = new Map([
    ['active', t('active', 'действует')],
    ['pending', t('pending', 'ожидает начала')],
    ['expired', t('expired', 'завершено')],
  ])
  const { lastSuccess, lastFailure, lastWebhook } = status
  const failed = lastFailure && (!lastSuccess || Date.parse(lastFailure) > Date.parse(lastSuccess))
  const alerts = status.alerts ?? []
  const missing = alerts.filter(alert => alert.missing > 0)
  const suppressed = alerts.filter(alert =>
    alert.state === 'suppressed' || alert.silencedBy?.length || alert.inhibitedBy?.length || alert.mutedBy?.length)

  return (
    <section aria-label={title} className={`${panel} overflow-hidden text-xs wrap-anywhere`}>
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-1 px-3 pt-3">
        <h2 className="text-sm font-semibold">{title}</h2>
        <code className="text-muted-foreground">{status.sourceId}</code>
        <span className="inline-grid text-muted-foreground">
          <span aria-hidden className="invisible col-start-1 row-start-1">{browserZone}</span>
          <span className="col-start-1 row-start-1">{zoneLabel}</span>
        </span>
        <span className={`font-medium sm:ml-auto ${failed ? 'text-destructive' : lastSuccess ? 'text-emerald-700 dark:text-emerald-300' : warning}`}>
          {failed ? t('Sync failed', 'Ошибка синхронизации') : lastSuccess ? t('Sync succeeded', 'Синхронизация успешна') : t('Awaiting first sync', 'Ожидание первой синхронизации')}
        </span>
      </header>
      <dl className="grid gap-2 p-3 sm:grid-cols-3">
        {([
          ['lastSuccess', t('Last successful sync', 'Последняя успешная синхронизация'), lastSuccess],
          ['lastFailure', t('Last failed sync', 'Последний сбой синхронизации'), lastFailure],
          ['lastWebhook', t('Last webhook', 'Последний вебхук'), lastWebhook],
        ] as const).map(([key, label, value]) => (
          <div key={key}>
            <dt className="text-muted-foreground">{label}</dt>
            <dd>{value ? <Timestamp value={value} /> : t('Never', 'Ни разу')}</dd>
          </div>
        ))}
      </dl>
      <div className="flex flex-wrap gap-x-4 gap-y-1 px-3 pb-3">
        <span>{t('Failures:', 'Сбоев:')} {status.failures ?? 0}</span>
        <span className={status.truncated ? warning : ''}>{t('Truncated alerts:', 'Отсечено алертов:')} {status.truncated ?? 0}</span>
        <span>{t('Ignored:', 'Пропущено:')} {status.ignored ?? 0}</span>
        <span>{t('Inferred resolutions:', 'Закрыто по косвенным признакам:')} {status.inferred ?? 0}</span>
      </div>
      <List title={t('Missing alerts', 'Отсутствующие алерты')} items={missing}>
        {alert => (
          <div className="flex flex-wrap gap-x-3 gap-y-1">
            <Link className="font-mono text-primary hover:underline" to={`/alerts/${encodeURIComponent(alert.id)}`}>{alert.id}</Link>
            <span className={warning}>{t('Missed syncs:', 'Пропущено синхронизаций:')} {alert.missing}</span>
            {alert.missingSince && <span>{t('Missing since', 'Отсутствует с')} <Timestamp value={alert.missingSince} /></span>}
          </div>
        )}
      </List>
      <List title={t('Suppressed alerts', 'Подавленные алерты')} items={suppressed}>
        {alert => (
          <>
            <Link className="font-mono text-primary hover:underline" to={`/alerts/${encodeURIComponent(alert.id)}`}>{alert.id}</Link>
            {!!alert.silencedBy?.length && <p>{t('Silenced by:', 'Заглушения:')} {alert.silencedBy.join(', ')}</p>}
            {!!alert.inhibitedBy?.length && <p>{t('Inhibited by:', 'Подавляющие алерты:')} {alert.inhibitedBy.join(', ')}</p>}
            {!!alert.mutedBy?.length && <p>{t('Muted by:', 'Интервалы отключения:')} {alert.mutedBy.join(', ')}</p>}
          </>
        )}
      </List>
      <List title={t('Upstream silences · Read only', 'Заглушения в Alertmanager · Только чтение')} items={status.silences ?? []}>
        {silence => (
          <>
            <div className="flex flex-wrap gap-x-3 gap-y-1">
              <span className="font-medium first-letter:uppercase">{silenceStates.get(silence.status) ?? silence.status}</span>
              <code>{silence.id}</code>
              <span className="text-muted-foreground"><Timestamp value={silence.startsAt} /> – <Timestamp value={silence.endsAt} /></span>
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
