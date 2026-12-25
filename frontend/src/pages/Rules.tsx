import { useMutation, useQuery } from '@tanstack/react-query'
import { Check, Download, FileUp, GitCompare, LoaderCircle, Upload } from 'lucide-react'
import { useRef, useState } from 'react'
import { useLocation } from 'react-router-dom'
import { api, errorText, unwrap } from '../api'
import { PolicyDiff } from '../components/PolicyDiff'
import { RuleDiff } from '../components/RuleDiff'
import { RuleEditor } from '../components/RuleEditor'
import { RuleImport } from '../components/RuleImport'
import type { components } from '../generated/schema'
import { useT } from '../i18n'
import routingExample from '../routing-example.yaml?raw'
import { DateTimeField, useZoneLabel } from '../time'
import { ReplayFields, replayError, replayQuery } from './Replay'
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

function Editor({ side, value, change, disabled, policy }: {
  side: Side; value: string; change: (value: string) => void; disabled: boolean; policy?: Policy
}) {
  const t = useT()
  const original = side === 'Baseline'
  const file = useRef<HTMLInputElement>(null)
  const [fileError, setFileError] = useState<'' | 'size' | 'read'>('')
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
      <header className="flex flex-wrap items-center gap-1 border-b bg-background px-2 py-1.5">
        <h2 className="mr-auto px-1 text-sm font-semibold">{original ? t('Baseline', 'Исходный набор') : t('Candidate', 'Новый набор')}</h2>
        <input hidden ref={file} type="file" accept=".yml,.yaml,.json" onChange={async event => {
          const item = event.target.files?.[0]
          event.target.value = ''
          if (!item) return
          if (item.size > 256 * 1024) return setFileError('size')
          try { change(await item.text()); setFileError('') } catch { setFileError('read') }
        }} />
        <button className={tool} disabled={disabled} title={t('Open YAML', 'Открыть YAML')}
          aria-label={t(`Open ${side} YAML`, original ? 'Открыть YAML исходного набора' : 'Открыть YAML нового набора')}
          onClick={() => file.current?.click()}><FileUp size={16} /></button>
        <button className={tool} title={t('Download YAML', 'Скачать YAML')}
          aria-label={t(`Download ${side} YAML`, original ? 'Скачать YAML исходного набора' : 'Скачать YAML нового набора')}
          onClick={() => download(`${policy ? `${policy}-` : ''}${side.toLowerCase()}.yaml`, value)}><Download size={16} /></button>
        {!policy && <button className="ml-1 inline-flex h-8 items-center gap-1 rounded border bg-card px-2 text-xs font-medium hover:bg-muted disabled:opacity-60"
          disabled={disabled || validation.isPending} aria-label={t(`Validate ${side}`, original ? 'Проверить исходный набор' : 'Проверить новый набор')} onClick={() => validation.mutate(value)}>
          {validation.isPending ? t('Checking…', 'Проверка…') : current && validation.isSuccess ? <><Check size={14} /> {t('Valid', 'Верно')}</> : t('Validate', 'Проверить')}
        </button>}
      </header>
      <RuleEditor label={t(`${side} YAML`, original ? 'YAML исходного набора' : 'YAML нового набора')} value={value} onChange={text => { setFileError(''); change(text) }} disabled={disabled} />
      {fileError && <p role="alert" className="p-3 text-sm text-destructive">
        {fileError === 'size' ? t('Choose a file up to 256 KiB.', 'Выберите файл размером до 256 КиБ.') : t('Could not read the file.', 'Не удалось прочитать файл.')}
      </p>}
      {current && validation.error && <pre role="alert" className="border-t p-3 text-xs whitespace-pre-wrap text-destructive wrap-anywhere">{errorText(validation.error, t)}</pre>}
    </section>
  )
}

type Policy = 'routing' | 'correlation'
type Mode = Policy | 'cel'
type Report = components['schemas']['RoutingComparison'] | components['schemas']['CorrelationComparison']

const examples = {
  routing: routingExample,
  correlation: `apiVersion: alertforge.io/v1alpha1
kind: CorrelationPolicy
rules:
  - name: by-alert
    match: 'status == "firing"'
    group_by: [alertname]
    window: 24h
`,
}

