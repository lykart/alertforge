import { Dropdown } from '../components/ui/select'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { flexRender, getCoreRowModel, useReactTable, type ColumnDef } from '@tanstack/react-table'
import { ChevronRight, Clock3, Search, SlidersHorizontal, X } from 'lucide-react'
import { Link, useLocation, useSearchParams } from 'react-router-dom'
import { api, unwrap, type Alert } from '../api'
import { Muted } from '../components/Suppression'
import { useT } from '../i18n'
import { DateTimeField, useZone, useZoneLabel, wallTime } from '../time'
import { alertName, button, Feedback, Heading, HistoryNotice, Pager, panel, Severity, Status, Timestamp, usePaging } from './shared'

const field = 'block min-h-9 w-full min-w-0 rounded-md border border-input bg-card px-2 py-1.5 text-sm text-foreground'

function filterInstant(value: string) {
  if (!value || value.endsWith('Z')) return value
  return value.length === 16 ? `${value}:00Z` : `${value}Z`
}

function filterParam(iso: string) {
  const utc = iso.replace(/(?:\.000)?Z$/, '')
  return utc.length === 19 && utc.endsWith(':00') ? utc.slice(0, 16) : utc
}

function Filters() {
  const t = useT()
  const zone = useZone()
  const zoneLabel = useZoneLabel()
  const statuses = new Map([
    ['firing', t('Firing', 'Активные')], ['resolved', t('Resolved', 'Завершённые')],
    ['expired', t('Expired', 'Истёкшие')], ['superseded', t('Superseded', 'Заменённые')],
  ])
  const names = new Map([
    ['status', t('Status', 'Статус')], ['muted', t('Muted', 'Подавление')], ['source', t('Source', 'Источник')],
    ['from', t('From', 'С')], ['to', t('Before', 'До')], ['label', t('Label', 'Метка')],
  ])
  const [params, setParams] = useSearchParams()
  const [error, setError] = useState<'' | 'labels' | 'range'>('')
  const [open, setOpen] = useState(false)
  const toggle = useRef<HTMLButtonElement>(null)
  const [reset, setReset] = useState(0)
  const active = [...params].filter(([key, value]) => names.has(key) && value)
  const advanced = new URLSearchParams(params)
  advanced.delete('status')
  advanced.delete('muted')

  function select(key: string, value: string) {
    const next = new URLSearchParams(params)
    if (value) next.set(key, value)
    else next.delete(key)
    update(next)
  }

  function update(next: URLSearchParams) {
    setError('')
    setParams(next)
  }

  function apply(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const value = (key: string) => String(form.get(key) ?? '')
    const labels = value('label').split('\n').filter(Boolean)
    const keys = labels.map(label => label.split('=')[0])
    if (labels.some(label => label.indexOf('=') < 1) || labels.length > 16 || new Set(keys).size !== labels.length) {
      setError('labels')
      return
    }
    if (value('from') && value('to') && Date.parse(value('from')) >= Date.parse(value('to'))) {
      setError('range')
      return
    }
    const next = new URLSearchParams()
    for (const key of ['status', 'muted']) {
      const current = params.get(key)
      if (current) next.set(key, current)
    }
    if (value('source')) next.set('source', value('source'))
    for (const key of ['from', 'to']) {
      if (value(key)) next.set(key, filterParam(value(key)))
    }
    for (const label of labels) next.append('label', label)
    update(next)
    setOpen(false)
    toggle.current?.focus()
  }

  return (
    <section aria-label={t('Alert filters', 'Фильтры алертов')} className={`${panel} @container p-2`}>
      <div className="flex flex-wrap items-center gap-2">
        <Dropdown label={t('Status', 'Статус')} value={params.get('status') ?? ''} className={`${field} max-w-40 flex-1 basis-32`}
          onChange={value => select('status', value)} options={[['', t('All statuses', 'Все статусы')], ...statuses]} />
        <Dropdown label={t('Suppression', 'Подавление')} value={params.get('muted') ?? ''} className={`${field} max-w-40 flex-1 basis-36`}
          onChange={value => select('muted', value)} options={[['', t('All alerts', 'Все алерты')],
            ['true', t('Muted', 'Подавленные')], ['false', t('Not muted', 'Без подавления')]]} />
        <button ref={toggle} type="button" className={button} aria-controls="alert-filters" aria-expanded={open}
          onClick={() => setOpen(!open)}>
          <SlidersHorizontal size={14} /> {t('Filters', 'Фильтры')} ({active.length})
        </button>
        {active.map(([key, value], i) => {
          const display = key === 'from' || key === 'to' ? `${wallTime(filterInstant(value), zone).replace('T', ' ')} ${zoneLabel}`
            : key === 'status' ? t(value, statuses.get(value) ?? value)
            : key === 'muted' && value === 'true' ? t('true', 'да')
            : key === 'muted' && value === 'false' ? t('false', 'нет') : value
          const text = key === 'label' ? value : `${names.get(key)}: ${display}`
          return (
            <button type="button" key={`${key}-${i}`} aria-label={t(`Remove ${text}`, `Убрать фильтр «${text}»`)}
              className="inline-flex min-h-8 max-w-full items-center gap-1 rounded-md border bg-muted px-2 text-left text-xs hover:bg-accent"
              onClick={() => {
                const next = new URLSearchParams(params)
                next.delete(key, value)
                update(next)
                toggle.current?.focus()
              }}>
              <span className="wrap-anywhere">{text}</span><X size={13} className="shrink-0" />
            </button>
          )
        })}
        {(open || active.length > 0) && (
          <button type="button" className="ml-auto min-h-9 px-2 text-sm font-medium hover:underline" onClick={() => {
            setReset(n => n + 1)
            update(new URLSearchParams())
            toggle.current?.focus()
          }}>{t('Reset', 'Сбросить')}</button>
        )}
      </div>
      <div id="alert-filters" hidden={!open}>
        <form key={`${reset}:${advanced}`} onSubmit={apply}
          className="mt-2 grid grid-cols-1 items-start gap-2 border-t pt-2 text-xs font-medium text-muted-foreground @xl:grid-cols-2 @5xl:grid-cols-[1fr_1.4fr_13rem_13rem_auto] [&>label]:min-w-0 [&>label>*]:mt-1">
          <label>{t('Source ID', 'ID источника')}
            <input name="source" defaultValue={params.get('source') ?? ''} className={field} placeholder={t('All sources', 'Все источники')} maxLength={64} />
          </label>
          <label>{t('Exact labels · one per line', 'Точные метки · по одной в строке')}
            <textarea name="label" rows={Math.min(4, Math.max(1, params.getAll('label').length))} className={field} defaultValue={params.getAll('label').join('\n')} placeholder={t('key=value', 'ключ=значение')} />
          </label>
          {['from', 'to'].map(bound => (
            <label key={bound}>
              {bound === 'from' ? t('Starts from', 'Начало с') : t('Starts before', 'Начало до')} ({zoneLabel})
              <DateTimeField name={bound} defaultValue={filterInstant(params.get(bound) ?? '')} className={field} />
            </label>
          ))}
          <button className="inline-flex min-h-9 items-center justify-center gap-2 rounded-md bg-primary px-3 text-sm text-primary-foreground hover:opacity-90 @xl:col-span-2 @5xl:col-span-1 @5xl:mt-5">
            <Search size={15} /> {t('Apply filters', 'Применить')}
          </button>
          {error && <span role="alert" className="col-span-full text-destructive">{error === 'labels'
            ? t('Use one key=value per line, with up to 16 distinct keys.', 'Укажите по одной паре ключ=значение в строке. До 16 ключей без повторов.')
            : t('The start of the range must be earlier than the end.', 'Начало периода должно быть раньше конца.')}</span>}
        </form>
      </div>
    </section>
  )
}

