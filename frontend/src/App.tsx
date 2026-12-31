import { useIsFetching, useQueryClient } from '@tanstack/react-query'
import { Activity, BellOff, BellRing, Clock3, FileCode2, History, Languages, Layers3, LayoutDashboard, Mail, Moon, Network, Pause, Route as RouteIcon, Server, Siren, Sun } from 'lucide-react'
import { lazy, Suspense, useEffect, useState } from 'react'
import { Dropdown } from './components/ui/select'
import { browserZone, offset, ZoneContext, type Zone } from './time'
import { Globe, Monitor } from 'lucide-react'
import { Link, Navigate, NavLink, Route, Routes, useLocation, useMatch, useSearchParams } from 'react-router-dom'
import { access, setAuthorization } from './api'
import { routePrefix, uiBase } from './paths'
import { QuickSearch } from './components/QuickSearch'
import { ReaderAccess } from './components/ReaderAccess'
import { Button } from './components/ui/button'
import { cn } from './lib/utils'
import { Alerts } from './pages/Alerts'
import { Overview } from './pages/Overview'
import { Timeline } from './pages/Timeline'
import { Sources } from './pages/Sources'
import { initialLanguage, LanguageContext, useLanguage, useT, type Language, type Translate } from './i18n'
import { System } from './pages/System'

const systemDark = matchMedia('(prefers-color-scheme: dark)')
function initialTheme() {
  const override = new URLSearchParams(location.search).get('theme')
  if (override === 'dark' || override === 'light') return override
  try {
    const saved = localStorage.getItem('theme')
    if (saved === 'dark' || saved === 'light') return saved
  } catch { /* Storage may be disabled. */ }
  return 'system'
}

function applyTheme(theme: string) {
  document.documentElement.classList.toggle('dark', theme === 'dark' || (theme === 'system' && systemDark.matches))
}
applyTheme(initialTheme())

const Replay = lazy(() => import('./pages/Replay').then(module => ({ default: module.Replay })))
const Rules = lazy(() => import('./pages/Rules'))
const Correlation = lazy(() => import('./pages/Correlation'))
const Incidents = lazy(() => import('./pages/Incidents'))
const Routing = lazy(() => import('./pages/Routing'))
const Notifications = lazy(() => import('./pages/Notifications'))
const Events = lazy(() => import('./pages/Events'))
const Silences = lazy(() => import('./pages/Silences'))
const groupsFor = (t: Translate) => [
  [
    { path: '/overview', label: t('Overview', 'Обзор'), icon: LayoutDashboard, page: Overview },
    { path: '/alerts', label: t('Alerts', 'Алерты'), icon: BellRing, page: Alerts },
    { path: '/incidents', label: t('Incidents', 'Инциденты'), icon: Siren, page: Incidents },
    { path: '/replay', label: t('Replay', 'Воспроизведение'), icon: History, page: Replay },
    { path: '/rules', label: t('Rule comparison', 'Сравнение правил'), icon: FileCode2, page: Rules },
    { path: '/correlation', label: t('Correlation', 'Корреляция'), icon: Network, page: Correlation },
    { path: '/routing', label: t('Routing', 'Маршрутизация'), icon: RouteIcon, page: Routing },
    { path: '/notifications', label: t('Notifications', 'Уведомления'), icon: Mail, page: Notifications },
    { path: '/silences', label: t('Silences', 'Заглушения'), icon: BellOff, page: Silences },
  ],
  [
    { path: '/events', label: t('Events', 'События'), icon: Activity, page: Events },
    { path: '/sources', label: t('Sources', 'Источники'), icon: Layers3, page: Sources },
    { path: '/system', label: t('System', 'Система'), icon: Server, page: System },
  ],
]

function Navigation({ groups }: { groups: ReturnType<typeof groupsFor> }) {
  const t = useT()
  return (
    <nav aria-label={t('Main', 'Главное меню')} className="flex flex-wrap border-b bg-card px-1 lg:fixed lg:inset-y-0 lg:left-0 lg:w-56 lg:flex-col lg:flex-nowrap lg:overflow-y-auto lg:border-r lg:border-b-0 lg:px-3">
      <Link to="/overview" className="hidden min-h-14 items-center gap-2.5 px-2 text-lg font-bold tracking-tight lg:flex">
        <img src={`${uiBase}/mark.svg`} width="30" height="30" alt="" />
        AlertForge
      </Link>
      {groups.map(group => (
        <div key={group[0].path} className="contents lg:grid lg:gap-1 lg:border-t lg:py-4">
          {group.map(({ path, label, icon: Icon }) => (
            <NavLink key={path} to={path} className={({ isActive }) => cn(
              'flex min-h-10 flex-1 basis-1/3 items-center justify-center gap-1 border-b-2 text-center text-[10px] font-medium min-[380px]:basis-1/4 min-[460px]:text-xs md:basis-1/6 md:text-sm lg:min-h-9 lg:justify-start lg:gap-3 lg:rounded-md lg:border-b-0 lg:border-l-2 lg:px-3',
              isActive ? 'border-brand text-primary lg:bg-accent lg:text-accent-foreground' : 'border-transparent text-muted-foreground hover:bg-muted hover:text-foreground',
            )}>
              <Icon size={17} className="hidden min-[900px]:block" />{label}
            </NavLink>
          ))}
        </div>
      ))}
    </nav>
  )
}

