import * as Dialog from '@radix-ui/react-dialog'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { History, Plus, X } from 'lucide-react'
import { Dropdown } from '../components/ui/select'
import { useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { api, errorText, unwrap } from '../api'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { useSuppression } from '../components/Suppression'
import type { components } from '../generated/schema'
import { useT, type Translate } from '../i18n'
import { DateTimeField, useZoneLabel } from '../time'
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
  const t = useT()
  return (
    <div className="min-w-0 space-y-1.5">
      <div className="flex flex-wrap items-center gap-1.5">
        <span className={`rounded-md px-2 py-0.5 font-medium capitalize ${colors[silence.status]}`}>
          {silence.status === 'active' ? t('active', 'Активно')
            : silence.status === 'pending' ? t('pending', 'Запланировано') : t('expired', 'Завершено')}
        </span>
        {silence.matchers.map((matcher, i) => (
          <code key={i} className="rounded bg-muted px-1.5 py-0.5 whitespace-pre-wrap">{expression(matcher)}</code>
        ))}
      </div>
      <p className="text-sm whitespace-pre-wrap">{silence.comment}</p>
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-muted-foreground">
        <span>{t('Start', 'Начало')} <Timestamp value={silence.startsAt} /></span>
        <span>{t('End', 'Конец')} <Timestamp value={silence.endsAt} /></span>
        {silence.expiredAt && <span>{t('Expired', 'Завершено')} <Timestamp value={silence.expiredAt} /></span>}
      </div>
      <p className="text-muted-foreground">
        {t(`Revision ${silence.revision} by ${silence.actor}`, `Версия ${silence.revision} · Автор: ${silence.actor}`)} · <Timestamp value={silence.updatedAt} />
      </p>
    </div>
  )
}

