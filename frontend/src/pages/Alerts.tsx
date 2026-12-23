import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { flexRender, getCoreRowModel, useReactTable, type ColumnDef } from '@tanstack/react-table'
import { ChevronRight, Clock3, Search, SlidersHorizontal, X } from 'lucide-react'
import { Link, useLocation, useSearchParams } from 'react-router-dom'
import { api, unwrap, type Alert } from '../api'
import { Muted } from '../components/Suppression'
import { alertName, button, Feedback, Heading, HistoryNotice, Pager, panel, Severity, Status, Timestamp, usePaging } from './shared'

const statuses: Alert['status'][] = ['firing', 'resolved', 'expired', 'superseded']
const field = 'block min-h-9 w-full min-w-0 rounded-md border border-input bg-card px-2 py-1.5 text-sm text-foreground'
const names = new Map([['status', 'Status'], ['muted', 'Muted'], ['source', 'Source'], ['from', 'From'], ['to', 'Before'], ['label', 'Label']])

function Filters() {
  const [params, setParams] = useSearchParams()
  const [error, setError] = useState('')
  const [open, setOpen] = useState(false)
  const toggle = useRef<HTMLButtonElement>(null)
  const formRef = useRef<HTMLFormElement>(null)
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
      setError('Use one key=value per line, with up to 16 distinct keys.')
      return
    }
    if (value('from') && value('to') && value('from') >= value('to')) {
      setError('The start of the range must be earlier than the end.')
      return
    }
    const next = new URLSearchParams()
    for (const key of ['status', 'muted']) {
      const current = params.get(key)
      if (current) next.set(key, current)
    }
    for (const key of ['source', 'from', 'to']) {
      if (value(key)) next.set(key, value(key))
    }
    for (const label of labels) next.append('label', label)
    update(next)
    setOpen(false)
    toggle.current?.focus()
  }

  return (
    <section aria-label="Alert filters" className={`${panel} @container p-2`}>
      <div className="flex flex-wrap items-center gap-2">
        <select aria-label="Status" name="status" value={params.get('status') ?? ''} className={`${field} max-w-40 flex-1`}
          onChange={event => select('status', event.target.value)}>
          <option value="">All statuses</option>
          {statuses.map(status => <option value={status} key={status}>{status[0].toUpperCase() + status.slice(1)}</option>)}
        </select>
        <select aria-label="Suppression" value={params.get('muted') ?? ''} className={`${field} max-w-40 flex-1`}
          onChange={event => select('muted', event.target.value)}>
          <option value="">All alerts</option>
          <option value="true">Muted</option>
          <option value="false">Not muted</option>
        </select>
        <button ref={toggle} type="button" className={button} aria-controls="alert-filters" aria-expanded={open}
          onClick={() => setOpen(!open)}>
          <SlidersHorizontal size={14} /> Filters ({active.length})
        </button>
        {active.map(([key, value], i) => {
          const display = key === 'from' || key === 'to' ? `${value.replace('T', ' ')} UTC` : value
          const text = key === 'label' ? value : `${names.get(key)}: ${display}`
          return (
            <button type="button" key={`${key}-${i}`} aria-label={`Remove ${text}`}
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
            formRef.current?.reset()
            update(new URLSearchParams())
            toggle.current?.focus()
          }}>Reset</button>
        )}
      </div>
      <div id="alert-filters" hidden={!open}>
        <form ref={formRef} key={advanced.toString()} onSubmit={apply}
          className="mt-2 grid grid-cols-1 items-start gap-2 border-t pt-2 text-xs font-medium text-muted-foreground @xl:grid-cols-2 @5xl:grid-cols-[1fr_1.4fr_13rem_13rem_auto] [&>label]:min-w-0 [&>label>*]:mt-1">
          <label>Source ID
            <input name="source" defaultValue={params.get('source') ?? ''} className={field} placeholder="All sources" maxLength={64} />
          </label>
          <label>Exact labels · one per line
            <textarea name="label" rows={Math.min(4, Math.max(1, params.getAll('label').length))} className={field} defaultValue={params.getAll('label').join('\n')} placeholder="key=value" />
          </label>
          {['from', 'to'].map(bound => (
            <label key={bound}>
              {bound === 'from' ? 'Starts from' : 'Starts before'} (UTC)
              <input type="datetime-local" name={bound} defaultValue={params.get(bound) ?? ''} className={field} />
            </label>
          ))}
          <button className="inline-flex min-h-9 items-center justify-center gap-2 rounded-md bg-primary px-3 text-sm text-primary-foreground hover:opacity-90 @xl:col-span-2 @5xl:col-span-1 @5xl:mt-5">
            <Search size={15} /> Apply filters
          </button>
          {error && <span role="alert" className="col-span-full text-destructive">{error}</span>}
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
      <span className="block @2xl:hidden"><Timestamp value={alert.startsAt} /> UTC</span>
    </Link>
  )
}

