import * as Dialog from '@radix-ui/react-dialog'
import { useMutation } from '@tanstack/react-query'
import { X } from 'lucide-react'
import { useState } from 'react'
import { api, errorText, unwrap } from '../api'
import { useT, type Translate } from '../i18n'
import type { Side } from '../pages/Rules'
import { button } from '../pages/shared'
import { RuleEditor } from './RuleEditor'

function diagnosticOutcome(outcome: string, t: Translate) {
  switch (outcome) {
    case 'translated': return t('translated', 'преобразовано')
    case 'invalid': return t('invalid', 'ошибка')
    case 'unsupported': return t('unsupported', 'не поддерживается')
    case 'manual action required': return t('manual action required', 'требуется ручная настройка')
    default: return outcome
  }
}

export function RuleImport({ close, apply }: { close: () => void; apply: (side: Side, yaml: string) => void }) {
  const t = useT()
  const [source, setSource] = useState('')
  const [error, setError] = useState<'' | 'size' | 'read'>('')
  const preview = useMutation({
    gcTime: 0, networkMode: 'always',
    mutationFn: async (document: string) => unwrap(await api.POST('/api/v1/rules/import', { body: { document } })),
  })
  function update(text: string) {
    preview.reset()
    setError('')
    setSource(text)
  }
  const result = preview.data
  return (
    <Dialog.Root open onOpenChange={open => { if (!open) close() }}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-black/50" />
        <Dialog.Content className="fixed top-1/2 left-1/2 z-50 max-h-[92dvh] w-[min(48rem,95vw)] -translate-x-1/2 -translate-y-1/2 space-y-3 overflow-y-auto rounded-md border bg-card p-4 sm:p-5">
          <div className="flex items-center justify-between gap-2">
            <Dialog.Title className="text-lg font-semibold">{t('Import Alertmanager', 'Импорт из Alertmanager')}</Dialog.Title>
            <Dialog.Close className={button} aria-label={t('Close import', 'Закрыть окно импорта')}><X size={15} /></Dialog.Close>
          </div>
          <Dialog.Description className="text-sm text-muted-foreground">
            {t('Preview v0.35.1 routes only. Remove credentials before sending YAML to this server. File references and upstream validation require the CLI.',
              'Предпросмотр только для маршрутов v0.35.1. Удалите учётные данные перед отправкой YAML на сервер. Для ссылок на файлы и проверки средствами Alertmanager нужен CLI.')}
          </Dialog.Description>
          <label className="relative inline-flex cursor-pointer rounded border bg-muted px-3 py-2 text-xs focus-within:ring-2 has-disabled:opacity-50">
            {t('Choose File', 'Выбрать файл')}
            <input type="file" aria-label={t('Open Alertmanager file', 'Открыть файл Alertmanager')} accept=".yaml,.yml,.json" disabled={preview.isPending}
              className="sr-only"
              onChange={async event => {
                const file = event.target.files?.[0]
                event.target.value = ''
                if (!file) return
                update('')
                if (file.size > 256 * 1024) return setError('size')
                try { update(await file.text()) } catch { setError('read') }
              }} />
          </label>
          <div className="overflow-hidden rounded-md border">
            <RuleEditor label={t('Alertmanager YAML', 'YAML Alertmanager')} value={source} onChange={update} disabled={preview.isPending} />
          </div>
          <button className={button} disabled={!source.trim() || preview.isPending} onClick={() => preview.mutate(source)}>
            {preview.isPending ? t('Checking…', 'Проверка…') : t('Preview routes', 'Просмотреть маршруты')}
          </button>
          {(error || preview.error) && <p role="alert" className="text-sm text-destructive wrap-anywhere">
            {error === 'size' ? t('Choose a file up to 256 KiB.', 'Выберите файл размером до 256 КиБ.')
              : error === 'read' ? t('Could not read the file.', 'Не удалось прочитать файл.') : preview.error && errorText(preview.error, t)}
          </p>}
          {result && <>
            <p role="status" className="text-sm font-medium">{result.yaml
              ? t('Route preview ready. Review diagnostics before replacing an editor.', 'Предпросмотр маршрутов готов. Изучите диагностику перед заменой содержимого редактора.')
              : t('No candidate generated. Check the diagnostics below.', 'Не удалось создать новый набор. См. диагностику ниже.')}</p>
            <details open={!result.yaml} className="text-sm">
              <summary className="cursor-pointer">{t('Diagnostics', 'Диагностика')} ({result.diagnostics.length})</summary>
              <ul className="mt-2 max-h-52 divide-y overflow-auto text-xs wrap-anywhere">
                {result.diagnostics.map(({ source, outcome, reason }, i) => <li key={i} className="py-2">
                  <code>{source}</code> · <strong>{diagnosticOutcome(outcome, t)}</strong><p className="text-muted-foreground">{reason}</p>
                </li>)}
              </ul>
            </details>
            {result.yaml && <div className="flex flex-wrap gap-2">
              {(['Baseline', 'Candidate'] as const).map(side => <button key={side} className={button}
                onClick={() => { apply(side, result.yaml!); close() }}>
                {t(`Replace ${side}`, side === 'Baseline' ? 'Заменить исходный набор' : 'Заменить новый набор')}
              </button>)}
            </div>}
          </>}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
