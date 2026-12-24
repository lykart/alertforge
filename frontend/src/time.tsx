import { createContext, useContext, useEffect, useRef, useState, type ComponentProps } from 'react'
import { useT } from './i18n'
import { Calendar } from './components/Calendar'

export type Zone = 'local' | 'utc'
export const ZoneContext = createContext<Zone>('local')
export const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone

export function useZone() {
  return useContext(ZoneContext)
}

export function useZoneLabel() {
  return useZone() === 'utc' ? 'UTC' : browserZone
}

export function offset(date: Date) {
  const minutes = -date.getTimezoneOffset()
  const pad = (n: number) => String(n).padStart(2, '0')
  return `UTC${minutes < 0 ? '-' : '+'}${pad(Math.floor(Math.abs(minutes) / 60))}:${pad(Math.abs(minutes) % 60)}`
}

export function wallTime(iso: string, zone: Zone) {
  const date = new Date(iso)
  if (!Number.isFinite(date.getTime())) return ''
  const shift = zone === 'local' ? date.getTimezoneOffset() * 60000 : 0
  return new Date(date.getTime() - shift).toISOString().slice(0, 19)
}

export function toInstant(wall: string, zone: Zone, original?: string) {
  if (!wall) return ''
  const normalized = wall.length === 16 ? `${wall}:00` : wall
  if (original && wallTime(original, zone) === normalized) return original
  const date = new Date(zone === 'utc' ? `${normalized}Z` : normalized)
  if (!Number.isFinite(date.getTime())) return ''
  const iso = date.toISOString()
  if (wallTime(iso, zone) !== normalized) return ''
  if (zone === 'local') {
    // A clock rollback can give the same wall time two distinct instants.
    const tomorrow = new Date(date.getTime() + 86400000)
    const delta = tomorrow.getTimezoneOffset() - date.getTimezoneOffset()
    if (delta > 0 && wallTime(new Date(date.getTime() + delta * 60000).toISOString(), zone) === normalized) return ''
  }
  return iso
}

type Props = Omit<ComponentProps<'input'>, 'value' | 'defaultValue' | 'onChange'> & {
  value?: string
  defaultValue?: string
  onValueChange?: (iso: string) => void
}

export function DateTimeField({ value, defaultValue = '', name, onValueChange, onPick, ...props }: Props & { onPick?: () => void }) {
  const t = useT()
  const zone = useZone()
  const ref = useRef<HTMLInputElement>(null)
  const [stored, setStored] = useState(defaultValue)
  const [draft, setDraft] = useState<string>()
  const [invalid, setInvalid] = useState('')
  const iso = value ?? stored
  const wall = wallTime(iso, zone)
  const error = invalid && !/^\d{4}-\d\d-\d\d[ T]\d\d:\d\d(:\d\d)?$/.test(invalid)
    ? t('Use YYYY-MM-DD HH:MM:SS.', 'Введите дату и время: ГГГГ-ММ-ДД ЧЧ:ММ:СС.')
    : invalid ? t('This time is missing or ambiguous. Enter a different time or use UTC.',
    'Такое местное время не существует или встречается дважды. Выберите другое время или UTC.') : ''
  useEffect(() => { ref.current?.setCustomValidity(error) }, [error])
  function change(text: string) {
    const next = toInstant(text.replace(' ', 'T'), zone, iso)
    setInvalid(text && !next ? text : '')
    setStored(next)
    onValueChange?.(next)
  }
  return <>
    <span className="relative block min-w-0">
      <input {...props} ref={ref} type="text" autoComplete="off" style={{paddingRight: '2.25rem'}}
        placeholder="YYYY-MM-DD HH:MM:SS" value={draft ?? (invalid || wall.replace('T', ' '))}
        aria-invalid={!!error} onBlur={() => setDraft(undefined)} onChange={event => {
          setDraft(event.target.value)
          change(event.target.value)
        }} />
      <Calendar withTime value={wall} required={props.required} disabled={props.disabled}
        now={() => wallTime(new Date().toISOString(), zone)} onSelect={next => {
          change(next)
          onPick?.()
        }} />
    </span>
    {name && <input type="hidden" name={name} value={iso} disabled={props.disabled} />}
    {error && (draft === undefined || draft.length >= 16) && <span role="alert" className="block text-xs text-destructive">{error}</span>}
  </>
}

export function DateField({ name, defaultValue, className }: { name: string; defaultValue: string; className: string }) {
  const t = useT()
  const ref = useRef<HTMLInputElement>(null)
  const [day, setDay] = useState(defaultValue)
  const valid = /^\d{4}-\d\d-\d\d$/.test(day) && wallTime(day, 'utc').slice(0, 10) === day
  useEffect(() => {
    ref.current?.setCustomValidity(valid ? '' : t('Use YYYY-MM-DD.', 'Введите дату: ГГГГ-ММ-ДД.'))
  }, [valid, t])
  return <span className="relative block min-w-0">
    <input ref={ref} name={name} required className={className} style={{paddingRight: '2.25rem'}} autoComplete="off"
      placeholder="YYYY-MM-DD" value={day}
      aria-invalid={!valid} onChange={e => setDay(e.target.value)} />
    <Calendar required value={valid ? day : ''} now={() => new Date().toISOString().slice(0, 10)} onSelect={setDay} />
  </span>
}