function PolicyComparison({ kind, active }: { kind: Policy; active: string }) {
  const t = useT()
  const zone = useZoneLabel()
  const source = active || examples[kind]
  const [docs, setDocs] = useState({ Baseline: source, Candidate: source })
  const [now] = useState(() => new Date().setUTCMilliseconds(0))
  const fields = kind === 'routing' ? ['from', 'to'] : ['at']
  const run = useMutation({
    gcTime: 0, networkMode: 'always',
    mutationFn: async (form: FormData) => {
      const body = { baseline: docs.Baseline, candidate: docs.Candidate }
      const result = kind === 'routing'
        ? await api.POST('/api/v1/routing/compare', { body, params: { query: replayQuery(form) } })
        : await api.POST('/api/v1/correlation/compare', { body, params: { query: { at: String(form.get('at')) } } })
      if (result.response.status === 422 && result.error) {
        throw new Error(typeof result.error === 'string' ? result.error : result.error.error)
      }
      return unwrap<Report>(result)
    },
  })
  function change(side: Side, text: string) {
    run.reset()
    setDocs(current => ({ ...current, [side]: text }))
  }
  return <div className="space-y-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <p role="status" className="text-sm text-muted-foreground">
        {docs.Baseline !== source ? t('Baseline: local draft', 'Исходный набор: локальный черновик')
          : active ? t('Source: active policy', 'Источник: действующая политика')
          : t('No active policy. Showing an example.', 'Действующей политики нет. Показан пример.')}
      </p>
      <button className={button} disabled={run.isPending || docs.Candidate === docs.Baseline}
        onClick={() => change('Candidate', docs.Baseline)}>{t('Reset candidate', 'Сбросить копию')}</button>
    </div>
    <div className={`${panel} grid min-w-0 overflow-hidden divide-y lg:grid-cols-2 lg:divide-x lg:divide-y-0`}>
      {(['Baseline', 'Candidate'] as const).map(side =>
        <Editor key={side} policy={kind} side={side} value={docs[side]} disabled={run.isPending} change={text => change(side, text)} />)}
    </div>
    <form onSubmit={event => {
      event.preventDefault()
      run.mutate(new FormData(event.currentTarget))
    }}>
      <fieldset disabled={run.isPending} className="flex min-w-0 flex-wrap items-end gap-3">
        {fields.map(field => <label key={field} className="min-w-0 w-full text-xs font-medium text-muted-foreground sm:w-56">
          {field === 'from' ? t('From', 'С') : field === 'to' ? t('To', 'До') : t('Evaluate at', 'На момент')} ({zone})
          <DateTimeField required name={field} onValueChange={() => run.reset()}
            defaultValue={new Date(field === 'from' ? now - 86400000 : now).toISOString()}
            className="mt-1 block min-h-9 w-full min-w-0 rounded-md border border-input bg-background px-2 text-[13px] text-foreground" />
        </label>)}
        <button type="submit" disabled={!docs.Baseline.trim() || !docs.Candidate.trim()}
          className="ml-auto inline-flex min-h-9 w-full items-center justify-center gap-2 rounded-md bg-primary px-4 text-sm text-primary-foreground hover:opacity-90 disabled:opacity-60 sm:w-auto">
          {run.isPending ? <><LoaderCircle size={16} className="motion-safe:animate-spin" /> {t('Comparing…', 'Сравнение…')}</> : <><GitCompare size={16} /> {t('Compare policies', 'Сравнить политики')}</>}
        </button>
      </fieldset>
    </form>
    {run.error && <pre role="alert" className="text-sm whitespace-pre-wrap text-destructive wrap-anywhere">{replayError(errorText(run.error, t), t)}</pre>}
    {run.data && <PolicyDiff report={run.data} />}
  </div>
}

