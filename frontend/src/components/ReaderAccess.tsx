import * as Dialog from '@radix-ui/react-dialog'
import { CircleUserRound, X } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { Button } from './ui/button'
import { Input } from './ui/input'
import { useT } from '../i18n'
import type { ReaderMethod } from '../api'

function basic(username: string, password: string) {
  const bytes = new TextEncoder().encode(`${username}:${password}`)
  return btoa(String.fromCharCode(...bytes))
}

export function ReaderAccess({ methods, onChange }: { methods: ReaderMethod[]; onChange: (authorization: string) => void }) {
  const t = useT()
  const title = t('Reader access', 'Доступ к API')
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState<ReaderMethod>()
  const [method, setMethod] = useState(methods[0])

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
      if (next) setMethod(active ?? methods[0])
      setOpen(next)
    }}>
      <Dialog.Trigger asChild>
        <Button variant="ghost" aria-label={title} title={active ? `${title}: ${active}` : title} className="px-2.5">
          <CircleUserRound className={active && 'text-primary'} />
          <span className="hidden md:inline">{active ?? title}</span>
          {active && <span className="sr-only">{t('Credentials set', 'Учётные данные заданы')}</span>}
        </Button>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-30 bg-black/45" />
        <Dialog.Content className="fixed top-1/2 left-1/2 z-40 max-h-[90dvh] w-[min(26rem,92vw)] -translate-1/2 overflow-auto rounded-lg border bg-card p-6">
          <Dialog.Title className="text-lg font-semibold">{title}</Dialog.Title>
          <Dialog.Close asChild>
            <Button className="absolute top-4 right-4" variant="ghost" size="icon" aria-label={t('Close', 'Закрыть')}><X /></Button>
          </Dialog.Close>
          <Dialog.Description className="mt-2 text-sm leading-6 text-muted-foreground">
            {active ? t(`${active} credentials are set.`, `Заданы учётные данные ${active}.`) : t('No credentials set.', 'Учётные данные не заданы.')} {t('Credentials stay in memory in this tab until you clear them or reload.', 'Данные хранятся в памяти этой вкладки до их удаления или перезагрузки страницы.')}
          </Dialog.Description>
          <form onSubmit={submit} autoComplete="off" className="mt-5 grid gap-4 text-sm font-medium">
            {methods.length > 1 && <div className="grid grid-cols-2 rounded-lg bg-muted p-1">
              {methods.map(item => (
                <Button key={item} variant="ghost" aria-pressed={method === item} onClick={() => setMethod(item)}
                  className="aria-pressed:bg-card aria-pressed:shadow-sm">{item}</Button>
              ))}
            </div>}
            {method === 'Basic' && (
              <label className="grid gap-2">{t('Username', 'Имя пользователя')}
                <Input name="username" required pattern="[^:]+" title={t('Username cannot contain a colon', 'Имя не должно содержать двоеточие')} maxLength={1024} />
              </label>
            )}
            <label key={method} className="grid gap-2">
              {method === 'Bearer' ? t('Bearer token', 'Токен Bearer') : t('Password', 'Пароль')}
              <Input type="password" autoComplete="off" name="secret" required maxLength={8192}
                pattern={method === 'Bearer' ? '[!-~]+' : undefined}
                title={method === 'Bearer' ? t('Use visible ASCII characters without spaces', 'Введите печатные символы ASCII без пробелов') : undefined} />
            </label>
            <div className="mt-2 flex flex-wrap items-center justify-between gap-2">
              {active && <Button variant="ghost" className="text-destructive" onClick={() => apply('')}>{t('Clear credentials', 'Удалить данные')}</Button>}
              <Button className="ml-auto" type="submit">{active ? t('Update', 'Обновить') : t('Apply credentials', 'Применить')}</Button>
            </div>
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
