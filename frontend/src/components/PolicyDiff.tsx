import { AlertTriangle, ChevronLeft, ChevronRight } from 'lucide-react'
import { useMemo, useState } from 'react'
import type { components } from '../generated/schema'
import { useT, type Translate } from '../i18n'
import { button, panel, Timestamp } from '../pages/shared'

type Routing = components['schemas']['RoutingComparison']
type Correlation = components['schemas']['CorrelationComparison']
type Decision = components['schemas']['RoutingTrace']['decisions'][number]
type Members = Map<string, string>
type Row = { title: string; members: Members; values?: Record<string, string | number>; at?: string }
type Rows = Map<string, Row>
type Metric = [string, number, number]
type Change = { title: string; status: string; removed: string[]; added: string[]; fields: string[]; before?: string; after?: string }
type Result = { metrics: Metric[]; sections: [string, Change[]][] }

const actions = { open: 'открытие', update: 'обновление', repeat: 'повтор', escalate: 'эскалация', resolved: 'устранение' }
const key = (...parts: unknown[]) => JSON.stringify(parts)
const subject = ({ name, sourceId, id }: { name: string; sourceId: string; id: string }) =>
  [name, sourceId, id].filter(Boolean).join(' · ')

function difference(a: Members, b: Members) {
  return [...a].filter(([id]) => !b.has(id)).map(([, label]) => label)
}

function compare(a: Rows, b: Rows, t: Translate, includeStable = false) {
  const changes: Change[] = []
  for (const id of new Set([...a.keys(), ...b.keys()])) {
    const left = a.get(id), right = b.get(id)
    const oldMembers = left?.members ?? new Map<string, string>(), newMembers = right?.members ?? new Map<string, string>()
    const removed = difference(oldMembers, newMembers), added = difference(newMembers, oldMembers)
    const fields: string[] = []
    for (const name of Object.keys({ ...left?.values, ...right?.values }).sort()) {
      const x = left?.values?.[name], y = right?.values?.[name]
      if (x !== y) fields.push(`${name}: ${x ?? '—'} → ${y ?? '—'}`)
    }
    const changed = removed.length || added.length || fields.length || left?.at !== right?.at
    if (left && right && !changed && !includeStable) continue
    const status = !left ? t('Added', 'Добавлено') : !right ? t('Removed', 'Удалено')
      : changed ? t('Changed', 'Изменено') : t('Unchanged', 'Без изменений')
    if (left?.at && right?.at && left.at !== right.at) {
      const shift = (Date.parse(right.at) - Date.parse(left.at)) / 1000
      if (shift) fields.push(`${t('Time shift', 'Сдвиг времени')}: ${shift > 0 ? '+' : ''}${shift} ${t('s', 'с')}`)
    }
    if (left?.at && right?.at && !removed.length && !added.length) fields.push([...newMembers.values()].join(', '))
    if (left && right && !left.at && !left.values && changed) {
      const common = [...newMembers.keys()].find(member => oldMembers.has(member))
      if (common) fields.push(`${t('Present in both', 'В обеих версиях')}: ${newMembers.get(common)}`)
    }
    changes.push({ title: (right ?? left)!.title, status, removed, added, fields, before: left?.at, after: right?.at })
  }
  return changes
}

function correlation(report: Correlation, t: Translate): Result {
  function collect({ groups }: Correlation['baseline']) {
    const rows: Rows = new Map()
    let count = 0, isolated = 0
    for (const group of groups) {
      const labels = Object.keys(group.labels).sort().map(name => [name, group.labels[name]])
      const single = group.isolated ? group.members[0]?.occurrenceId : null
      const title = [group.rule, group.sourceId ?? t('Cross-source', 'Все источники'),
        ...labels.map(pair => pair.join('=')), single && `${t('Isolated', 'Изолировано')}: ${single}`].filter(Boolean).join(' · ')
      const members: Members = new Map()
      for (const m of group.members) {
        members.set(m.occurrenceId, [m.alertName, m.instance, m.sourceId, m.occurrenceId].filter(Boolean).join(' · '))
      }
      const values = Object.fromEntries(Object.entries(group.aggregates).map(([name, value]) => [`${t('Aggregate', 'Агрегат')} ${name}`, value]))
      rows.set(key(group.rule, group.sourceId, labels, single), {
        title, members, values: { ...values, [t('Window', 'Окно')]: group.window, [t('Members', 'Участники')]: group.count },
      })
      count += group.count
      if (group.isolated) isolated++
    }
    return { rows, count, isolated }
  }
  const a = collect(report.baseline), b = collect(report.candidate)
  const groups = t('Groups', 'Группы')
  return {
    metrics: [
      [groups, a.rows.size, b.rows.size],
      [t('Isolated groups', 'Изолированные группы'), a.isolated, b.isolated],
      [t('Group memberships', 'Участники групп'), a.count, b.count],
      [t('Skipped', 'Пропущено'), report.baseline.skipped, report.candidate.skipped],
    ],
    sections: [[groups, compare(a.rows, b.rows, t)]],
  }
}

