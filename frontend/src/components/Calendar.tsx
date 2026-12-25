import * as Popover from '@radix-ui/react-popover'
import { CalendarDays, ChevronLeft, ChevronRight } from 'lucide-react'
import { useState } from 'react'
import { useLanguage, useT } from '../i18n'
import { Button } from './ui/button'
import { Dropdown } from './ui/select'

type Props = {
  value: string
  today: string
  withTime?: boolean
  required?: boolean
  disabled?: boolean
  onSelect: (value: string) => void
}

const numbers = Array.from({ length: 60 }, (_, i) => String(i).padStart(2, '0')).map(n => [n, n] as const)

function CalendarPanel({ value, today, withTime, required, onSelect }: Props) {
  const t = useT()
  const lang = useLanguage()
  const initial = value || today
  const [day, setDay] = useState(initial.slice(0, 10))
  const [clock, setClock] = useState(initial.slice(11, 19).split(':'))
  const [month, setMonth] = useState(() => new Date(`${day.slice(0, 7)}-01T00:00:00Z`))
  const year = month.getUTCFullYear()
  const index = month.getUTCMonth()
  const first = (month.getUTCDay() + 6) % 7
  const last = new Date(month)
  last.setUTCMonth(index + 1, 0)
  const count = last.getUTCDate()
  const prefix = month.toISOString().slice(0, 8)
  const weekdays = t('Mo Tu We Th Fr Sa Su', 'Пн Вт Ср Чт Пт Сб Вс').split(' ')
  const units = [t('Hours', 'Часы'), t('Minutes', 'Минуты'), t('Seconds', 'Секунды')]

  function move(delta: number) {
    const next = new Date(month)
    next.setUTCMonth(index + delta)
    setMonth(next)
  }

  return <>
    <div className="mb-1 flex items-center justify-between">
      <Button variant="ghost" size="icon" aria-label={t('Previous month', 'Предыдущий месяц')}
        disabled={year === 1 && index === 0} onClick={() => move(-1)}><ChevronLeft /></Button>
      <strong aria-live="polite" className="capitalize">
        {month.toLocaleDateString(lang, { month: 'long', year: 'numeric', timeZone: 'UTC' })}
      </strong>
      <Button variant="ghost" size="icon" aria-label={t('Next month', 'Следующий месяц')}
        disabled={year === 9999 && index === 11} onClick={() => move(1)}><ChevronRight /></Button>
    </div>
    <div className="grid grid-cols-7 text-center tabular-nums">
      {weekdays.map(name => <span key={name} className="py-1 text-xs text-muted-foreground">{name}</span>)}
      {Array.from({ length: count }, (_, i) => {
        const key = prefix + String(i + 1).padStart(2, '0')
        return <button key={key} type="button" aria-label={key} aria-pressed={key === day}
          aria-current={key === today.slice(0, 10) ? 'date' : undefined}
          style={i === 0 ? { gridColumnStart: first + 1 } : undefined}
          className="h-8 rounded-md hover:bg-muted aria-[current=date]:underline aria-pressed:bg-primary aria-pressed:text-primary-foreground sm:h-9"
          onClick={() => withTime ? setDay(key) : onSelect(key)}>{i + 1}</button>
      })}
    </div>
    {withTime && <div className="mt-2 flex justify-between gap-1 border-t pt-2 tabular-nums sm:pt-3">
      {units.map((unit, i) => <label key={unit} className="grid flex-1 gap-1 text-xs text-muted-foreground">
        {unit}
        <Dropdown label={unit} className="justify-between text-foreground" value={clock[i]}
          options={i ? numbers : numbers.slice(0, 24)}
          onChange={next => setClock(clock.map((part, j) => i === j ? next : part))} />
      </label>)}
    </div>}
    <div className="sticky bottom-0 mt-3 flex items-center justify-between border-t bg-card pt-2 pb-3">
      <Button variant="ghost" className="px-2 text-primary" onClick={() => {
        if (!withTime) return onSelect(today)
        setDay(today.slice(0, 10))
        setMonth(new Date(`${today.slice(0, 7)}-01T00:00:00Z`))
        setClock(today.slice(11).split(':'))
      }}>{withTime ? t('Now', 'Сейчас') : t('Today', 'Сегодня')}</Button>
      {!required && <Button variant="ghost" className="px-2" onClick={() => onSelect('')}>{t('Clear', 'Очистить')}</Button>}
      {withTime && <Button onClick={() => onSelect(`${day}T${clock.join(':')}`)}>{t('Apply', 'Применить')}</Button>}
    </div>
  </>
}

export function Calendar({ now, ...props }: Omit<Props, 'today'> & { now: () => string }) {
  const t = useT()
  const [today, setToday] = useState('')
  const label = t('Open calendar', 'Открыть календарь')
  return <Popover.Root open={!!today} onOpenChange={open => setToday(open ? now() : '')}>
    <Popover.Trigger type="button" aria-label={label} disabled={props.disabled}
      className="absolute right-0 bottom-0 grid size-9 place-items-center rounded-md text-muted-foreground hover:text-primary data-[state=open]:text-primary">
      <CalendarDays size={16} />
    </Popover.Trigger>
    <Popover.Portal>
      <Popover.Content align="end" sideOffset={5} collisionPadding={8} aria-label={label}
        className="z-50 max-h-[var(--radix-popover-content-available-height)] w-72 max-w-[calc(100vw-1rem)] overflow-auto scroll-pb-16 px-3 pt-3 text-sm shadow-lg">
        {today && <CalendarPanel {...props} today={today} onSelect={next => {
          props.onSelect(next)
          setToday('')
        }} />}
      </Popover.Content>
    </Popover.Portal>
  </Popover.Root>
}
