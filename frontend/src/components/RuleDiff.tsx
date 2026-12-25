import { AlertTriangle, ChevronLeft, ChevronRight, ExternalLink } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import type { components } from '../generated/schema'
import { useT } from '../i18n'
import { changeName } from '../pages/Timeline'
import { button, panel, Timestamp } from '../pages/shared'
import { useZoneLabel } from '../time'

type Report = components['schemas']['RuleComparison']
type Simulation = Report['rows'][number]['simulation']
const pageSize = 10
const statuses = { firing: 'Активен', resolved: 'Завершён', expired: 'Истёк', superseded: 'Заменён' }

function Matches({ title, items, sign }: {
  title: string
  items: Simulation['baseline']
  sign?: '+' | '−'
}) {
  const t = useT()
  const [limit, setLimit] = useState(10)
  const more = Math.min(25, items.length - limit)
  const tone = sign === '+' ? 'text-emerald-700 dark:text-emerald-300' : sign ? 'text-destructive' : ''
  return (
    <div className={`min-w-0 ${tone}`}>
      <h4 className="font-medium">{title} ({items.length})</h4>
      {!items.length && <p className="text-muted-foreground">{t('No matches', 'Нет совпадений')}</p>}
      <ol className="mt-1 space-y-0.5 font-mono">
        {items.slice(0, limit).map(({ name, receiver }, index) => (
          <li key={index} className="flex gap-2">
            <span aria-hidden="true">{sign ?? `${index + 1}.`}</span>
            <span>{name}{receiver && <span className="text-muted-foreground"> → {receiver}</span>}</span>
          </li>
        ))}
      </ol>
      {items.length > limit && (
        <button type="button" className="py-2 text-primary hover:underline" onClick={() => setLimit(limit + 25)}>
          {t(`Show ${more} more`, `Показать ещё ${more}`)}
        </button>
      )}
    </div>
  )
}

function Changes({ simulation }: { simulation: Simulation }) {
  const t = useT()
  const { baseline, candidate, added, removed, changed } = simulation
  if (!changed) return baseline.length
    ? <Matches title={t('Unchanged', 'Без изменений')} items={baseline} />
    : <p className="text-muted-foreground">{t('No matches in either rule set.', 'Совпадений нет ни в одном наборе правил.')}</p>

  const reordered = !added.length && !removed.length
  const columns = 'grid gap-3 @md:grid-cols-2'
  return (
    <div className="space-y-2">
      {reordered ? <p className="font-medium text-accent-foreground">{t('Reordered', 'Порядок изменён')}</p> : (
        <div className={columns}>
          {!!removed.length && <Matches title={t('Removed', 'Удалено')} items={removed} sign="−" />}
          {!!added.length && <Matches title={t('Added', 'Добавлено')} items={added} sign="+" />}
        </div>
      )}
      <details open={reordered}>
        <summary className="cursor-pointer text-muted-foreground hover:text-foreground">
          {t('Baseline', 'Исходный набор')} ({baseline.length}) → {t('Candidate', 'Новый набор')} ({candidate.length})
        </summary>
        <div className={`${columns} mt-2 rounded-md bg-muted p-2`}>
          <Matches title={t('Baseline', 'Исходный набор')} items={baseline} />
          <Matches title={t('Candidate', 'Новый набор')} items={candidate} />
        </div>
      </details>
    </div>
  )
}