function AlertLink({ alert }: { alert: Alert }) {
  const location = useLocation()
  const summary = alert.annotations['summary']
  const target = [alert.labels.service, alert.labels.instance].filter(Boolean).join(' · ')
  return (
    <Link to={`/alerts/${alert.id}`} state={{ search: location.search, listCursors: location.state?.cursors }}
      className="block rounded-sm text-xs text-muted-foreground wrap-anywhere after:absolute after:inset-0 hover:underline">
      <span className="line-clamp-2 text-[13px] leading-5 font-semibold text-foreground">{alertName(alert)}</span>
      {alert.status === 'firing' && <Muted id={alert.id} />}
      {target && <span className="line-clamp-2">{target}</span>}
      {summary && summary !== target && <span className="line-clamp-1">{summary}</span>}
      <span className="block @4xl:hidden">{alert.sourceId}</span>
      <span className="block @2xl:hidden"><Timestamp value={alert.startsAt} /></span>
    </Link>
  )
}

function Duration({ alert }: { alert: Alert }) {
  const t = useT()
  const firing = alert.status === 'firing'
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    if (!firing) return
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [firing])
  const end = firing ? now : Date.parse(alert.endsAt ?? '')
  const seconds = Math.max(0, Math.floor((end - Date.parse(alert.startsAt)) / 1000))
  if (!Number.isFinite(seconds)) return <>—</>
  const minutes = Math.floor(seconds / 60)
  const hours = Math.floor(minutes / 60)
  const text = hours >= 24 ? `${Math.floor(hours / 24)}${t('d', 'д')} ${hours % 24}${t('h', 'ч')}`
    : hours ? `${hours}${t('h', 'ч')} ${minutes % 60}${t('m', 'м')}`
    : minutes ? `${minutes}${t('m', 'м')} ${seconds % 60}${t('s', 'с')}` : `${seconds}${t('s', 'с')}`
  return (
    <span className="inline-flex items-center gap-1 whitespace-nowrap" title={`${seconds}${t('s', 'с')}`}>
      <Clock3 size={12} aria-hidden="true" className="text-muted-foreground @2xl:hidden" />
      {text}
    </span>
  )
}