type Group = Row & { scope: string; messages: Decision[] }

function trace({ decisions }: Routing['baseline'], unrouted: Routing['baselineUnrouted'], t: Translate) {
  const groups = new Map<string, Group>(), receivers: Rows = new Map(), missing: Rows = new Map()
  const counts = { open: 0, update: 0, repeat: 0, escalate: 0, resolved: 0 }
  for (const alert of unrouted) missing.set(alert.id, { title: subject(alert), members: new Map() })
  for (const d of decisions) {
    if (d.action === 'suppressed') continue
    const scope = key(d.route, d.target)
    const id = key(scope, d.groupId ?? d.subjects.map(s => s.id).sort())
    let group = groups.get(id)
    if (!group) {
      const title = `${d.route} · ${d.target === 'alert' ? t('Alerts', 'Алерты') : t('Incidents', 'Инциденты')}`
      group = { title, scope, members: new Map(), messages: [] }
      groups.set(id, group)
    }
    for (const s of d.subjects) group.members.set(s.id, subject(s))
    if (d.action === 'selected') continue
    counts[d.action]++
    group.messages.push(d)
    let receiver = receivers.get(d.receiver)
    if (!receiver) {
      receiver = { title: d.receiver, members: new Map() }
      receivers.set(d.receiver, receiver)
    }
    for (const s of d.subjects) receiver.members.set(key(d.target, s.id), subject(s))
  }
  return { groups, receivers, missing, counts }
}

// Group IDs are local to a trace. Pair groups by shared subjects within a route.
function align(a: Map<string, Group>, b: Map<string, Group>) {
  const index = new Map<string, string[]>()
  for (const [id, group] of a) {
    for (const member of group.members.keys()) {
      const k = key(group.scope, member)
      const ids = index.get(k) ?? []
      ids.push(id)
      index.set(k, ids)
    }
  }
  const result = new Map<string, Group>()
  for (const [id, group] of [...b].sort(([, x], [, y]) => y.members.size - x.members.size)) {
    const scores = new Map<string, number>()
    for (const member of group.members.keys()) {
      for (const match of index.get(key(group.scope, member)) ?? []) {
        if (!result.has(match)) scores.set(match, (scores.get(match) ?? 0) + 1)
      }
    }
    const best = [...scores].sort((x, y) => y[1] - x[1])[0]
    result.set(best?.[0] ?? `new:${id}`, group)
  }
  return result
}

function messages(groups: Map<string, Group>, other: Map<string, Group>, t: Translate) {
  const rows: Rows = new Map()
  for (const [id, group] of groups) {
    const slot = (d: Decision) => key(d.receiver, d.action, d.at)
    const shared = new Set(other.get(id)?.messages.map(slot))
    const sequence = new Map<string, number>()
    for (const d of group.messages) {
      const bucket = key(id, d.receiver, d.action, shared.has(slot(d)) ? d.at : null)
      const n = sequence.get(bucket) ?? 0
      sequence.set(bucket, n + 1)
      const action = t(d.action, actions[d.action as keyof typeof actions])
      rows.set(key(bucket, n), {
        title: `${action} · ${group.title} → ${d.receiver}`, at: d.at,
        members: new Map(d.subjects.map(s => [s.id, subject(s)])),
      })
    }
  }
  return rows
}

function routing(report: Routing, t: Translate): Result {
  const a = trace(report.baseline, report.baselineUnrouted, t)
  const b = trace(report.candidate, report.candidateUnrouted, t)
  const paired = align(a.groups, b.groups)
  const left = messages(a.groups, paired, t), right = messages(paired, a.groups, t)
  const planned = t('Planned notifications', 'Планируемые уведомления'), groups = t('Route groups', 'Группы маршрутизации')
  const receivers = t('Receivers', 'Получатели'), missing = t('Unrouted alerts', 'Алерты без маршрута')
  const metrics: Metric[] = [[planned, left.size, right.size]]
  for (const name of Object.keys(actions) as (keyof typeof actions)[]) {
    metrics.push([t(name, actions[name]), a.counts[name], b.counts[name]])
  }
  metrics.push([groups, a.groups.size, b.groups.size], [receivers, a.receivers.size, b.receivers.size],
    [missing, a.missing.size, b.missing.size])
  return { metrics, sections: [
    [missing, compare(a.missing, b.missing, t, true)],
    [receivers, compare(a.receivers, b.receivers, t)],
    [groups, compare(a.groups, paired, t)],
    [planned, compare(left, right, t)],
  ] }
}

