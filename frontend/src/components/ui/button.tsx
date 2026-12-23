import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'

const variants = {
  default: 'bg-primary text-primary-foreground hover:bg-primary/90',
  outline: 'border bg-card shadow-xs hover:bg-muted',
  ghost: 'hover:bg-muted hover:text-foreground',
}

type Props = ComponentProps<'button'> & {
  variant?: keyof typeof variants
  size?: 'default' | 'icon'
}

export function Button({ className, variant = 'default', size = 'default', type = 'button', ...props }: Props) {
  return (
    <button
      type={type}
      data-slot="button"
      className={cn(
        'inline-flex shrink-0 items-center justify-center gap-2 rounded-md text-sm font-medium disabled:opacity-50 [&_svg]:size-4',
        variants[variant],
        size === 'icon' ? 'size-9' : 'h-9 px-3',
        className,
      )}
      {...props}
    />
  )
}
