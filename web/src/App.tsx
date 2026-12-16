import { useEffect, useState } from 'react'
import {
  Activity,
  ChevronDown,
  ChevronRight,
  Eye,
  EyeOff,
  Film,
  FolderCog,
  LayoutDashboard,
  LogOut,
  Moon,
  Recycle,
  Settings,
  ShieldCheck,
  Subtitles,
  Sun,
} from 'lucide-react'
import { api, AuthStatus } from './api'
import { Btn, Card, Field, Input } from './components/UI'
import { DashboardView } from './views/DashboardView'
import { LibrariesView } from './views/LibrariesView'
import { TasksView } from './views/TasksView'
import { MediaView } from './views/MediaView'
import { WashTrashView } from './views/WashTrashView'
import { SubtitlesView } from './views/SubtitlesView'
import { AuditOpsView } from './views/AuditOpsView'
import { SettingsView } from './views/SettingsView'

type Page = 'dashboard' | 'libraries' | 'tasks' | 'media' | 'wash' | 'subtitles' | 'audit' | 'settings'

export default function App() {
  const [auth, setAuth] = useState<AuthStatus | null>(null)
  const [page, setPage] = useState<Page>('dashboard')
  const [dark, setDark] = useState(() => localStorage.getItem('mtt_theme') !== 'light')
  const [blurNSFW, setBlurNSFW] = useState(() => localStorage.getItem('mtt_blur') === 'true')
  const [showLocalTools, setShowLocalTools] = useState(() => localStorage.getItem('mtt_plus_show_local') === 'true')
  const [sseTick, setSseTick] = useState(0)
  const [toast, setToast] = useState<string | null>(null)

  // Auth form
  const [username, setUsername] = useState('admin')
  const [password, setPassword] = useState('')
  const [authErr, setAuthErr] = useState('')

  const showToast = (msg: string) => {
    setToast(msg)
    setTimeout(() => setToast((cur) => (cur === msg ? null : cur)), 3800)
  }

  const checkAuth = () => {
    api<AuthStatus>('/api/v1/auth/status')
      .then(setAuth)
      .catch(() => {})
  }

  useEffect(() => {
    checkAuth()
  }, [])

  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark)
    localStorage.setItem('mtt_theme', dark ? 'dark' : 'light')
  }, [dark])

  useEffect(() => {
    localStorage.setItem('mtt_blur', String(blurNSFW))
  }, [blurNSFW])

  useEffect(() => {
    localStorage.setItem('mtt_plus_show_local', String(showLocalTools))
  }, [showLocalTools])

  // Subscribe to live SSE task stream when authenticated (never clobbers Settings form!)
  useEffect(() => {
    if (!auth?.authenticated) return
    const es = new EventSource('/api/v1/events/stream')
    const bump = () => setSseTick((n) => n + 1)
    es.addEventListener('task_created', bump)
    es.addEventListener('task_updated', bump)
    es.addEventListener('task_log', bump)
    return () => es.close()
  }, [auth?.authenticated])

  const submitAuth = async (e: React.FormEvent) => {
    e.preventDefault()
    setAuthErr('')
    try {
      const endpoint = auth?.needs_setup ? '/api/v1/auth/setup' : '/api/v1/auth/login'
      await api(endpoint, { method: 'POST', body: JSON.stringify({ username, password }) })
      setPassword('')
      checkAuth()
    } catch (err: any) {
      setAuthErr(err.message)
    }
  }

  const logout = async () => {
    await api('/api/v1/auth/logout', { method: 'POST' })
    checkAuth()
  }

  if (!auth) {
    return <div className="min-h-screen flex items-center justify-center text-sm text-zinc-500">正在连接 mtt...</div>
  }

  if (!auth.authenticated) {
    return (
      <div className="min-h-screen flex items-center justify-center p-4 bg-zinc-50 dark:bg-zinc-950">
        <div className="w-full max-w-sm">
          <Card
            title={auth.needs_setup ? '首次启动 · 初始化 mtt 管理员' : '登录 mtt 控制台'}
            subtitle="MetaTube 零侵入外围伴侣服务"
          >
            <form onSubmit={submitAuth} className="space-y-3.5">
              <Field label="用户名"><Input value={username} onChange={(e) => setUsername(e.target.value)} required /></Field>
              <Field label="密码" hint={auth.needs_setup ? '至少 6 位' : ''}>
                <Input type="password" value={password} onChange={(e) => setPassword(e.target.value)} required autoFocus />
              </Field>
              {authErr && <div className="text-xs text-rose-500">{authErr}</div>}
              <Btn variant="primary" type="submit" className="w-full">
                {auth.needs_setup ? '创建管理员并进入' : '登录'}
              </Btn>
            </form>
          </Card>
        </div>
      </div>
    )
  }

  const coreNav: { id: Page; label: string; icon: any }[] = [
    { id: 'dashboard', label: '网关与概览', icon: LayoutDashboard },
    { id: 'tasks', label: '任务与日志', icon: Activity },
    { id: 'settings', label: '系统设置', icon: Settings },
  ]

  const localNav: { id: Page; label: string; icon: any }[] = [
    { id: 'libraries', label: '媒体库 & 清洗', icon: FolderCog },
    { id: 'media', label: '媒体与裁剪', icon: Film },
    { id: 'wash', label: '洗版与回收站', icon: Recycle },
    { id: 'subtitles', label: '三源字幕', icon: Subtitles },
    { id: 'audit', label: '体检与缓存', icon: ShieldCheck },
  ]

  return (
    <div className="min-h-screen flex flex-col lg:flex-row">
      {/* Sidebar */}
      <aside className="w-full lg:w-56 shrink-0 border-b lg:border-b-0 lg:border-r border-zinc-200 dark:border-zinc-800 bg-white dark:bg-zinc-950 flex flex-col">
        <div className="px-4 py-3.5 flex items-center justify-between border-b border-zinc-200 dark:border-zinc-800">
          <div className="flex items-center gap-2">
            <div className="w-7 h-7 rounded-lg bg-indigo-600 text-white font-mono font-bold text-xs flex items-center justify-center">mtt</div>
            <div>
              <div className="flex items-center gap-1.5">
                <span className="text-sm font-semibold leading-none">mtt</span>
                <span className="rounded bg-indigo-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-indigo-600 dark:text-indigo-300 leading-none">Plus</span>
              </div>
              <div className="text-[10px] text-zinc-400 font-mono mt-0.5">v{auth.version}</div>
            </div>
          </div>
          <div className="flex items-center gap-1">
            <button
              title={blurNSFW ? '已开启防社死模糊 (点击关闭)' : '一键模糊封面 (防社死)'}
              onClick={() => setBlurNSFW(!blurNSFW)}
              className={`p-1.5 rounded-lg transition ${blurNSFW ? 'bg-indigo-600 text-white' : 'text-zinc-500 hover:bg-zinc-100 dark:hover:bg-zinc-800'}`}
            >
              {blurNSFW ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
            </button>
            <button
              title="切换深/浅色主题"
              onClick={() => setDark(!dark)}
              className="p-1.5 rounded-lg text-zinc-500 hover:bg-zinc-100 dark:hover:bg-zinc-800"
            >
              {dark ? <Sun className="w-4 h-4" /> : <Moon className="w-4 h-4" />}
            </button>
          </div>
        </div>

        <nav className="p-2 flex lg:flex-col gap-1 overflow-x-auto">
          <div className="hidden lg:block px-3 pt-1 pb-0.5 text-[10px] font-semibold uppercase tracking-wider text-zinc-400">
            Emby 增强网关
          </div>
          {coreNav.map((item) => {
            const Icon = item.icon
            const active = page === item.id
            return (
              <button
                key={item.id}
                onClick={() => setPage(item.id)}
                className={`flex items-center gap-2.5 px-3 py-2 rounded-lg text-xs font-medium whitespace-nowrap transition ${
                  active
                    ? 'bg-indigo-600/10 text-indigo-600 dark:text-indigo-400'
                    : 'text-zinc-600 dark:text-zinc-400 hover:bg-zinc-100 dark:hover:bg-zinc-900'
                }`}
              >
                <Icon className="w-4 h-4 shrink-0" />
                {item.label}
              </button>
            )
          })}

          <button
            onClick={() => setShowLocalTools(!showLocalTools)}
            className="mt-0 lg:mt-2 flex items-center justify-between gap-1.5 px-3 py-1.5 rounded-lg text-[11px] font-semibold text-zinc-400 hover:text-zinc-600 dark:hover:text-zinc-200 hover:bg-zinc-100 dark:hover:bg-zinc-900 whitespace-nowrap transition"
          >
            <span>本地整理工具 ({localNav.length})</span>
            {showLocalTools ? <ChevronDown className="w-3.5 h-3.5" /> : <ChevronRight className="w-3.5 h-3.5" />}
          </button>

          {showLocalTools &&
            localNav.map((item) => {
              const Icon = item.icon
              const active = page === item.id
              return (
                <button
                  key={item.id}
                  onClick={() => setPage(item.id)}
                  className={`flex items-center gap-2.5 px-3 py-2 rounded-lg text-xs font-medium whitespace-nowrap transition ${
                    active
                      ? 'bg-indigo-600/10 text-indigo-600 dark:text-indigo-400'
                      : 'text-zinc-600 dark:text-zinc-400 hover:bg-zinc-100 dark:hover:bg-zinc-900'
                  }`}
                >
                  <Icon className="w-4 h-4 shrink-0" />
                  {item.label}
                </button>
              )
            })}
        </nav>

        <div className="mt-auto hidden lg:flex items-center justify-between px-4 py-3 border-t border-zinc-200 dark:border-zinc-800 text-xs text-zinc-500">
          <span className="truncate">{auth.username}</span>
          {!auth.auth_disabled && (
            <button onClick={logout} title="退出登录" className="p-1 rounded hover:bg-zinc-100 dark:hover:bg-zinc-800">
              <LogOut className="w-3.5 h-3.5" />
            </button>
          )}
        </div>
      </aside>

      {/* Main Content */}
      <main className="flex-1 min-w-0 p-4 lg:p-6 max-w-7xl mx-auto w-full">
        {page === 'dashboard' && <DashboardView apiKey={auth.api_key || ''} onToast={showToast} />}
        {page === 'libraries' && <LibrariesView onToast={showToast} />}
        {page === 'tasks' && <TasksView sseTick={sseTick} onToast={showToast} />}
        {page === 'media' && <MediaView blurNSFW={blurNSFW} onToast={showToast} />}
        {page === 'wash' && <WashTrashView onToast={showToast} />}
        {page === 'subtitles' && <SubtitlesView onToast={showToast} />}
        {page === 'audit' && <AuditOpsView onToast={showToast} />}
        {page === 'settings' && (
          <SettingsView
            apiKey={auth.api_key || ''}
            onAPIKeyChange={(k) => setAuth((a) => (a ? { ...a, api_key: k } : a))}
            onToast={showToast}
          />
        )}
      </main>

      {/* Toast Notification */}
      {toast && (
        <div className="fixed bottom-5 right-5 z-50 max-w-md rounded-xl bg-zinc-900 dark:bg-zinc-100 text-white dark:text-zinc-900 px-4 py-2.5 text-xs font-medium shadow-xl border border-zinc-700/50">
          {toast}
        </div>
      )}
    </div>
  )
}