function Revisions({ id }: { id: string }) {
  const t = useT()
  const request = useQuery({
    queryKey: ['silences', id],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/silences/{id}', {
      params: { path: { id } }, signal,
    })),
  })
  return (
    <section className="mx-3 mb-3 border-l-2 border-primary bg-muted/40 px-3 py-2">
      <h3 className="mb-1 font-semibold">{t('Revision history', 'История версий')} · <code>{id}</code></h3>
      {request.error || !request.data?.data.length ? (
        <Feedback request={request} empty={t('No revisions recorded.', 'Нет сохранённых версий.')} />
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
  const t = useT()
  const [expanded, setExpanded] = useState(false)
  return (
    <li>
      <div className="grid items-start gap-3 p-3 @3xl:grid-cols-[1fr_auto]">
        <Summary silence={silence} />
        <div className="flex flex-wrap gap-1.5">
          <Button variant="ghost" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
            <History /> {t('History', 'История')}
          </Button>
          {writable && silence.status !== 'expired' && (
            <>
              <Button variant="outline" onClick={() => open({ kind: 'edit', silence })}>{t('Edit', 'Изменить')}</Button>
              <Button variant="outline" onClick={() => open({ kind: 'expire', silence })}>{t('Expire', 'Завершить')}</Button>
            </>
          )}
        </div>
      </div>
      {expanded && <Revisions id={silence.id} />}
    </li>
  )
}

class SilenceError extends Error {
  constructor(message: string, readonly russian: string) {
    super(message)
  }
}

function SilenceDialog({ action, close, saved }: {
  action: Action
  close: () => void
  saved: () => void
}) {
  const t = useT()
  const zoneLabel = useZoneLabel()
  const current = action.kind === 'create' ? undefined : action.silence
  const expiring = action.kind === 'expire'
  const [now] = useState(() => Math.floor(Date.now() / 1000) * 1000)
  const [startsAt, setStartsAt] = useState(() => current?.startsAt ?? new Date(now).toISOString())
  const [endsAt, setEndsAt] = useState(() => current?.endsAt ?? new Date(now + 3600000).toISOString())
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
        if (!comment.trim()) throw new SilenceError('Enter a comment explaining the silence.', 'Укажите причину заглушения в комментарии.')
        if (matchers.some(m => !m.name.trim())) throw new SilenceError('Enter a label name for each matcher.', 'Укажите имя метки в каждом условии.')
        if (!(Date.parse(endsAt) > Date.parse(startsAt))) throw new SilenceError('End must be after start.', 'Конец должен быть позже начала.')
        if (Date.parse(endsAt) <= Date.now()) throw new SilenceError('End must be in the future.', 'Время окончания должно быть в будущем.')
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
            startsAt, endsAt,
          },
        })
      switch (result.response.status) {
        case 400:
        case 422:
          throw new SilenceError('Check label names, regular expressions and the time interval. At least one matcher must reject an empty value.',
            'Проверьте имена меток, регулярные выражения и интервал времени. Хотя бы одно условие должно исключать пустое значение.')
        case 403:
          throw new SilenceError('Your credentials do not allow silence changes.', 'У вас нет прав на изменение заглушений.')
        case 404:
        case 409:
          throw new SilenceError('This silence may have changed or expired. Close this dialog and refresh the list.',
            'Возможно, заглушение изменилось или завершилось. Закройте окно и обновите список.')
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
            {expiring ? t('Expire silence?', 'Завершить заглушение?') : current ? t('Edit silence', 'Изменить заглушение') : t('New silence', 'Новое заглушение')}
          </Dialog.Title>
          <Dialog.Description className="mt-1 mb-4 text-muted-foreground">
            {expiring ? t('This ends suppression immediately and cannot be undone.',
              'Заглушение завершится сразу. Отменить это действие нельзя.')
              : t('Mute notifications for alerts that match all of these conditions.', 'Заглушить уведомления об алертах, которые соответствуют всем условиям.')}
          </Dialog.Description>
          <form onSubmit={event => { event.preventDefault(); write.mutate() }}>
            <fieldset disabled={write.isPending} className="grid min-w-0 gap-4">
              {action.kind === 'expire' ? <Summary silence={action.silence} /> : (
                <>
                  <div className="min-w-0 space-y-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <h3 className="font-medium">{t('Matchers', 'Условия')}</h3>
                      <Button variant="outline" disabled={matchers.length >= 16}
                        onClick={() => setMatchers([...matchers, { name: '', op: '=', value: '' }])}>
                        <Plus /> {t('Add matcher', 'Добавить условие')}
                      </Button>
                    </div>
                    {matchers.map((matcher, i) => (
                      <div key={i} className="grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-2 font-mono sm:grid-cols-[minmax(0,1fr)_auto_minmax(0,1.5fr)_auto]">
                        <Input aria-label={t(`Label name ${i + 1}`, `Имя метки ${i + 1}`)} required placeholder={t('Label', 'Метка')} value={matcher.name}
                          onChange={event => update(i, { name: event.target.value })} />
                        <Dropdown label={t(`Operator ${i + 1}`, `Оператор ${i + 1}`)} className={select} value={matcher.op}
                          onChange={op => update(i, { op: op as Matcher['op'] })}
                          options={['=', '!=', '=~', '!~'].map(op => [op, op])} />
                        <Input aria-label={t(`Value ${i + 1}`, `Значение ${i + 1}`)} className="col-span-3 row-start-2 sm:col-span-1 sm:row-auto"
                          placeholder={matcher.op.endsWith('~') ? t('Regular expression', 'Регулярное выражение') : t('Value', 'Значение')} value={matcher.value}
                          onChange={event => update(i, { value: event.target.value })} />
                        <Button variant="ghost" size="icon" aria-label={t(`Remove matcher ${i + 1}`, `Удалить условие ${i + 1}`)}
                          disabled={matchers.length === 1} onClick={() => setMatchers(matchers.filter((_, n) => n !== i))}>
                          <X />
                        </Button>
                      </div>
                    ))}
                  </div>
                  <div className="grid min-w-0 grid-cols-1 gap-3 sm:grid-cols-2">
                    <label className="grid min-w-0 gap-1">{t('Start', 'Начало')} ({zoneLabel})
                      <DateTimeField name="startsAt" required value={startsAt} onValueChange={setStartsAt} className={`${select} min-w-0 w-full`} />
                    </label>
                    <label className="grid min-w-0 gap-1">{t('End', 'Конец')} ({zoneLabel})
                      <DateTimeField name="endsAt" required value={endsAt} onValueChange={setEndsAt} className={`${select} min-w-0 w-full`} />
                    </label>
                  </div>
                  <label className="grid grid-cols-1 gap-1">{t('Comment', 'Комментарий')}
                    <textarea required rows={2} className="rounded-md border border-input bg-background px-3 py-2"
                      placeholder={t('Why are notifications being muted?', 'Почему нужно заглушить уведомления?')} value={comment} onChange={event => setComment(event.target.value)} />
                  </label>
                </>
              )}
              {write.error && <p role="alert" className="text-destructive">
                {write.error instanceof SilenceError ? t(write.error.message, write.error.russian) : errorText(write.error, t)}
              </p>}
              <div className="flex flex-wrap justify-end gap-2">
                <Button variant="outline" onClick={close}>{t('Cancel', 'Отмена')}</Button>
                <Button type="submit">{expiring ? t('Expire silence', 'Завершить заглушение')
                  : current ? t('Save changes', 'Сохранить изменения') : t('Create silence', 'Создать заглушение')}</Button>
              </div>
            </fieldset>
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

function weekday(day: string, t: Translate) {
  switch (day) {
    case 'monday': return t('monday', 'пн')
    case 'tuesday': return t('tuesday', 'вт')
    case 'wednesday': return t('wednesday', 'ср')
    case 'thursday': return t('thursday', 'чт')
    case 'friday': return t('friday', 'пт')
    case 'saturday': return t('saturday', 'сб')
    case 'sunday': return t('sunday', 'вс')
    default: return day
  }
}

export default function Silences() {
  const t = useT()
  const suppression = useSuppression()
  const policy = suppression.data?.policy
  const muted = Object.keys(suppression.data?.muted ?? {}).length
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
      <Heading title={t('Silences', 'Заглушения')} description={t('Mute notifications by label.',
        'Заглушайте уведомления по меткам.')} request={request} />
      {suppression.error && <p role="alert">{t('Suppression state unavailable.', 'Данные о подавлении недоступны.')}</p>}
      {suppression.data && !suppression.data.enabled && <p className="text-sm text-muted-foreground">{t('Notification planning is disabled.', 'Планирование уведомлений отключено.')}</p>}
      <section aria-label={t('Silence list', 'Список заглушений')} className={`${panel} @container text-xs wrap-anywhere`}>
        <div className="flex flex-wrap items-center gap-2 border-b bg-muted/50 px-3 py-2">
          <Dropdown label={t('Status', 'Статус')} className={select} value={status} onChange={setStatus}
            options={[['', t('All statuses', 'Все статусы')], ['active', t('Active', 'Активные')],
              ['pending', t('Pending', 'Запланированные')], ['expired', t('Expired', 'Завершённые')]]} />
          <Input type="search" aria-label={t('Filter silences', 'Фильтр заглушений')} placeholder={t('Filter by matcher, comment, actor or ID', 'Условие, комментарий, автор или ID')}
            className="min-w-0 flex-[1_1_18rem] bg-card" value={filter} onChange={event => setFilter(event.target.value)} />
          {writable ? (
            <Button onClick={() => setAction({ kind: 'create', alertname: '' })}><Plus /> {t('New silence', 'Новое заглушение')}</Button>
          ) : request.data && <span className="text-muted-foreground">{t('Read only · Silence writes are disabled.', 'Только чтение · Изменение заглушений отключено.')}</span>}
        </div>
        <ul className="divide-y">
          {rows.map(item => <SilenceRow key={item.id} silence={item} writable={writable} open={setAction} />)}
        </ul>
      </section>
      {(request.error || !rows.length) && (
        <Feedback request={request} empty={query || status ? t('No matching silences. Try clearing the filters.', 'Нет подходящих заглушений. Попробуйте сбросить фильтры.')
          : t('No silences yet.', 'Заглушений пока нет.')} />
      )}
      {policy && <section className={`${panel} divide-y text-sm wrap-anywhere`}>
        <h2 className="bg-muted/50 px-3 py-2 font-semibold">
          {t(`Inhibition & schedules · ${muted} muted`, `Правила подавления и расписания · Подавлено: ${muted}`)}
        </h2>
        {policy.inhibitRules?.map(rule => <div key={rule.name} className="space-y-1 p-3">
          <strong>{rule.name}</strong>
          <p className="text-xs"><code>{rule.sourceMatchers.map(expression).join(', ')}</code> {t('inhibits', 'подавляет')} <code>{rule.targetMatchers.map(expression).join(', ')}</code> {t('within the same source', 'в пределах одного источника')}
            {rule.equal?.length ? t(` and matching ${rule.equal.join(', ')}`, ` при совпадении меток: ${rule.equal.join(', ')}`) : ''}.</p>
        </div>)}
        {policy.schedules?.map(s => <div key={s.name} className="space-y-1 p-3">
          <strong>{s.name}</strong> · {s.mode === 'mute' ? t('mute', 'заглушение')
            : s.mode === 'active' ? t('active', 'активное окно') : t('repeat', 'повтор')} {s.repeatInterval}
          <p className="text-xs">{s.weekdays?.map(day => weekday(day, t)).join(', ') || t('Every day', 'Ежедневно')} · {s.start}–{s.end} {s.location}</p>
          <code className="text-xs">{s.matchers.map(expression).join(', ')}</code>
        </div>)}
      </section>}
      {writable && (action || alertname) && (
        <SilenceDialog action={action ?? { kind: 'create', alertname: alertname ?? '' }} close={close} saved={saved} />
      )}
    </div>
  )
}
