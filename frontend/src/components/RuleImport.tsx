import * as Dialog from '@radix-ui/react-dialog'
import { useMutation } from '@tanstack/react-query'
import { X } from 'lucide-react'
import { useState } from 'react'
import { api, unwrap } from '../api'
import type { Side } from '../pages/Rules'
import { button } from '../pages/shared'
import { RuleEditor } from './RuleEditor'

export function RuleImport({ close, apply }: { close: () => void; apply: (side: Side, yaml: string) => void }) {
  const [source, setSource] = useState('')
  const [error, setError] = useState('')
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
          <div className="flex items-center justify-between">
            <Dialog.Title className="text-lg font-semibold">Import Alertmanager</Dialog.Title>
            <Dialog.Close className={button} aria-label="Close import"><X size={15} /></Dialog.Close>
          </div>
          <Dialog.Description className="text-sm text-muted-foreground">
            Preview v0.35.1 routes only. Remove credentials before sending YAML to this server.
            File references and upstream validation require the CLI.
          </Dialog.Description>
          <input type="file" aria-label="Open Alertmanager file" accept=".yaml,.yml,.json" disabled={preview.isPending}
            className="w-full text-xs file:mr-2 file:rounded file:border file:bg-muted file:px-3 file:py-2"
            onChange={async event => {
              const file = event.target.files?.[0]
              event.target.value = ''
              if (!file) return
              update('')
              if (file.size > 256 * 1024) return setError('Choose a file up to 256 KiB.')
              try { update(await file.text()) } catch { setError('Could not read the file.') }
            }} />
          <div className="overflow-hidden rounded-md border">
            <RuleEditor label="Alertmanager YAML" value={source} onChange={update} disabled={preview.isPending} />
          </div>
          <button className={button} disabled={!source.trim() || preview.isPending} onClick={() => preview.mutate(source)}>
            {preview.isPending ? 'Checking…' : 'Preview routes'}
          </button>
          {(error || preview.error) && <p role="alert" className="text-sm text-destructive">{error || preview.error?.message}</p>}
          {result && <>
            <p role="status" className="text-sm font-medium">{result.yaml ? 'Route preview ready. Review diagnostics before replacing an editor.' : 'No candidate generated. Check the diagnostics below.'}</p>
            <details open={!result.yaml} className="text-sm">
              <summary className="cursor-pointer">Diagnostics ({result.diagnostics.length})</summary>
              <ul className="mt-2 max-h-52 divide-y overflow-auto text-xs wrap-anywhere">
                {result.diagnostics.map(({ source, outcome, reason }, i) => <li key={i} className="py-2">
                  <code>{source}</code> · <strong>{outcome}</strong><p className="text-muted-foreground">{reason}</p>
                </li>)}
              </ul>
            </details>
            {result.yaml && <div className="flex flex-wrap gap-2">
              {(['Baseline', 'Candidate'] as const).map(side => <button key={side} className={button}
                onClick={() => { apply(side, result.yaml!); close() }}>Replace {side}</button>)}
            </div>}
          </>}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
