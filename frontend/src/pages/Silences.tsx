import * as Dialog from '@radix-ui/react-dialog'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { History, Plus, X } from 'lucide-react'
import { useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { api, unwrap } from '../api'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { useSuppression } from '../components/Suppression'
import type { components } from '../generated/schema'
import { Feedback, Heading, panel, Timestamp } from './shared'

type Silence = components['schemas']['Silence']
type Matcher = Silence['matchers'][number]
type Action = { kind: 'create'; alertname: string } | { kind: 'edit' | 'expire'; silence: Silence }

const colors = {
  active: 'bg-blue-500/10 text-blue-700 dark:text-blue-300',
  pending: 'bg-amber-500/10 text-amber-800 dark:text-amber-300',
  expired: 'bg-muted text-muted-foreground',
} satisfies Record<Silence['status'], string>
const select = 'h-10 rounded-md border border-input bg-card px-2 text-sm'
const header = { 'X-AlertForge-Write': '1' } as const

function expression({ name, op, value }: Matcher) {
  return `${name}${op}${JSON.stringify(value)}`
}

function Summary({ silence }: { silence: Silence }) {
  return (
    <div className="min-w-0 space-y-1.5">
      <div className="flex flex-wrap items-center gap-1.5">
        <span className={`rounded-md px-2 py-0.5 font-medium capitalize ${colors[silence.status]}`}>
          {silence.status}
        </span>
        {silence.matchers.map((matcher, i) => (
          <code key={i} className="rounded bg-muted px-1.5 py-0.5 whitespace-pre-wrap">{expression(matcher)}</code>
        ))}
      </div>
      <p className="text-sm whitespace-pre-wrap">{silence.comment}</p>
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-muted-foreground">
        <span>Start <Timestamp value={silence.startsAt} /></span>
        <span>End <Timestamp value={silence.endsAt} /></span>
        {silence.expiredAt && <span>Expired <Timestamp value={silence.expiredAt} /></span>}
      </div>
      <p className="text-muted-foreground">
        Revision {silence.revision} by {silence.actor} · <Timestamp value={silence.updatedAt} />
      </p>
    </div>
  )
}

function Revisions({ id }: { id: string }) {
  const request = useQuery({
    queryKey: ['silences', id],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/silences/{id}', {
      params: { path: { id } }, signal,
    })),
  })
  return (
    <section className="mx-3 mb-3 border-l-2 border-primary bg-muted/40 px-3 py-2">
      <h3 className="mb-1 font-semibold">Revision history · <code>{id}</code></h3>
      {request.error || !request.data?.data.length ? (
        <Feedback request={request} empty="No revisions recorded." />
      ) : (
        <ol className="divide-y">
          {request.data.data.map(item => (
            <li className="py-3" key={item.revision}><Summary silence={item} /></li>
          ))}
        </ol>
      )}
    </section>
  )
}

function SilenceRow({ silence, writable, open }: {
  silence: Silence
  writable: boolean
  open: (action: Action) => void
}) {
  const [expanded, setExpanded] = useState(false)
  return (
    <li>
      <div className="grid items-start gap-3 p-3 @3xl:grid-cols-[1fr_auto]">
        <Summary silence={silence} />
        <div className="flex flex-wrap gap-1.5">
          <Button variant="ghost" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
            <History /> History
          </Button>
          {writable && silence.status !== 'expired' && (
            <>
              <Button variant="outline" onClick={() => open({ kind: 'edit', silence })}>Edit</Button>
              <Button variant="outline" onClick={() => open({ kind: 'expire', silence })}>Expire</Button>
            </>
          )}
        </div>
      </div>
      {expanded && <Revisions id={silence.id} />}
    </li>
  )
}

function dateInput(date: Date) {
  return date.toISOString().slice(0, 19)
}

function timestamp(input: string, original?: string) {
  if (original && input === dateInput(new Date(original))) return original
  return new Date(input + 'Z').toISOString()
}

