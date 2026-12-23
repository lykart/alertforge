import * as Dialog from '@radix-ui/react-dialog'
import { useQuery } from '@tanstack/react-query'
import { BellRing, ListFilter, Search, X, type LucideIcon } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { api, unwrap } from '../api'
import { alertName, Status, Timestamp } from '../pages/shared'
import { Button } from './ui/button'

type Section = { path: string; label: string; icon: LucideIcon }
const uuid = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i

function SearchResults({ sections, close }: { sections: Section[]; close: () => void }) {
  const navigate = useNavigate()
  const [input, setInput] = useState('')
  const [settled, setSettled] = useState('')
  const [selected, setSelected] = useState('')
  const term = input.trim()
  const id = uuid.test(term) ? term.toLowerCase() : undefined
  const label = `alertname=${term}`
  useEffect(() => {
    const timer = window.setTimeout(() => setSettled(term), 300)
    return () => window.clearTimeout(timer)
  }, [term])
  const request = useQuery({
    queryKey: ['quick-search', term],
    enabled: !!term && term === settled,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      if (id) {
        const result = await api.GET('/api/v1/alerts/{id}', { params: { path: { id } }, signal })
        return [unwrap(result).data]
      }
      const query = { label: [label], limit: 5 }
      return unwrap(await api.GET('/api/v1/alerts', { params: { query }, signal })).data
    },
  })

  const options = sections
    .filter(section => section.label.toLowerCase().includes(term.toLowerCase()))
    .map(({ path, label, icon: Icon }) => ({ path, content: <><Icon size={16} />{label}</> }))
  for (const alert of request.data ?? []) {
    options.push({
      path: `/alerts/${alert.id}`,
      content: <>
        <BellRing size={16} className="shrink-0" />
        <span className="min-w-0 flex-1">
          <span className="block truncate font-medium">{alertName(alert)}</span>
          <span className="block truncate text-xs text-muted-foreground">{alert.sourceId} · <Timestamp value={alert.startsAt} /> UTC</span>
        </span>
        <Status status={alert.status} />
      </>,
    })
  }
  const name = id ? request.data?.[0]?.labels.alertname : term
  const filter = name ? `?${new URLSearchParams({ label: `alertname=${name}` })}` : ''
  if (!options.some(option => option.path === '/alerts') || filter) {
    options.push({
      path: `/alerts${filter}`,
      content: <><ListFilter size={16} className="shrink-0" /><span className="shrink-0">Open filters</span>{filter && <code className="truncate text-xs">alertname={name}</code>}</>,
    })
  }
  const active = Math.max(0, options.findIndex(option => option.path === selected))
  function choose(path: string) {
    close()
    navigate(path)
  }

  return (
    <>
      <div className="flex items-center gap-3 border-b px-4 py-2 focus-within:border-ring">
        <Search size={18} className="text-muted-foreground" />
        <input role="combobox" aria-label="Search sections and alerts" aria-expanded="true" aria-controls="search-results"
          aria-activedescendant={`result-${active}`} autoComplete="off" spellCheck={false} value={input}
          className="h-10 min-w-0 flex-1 outline-none sm:text-sm" placeholder="Section, exact alert name or UUID"
          onChange={event => { setInput(event.target.value); setSelected('') }}
          onKeyDown={event => {
            if (event.nativeEvent.isComposing) return
            if (event.key === 'Enter') choose(id && request.isPending ? `/alerts/${id}` : options[active].path)
            if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
            event.preventDefault()
            const next = (active + (event.key === 'ArrowDown' ? 1 : -1) + options.length) % options.length
            setSelected(options[next].path)
            document.getElementById(`result-${next}`)?.scrollIntoView({ block: 'nearest' })
          }} />
        <Dialog.Close asChild><Button variant="ghost" size="icon" aria-label="Close search"><X /></Button></Dialog.Close>
      </div>
      <div role="listbox" id="search-results" aria-label="Search results" className="min-h-0 overflow-y-auto p-2 text-sm">
        {options.map(({ path, content }, index) => (
          <div key={path} id={`result-${index}`} role="option" aria-selected={index === active}
            className="flex min-h-10 cursor-pointer items-center gap-3 rounded-md px-3 py-2 aria-selected:bg-accent aria-selected:text-accent-foreground"
            onMouseMove={() => setSelected(path)} onClick={() => choose(path)}>
            {content}
          </div>
        ))}
      </div>
      <Dialog.Description aria-live="polite" className="border-t px-4 py-3 text-xs text-muted-foreground">
        {!term ? 'Search sections or enter an exact alert name or UUID.' :
          request.isPending ? 'Searching alerts…' : request.error ? request.error.message :
          !request.data.length ? 'No alerts found. Check the exact name and capitalization.' :
          'Use ↑ ↓ to select, Enter to open or Esc to close.'}
      </Dialog.Description>
    </>
  )
}

export function QuickSearch({ sections }: { sections: Section[] }) {
  const [open, setOpen] = useState(false)
  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      if (!(event.metaKey || event.ctrlKey) || (event.code !== 'KeyK' && event.key.toLowerCase() !== 'k')) return
      event.preventDefault()
      if (!event.repeat && !document.querySelector('[role="dialog"]')) setOpen(true)
    }
    window.addEventListener('keydown', shortcut)
    return () => window.removeEventListener('keydown', shortcut)
  }, [])
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger asChild>
        <button aria-label="Search sections and alerts" aria-keyshortcuts="Control+k Meta+k"
          className="flex h-9 min-w-9 max-w-md flex-1 items-center gap-2 rounded-md border bg-background px-2.5 text-sm text-muted-foreground hover:border-input hover:text-foreground">
          <Search size={16} className="shrink-0" />
          <span className="truncate">Search<span className="hidden lg:inline"> sections and alerts</span></span>
          <kbd className="ml-auto hidden shrink-0 rounded-sm border bg-card px-1.5 text-xs md:block">
            {navigator.platform.includes('Mac') ? '⌘ K' : 'Ctrl K'}
          </kbd>
        </button>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-30 bg-black/45" />
        <Dialog.Content className="fixed top-[8dvh] left-1/2 z-40 flex max-h-[84dvh] w-[min(36rem,94vw)] -translate-x-1/2 flex-col rounded-lg border bg-card sm:top-[15dvh] sm:max-h-[70dvh]">
          <Dialog.Title className="sr-only">Quick search</Dialog.Title>
          <SearchResults sections={sections} close={() => setOpen(false)} />
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
