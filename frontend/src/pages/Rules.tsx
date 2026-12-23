import { useMutation } from '@tanstack/react-query'
import { Check, Download, FileUp, GitCompare, LoaderCircle, Upload } from 'lucide-react'
import { useRef, useState } from 'react'
import { useLocation } from 'react-router-dom'
import { api, unwrap } from '../api'
import { RuleDiff } from '../components/RuleDiff'
import { RuleEditor } from '../components/RuleEditor'
import { RuleImport } from '../components/RuleImport'
import { ReplayFields, replayQuery } from './Replay'
import { button, panel } from './shared'

const baseline = `apiVersion: alertforge.io/v1alpha1
kind: RuleSet
rules:
  - name: page
    receiver: oncall
    match: >-
      status == "firing" && "severity" in labels
      && labels["severity"] == "critical"`
const candidate = baseline + `
  - name: investigate
    receiver: triage
    match: >-
      status == "firing" && "severity" in labels
      && labels["severity"] == "warning"`

const initial = { Baseline: baseline, Candidate: candidate }
export type Side = keyof typeof initial

function download(name: string, value: string) {
  const link = document.createElement('a')
  link.download = name
  link.href = URL.createObjectURL(new Blob([value], { type: 'application/yaml' }))
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}

function Editor({ side, value, change, disabled }: {
  side: Side; value: string; change: (value: string) => void; disabled: boolean
}) {
  const file = useRef<HTMLInputElement>(null)
  const [fileError, setFileError] = useState('')
  const validation = useMutation({
    gcTime: 0, networkMode: 'always',
    mutationFn: async (document: string) => {
      const result = await api.POST('/api/v1/rules/validate', { body: { document } })
      if (typeof result.error === 'object') throw new Error(result.error.error)
      return unwrap(result)
    },
  })
  const current = validation.variables === value
  const tool = 'inline-flex size-8 items-center justify-center rounded hover:bg-muted disabled:opacity-50'
  return (
    <section className="min-w-0">
      <header className="flex items-center gap-1 border-b bg-background px-2 py-1.5">
        <h2 className="mr-auto px-1 text-sm font-semibold">{side}</h2>
        <input hidden ref={file} type="file" accept=".yml,.yaml,.json" onChange={async event => {
          const item = event.target.files?.[0]
          event.target.value = ''
          if (!item) return
          if (item.size > 256 * 1024) return setFileError('Choose a RuleSet up to 256 KiB.')
          try { change(await item.text()); setFileError('') } catch { setFileError('Could not read the file.') }
        }} />
        <button className={tool} disabled={disabled} title="Open RuleSet" aria-label={`Open ${side} YAML`} onClick={() => file.current?.click()}><FileUp size={16} /></button>
        <button className={tool} title="Download RuleSet" aria-label={`Download ${side} YAML`} onClick={() => download(`${side.toLowerCase()}.yaml`, value)}><Download size={16} /></button>
        <button className="ml-1 inline-flex h-8 items-center gap-1 rounded border bg-card px-2 text-xs font-medium hover:bg-muted disabled:opacity-60"
          disabled={disabled || validation.isPending} aria-label={`Validate ${side}`} onClick={() => validation.mutate(value)}>
          {validation.isPending ? 'Checking…' : current && validation.isSuccess ? <><Check size={14} /> Valid</> : 'Validate'}
        </button>
      </header>
      <RuleEditor label={`${side} YAML`} value={value} onChange={text => { setFileError(''); change(text) }} disabled={disabled} />
      {fileError && <p role="alert" className="p-3 text-sm text-destructive">{fileError}</p>}
      {current && validation.error && <pre role="alert" className="border-t p-3 text-xs whitespace-pre-wrap text-destructive wrap-anywhere">{validation.error.message}</pre>}
    </section>
  )
}

export default function Rules() {
  const { state } = useLocation()
  const [window] = useState(() => state?.replay ?? {
    from: new Date(Date.now() - 86400000).toISOString(), to: new Date().toISOString(),
  })
  const [docs, setDocs] = useState(initial)
  const [importing, setImporting] = useState(false)
  const run = useMutation({
    gcTime: 0, networkMode: 'always',
    mutationFn: async (form: FormData) => {
      const result = await api.POST('/api/v1/rules/compare', {
        body: { baseline: docs.Baseline, candidate: docs.Candidate },
        params: { query: replayQuery(form) },
      })
      if (typeof result.error === 'object') throw new Error(result.error.error)
      return unwrap(result)
    },
  })
  function change(side: Side, text: string) {
    run.reset()
    setDocs(current => ({ ...current, [side]: text }))
  }
  return (
    <div className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Rules</h1>
          <p className="text-sm text-muted-foreground">Compare matches on recorded alerts. Edits are temporary and never send notifications.</p>
        </div>
        <button className={button} disabled={run.isPending} onClick={() => setImporting(true)}><Upload size={15} /> Import Alertmanager</button>
      </header>
      <div className={`${panel} grid min-w-0 overflow-hidden divide-y lg:grid-cols-2 lg:divide-x lg:divide-y-0`}>
        {(['Baseline', 'Candidate'] as const).map(side =>
          <Editor key={side} side={side} value={docs[side]} disabled={run.isPending} change={text => change(side, text)} />)}
      </div>
      <form className="space-y-3" onChange={() => run.reset()} onSubmit={event => {
        event.preventDefault()
        run.mutate(new FormData(event.currentTarget))
      }}>
        <fieldset disabled={run.isPending} className="grid min-w-0 items-end gap-2 text-xs font-medium text-muted-foreground sm:grid-cols-2 xl:grid-cols-[14rem_14rem_1fr_1.2fr_auto]">
          <legend className="mb-1 text-sm font-semibold text-foreground">{state?.replay ? 'Window from Replay' : 'Replay window'}</legend>
          <ReplayFields initial={window} />
          <button type="submit" className="inline-flex min-h-9 items-center justify-center gap-2 rounded-md bg-primary px-4 text-sm text-primary-foreground hover:opacity-90 disabled:opacity-60 sm:col-span-full sm:justify-self-end xl:col-auto">
            {run.isPending ? <><LoaderCircle size={16} className="motion-safe:animate-spin" /> Comparing…</> : <><GitCompare size={16} /> Compare rules</>}
          </button>
        </fieldset>
        {run.error && <pre role="alert" className="text-sm whitespace-pre-wrap text-destructive wrap-anywhere">{run.error.message}</pre>}
      </form>
      {run.data ? <RuleDiff report={run.data} /> : <p className="border-t pt-3 text-xs text-muted-foreground">
        {docs.Baseline === baseline && docs.Candidate === candidate && 'Example: the candidate also routes firing warnings to triage. '}
        Download your YAML before leaving this page.
      </p>}
      {importing && <RuleImport close={() => setImporting(false)} apply={change} />}
    </div>
  )
}
