import { ArrowRight, Clock3, CornerDownRight } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import type { components } from '../generated/schema'
import { useT, type Translate } from '../i18n'

type Correlation = components['schemas']['CorrelationOverview']
type Routing = components['schemas']['RoutingOverview']

const list = 'min-w-0 divide-y text-xs leading-5 tabular-nums wrap-anywhere'
const summary = 'flex flex-wrap justify-between gap-x-3 bg-muted/50 px-3 py-1.5 text-muted-foreground'

function scope(bySource: boolean, t: Translate) {
  return bySource ? t('Separate by source', 'По источникам') : t('Across sources', 'Все источники вместе')
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return <div className="grid grid-cols-[min(36%,7.5rem)_1fr] gap-x-2">
    <dt className="text-muted-foreground">{label}</dt>
    <dd className="min-w-0">{children}</dd>
  </div>
}

function Names({ values }: { values: string[] }) {
  return <span className="flex max-h-32 flex-wrap gap-1 overflow-y-auto">
    {values.map((value, i) => <code key={i} className="rounded bg-muted px-1.5">{value}</code>)}
  </span>
}

function Criteria({ match, groupBy }: { match: string; groupBy: string[] }) {
  const t = useT()
  return <>
    <Field label={t('Match', 'Условие')}>
      {!match || match === 'true' ? t('Always', 'Всегда') : <code className="whitespace-pre-wrap">{match}</code>}
    </Field>
    <Field label={t('Group by', 'Группировка')}>
      {!groupBy.length ? t('No labels', 'Без меток') : groupBy[0] === '...' ? t('All labels', 'Все метки') : <Names values={groupBy} />}
    </Field>
  </>
}

export function CorrelationOverview({ policy }: { policy: Correlation }) {
  const t = useT()
  return <div className={list}>
    <div className={summary}>
      <span>{t('Rules', 'Правила')}: {policy.rules.length}</span>
      <span>{policy.overlap === 'first' ? t('First match only', 'Только первое совпадение') : t('All matches', 'Все совпадения')}</span>
    </div>
    <ol className="divide-y">
      {policy.rules.map(rule => <li key={rule.name} className="space-y-1.5 px-3 py-3">
        <div className="flex flex-wrap items-baseline justify-between gap-x-2">
          <h3 className="text-sm font-semibold">{rule.name}</h3>
          <span className="inline-flex items-center gap-1 text-primary">
            <Clock3 className="size-3.5" />{t('Window', 'Окно')} {rule.window}
          </span>
        </div>
        <dl className="space-y-1">
          <Criteria match={rule.match} groupBy={rule.groupBy} />
          <Field label={t('Scope', 'Область')}>{scope(!rule.crossSource, t)}</Field>
          <Field label={t('Missing key', 'Нет ключа')}>
            {rule.missing === 'skip' ? t('Skip', 'Пропустить') : t('Isolate', 'Изолировать')}
          </Field>
          {rule.aggregates.length > 0 && <Field label={t('Aggregates', 'Агрегаты')}>
            {rule.aggregates.map(a => <code key={a.name} className="block">{a.name} = {a.function}({a.label})</code>)}
          </Field>}
        </dl>
      </li>)}
    </ol>
  </div>
}

export function RoutingOverview({ policy }: { policy: Routing }) {
  const t = useT()
  const [limit, setLimit] = useState(10)
  return <div className={list}>
    <div className={summary}>
      <span>{policy.tree ? t('Alertmanager tree', 'Дерево Alertmanager') : t('CEL routes', 'Маршруты CEL')}: {policy.routes.length}</span>
      <span>{scope(policy.groupBySource, t)}</span>
    </div>
    <ol className="divide-y">
      {policy.routes.slice(0, limit).map(route => {
        const depth = policy.tree ? route.depth : 0
        return <li key={route.name} className="px-3 py-3">
          <div className={depth ? 'space-y-1.5 border-l-2 border-primary/30 pl-2' : 'space-y-1.5'}
            style={{ marginInlineStart: Math.min(depth, 5) * 8 }}>
            <div className="flex flex-wrap items-center gap-x-2">
              {depth > 0 && <CornerDownRight className="size-3.5 text-primary" />}
              <h3 className="text-sm font-semibold">{route.name}</h3>
              <span className="text-muted-foreground">
                {route.target === 'incident' ? t('Incidents', 'Инциденты') : t('Alerts', 'Алерты')}
              </span>
            </div>
            <dl className="space-y-1">
              <Criteria match={route.match} groupBy={route.groupBy} />
              <Field label={t('Receiver', 'Получатель')}>
                <span className="font-semibold text-primary">{route.receiver}</span>
              </Field>
              {route.escalations.length > 0 && <Field label={t('Escalations', 'Эскалации')}>
                {route.escalations.map(step => <div key={step.after} className="flex items-center gap-1.5">
                  <span>{t('After', 'Через')} {step.after}</span>
                  <ArrowRight className="size-3.5 shrink-0 text-muted-foreground" />
                  <span className="font-medium">{step.receiver}</span>
                </div>)}
              </Field>}
              {route.activeTimeIntervals.length > 0 && <Field label={t('Active during', 'Активен')}>
                <Names values={route.activeTimeIntervals} />
              </Field>}
              {route.muteTimeIntervals.length > 0 && <Field label={t('Muted during', 'Заглушён')}>
                <Names values={route.muteTimeIntervals} />
              </Field>}
            </dl>
            <dl className="flex flex-wrap gap-x-4 rounded bg-muted/50 px-2 py-1">
              {[[t('Wait', 'Ожидание'), route.groupWait], [t('Interval', 'Интервал'), route.groupInterval],
                [t('Repeat', 'Повтор'), route.repeatInterval]].map(([label, value]) =>
                <div key={label} className="flex gap-1">
                  <dt className="text-muted-foreground">{label}</dt>
                  <dd className="font-medium">{value}</dd>
                </div>)}
            </dl>
            <div className="flex flex-wrap gap-x-3 text-muted-foreground">
              <span>{route.sendResolved ? t('Notify on resolution', 'Уведомлять об устранении') : t('No resolution notice', 'Без уведомления об устранении')}</span>
              {route.continue && <span className="text-primary">{t('Continue matching', 'Продолжить поиск')}</span>}
              {route.bypass && <span className="text-primary">{t('Bypass incident coverage', 'В обход инцидентов')}</span>}
            </div>
          </div>
        </li>
      })}
    </ol>
    {limit < policy.routes.length && <button type="button" className="w-full p-2 font-medium hover:bg-muted"
      onClick={() => setLimit(limit + 10)}>{t('Show more routes', 'Показать ещё маршруты')} ({limit}/{policy.routes.length})</button>}
  </div>
}
