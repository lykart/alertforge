import { useIsFetching, useQueryClient } from '@tanstack/react-query'
import { BellOff, BellRing, Clock3, FileCode2, History, Layers3, LayoutDashboard, Mail, Moon, Network, Pause, Route as RouteIcon, Server, ShieldCheck, Siren, Sun } from 'lucide-react'
import { lazy, Suspense, useEffect, useState } from 'react'
import { Link, Navigate, NavLink, Route, Routes, useLocation, useMatch } from 'react-router-dom'
import { setAuthorization } from './api'
import { QuickSearch } from './components/QuickSearch'
import { ReaderAccess } from './components/ReaderAccess'
import { Button } from './components/ui/button'
import { cn } from './lib/utils'
import { Alerts } from './pages/Alerts'
import { Overview } from './pages/Overview'
import { Timeline } from './pages/Timeline'
import { Sources } from './pages/Sources'
import { Activity } from 'lucide-react'
import { System } from './pages/System'

let theme
try { theme = localStorage.getItem('theme') } catch {}
if (theme === 'dark' || (!theme && matchMedia('(prefers-color-scheme: dark)').matches)) {
  document.documentElement.classList.add('dark')
}

const Replay = lazy(() => import('./pages/Replay').then(module => ({ default: module.Replay })))
const Rules = lazy(() => import('./pages/Rules'))
const Correlation = lazy(() => import('./pages/Correlation'))
const Incidents = lazy(() => import('./pages/Incidents'))
const Routing = lazy(() => import('./pages/Routing'))
const Notifications = lazy(() => import('./pages/Notifications'))
const Events = lazy(() => import('./pages/Events'))
const Silences = lazy(() => import('./pages/Silences'))
const groups = [
  [
    { path: '/overview', label: 'Overview', icon: LayoutDashboard, page: Overview },
    { path: '/alerts', label: 'Alerts', icon: BellRing, page: Alerts },
    { path: '/incidents', label: 'Incidents', icon: Siren, page: Incidents },
    { path: '/replay', label: 'Replay', icon: History, page: Replay },
    { path: '/rules', label: 'Rules', icon: FileCode2, page: Rules },
    { path: '/correlation', label: 'Correlation', icon: Network, page: Correlation },
    { path: '/routing', label: 'Routing', icon: RouteIcon, page: Routing },
    { path: '/notifications', label: 'Notifications', icon: Mail, page: Notifications },
    { path: '/silences', label: 'Silences', icon: BellOff, page: Silences },
  ],
  [
    { path: '/events', label: 'Events', icon: Activity, page: Events },
    { path: '/sources', label: 'Sources', icon: Layers3, page: Sources },
    { path: '/system', label: 'System', icon: Server, page: System },
  ],
]
const sections = groups.flat()

function Navigation() {
  return (
    <nav aria-label="Main" className="flex flex-wrap border-b bg-card px-1 lg:fixed lg:inset-y-0 lg:left-0 lg:w-56 lg:flex-col lg:flex-nowrap lg:overflow-y-auto lg:border-r lg:border-b-0 lg:px-3">
      <Link to="/overview" className="hidden min-h-14 items-center gap-2.5 px-2 text-lg font-bold tracking-tight lg:flex">
        <img src={`${import.meta.env.BASE_URL}mark.svg`} width="30" height="30" alt="" />
        AlertForge
      </Link>
      {groups.map(group => (
        <div key={group[0].path} className="contents lg:grid lg:gap-1 lg:border-t lg:py-4">
          {group.map(({ path, label, icon: Icon }) => (
            <NavLink key={path} to={path} className={({ isActive }) => cn(
              'flex min-h-10 flex-1 basis-1/5 items-center justify-center gap-1 border-b-2 text-[10px] font-medium min-[380px]:text-xs min-[680px]:basis-auto md:text-sm lg:min-h-9 lg:justify-start lg:gap-3 lg:rounded-md lg:border-b-0 lg:border-l-2 lg:px-3',
              isActive ? 'border-brand text-primary lg:bg-accent lg:text-accent-foreground' : 'border-transparent text-muted-foreground hover:bg-muted hover:text-foreground',
            )}>
              <Icon size={17} className="hidden min-[900px]:block" />{label}
            </NavLink>
          ))}
        </div>
      ))}
      <div className="mt-auto hidden items-center gap-2 border-t px-3 pt-4 pb-1 text-xs text-muted-foreground lg:flex">
        <ShieldCheck size={16} /> Read-only console
      </div>
    </nav>
  )
}

