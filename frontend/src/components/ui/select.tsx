import * as Select from '@radix-ui/react-select'
import { Check, ChevronDown } from 'lucide-react'
import { useRef, type ReactNode } from 'react'
import { cn } from '@/lib/utils'

type Props = {
  label: string
  value: string
  onChange: (value: string) => void
  options: ReadonlyArray<readonly [string, string]>
  className?: string
  children?: ReactNode
  align?: 'start' | 'end'
}

export function Dropdown({ label, value, onChange, options, className, children, align = 'start' }: Props) {
  const pointer = useRef(false)
  // Radix reserves the empty string for clearing the selection.
  return (
    <Select.Root value={`:${value}`} onValueChange={next => onChange(next.slice(1))}>
      <Select.Trigger aria-label={label} title={label}
        onPointerDownCapture={() => { pointer.current = true }}
        onKeyDownCapture={() => { pointer.current = false }}
        className={cn('group h-9 min-w-0 max-w-full items-center gap-2 rounded-md border border-input bg-card px-2 text-sm hover:bg-muted data-[state=open]:bg-muted', className, 'inline-flex')}>
        {children ?? <span className="truncate"><Select.Value /></span>}
        <Select.Icon asChild><ChevronDown size={14} className="ml-auto shrink-0 group-data-[state=open]:rotate-180" /></Select.Icon>
      </Select.Trigger>
      <Select.Portal>
        <Select.Content aria-label={label} position="popper" side="bottom" align={align} sideOffset={6} collisionPadding={8}
          onPointerDownCapture={() => { pointer.current = true }}
          onPointerDownOutside={() => { pointer.current = true }}
          onKeyDownCapture={() => { pointer.current = false }}
          onCloseAutoFocus={event => { if (pointer.current) event.preventDefault() }}
          className="z-[60] max-h-[min(20rem,var(--radix-select-content-available-height))] max-w-[calc(100vw-1rem)] min-w-[var(--radix-select-trigger-width)] overflow-hidden rounded-md border bg-card text-sm text-foreground shadow-md">
          <Select.Viewport className="p-1">
            {options.map(([id, name]) => (
              <Select.Item key={id} value={`:${id}`} className="flex min-h-9 cursor-pointer items-center justify-between gap-4 rounded px-2.5 outline-none select-none data-[highlighted]:bg-muted data-[state=checked]:font-medium data-[state=checked]:text-primary">
                <span className="wrap-anywhere"><Select.ItemText>{name}</Select.ItemText></span>
                <span className="w-4 shrink-0"><Select.ItemIndicator><Check size={15} /></Select.ItemIndicator></span>
              </Select.Item>
            ))}
          </Select.Viewport>
        </Select.Content>
      </Select.Portal>
    </Select.Root>
  )
}
