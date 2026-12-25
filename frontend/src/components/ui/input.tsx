import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'

export function Input({ className, ...props }: ComponentProps<'input'>) {
  return (
    <input
      data-slot="input"
      className={cn('h-10 w-full rounded-md border border-input bg-background px-3 text-base font-normal shadow-xs sm:text-sm', className)}
      {...props}
    />
  )
}