export function RuleDiff({ report }: { report: Report }) {
  const t = useT()
  const zone = useZoneLabel()
  const region = useRef<HTMLElement>(null)
  useEffect(() => {
    const node = region.current
    if (node && node.getBoundingClientRect().top > window.innerHeight - 200) {
      node.scrollIntoView({ block: 'start' })
    }
  }, [report])
  const [onlyChanged, setOnlyChanged] = useState(true)
  const [page, setPage] = useState({ report, offset: 0 })
  const rows = useMemo(() => onlyChanged
    ? report.rows.filter(row => row.simulation.changed)
    : report.rows, [report, onlyChanged])
  const start = page.report === report ? page.offset : 0
  const end = Math.min(start + pageSize, rows.length)

  return (
    <section ref={region} aria-label={t('Rule comparison', 'Сравнение правил')} className={`${panel} @container min-w-0 scroll-mt-3 text-xs wrap-anywhere`}>
      <header className="flex flex-wrap items-center justify-between gap-2 p-3">
        <div>
          <h2 className="text-sm font-semibold">{t('Simulated matches', 'Совпадения при моделировании')}</h2>
          <p className="mt-1 text-muted-foreground">
            <Timestamp value={report.from} /> – <Timestamp value={report.to} /> {zone}
          </p>
        </div>
        <strong className="text-sm">{t(`${report.changedRows} of ${report.rows.length} rows changed`, `Изменено строк: ${report.changedRows} из ${report.rows.length}`)}</strong>
      </header>
      {!!report.warnings.length && (
        <div role="alert" className="flex gap-2 border-t bg-accent p-3 text-accent-foreground">
          <AlertTriangle size={16} className="shrink-0" />
          <ul className="space-y-1">{report.warnings.map((warning, i) => <li key={i}>{warning}</li>)}</ul>
        </div>
      )}
      {!!report.rows.length && (
        <div className="flex flex-wrap items-center justify-between gap-2 border-t bg-background px-3 py-1">
          <label className="flex min-h-9 cursor-pointer items-center gap-2 font-medium">
            <input type="checkbox" className="size-4 accent-primary" checked={onlyChanged}
              onChange={event => {
                setOnlyChanged(event.target.checked)
                setPage({ report, offset: 0 })
              }} />
            {t('Only changed', 'Только изменения')}
          </label>
          {rows.length > pageSize && (
            <nav aria-label={t('Comparison pages', 'Страницы сравнения')} className="flex items-center gap-2">
              <button type="button" className={button} aria-label={t('Previous comparison page', 'Предыдущая страница сравнения')} disabled={!start}
                onClick={() => setPage({ report, offset: start - pageSize })}><ChevronLeft size={15} /></button>
              <span aria-live="polite">{t(`${start + 1}–${end} of ${rows.length}`, `${start + 1}–${end} из ${rows.length}`)}</span>
              <button type="button" className={button} aria-label={t('Next comparison page', 'Следующая страница сравнения')} disabled={end === rows.length}
                onClick={() => setPage({ report, offset: end })}><ChevronRight size={15} /></button>
            </nav>
          )}
        </div>
      )}
      {!rows.length && (
        <p role="status" className="border-t p-4 text-muted-foreground">
          {report.rows.length
            ? t('No changes. Clear “Only changed” to inspect all rows.', 'Изменений нет. Снимите флажок «Только изменения», чтобы увидеть все строки.')
            : t('No replay rows in this interval.', 'За этот период нет записей для воспроизведения.')}
        </p>
      )}
      <ol start={start + 1}>
        {rows.slice(start, end).map(({ occurrenceId, alertName, sourceId, sequence, observedAt, initial, kind, status, simulation }) => (
          <li key={`${occurrenceId}:${sequence}`} className="grid gap-3 border-t p-3 @2xl:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]">
            <div className="space-y-1">
              <h3 className="flex flex-wrap items-center gap-x-2 font-medium">
                <span className="text-sm font-semibold">{alertName || sourceId}</span>
                <span className="font-mono">#{sequence}</span>
                {initial && <span className="rounded bg-muted px-1.5 py-0.5">{t('Initial', 'Начальное состояние')}</span>}
                <span className="first-letter:uppercase">{changeName(t, kind)}</span>
                <span className="text-muted-foreground">{t(status, statuses[status] ?? status)}</span>
              </h3>
              <Link to={`/alerts/${encodeURIComponent(occurrenceId)}`} target="_blank" rel="noopener noreferrer"
                className="block font-mono text-primary hover:underline">
                {sourceId} / {occurrenceId.slice(0, 8)} <ExternalLink size={12} className="inline" />
                <span className="sr-only"> {t('timeline (opens in a new tab)', 'история (откроется в новой вкладке)')}</span>
              </Link>
              <p className="text-muted-foreground"><Timestamp value={observedAt} /></p>
            </div>
            <Changes simulation={simulation} />
          </li>
        ))}
      </ol>
    </section>
  )
}
