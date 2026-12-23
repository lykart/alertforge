import { useQuery } from '@tanstack/react-query'
import { ChevronRight } from 'lucide-react'
import { Link } from 'react-router-dom'
import { api, unwrap, type Source } from '../api'
import { Companion } from './Companion'
import { Feedback, Heading, HistoryNotice, Pager, panel, Timestamp, usePaging } from './shared'

const columns = 'grid items-center gap-x-3 gap-y-1 px-3 py-2 sm:grid-cols-[minmax(0,1fr)_10rem_5rem_5rem_1rem]'

function SourceRow({ source }: { source: Source }) {
  return (
    <li>
      <Link to={`/alerts?source=${encodeURIComponent(source.id)}`}
        className={`${columns} group grid-cols-[1fr_auto_1rem] text-xs wrap-anywhere tabular-nums hover:bg-muted/60 focus-visible:-outline-offset-2 sm:text-sm`}>
        <span className="col-span-2 font-mono text-[13px] font-medium group-hover:underline sm:col-span-1">{source.id}</span>
        <span className="col-span-full text-xs text-muted-foreground sm:col-span-1">
          <span className="sm:hidden">Last seen </span><Timestamp value={source.lastSeenAt} /><span className="sm:hidden"> UTC</span>
        </span>
        <span className={`font-semibold sm:text-right ${source.active ? 'text-destructive' : 'text-muted-foreground'}`}>
          <span className="sm:sr-only">Active: </span>{source.active.toLocaleString('en')}
        </span>
        <span className="col-span-2 text-right sm:col-span-1"><span className="sm:sr-only">Total: </span>{source.total.toLocaleString('en')}</span>
        <ChevronRight size={16} className="col-start-3 row-start-1 text-muted-foreground group-hover:text-primary sm:col-auto sm:row-auto" />
      </Link>
    </li>
  )
}

export function Sources() {
  const paging = usePaging()
  const request = useQuery({
    queryKey: ['sources', paging.query],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/sources', { params: { query: paging.query }, signal })),
  })
  const companion = useQuery({
    queryKey: ['companion'],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/companion', { signal })),
  })
  const page = request.data
  return (
    <div className="space-y-3">
      <Heading title="Sources" description="Current alert counts by source. Select a source to view its history." request={{
        isFetching: request.isFetching || companion.isFetching,
        error: request.error ?? companion.error,
        refetch: () => Promise.all([request.refetch(), companion.refetch()]),
      }} />
      {page && <HistoryNotice history={page.history} />}
      {companion.error ? <Feedback request={companion} /> : companion.data && <Companion status={companion.data} />}
      {page?.data.length && !request.error ? (
        <section className={`${panel} overflow-hidden`}>
          <div className={`${columns} max-sm:hidden border-b bg-muted/60 text-right text-xs font-medium text-muted-foreground`}>
            <span className="text-left">Source ID</span>
            <span className="text-left">Last seen (UTC)</span>
            <span>Active</span>
            <span>Total</span>
          </div>
          <ul className="divide-y divide-border">
            {page.data.map(source => <SourceRow key={source.id} source={source} />)}
          </ul>
        </section>
      ) : <Feedback request={request} empty="No sources observed yet." />}
      <Pager paging={paging} next={page?.nextCursor} />
    </div>
  )
}