function Duration({ alert }: { alert: Alert }) {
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
  const text = hours >= 24 ? `${Math.floor(hours / 24)}d ${hours % 24}h`
    : hours ? `${hours}h ${minutes % 60}m`
    : minutes ? `${minutes}m ${seconds % 60}s` : `${seconds}s`
  return (
    <span className="inline-flex items-center gap-1 whitespace-nowrap" title={`${seconds}s`}>
      <Clock3 size={12} aria-hidden="true" className="text-muted-foreground @2xl:hidden" />
      {text}
    </span>
  )
}

const columns: ColumnDef<Alert>[] = [
  { header: 'Alert', cell: ({ row }) => <AlertLink alert={row.original} /> },
  { header: 'Status', cell: ({ row }) => <Status status={row.original.status} /> },
  { header: 'Severity', cell: ({ row }) => <Severity value={row.original.labels.severity} /> },
  { header: 'Duration', cell: ({ row }) => <Duration alert={row.original} /> },
  { header: 'Source', accessorKey: 'sourceId' },
  { header: 'Started ↓ (UTC)', cell: ({ row }) => <Timestamp value={row.original.startsAt} /> },
  { header: 'Last seen (UTC)', cell: ({ row }) => <Timestamp value={row.original.lastSeenAt} /> },
  { id: 'open', header: () => null, cell: () => <ChevronRight className="text-muted-foreground" size={16} /> },
]
const widths = [
  'row-span-3 min-w-0', '@2xl:w-30', '@2xl:w-26', '@2xl:w-22',
  'hidden @4xl:table-cell @4xl:w-1/7', 'hidden @2xl:table-cell @2xl:w-42',
  'hidden @5xl:table-cell @5xl:w-42', 'hidden @4xl:table-cell @4xl:w-9',
]

function AlertTable({ data }: { data: Alert[] }) {
  const table = useReactTable({ data, columns, getCoreRowModel: getCoreRowModel(), getRowId: alert => alert.id })
  return (
    <div className={`${panel} @container overflow-hidden`}>
      <table aria-label="Alerts" className="block w-full table-fixed text-left text-xs @2xl:table">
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
  const [params] = useSearchParams()
  const paging = usePaging()
  const label = params.getAll('label')
  const query = {
    ...paging.query,
    status: (params.get('status') || undefined) as Alert['status'] | undefined,
    muted: params.has('muted') ? params.get('muted') === 'true' : undefined,
    source: params.get('source') || undefined,
    label: label.length ? label : undefined,
    from: params.get('from') ? `${params.get('from')}:00Z` : undefined,
    to: params.get('to') ? `${params.get('to')}:00Z` : undefined,
  }
  const request = useQuery({
    queryKey: ['alerts', query],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/alerts', { params: { query }, signal })),
  })
  const page = request.data
  return (
    <div className="space-y-3">
      <Heading title="Alerts" description="Recorded occurrences, newest starts first." request={request} />
      <Filters />
      {page && <HistoryNotice history={page.history} />}
      {page?.data.length && !request.error ? <AlertTable data={page.data} /> :
        <Feedback request={request} empty={params.size ? 'No alerts match these filters.' : 'No alert occurrences recorded.'} />}
      <Pager paging={paging} next={page?.nextCursor} />
    </div>
  )
}