function ThemePicker() {
  const t = useT()
  const [params, setParams] = useSearchParams()
  const [theme, setTheme] = useState<string>(initialTheme)
  useEffect(() => {
    const update = () => applyTheme(theme)
    update()
    if (theme !== 'system') return
    systemDark.addEventListener('change', update)
    return () => systemDark.removeEventListener('change', update)
  }, [theme])
  const Icon = theme === 'system' ? Monitor : theme === 'dark' ? Moon : Sun
  return (
    <Dropdown label={t('Theme', 'Тема')} value={theme} align="end" className={compactPicker}
      options={[['system', t('System', 'Системная')], ['light', t('Light', 'Светлая')], ['dark', t('Dark', 'Тёмная')]]}
      onChange={value => {
        setTheme(value)
        if (params.has('theme')) {
          const next = new URLSearchParams(params)
          next.delete('theme')
          setParams(next, { replace: true })
        }
        try { localStorage.setItem('theme', value) } catch { /* Storage may be disabled. */ }
      }}>
      <Icon size={16} />
    </Dropdown>
  )
}

function AutoRefresh({ paused }: { paused: boolean }) {
  const t = useT()
  const label = t('Auto-refresh', 'Автообновление')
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
    <span className="flex items-center gap-1.5 text-xs text-muted-foreground" title={t('Auto-refresh paused during simulation', 'Автообновление приостановлено на время симуляции')}>
      <Pause size={14} /> {t('Paused', 'Пауза')}
    </span>
  ) : null
  const options = refreshOptions(t)
  return (
    <Dropdown label={label} value={String(seconds)} onChange={value => setSeconds(Number(value))}
      className="shrink-0 gap-1 px-1 sm:gap-1.5 sm:px-2" align="end"
      options={options}>
      <Clock3 size={15} className={cn('hidden min-[380px]:block', fetching ? 'animate-pulse text-primary' : 'text-muted-foreground')} />
      <span className="hidden text-muted-foreground lg:inline">{label}</span>
      <span className="w-10 whitespace-nowrap text-center tabular-nums">{options.find(([id]) => id === String(seconds))?.[1]}</span>
    </Dropdown>
  )
}

function refreshOptions(t: Translate): [string, string][] {
  return [['0', t('Off', 'Выкл.')], ['15', t('15s', '15 с')], ['30', t('30s', '30 с')],
    ['60', t('1m', '1 мин')], ['300', t('5m', '5 мин')]]
}

export function App() {
  const [language, setLanguage] = useState(initialLanguage)
  useEffect(() => {
    document.documentElement.lang = language
  }, [language])
  function changeLanguage(next: Language) {
    setLanguage(next)
    if (import.meta.env.MODE === 'demo') {
      const url = new URL(location.href)
      url.searchParams.set('lang', next)
      history.replaceState(history.state, '', url)
    }
    try { localStorage.setItem('language', next) } catch {
      // Storage may be disabled.
    }
  }
  return <LanguageContext value={language}><Workspace onLanguage={changeLanguage} /></LanguageContext>
}

const compactPicker = 'gap-1 border-0 px-1 text-xs max-[380px]:w-8 max-[380px]:justify-center max-[380px]:[&>svg:last-child]:hidden sm:px-2'

function LanguagePicker({ onChange }: { onChange: (language: Language) => void }) {
  const label = useT()('Language', 'Язык')
  const language = useLanguage()
  return (
    <Dropdown label={label} value={language} onChange={value => onChange(value as Language)} align="end"
      className={`${compactPicker} font-medium sm:gap-1.5`} options={[['en', 'English'], ['ru', 'Русский']]}>
      <Languages size={16} className="hidden sm:block" />
      <span className="w-4 text-center">{language.toUpperCase()}</span>
    </Dropdown>
  )
}

