import * as Dialog from '@radix-ui/react-dialog'
import { CircleUserRound, X } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { Button } from './ui/button'
import { Input } from './ui/input'

type Method = 'Bearer' | 'Basic'

function basic(username: string, password: string) {
  const bytes = new TextEncoder().encode(`${username}:${password}`)
  return btoa(String.fromCharCode(...bytes))
}

export function ReaderAccess({ onChange }: { onChange: (authorization: string) => void }) {
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState<Method>()
  const [method, setMethod] = useState<Method>('Bearer')

  function apply(value: string) {
    onChange(value)
    setActive(value ? method : undefined)
    setOpen(false)
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const data = new FormData(event.currentTarget)
    const secret = String(data.get('secret'))
    const value = method === 'Bearer' ? secret : basic(String(data.get('username')), secret)
    apply(`${method} ${value}`)
  }

  return (
    <Dialog.Root open={open} onOpenChange={next => {
      if (next) setMethod(active ?? 'Bearer')
      setOpen(next)
    }}>
      <Dialog.Trigger asChild>
        <Button variant="ghost" aria-label="Reader access" title={active ? `Reader access: ${active}` : 'Reader access'} className="px-2.5">
          <CircleUserRound className={active && 'text-primary'} />
          <span className="hidden sm:inline">{active ?? 'Reader access'}</span>
          {active && <span className="sr-only">Credentials set</span>}
        </Button>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-30 bg-black/45" />
        <Dialog.Content className="fixed top-1/2 left-1/2 z-40 max-h-[90dvh] w-[min(26rem,92vw)] -translate-1/2 overflow-auto rounded-lg border bg-card p-6">
          <Dialog.Title className="text-lg font-semibold">Reader access</Dialog.Title>
          <Dialog.Close asChild>
            <Button className="absolute top-4 right-4" variant="ghost" size="icon" aria-label="Close"><X /></Button>
          </Dialog.Close>
          <Dialog.Description className="mt-2 text-sm leading-6 text-muted-foreground">
            {active ? `${active} credentials are set.` : 'No credentials set.'} Credentials stay in memory in this tab until you clear them or reload.
          </Dialog.Description>
          <form onSubmit={submit} autoComplete="off" className="mt-5 grid gap-4 text-sm font-medium">
            <div className="grid grid-cols-2 rounded-lg bg-muted p-1">
              {(['Bearer', 'Basic'] as const).map(item => (
                <Button key={item} variant="ghost" aria-pressed={method === item} onClick={() => setMethod(item)}
                  className="aria-pressed:bg-card aria-pressed:shadow-sm">{item}</Button>
              ))}
            </div>
            {method === 'Basic' && (
              <label className="grid gap-2">Username
                <Input name="username" required pattern="[^:]+" title="Username cannot contain a colon" maxLength={1024} />
              </label>
            )}
            <label key={method} className="grid gap-2">
              {method === 'Bearer' ? 'Bearer token' : 'Password'}
              <Input type="password" autoComplete="off" name="secret" required maxLength={8192}
                pattern={method === 'Bearer' ? '[!-~]+' : undefined}
                title={method === 'Bearer' ? 'Use visible ASCII characters without spaces' : undefined} />
            </label>
            <div className="mt-2 flex flex-wrap items-center justify-between gap-2">
              {active && <Button variant="ghost" className="text-destructive" onClick={() => apply('')}>Clear credentials</Button>}
              <Button className="ml-auto" type="submit">{active ? 'Update' : 'Apply credentials'}</Button>
            </div>
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
