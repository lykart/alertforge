import { createContext, useContext, useEffect, useRef, useState, type ComponentProps } from 'react'
import { useT } from './i18n'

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

export function DateTimeField({ value, defaultValue = '', name, onValueChange, ...props }: Props) {
  const t = useT()
  const zone = useZone()
  const ref = useRef<HTMLInputElement>(null)
  const [stored, setStored] = useState(defaultValue)
  const [invalid, setInvalid] = useState('')
  const iso = value ?? stored
  const error = invalid ? t('This time is missing or ambiguous. Enter a different time or use UTC.',
    'Такое местное время не существует или встречается дважды. Выберите другое время или UTC.') : ''
  useEffect(() => { ref.current?.setCustomValidity(error) }, [error])
  return <>
    <input {...props} type="datetime-local" step="1" ref={ref} value={invalid || wallTime(iso, zone)}
      aria-invalid={!!error} onChange={event => {
        const wall = event.target.value
        const next = toInstant(wall, zone, iso)
        setInvalid(wall && !next ? wall : '')
        setStored(next)
        onValueChange?.(next)
      }} />
    {name && <input type="hidden" name={name} value={iso} disabled={props.disabled} />}
    {error && <span role="alert" className="block text-xs text-destructive">{error}</span>}
  </>
}