function Changes({ title, rows }: { title: string; rows: Change[] }) {
  const t = useT()
  const [page, setPage] = useState({ rows, start: 0 })
  const start = page.rows === rows ? page.start : 0
  const end = Math.min(start + 10, rows.length)
  if (!rows.length) return null
  return <>
    <header className="flex flex-wrap items-center justify-between gap-2 border-t bg-muted/50 px-3 py-2">
      <h3 className="font-semibold">{title} ({rows.length})</h3>
      {rows.length > 10 && <nav aria-label={title} className="flex items-center gap-2">
        <button type="button" className={button} disabled={!start} aria-label={t('Previous page', 'Предыдущая страница')}
          onClick={() => setPage({ rows, start: start - 10 })}><ChevronLeft size={15} /></button>
        <span aria-live="polite">{start + 1}–{end} {t('of', 'из')} {rows.length}</span>
        <button type="button" className={button} disabled={end === rows.length} aria-label={t('Next page', 'Следующая страница')}
          onClick={() => setPage({ rows, start: end })}><ChevronRight size={15} /></button>
      </nav>}
    </header>
    <ul className="divide-y">
      {rows.slice(start, end).map(({ title, status, fields, before, after, removed, added }, i) => (
        <li className="grid gap-1 px-3 py-2 @2xl:grid-cols-[1fr_2fr]" key={start + i}>
          <div><span className="mr-2 rounded bg-muted px-1.5 py-0.5">{status}</span><strong>{title}</strong></div>
          <div className="min-w-0 space-y-1">
            {(before || after) && <p>{before ? <Timestamp value={before} /> : '—'} → {after ? <Timestamp value={after} /> : '—'}</p>}
            {!!fields.length && <p>{fields.join(' · ')}</p>}
            <div className="max-h-48 overflow-y-auto font-mono">
              {removed.map((item, index) => <p key={index} className="text-destructive">− {item}</p>)}
              {added.map((item, index) => <p key={index} className="text-emerald-700 dark:text-emerald-300">+ {item}</p>)}
            </div>
          </div>
        </li>
      ))}
    </ul>
  </>
}

export function PolicyDiff({ report }: { report: Routing | Correlation }) {
  const t = useT()
  const { metrics, sections } = useMemo(() => 'baselineUnrouted' in report
    ? routing(report, t) : correlation(report, t), [report, t])
  const baseline = t('Baseline', 'Исходная'), candidate = t('Candidate', 'Новая')
  const warnings = [...report.baseline.warnings.map(w => `${baseline}: ${w}`), ...report.candidate.warnings.map(w => `${candidate}: ${w}`)]
  return (
    <section aria-label={t('Policy comparison results', 'Результаты сравнения политик')} className={`${panel} @container min-w-0 text-xs wrap-anywhere`}>
      {!!warnings.length && <aside role="alert" className="flex gap-2 bg-amber-500/10 p-3 text-amber-900 dark:text-amber-200">
        <AlertTriangle size={16} className="shrink-0" />
        <ul>{warnings.map((warning, i) => <li key={i}>{warning}</li>)}</ul>
      </aside>}
      <table className="w-full text-right tabular-nums [&_td]:px-2 [&_th]:px-2 [&_th]:py-1">
        <thead className="bg-muted/50"><tr>
          <th className="text-left">{t('Metric', 'Показатель')}</th><th>{baseline}</th><th>{candidate}</th><th>Δ</th>
        </tr></thead>
        <tbody>{metrics.map(([label, a, b]) => (
          <tr key={label} className="border-t">
            <th scope="row" className="text-left font-medium">{label}</th><td>{a}</td><td>{b}</td>
            <td className={a === b ? 'text-muted-foreground' : 'font-semibold'}>{b > a && '+'}{b - a}</td>
          </tr>
        ))}</tbody>
      </table>
      {'baselineUnrouted' in report && <p className="border-t px-3 py-2 text-muted-foreground">
        {t('Counts are planned messages before delivery and retries. Alerts covered by routed incidents count as routed.',
          'Учтены планируемые сообщения до отправки и повторных попыток. Алерты, переданные в составе инцидента, считаются маршрутизированными.')}
      </p>}
      {sections.every(([, rows]) => !rows.length) && metrics.every(([, a, b]) => a === b) &&
        <p role="status" className="border-t p-3 text-muted-foreground">{t('No changes.', 'Без изменений.')}</p>}
      {sections.map(([title, rows]) => <Changes key={title} title={title} rows={rows} />)}
    </section>
  )
}