function ThemeToggle() {
  const [dark, setDark] = useState(() => document.documentElement.classList.contains('dark'))
  const label = `Switch to ${dark ? 'light' : 'dark'} theme`
  return (
    <Button variant="ghost" size="icon" title={label} aria-label={label} onClick={() => {
      document.documentElement.classList.toggle('dark', !dark)
      setDark(!dark)
      try {
        localStorage.setItem('theme', dark ? 'light' : 'dark')
      } catch {
        // Storage may be disabled.
      }
    }}>
      {dark ? <Sun /> : <Moon />}
    </Button>
  )
}

function AutoRefresh({ paused }: { paused: boolean }) {
  const [seconds, setSeconds] = useState(0)
  const client = useQueryClient()
  const fetching = useIsFetching()
  useEffect(() => {
    if (paused || !seconds) return
    const timer = window.setInterval(() => {
      if (!document.hidden) void client.refetchQueries({ type: 'active' }, { cancelRefetch: false })
    }, seconds * 1000)
    return () => window.clearInterval(timer)
  }, [client, paused, seconds])
  if (paused) return seconds ? (
    <span className="flex items-center gap-1.5 text-xs text-muted-foreground" title="Auto-refresh paused during simulation">
      <Pause size={14} /> Paused
    </span>
  ) : null
  return (
    <label className="flex shrink-0 items-center gap-1.5 rounded-md border pl-2.5 text-sm" title="Auto-refresh">
      <Clock3 size={15} className={fetching ? 'animate-pulse text-primary' : 'text-muted-foreground'} />
      <span className="hidden text-muted-foreground md:inline">Auto-refresh</span>
      <select aria-label="Auto-refresh" value={seconds} onChange={event => setSeconds(Number(event.target.value))}
        className="h-8.5 rounded-md bg-card pr-1 font-medium">
        <option value="0">Off</option>
        <option value="15">15s</option>
        <option value="30">30s</option>
        <option value="60">1m</option>
        <option value="300">5m</option>
      </select>
    </label>
  )
}

export function App() {
  const client = useQueryClient()
  const [session, setSession] = useState(0)
  const { pathname } = useLocation()
  const timeline = useMatch('/alerts/:id')
  const current = sections.find(item => pathname.toLowerCase().startsWith(item.path)) ?? sections[0]

  function changeAccess(value: string) {
    setAuthorization(value)
    client.clear()
    setSession(previous => previous + 1)
  }

  return (
    <div className="lg:pl-56">
      <title>{`${timeline ? 'Timeline' : current.label} · AlertForge`}</title>
      <header className="flex h-14 items-center gap-2 border-b bg-card px-3 sm:gap-4 sm:px-6 lg:px-8">
        <Link to="/overview" className="flex shrink-0 items-center gap-2 font-bold tracking-tight lg:hidden">
          <img src={`${import.meta.env.BASE_URL}mark.svg`} width="30" height="30" alt="AlertForge" />
          <span aria-hidden className="hidden min-[480px]:inline">AlertForge</span>
        </Link>
        <QuickSearch key={session} sections={sections} />
        <div className="ml-auto flex items-center gap-1 sm:gap-2">
          <AutoRefresh paused={current.page === Replay || current.page === Rules || current.page === Correlation || current.page === Routing} />
          <ThemeToggle />
          <ReaderAccess onChange={changeAccess} />
        </div>
      </header>
      <Navigation />
      <main className="mx-auto max-w-[1600px] px-3 py-5 sm:px-6 lg:px-8 lg:py-6">
        <Suspense fallback={<p role="status">Loading workspace…</p>}>
          <Routes key={session}>
            {sections.map(({ path, page: Page }) => <Route key={path} path={path} element={<Page />} />)}
            <Route path="/alerts/:id" element={<Timeline />} />
            <Route path="*" element={<Navigate to="/overview" replace />} />
          </Routes>
        </Suspense>
      </main>
    </div>
  )
}