export default function Rules() {
  const t = useT()
  const { state, search } = useLocation()
  const [mode, setMode] = useState<Mode>(() => state?.replay ? 'cel'
    : new URLSearchParams(search).get('mode') === 'correlation' ? 'correlation' : 'routing')
  const [visited, setVisited] = useState<Mode[]>([mode])
  const policies = useQuery({
    queryKey: ['comparison-policies'], enabled: mode !== 'cel', gcTime: 0, staleTime: 'static',
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/policies', { signal })),
  })
  const labels = {
    routing: t('Routing', 'Маршрутизация'),
    correlation: t('Correlation', 'Корреляция'),
    cel: t('CEL rules', 'Правила CEL'),
  }
  return <div className="space-y-4">
    <header>
      <h1 className="text-xl font-semibold tracking-tight">{t('Rule comparison', 'Сравнение правил')}</h1>
      <p className="text-sm text-muted-foreground">{t('Compare rules on recorded data. Edits are temporary and never send notifications.', 'Сравните правила на записанных данных. Правки временные, уведомления не отправляются.')}</p>
    </header>
    <div role="group" aria-label={t('Rule type', 'Тип правил')} className="flex flex-wrap gap-1 border-b max-[380px]:text-[11px] min-[380px]:text-xs sm:text-sm">
      {(['routing', 'correlation', 'cel'] as const).map(key =>
        <button key={key} aria-pressed={mode === key} className={`min-h-9 border-b-2 px-1 font-medium sm:px-3 ${mode === key ? 'border-brand text-primary' : 'border-transparent text-muted-foreground hover:bg-muted'}`}
          onClick={() => {
            if (!visited.includes(key)) setVisited([...visited, key])
            setMode(key)
          }}>{labels[key]}</button>)}
    </div>
    {mode !== 'cel' && policies.isPending && <p role="status">{t('Loading active policy…', 'Загрузка действующей политики…')}</p>}
    {mode !== 'cel' && policies.error && <div role="alert" className="space-y-2 text-sm text-destructive">
      <p>{errorText(policies.error, t)}</p>
      <button className={button} onClick={() => void policies.refetch()}>{t('Retry', 'Повторить')}</button>
    </div>}
    {visited.map(key => <div key={key} hidden={mode !== key}>
      {key === 'cel' ? <CELComparison /> : policies.data && <PolicyComparison kind={key} active={policies.data[key]} />}
    </div>)}
  </div>
}

function CELComparison() {
  const t = useT()
  const { state } = useLocation()
  const [window] = useState(() => {
    const now = new Date().setUTCMilliseconds(0)
    return state?.replay ?? {
      from: new Date(now - 86400000).toISOString(), to: new Date(now).toISOString(),
    }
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
        <p className="max-w-2xl text-sm text-muted-foreground">{t(
          'CEL (Common Expression Language) defines conditions for matching alerts. Compare matches without grouping or delivery timers.',
          'CEL (Common Expression Language) — язык условий отбора алертов. Здесь сравниваются совпадения без группировки и таймеров доставки.',
        )}</p>
        <button className={button} disabled={run.isPending} onClick={() => setImporting(true)}><Upload size={15} /> {t('Import Alertmanager', 'Импорт из Alertmanager')}</button>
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
          <legend className="mb-1 text-sm font-semibold text-foreground">{state?.replay ? t('Window from Replay', 'Период из раздела «Воспроизведение»') : t('Replay window', 'Период воспроизведения')}</legend>
          <ReplayFields initial={window} onPick={run.reset} />
          <button type="submit" className="inline-flex min-h-9 items-center justify-center gap-2 rounded-md bg-primary px-4 text-sm text-primary-foreground hover:opacity-90 disabled:opacity-60 sm:col-span-full sm:justify-self-end xl:col-auto">
            {run.isPending ? <><LoaderCircle size={16} className="motion-safe:animate-spin" /> {t('Comparing…', 'Сравнение…')}</> : <><GitCompare size={16} /> {t('Compare rules', 'Сравнить правила')}</>}
          </button>
        </fieldset>
        {run.error && <pre role="alert" className="text-sm whitespace-pre-wrap text-destructive wrap-anywhere">{replayError(errorText(run.error, t), t)}</pre>}
      </form>
      {run.data ? <RuleDiff report={run.data} /> : <p className="border-t pt-3 text-xs text-muted-foreground">
        {docs.Baseline === baseline && docs.Candidate === candidate && t('Example: the candidate also routes firing warnings to triage. ', 'Пример: новый набор также направляет активные предупреждения в triage. ')}
        {t('Download your YAML before leaving this page.', 'Скачайте YAML перед уходом со страницы.')}
      </p>}
      {importing && <RuleImport close={() => setImporting(false)} apply={change} />}
    </div>
  )
}