function DemoBanner() {
  const t = useT()
  const [ready, setReady] = useState<boolean>()
  useEffect(() => {
    void import('./demo').then(module => module.ready).then(setReady, () => setReady(false))
  }, [])
  return <div className="mb-4 flex flex-wrap items-center gap-x-3 gap-y-1 rounded-md border bg-muted px-3 py-2 text-xs">
    <strong className="text-primary">{t('Demo · Synthetic data', 'Демо · Синтетические данные')}</strong>
    <span role="status">{ready === undefined ? t('Loading the engine (10 MB)…', 'Загрузка движка (10 МБ)…')
      : ready ? t('Runs in this tab. Reload to reset changes.', 'Работает в этой вкладке. Обновите страницу для сброса изменений.')
        : t('Could not start the demo. Reload to retry.', 'Не удалось запустить демо. Обновите страницу.')}</span>
    <a className="ml-auto underline" href={t('../', '../ru/')}>{t('Back to website', 'На сайт')}</a>
  </div>
}

function Workspace({ onLanguage }: { onLanguage: (language: Language) => void }) {
  const t = useT()
  const [zone, setZone] = useState<Zone>(() => {
    try { if (localStorage.getItem('zone') === 'utc') return 'utc' } catch { /* Storage may be disabled. */ }
    return 'local'
  })
  const local = offset(new Date())
  const groups = groupsFor(t)
  const sections = groups.flat()
  const client = useQueryClient()
  const [session, setSession] = useState(0)
  const [signedOut, setSignedOut] = useState(false)
  const [logoutFailed, setLogoutFailed] = useState(false)
  const { pathname } = useLocation()
  const timeline = useMatch('/alerts/:id')
  const current = sections.find(item => pathname.toLowerCase().startsWith(item.path)) ?? sections[0]

  function changeAccess(value: string) {
    setAuthorization(value)
    client.clear()
    setSession(previous => previous + 1)
  }

  async function logout() {
    try {
      const response = await fetch(`${routePrefix}/auth/logout`, {method: 'POST', headers: {'X-AlertForge-Write': '1'}})
      if (!response.ok) throw new Error()
      changeAccess('')
      setSignedOut(true)
    } catch { setLogoutFailed(true) }
  }
  if (access.oidc && (!access.authenticated || signedOut)) {
    return <main className="p-8"><a className="text-primary underline" href={`${routePrefix}/auth/login`}>{t('Sign in with OIDC', 'Войти через OIDC')}</a></main>
  }

  return (
    <ZoneContext value={zone}><div className="lg:pl-56">
      <title>{`${timeline ? t('Timeline', 'Хронология') : current.label} · AlertForge`}</title>
      <header className="flex h-14 items-center gap-1 border-b bg-card px-1.5 min-[380px]:gap-2 min-[380px]:px-3 sm:gap-4 sm:px-6 lg:px-8">
        <Link to="/overview" className="flex shrink-0 items-center gap-2 font-bold tracking-tight lg:hidden">
          <img src={`${uiBase}/mark.svg`} width="30" height="30" alt="AlertForge" />
          <span aria-hidden className="hidden min-[480px]:inline">AlertForge</span>
        </Link>
        <QuickSearch key={session} sections={sections} />
        <div className="ml-auto flex items-center gap-1 sm:gap-2">
          <AutoRefresh paused={current.page === Replay || current.page === Rules || current.page === Correlation || current.page === Routing} />
          <Dropdown label={t('Time zone', 'Часовой пояс')} value={zone} align="end"
            className={compactPicker}
            options={[['local', `${t('Browser', 'Браузер')} · ${browserZone} (${local})`], ['utc', 'UTC']]}
            onChange={value => {
              setZone(value as Zone)
              try { localStorage.setItem('zone', value) } catch { /* Storage may be disabled. */ }
            }}>
            <Globe size={15} />
            <span className="hidden w-17 text-center whitespace-nowrap tabular-nums min-[540px]:inline">{zone === 'utc' ? 'UTC' : local}</span>
          </Dropdown>
          <LanguagePicker onChange={onLanguage} />
          <ThemePicker />
          {access.oidc ? <Button variant="ghost" onClick={logout} className="px-1 text-xs">{t('Sign out', 'Выйти')}</Button>
            : access.readerMethods.length > 0 && <ReaderAccess methods={access.readerMethods} onChange={changeAccess} />}
        </div>
      </header>
      <Navigation groups={groups} />
      <main className="mx-auto max-w-[1600px] px-3 py-5 sm:px-6 lg:px-8 lg:py-6">
        {import.meta.env.MODE === 'demo' && <DemoBanner />}
        {logoutFailed && <p role="alert">{t('Sign out failed. Try again.', 'Выйти не удалось. Повторите попытку.')}</p>}
        <Suspense fallback={<p role="status">{t('Loading workspace…', 'Загрузка…')}</p>}>
          <Routes key={session}>
            {sections.map(({ path, page: Page }) => <Route key={path} path={path} element={<Page />} />)}
            <Route path="/alerts/:id" element={<Timeline />} />
            <Route path="/incidents/:id" element={<Incidents />} />
            <Route path="*" element={<Navigate to="/overview" replace />} />
          </Routes>
        </Suspense>
      </main>
    </div></ZoneContext>
  )
}