function columnTitle(english: string, russian: string) {
  return function Header() {
    const t = useT()
    return t(english, russian)
  }
}

const columns: ColumnDef<Alert>[] = [
  { id: 'Alert', header: columnTitle('Alert', 'Алерт'), cell: ({ row }) => <AlertLink alert={row.original} /> },
  { id: 'Status', header: columnTitle('Status', 'Статус'), cell: ({ row }) => <Status status={row.original.status} /> },
  { id: 'Severity', header: columnTitle('Severity', 'Важность'), cell: ({ row }) => <Severity value={row.original.labels.severity} /> },
  { id: 'Duration', header: columnTitle('Duration', 'Длительность'), cell: ({ row }) => <Duration alert={row.original} /> },
  { header: columnTitle('Source', 'Источник'), accessorKey: 'sourceId' },
  { id: 'startsAt', header: columnTitle('Started ↓', 'Начало ↓'), cell: ({ row }) => <Timestamp value={row.original.startsAt} /> },
  { id: 'lastSeenAt', header: columnTitle('Last seen', 'Последний раз'), cell: ({ row }) => <Timestamp value={row.original.lastSeenAt} /> },
  { id: 'open', header: () => null, cell: () => <ChevronRight className="text-muted-foreground" size={16} /> },
]
const widths = [
  'row-span-3 min-w-0', '@2xl:w-30', '@2xl:w-26', '@2xl:w-28',
  'hidden @4xl:table-cell @4xl:w-1/7', 'hidden @2xl:table-cell @2xl:w-42',
  'hidden @5xl:table-cell @5xl:w-42', 'hidden @4xl:table-cell @4xl:w-9',
]

function AlertTable({ data }: { data: Alert[] }) {
  const t = useT()
  const table = useReactTable({ data, columns, getCoreRowModel: getCoreRowModel(), getRowId: alert => alert.id })
  return (
    <div className={`${panel} @container overflow-hidden`}>
      <table aria-label={t('Alerts', 'Алерты')} className="block w-full table-fixed text-left text-xs @2xl:table">
        <thead className="border-b bg-muted text-muted-foreground @max-2xl:sr-only">
          {table.getHeaderGroups().map(group => (
            <tr key={group.id}>
              {group.headers.map((header, i) => (
                <th scope="col" key={header.id} className={`px-2.5 py-2 font-medium ${widths[i]}`}>
                  {flexRender(header.column.columnDef.header, header.getContext())}
                </th>
              ))}
            </tr>
          ))}
        </thead>
        <tbody className="block divide-y divide-border @2xl:table-row-group">
          {table.getRowModel().rows.map(row => (
            <tr key={row.id} className="relative grid grid-cols-[minmax(0,1fr)_6.5rem] items-center gap-x-2 gap-y-1 px-2.5 py-2 hover:bg-muted/60 @2xl:table-row">
              {row.getVisibleCells().map((cell, i) => (
                <td key={cell.id} className={`wrap-anywhere @2xl:px-2.5 @2xl:py-2 ${widths[i]}`}>
                  {flexRender(cell.column.columnDef.cell, cell.getContext())}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export function Alerts() {
  const t = useT()
  const [params] = useSearchParams()
  const paging = usePaging()
  const label = params.getAll('label')
  const query = {
    ...paging.query,
    status: (params.get('status') || undefined) as Alert['status'] | undefined,
    muted: params.has('muted') ? params.get('muted') === 'true' : undefined,
    source: params.get('source') || undefined,
    label: label.length ? label : undefined,
    from: filterInstant(params.get('from') ?? '') || undefined,
    to: filterInstant(params.get('to') ?? '') || undefined,
  }
  const request = useQuery({
    queryKey: ['alerts', query],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/alerts', { params: { query }, signal })),
  })
  const page = request.data
  return (
    <div className="space-y-3">
      <Heading title={t('Alerts', 'Алерты')} description={t('Recorded occurrences, newest starts first.', 'Срабатывания по времени начала, сначала новые.')} request={request} />
      <Filters />
      {page && <HistoryNotice history={page.history} />}
      {page?.data.length && !request.error ? <AlertTable data={page.data} /> :
        <Feedback request={request} empty={params.size ? t('No alerts match these filters.', 'Нет алертов по этим фильтрам.') : t('No alert occurrences recorded.', 'Срабатываний пока нет.')} />}
      <Pager paging={paging} next={page?.nextCursor} />
    </div>
  )
}