function SilenceDialog({ action, close, saved }: {
  action: Action
  close: () => void
  saved: () => void
}) {
  const current = action.kind === 'create' ? undefined : action.silence
  const expiring = action.kind === 'expire'
  const [now] = useState(() => Date.now())
  const [startsAt, setStartsAt] = useState(() => dateInput(new Date(current?.startsAt ?? now)))
  const [endsAt, setEndsAt] = useState(() => dateInput(new Date(current?.endsAt ?? now + 3600000)))
  const [comment, setComment] = useState(current?.comment ?? '')
  const [matchers, setMatchers] = useState<Matcher[]>(() => action.kind === 'create'
    ? [{ name: 'alertname', op: '=', value: action.alertname }]
    : action.silence.matchers)

  function update(index: number, patch: Partial<Matcher>) {
    setMatchers(matchers.map((matcher, i) => i === index ? { ...matcher, ...patch } : matcher))
  }

  const write = useMutation({
    mutationFn: async () => {
      if (!expiring) {
        if (!comment.trim()) throw new Error('Enter a comment explaining the silence.')
        if (matchers.some(m => !m.name.trim())) throw new Error('Enter a label name for each matcher.')
        if (!(Date.parse(endsAt + 'Z') > Date.parse(startsAt + 'Z'))) throw new Error('End must be after start.')
        if (Date.parse(endsAt + 'Z') <= Date.now()) throw new Error('End must be in the future.')
      }
      const result = action.kind === 'expire'
        ? await api.POST('/api/v1/silences/{id}/expire', {
          params: { header, path: { id: action.silence.id } },
          body: { revision: action.silence.revision },
        })
        : await api.POST('/api/v1/silences', {
          params: { header },
          body: {
            id: current?.id, revision: current?.revision, matchers, comment: comment.trim(),
            startsAt: timestamp(startsAt, current?.startsAt),
            endsAt: timestamp(endsAt, current?.endsAt),
          },
        })
      switch (result.response.status) {
        case 400:
        case 422:
          throw new Error('Check label names, regular expressions and the UTC interval. At least one matcher must reject an empty value.')
        case 403:
          throw new Error('Your credentials do not allow silence changes.')
        case 404:
        case 409:
          throw new Error('This silence may have changed or expired. Close this dialog and refresh the list.')
      }
      return unwrap(result)
    },
    onSuccess: saved,
  })

  return (
    <Dialog.Root open onOpenChange={next => { if (!next && !write.isPending) close() }}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-30 bg-black/45" />
        <Dialog.Content className="fixed top-1/2 left-1/2 z-40 max-h-[92dvh] w-[min(40rem,94vw)] -translate-1/2 overflow-auto rounded-lg border bg-card p-4 text-sm wrap-anywhere sm:p-6">
          <Dialog.Title className="text-lg font-semibold">
            {expiring ? 'Expire silence?' : current ? 'Edit silence' : 'New silence'}
          </Dialog.Title>
          <Dialog.Description className="mt-1 mb-4 text-muted-foreground">
            {expiring ? 'This ends suppression immediately and cannot be undone. Times are in UTC.'
              : 'Mute notifications for alerts that match all of these conditions.'}
          </Dialog.Description>
          <form onSubmit={event => { event.preventDefault(); write.mutate() }}>
            <fieldset disabled={write.isPending} className="grid min-w-0 gap-4">
              {action.kind === 'expire' ? <Summary silence={action.silence} /> : (
                <>
                  <div className="min-w-0 space-y-2">
                    <div className="flex items-center justify-between gap-2">
                      <h3 className="font-medium">Matchers</h3>
                      <Button variant="outline" disabled={matchers.length >= 16}
                        onClick={() => setMatchers([...matchers, { name: '', op: '=', value: '' }])}>
                        <Plus /> Add matcher
                      </Button>
                    </div>
                    {matchers.map((matcher, i) => (
                      <div key={i} className="grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-2 font-mono sm:grid-cols-[minmax(0,1fr)_auto_minmax(0,1.5fr)_auto]">
                        <Input aria-label={`Label name ${i + 1}`} required placeholder="Label" value={matcher.name}
                          onChange={event => update(i, { name: event.target.value })} />
                        <select aria-label={`Operator ${i + 1}`} className={select} value={matcher.op}
                          onChange={event => update(i, { op: event.target.value as Matcher['op'] })}>
                          {['=', '!=', '=~', '!~'].map(op => <option key={op}>{op}</option>)}
                        </select>
                        <Input aria-label={`Value ${i + 1}`} className="col-span-3 row-start-2 sm:col-span-1 sm:row-auto"
                          placeholder={matcher.op.endsWith('~') ? 'Regular expression' : 'Value'} value={matcher.value}
                          onChange={event => update(i, { value: event.target.value })} />
                        <Button variant="ghost" size="icon" aria-label={`Remove matcher ${i + 1}`}
                          disabled={matchers.length === 1} onClick={() => setMatchers(matchers.filter((_, n) => n !== i))}>
                          <X />
                        </Button>
                      </div>
                    ))}
                  </div>
                  <div className="grid min-w-0 grid-cols-1 gap-3 sm:grid-cols-2">
                    <label className="grid min-w-0 gap-1">Start (UTC)
                      <Input type="datetime-local" step="1" required value={startsAt} onChange={event => setStartsAt(event.target.value)} />
                    </label>
                    <label className="grid min-w-0 gap-1">End (UTC)
                      <Input type="datetime-local" step="1" required value={endsAt} onChange={event => setEndsAt(event.target.value)} />
                    </label>
                  </div>
                  <label className="grid grid-cols-1 gap-1">Comment
                    <textarea required rows={2} className="rounded-md border border-input bg-background px-3 py-2"
                      placeholder="Why are notifications being muted?" value={comment} onChange={event => setComment(event.target.value)} />
                  </label>
                </>
              )}
              {write.error && <p role="alert" className="text-destructive">{write.error.message}</p>}
              <div className="flex flex-wrap justify-end gap-2">
                <Button variant="outline" onClick={close}>Cancel</Button>
                <Button type="submit">{expiring ? 'Expire silence' : current ? 'Save changes' : 'Create silence'}</Button>
              </div>
            </fieldset>
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

export default function Silences() {
  const suppression = useSuppression()
  const policy = suppression.data?.policy
  const client = useQueryClient()
  const [params, setParams] = useSearchParams()
  const alertname = params.get('alertname')
  const [action, setAction] = useState<Action>()
  const [status, setStatus] = useState('')
  const [filter, setFilter] = useState('')
  const request = useQuery({
    queryKey: ['silences'],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/silences', { signal })),
    refetchInterval: 15000,
  })
  const writable = request.data?.writable ?? false
  const query = filter.trim().toLowerCase()
  const rows = request.data?.data.filter(item =>
    (!status || item.status === status) && (!query ||
      [item.comment, item.actor, item.id, ...item.matchers.map(expression)].some(text => text.toLowerCase().includes(query)))) ?? []

  function close() {
    setAction(undefined)
    if (alertname) {
      const next = new URLSearchParams(params)
      next.delete('alertname')
      setParams(next, { replace: true })
    }
  }

  function saved() {
    close()
    setStatus('')
    setFilter('')
    void client.invalidateQueries({ queryKey: ['silences'] })
    void client.invalidateQueries({ queryKey: ['suppression'] })
  }

  return (
    <div className="space-y-4">
      <Heading title="Silences" description="Mute notifications by label. Silence times are in UTC." request={request} />
      {suppression.error && <p role="alert">Suppression state unavailable.</p>}
      {suppression.data && !suppression.data.enabled && <p className="text-sm text-muted-foreground">Notification planning is disabled.</p>}
      <section aria-label="Silence list" className={`${panel} @container text-xs wrap-anywhere`}>
        <div className="flex flex-wrap items-center gap-2 border-b bg-muted/50 px-3 py-2">
          <select aria-label="Status" className={select} value={status} onChange={event => setStatus(event.target.value)}>
            <option value="">All statuses</option>
            <option value="active">Active</option>
            <option value="pending">Pending</option>
            <option value="expired">Expired</option>
          </select>
          <Input type="search" aria-label="Filter silences" placeholder="Filter by matcher, comment, actor or ID"
            className="min-w-0 flex-[1_1_18rem] bg-card" value={filter} onChange={event => setFilter(event.target.value)} />
          {writable ? (
            <Button onClick={() => setAction({ kind: 'create', alertname: '' })}><Plus /> New silence</Button>
          ) : request.data && <span className="text-muted-foreground">Read only · Silence writes are disabled.</span>}
        </div>
        <ul className="divide-y">
          {rows.map(item => <SilenceRow key={item.id} silence={item} writable={writable} open={setAction} />)}
        </ul>
      </section>
      {(request.error || !rows.length) && (
        <Feedback request={request} empty={query || status ? 'No matching silences. Try clearing the filters.' : 'No silences yet.'} />
      )}
      {policy && <section className={`${panel} divide-y text-sm wrap-anywhere`}>
        <h2 className="bg-muted/50 px-3 py-2 font-semibold">Inhibition & schedules · {Object.keys(suppression.data!.muted).length} muted</h2>
        {policy.inhibitRules?.map(rule => <div key={rule.name} className="space-y-1 p-3">
          <strong>{rule.name}</strong>
          <p className="text-xs"><code>{rule.sourceMatchers.map(expression).join(', ')}</code> inhibits <code>{rule.targetMatchers.map(expression).join(', ')}</code> within the same source{rule.equal?.length ? ` and matching ${rule.equal.join(', ')}` : ''}.</p>
        </div>)}
        {policy.schedules?.map(s => <div key={s.name} className="space-y-1 p-3">
          <strong>{s.name}</strong> · {s.mode} {s.repeatInterval}
          <p className="text-xs">{s.weekdays?.join(', ') || 'Every day'} · {s.start}–{s.end} {s.location}</p>
          <code className="text-xs">{s.matchers.map(expression).join(', ')}</code>
        </div>)}
      </section>}
      {writable && (action || alertname) && (
        <SilenceDialog action={action ?? { kind: 'create', alertname: alertname ?? '' }} close={close} saved={saved} />
      )}
    </div>
  )
}
