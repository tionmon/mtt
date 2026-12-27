import { useEffect, useState } from 'react'
import {
  Activity,
  Check,
  Copy,
  Database,
  Download,
  Film,
  ImagePlus,
  LogOut,
  Moon,
  RefreshCw,
  Search,
  Settings,
  Sun,
  Trash2,
  Users,
  Wrench,
} from 'lucide-react'
import { api, AuthStatus, fmtBytes, RuntimeSettings } from '../api'
import { Badge, Btn, Card, Field, Input, Select } from '../components/UI'

type LitePage = 'monitor' | 'tools' | 'settings'

interface LiteHealth {
  edition: string
  version: string
  gateway_addr: string
  webui_addr: string
  public_base_url: string
  metatube_ok: boolean
  metatube_info: any
  providers: any
  mediaserver_type: string
  mediaserver_ok: boolean
  mediaserver_info: any
  mediaserver?: {
    connected: boolean
    server_name?: string
    version?: string
    total_movies?: number
    with_stills_count?: number
    with_trailer_count?: number
    with_metatube_count?: number
    error?: string
  }
  translation_cache: number
  trailer_cooldowns: Record<string, string>
  gateway_events_24h?: number
  mediaserver_events_24h?: number
}

interface LogEntry {
  id: number
  module: string
  level: string
  message: string
  created_at: string
}

export default function LiteApp() {
  const [auth, setAuth] = useState<AuthStatus | null>(null)
  const [page, setPage] = useState<LitePage>('monitor')
  const [dark, setDark] = useState(() => localStorage.getItem('mtt_theme') !== 'light')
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
    return <div className="min-h-screen flex items-center justify-center text-sm text-zinc-500">正在连接 mtt Lite...</div>
  }

  if (!auth.authenticated) {
    return (
      <div className="min-h-screen flex items-center justify-center p-4 bg-zinc-50 dark:bg-zinc-950">
        <div className="w-full max-w-sm">
          <Card
            title={auth.needs_setup ? '首次启动 · 初始化 mtt Lite 管理员' : '登录 mtt Lite 管理端'}
            subtitle="纯 Emby MetaTube 增强后端 · 可选独立管理端口"
          >
            <form onSubmit={submitAuth} className="space-y-3.5">
              <Field label="用户名">
                <Input value={username} onChange={(e) => setUsername(e.target.value)} required />
              </Field>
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

  const nav: { id: LitePage; label: string; icon: any }[] = [
    { id: 'monitor', label: '观测台', icon: Activity },
    { id: 'tools', label: '工具箱', icon: Wrench },
    { id: 'settings', label: '系统设置', icon: Settings },
  ]

  return (
    <div className="min-h-screen flex flex-col bg-zinc-50 dark:bg-zinc-950">
      {/* Top Bar */}
      <header className="sticky top-0 z-30 border-b border-zinc-200 dark:border-zinc-800 bg-white/90 dark:bg-zinc-950/90 backdrop-blur">
        <div className="max-w-5xl mx-auto px-4 h-14 flex items-center justify-between gap-4">
          <div className="flex items-center gap-3">
            <div className="w-7 h-7 rounded-lg bg-emerald-600 text-white font-mono font-bold text-xs flex items-center justify-center">
              mtt
            </div>
            <div className="flex items-center gap-2">
              <span className="text-sm font-semibold">mtt</span>
              <Badge color="green">Lite</Badge>
              <span className="hidden sm:inline text-[11px] font-mono text-zinc-400">v{auth.version}</span>
            </div>
          </div>

          <nav className="flex items-center gap-1">
            {nav.map((item) => {
              const Icon = item.icon
              const active = page === item.id
              return (
                <button
                  key={item.id}
                  onClick={() => setPage(item.id)}
                  className={`flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-sm font-medium transition ${
                    active
                      ? 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'
                      : 'text-zinc-600 dark:text-zinc-400 hover:bg-zinc-100 dark:hover:bg-zinc-800'
                  }`}
                >
                  <Icon className="w-4 h-4" />
                  <span>{item.label}</span>
                </button>
              )
            })}
          </nav>

          <div className="flex items-center gap-1">
            <button
              title="切换深/浅色主题"
              onClick={() => setDark(!dark)}
              className="p-1.5 rounded-lg text-zinc-500 hover:bg-zinc-100 dark:hover:bg-zinc-800"
            >
              {dark ? <Sun className="w-4 h-4" /> : <Moon className="w-4 h-4" />}
            </button>
            {!auth.auth_disabled && (
              <button
                title="退出登录"
                onClick={logout}
                className="p-1.5 rounded-lg text-zinc-500 hover:bg-zinc-100 dark:hover:bg-zinc-800"
              >
                <LogOut className="w-4 h-4" />
              </button>
            )}
          </div>
        </div>
      </header>

      <main className="flex-1 max-w-5xl w-full mx-auto px-4 py-6 space-y-5">
        {page === 'monitor' && <MonitorView auth={auth} showToast={showToast} />}
        {page === 'tools' && <ToolsView showToast={showToast} />}
        {page === 'settings' && <LiteSettingsView auth={auth} onAuthReload={checkAuth} showToast={showToast} />}
      </main>

      {toast && (
        <div className="fixed bottom-5 right-5 z-50 rounded-xl bg-zinc-900 dark:bg-zinc-100 text-white dark:text-zinc-900 px-4 py-2.5 text-sm shadow-lg">
          {toast}
        </div>
      )}
    </div>
  )
}

/* ==================== 1. Monitor View ==================== */

function MonitorView({ auth, showToast }: { auth: AuthStatus; showToast: (m: string) => void }) {
  const [health, setHealth] = useState<LiteHealth | null>(null)
  const [logs, setLogs] = useState<LogEntry[]>([])
  const [moduleFilter, setModuleFilter] = useState('')
  const [autoRefresh, setAutoRefresh] = useState(true)
  const [copied, setCopied] = useState('')

  const load = async (forceRefresh = false) => {
    try {
      const [h, l] = await Promise.all([
        api<LiteHealth>(`/api/v1/meta/health${forceRefresh ? '?refresh=1' : ''}`),
        api<LogEntry[]>(`/api/v1/logs?limit=80${moduleFilter ? `&module=${encodeURIComponent(moduleFilter)}` : ''}`),
      ])
      setHealth(h)
      setLogs(l)
    } catch {
      // ignore transient poll error
    }
  }

  const backupNow = async () => {
    try {
      const res = await api('/api/v1/db/backup', { method: 'POST' })
      showToast(`数据库备份完成：${res.path} (${fmtBytes(res.size_bytes)})`)
    } catch (err: any) {
      showToast('备份失败: ' + err.message)
    }
  }

  useEffect(() => {
    load()
    if (!autoRefresh) return
    const timer = setInterval(load, 5000)
    return () => clearInterval(timer)
  }, [moduleFilter, autoRefresh])

  const copyText = (key: string, val: string) => {
    navigator.clipboard?.writeText(val)
    setCopied(key)
    showToast('已复制到剪贴板')
    setTimeout(() => setCopied(''), 1800)
  }

  const baseURL = health?.public_base_url || 'http://<宿主机IP>:9300'
  const webhookURL = `${baseURL.replace(/\/$/, '')}/api/v1/webhooks/mediaserver?api_key=${auth.api_key || '<API_KEY>'}`
  const cooldownCount = Object.keys(health?.trailer_cooldowns || {}).length
  const ms = health?.mediaserver
  const totalMovies = ms?.total_movies ?? 0
  const stillsPct = totalMovies > 0 ? Math.round(((ms?.with_stills_count ?? 0) / totalMovies) * 100) : 0
  const trailerPct = totalMovies > 0 ? Math.round(((ms?.with_trailer_count ?? 0) / totalMovies) * 100) : 0

  return (
    <div className="space-y-5">
      {/* Status Cards */}
      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3.5">
        <div className="rounded-xl border border-zinc-200 dark:border-zinc-800 bg-white dark:bg-zinc-900/70 p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs text-zinc-500">上游 MetaTube</span>
            <Badge color={health?.metatube_ok ? 'green' : 'red'}>{health?.metatube_ok ? '在线' : '离线'}</Badge>
          </div>
          <div className="mt-2 text-sm font-mono truncate text-zinc-900 dark:text-zinc-100">
            {health?.metatube_ok ? health.metatube_info?.version || 'connected' : String(health?.metatube_info || '检查中...')}
          </div>
          <div className="mt-1 text-[11px] text-zinc-400">
            网关 {health?.gateway_addr || ':9300'} · 24h 刮削 {health?.gateway_events_24h ?? 0} 次
          </div>
        </div>

        <div className="rounded-xl border border-zinc-200 dark:border-zinc-800 bg-white dark:bg-zinc-900/70 p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs text-zinc-500">Emby 媒体库</span>
            <Badge color={health?.mediaserver_ok ? 'green' : 'amber'}>
              {health?.mediaserver_ok ? `${totalMovies} 部` : health?.mediaserver_type === 'none' ? '未配置' : '异常'}
            </Badge>
          </div>
          <div className="mt-2 text-sm font-medium truncate text-zinc-900 dark:text-zinc-100">
            {health?.mediaserver_ok
              ? `${ms?.server_name || 'Emby'} ${ms?.version || ''}`
              : String(health?.mediaserver_info || '未配置')}
          </div>
          <div className="mt-1 text-[11px] text-zinc-400">
            {health?.mediaserver_ok
              ? `多剧照 ${stillsPct}% · 预告片 ${trailerPct}% · 匹配 ${ms?.with_metatube_count ?? 0}`
              : 'Webhook 自动补剧照 & 预告片'}
          </div>
        </div>

        <div className="rounded-xl border border-zinc-200 dark:border-zinc-800 bg-white dark:bg-zinc-900/70 p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs text-zinc-500">SQLite 翻译缓存</span>
            <Badge color="indigo">持久命中</Badge>
          </div>
          <div className="mt-2 text-2xl font-bold font-mono text-zinc-900 dark:text-zinc-100">
            {health?.translation_cache ?? 0}
          </div>
          <div className="mt-1 text-[11px] text-zinc-400">24h Emby 联动 {health?.mediaserver_events_24h ?? 0} 次</div>
        </div>

        <div className="rounded-xl border border-zinc-200 dark:border-zinc-800 bg-white dark:bg-zinc-900/70 p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs text-zinc-500">预告片失败冷却</span>
            <Badge color={cooldownCount === 0 ? 'green' : 'amber'}>{cooldownCount === 0 ? '正常' : `${cooldownCount} 项`}</Badge>
          </div>
          <div className="mt-2 text-2xl font-bold font-mono text-zinc-900 dark:text-zinc-100">{cooldownCount}</div>
          <div className="mt-1 text-[11px] text-zinc-400">1080p/720p 自适应 .strm 流代理</div>
        </div>
      </div>

      {/* Quick Pairing Addresses */}
      <Card
        title="Emby 快速对接地址"
        subtitle="网关端口仅提供无头后端服务；本管理界面运行在独立映射端口上"
        action={
          <div className="flex items-center gap-2">
            <Btn size="sm" onClick={backupNow}><Database className="w-3.5 h-3.5" />备份 DB</Btn>
            <Btn size="sm" onClick={() => load(true)}><RefreshCw className="w-3.5 h-3.5" />刷新统计</Btn>
          </div>
        }
      >
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3 text-xs">
          <div className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-3 flex items-center justify-between gap-2">
            <div className="min-w-0">
              <div className="text-zinc-500 mb-1">Emby MetaTube 插件 Server 地址</div>
              <div className="font-mono text-zinc-900 dark:text-zinc-100 truncate">{baseURL}</div>
            </div>
            <Btn size="sm" onClick={() => copyText('gw', baseURL)}>
              {copied === 'gw' ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
            </Btn>
          </div>

          <div className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-3 flex items-center justify-between gap-2">
            <div className="min-w-0">
              <div className="text-zinc-500 mb-1">Emby Webhook 地址（事件选 library.new）</div>
              <div className="font-mono text-zinc-900 dark:text-zinc-100 truncate">{webhookURL}</div>
            </div>
            <Btn size="sm" onClick={() => copyText('wh', webhookURL)}>
              {copied === 'wh' ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
            </Btn>
          </div>
        </div>
      </Card>

      {/* Live Activity Logs */}
      <Card
        title="实时刮削与联动日志"
        subtitle="实时查看 Emby 刮削去牛皮癣、跨源补图、Webhook 自动补剧照与预告片流水线"
        action={
          <div className="flex items-center gap-2 flex-wrap">
            <Select
              className="!w-32 !py-1 !text-xs"
              value={moduleFilter}
              onChange={(e) => setModuleFilter(e.target.value)}
            >
              <option value="">全部模块</option>
              <option value="gateway">网关刮削</option>
              <option value="mediaserver">Emby 联动</option>
              <option value="settings">系统设置</option>
              <option value="system">系统启停</option>
            </Select>
            <Btn size="sm" variant={autoRefresh ? 'primary' : 'secondary'} onClick={() => setAutoRefresh(!autoRefresh)}>
              <RefreshCw className={`w-3.5 h-3.5 ${autoRefresh ? 'animate-spin' : ''}`} />
              {autoRefresh ? '5s 自动' : '已暂停'}
            </Btn>
            <Btn size="sm" onClick={() => load(true)}>刷新</Btn>
            <a href="/api/v1/logs/export" download>
              <Btn size="sm"><Download className="w-3.5 h-3.5" />导出脱敏日志</Btn>
            </a>
          </div>
        }
      >
        <div className="max-h-[460px] overflow-y-auto divide-y divide-zinc-200/70 dark:divide-zinc-800/70 font-mono text-xs">
          {logs.length === 0 ? (
            <div className="py-10 text-center text-zinc-400">暂无活动日志，等待 Emby 刮削或 Webhook 触发...</div>
          ) : (
            logs.map((l) => (
              <div key={l.id} className="py-2 flex items-start gap-2.5">
                <span className="text-zinc-400 shrink-0">{new Date(l.created_at).toLocaleTimeString()}</span>
                <Badge color={l.module === 'gateway' ? 'indigo' : l.module === 'mediaserver' ? 'green' : 'zinc'}>
                  {l.module}
                </Badge>
                <span className="text-zinc-800 dark:text-zinc-200 break-all">{l.message}</span>
              </div>
            ))
          )}
        </div>
      </Card>
    </div>
  )
}

/* ==================== 2. Tools View ==================== */

function ToolsView({ showToast }: { showToast: (m: string) => void }) {
  const [filename, setFilename] = useState('4k2.me@juvr00294_1_8k.strm')
  const [liveSearch, setLiveSearch] = useState(true)
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<any>(null)

  const [trailerNum, setTrailerNum] = useState('SONE-400')
  const [trailerRes, setTrailerRes] = useState<any>(null)
  const [resolving, setResolving] = useState(false)

  const [enrichLimit, setEnrichLimit] = useState(0)
  const [enrichForce, setEnrichForce] = useState(false)
  const [busyAction, setBusyAction] = useState('')
  const [actionSummary, setActionSummary] = useState<string>('')

  const runCleanerTest = async () => {
    if (!filename.trim()) return
    setTesting(true)
    try {
      const res = await api('/api/v1/cleaner/test', {
        method: 'POST',
        body: JSON.stringify({ filename: filename.trim(), live_search: liveSearch, resolve_trailer: liveSearch }),
      })
      setTestResult(res)
      if (res?.parsed?.number) {
        setTrailerNum(res.parsed.number)
      }
    } catch (err: any) {
      showToast('测试失败: ' + err.message)
    } finally {
      setTesting(false)
    }
  }

  const runTrailerResolve = async () => {
    if (!trailerNum.trim()) return
    setResolving(true)
    try {
      const res = await api(`/api/v1/trailers/resolve/${encodeURIComponent(trailerNum.trim())}`)
      setTrailerRes(res)
    } catch (err: any) {
      setTrailerRes({ error: err.message })
    } finally {
      setResolving(false)
    }
  }

  const runEnrich = async () => {
    setBusyAction('enrich')
    setActionSummary('')
    try {
      const res = await api('/api/v1/mediaserver/enrich', {
        method: 'POST',
        body: JSON.stringify({ max_stills: 8, limit: enrichLimit, force: enrichForce }),
      })
      const msg = `存量补剧照完成：检查 ${res.checked ?? 0} 部，成功补图 ${res.enriched ?? 0} 部（共上传 ${res.stills_uploaded ?? 0} 张高清剧照），跳过 ${res.skipped ?? 0} 部`
      setActionSummary(msg)
      showToast(msg)
    } catch (err: any) {
      showToast('补剧照失败: ' + err.message)
    } finally {
      setBusyAction('')
    }
  }

  const runGenerateTrailers = async () => {
    setBusyAction('trailers')
    setActionSummary('')
    try {
      const res = await api('/api/v1/mediaserver/trailers/generate', { method: 'POST' })
      const msg = res.triggered
        ? '已触发 Emby Generate Trailers 任务并完成自动扫库！'
        : '未在 Emby 中找到 Generate Trailers 计划任务（请检查 MetaTube 插件）'
      setActionSummary(msg)
      showToast(msg)
    } catch (err: any) {
      showToast('触发预告片任务失败: ' + err.message)
    } finally {
      setBusyAction('')
    }
  }

  const runSyncActors = async () => {
    setBusyAction('actors')
    setActionSummary('')
    try {
      const res = await api('/api/v1/mediaserver/actors/backfill?limit=50', { method: 'POST' })
      const msg = `演员头像补全完成：检查 ${res.checked ?? 0} · 补全 ${res.updated ?? 0} · 跳过 ${res.skipped ?? 0}`
      setActionSummary(msg)
      showToast(msg)
    } catch (err: any) {
      showToast('补全演员头像失败: ' + err.message)
    } finally {
      setBusyAction('')
    }
  }

  const clearCache = async (domain: string, label: string) => {
    setBusyAction('cache-' + domain)
    try {
      await api(`/api/v1/cache/domains/${domain}`, { method: 'DELETE' })
      showToast(`已清理 ${label}`)
    } catch (err: any) {
      showToast('清理失败: ' + err.message)
    } finally {
      setBusyAction('')
    }
  }

  return (
    <div className="space-y-5">
      {/* Filename Cleaner + Live Scrape Tester */}
      <Card
        title="去牛皮癣 & 网关刮削在线诊断"
        subtitle="输入任意带网址前缀、CID 或分卷后缀的文件名，验证清洗结果和上游排序命中"
      >
        <div className="flex flex-col sm:flex-row gap-2.5">
          <Input
            value={filename}
            onChange={(e) => setFilename(e.target.value)}
            placeholder="例如：4k2.me@juvr00294_1_8k.strm 或 [hhd800.com]@SONE-400.strm"
            onKeyDown={(e) => e.key === 'Enter' && runCleanerTest()}
          />
          <label className="inline-flex items-center gap-1.5 text-xs text-zinc-500 shrink-0 px-1">
            <input type="checkbox" checked={liveSearch} onChange={(e) => setLiveSearch(e.target.checked)} />
            实时查 MetaTube
          </label>
          <Btn variant="primary" onClick={runCleanerTest} disabled={testing} className="shrink-0">
            <Search className="w-4 h-4" />
            {testing ? '诊断中...' : '立即测试'}
          </Btn>
        </div>

        {testResult && (
          <div className="mt-4 space-y-3 text-xs">
            <div className="rounded-lg bg-zinc-100 dark:bg-zinc-950 p-3 flex flex-wrap gap-3 items-center">
              <span>识别番号：<strong className="font-mono text-emerald-600 dark:text-emerald-400">{testResult.parsed?.number || '(未识别)'}</strong></span>
              <span>清洗后名称：<code className="font-mono">{testResult.parsed?.cleaned_name}</code></span>
              {testResult.parsed?.part_index > 0 && <Badge color="sky">分卷 CD{testResult.parsed.part_index}</Badge>}
              {testResult.parsed?.is_uncensored && <Badge color="amber">无码</Badge>}
            </div>

            {testResult.search_error && <div className="text-rose-500">上游搜索失败：{testResult.search_error}</div>}

            {Array.isArray(testResult.hits) && testResult.hits.length > 0 && (
              <div className="space-y-1.5">
                <div className="text-zinc-500">网关排序后前 {testResult.hits.length} 条命中（#1 即返回给 Emby 的首选）：</div>
                {testResult.hits.map((h: any, idx: number) => (
                  <div key={`${h.provider}-${h.id}-${idx}`} className="rounded-lg border border-zinc-200 dark:border-zinc-800 px-3 py-2 flex items-center justify-between gap-2">
                    <div className="min-w-0">
                      <Badge color={idx === 0 ? 'green' : 'zinc'}>#{idx + 1} {h.provider}</Badge>
                      <span className="ml-2 font-mono text-zinc-500">{h.id}</span>
                      <span className="ml-2 text-zinc-900 dark:text-zinc-100">{h.title}</span>
                    </div>
                    <span className="font-mono text-zinc-400 shrink-0">{h.number}</span>
                  </div>
                ))}
              </div>
            )}

            {testResult.signed_stream_url && (
              <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/5 px-3 py-2 font-mono break-all text-emerald-700 dark:text-emerald-300">
                动态高清预告片直链：{testResult.signed_stream_url}
              </div>
            )}
          </div>
        )}
      </Card>

      {/* Trailer Resolution Tester */}
      <Card title="预告片跨源解析测试" subtitle="查看某番号可解析的预告片候选及签名 .strm 播放直链">
        <div className="flex gap-2.5">
          <Input
            value={trailerNum}
            onChange={(e) => setTrailerNum(e.target.value)}
            placeholder="输入番号，例如 SONE-400 / JUVR-294 / IPX-177"
            onKeyDown={(e) => e.key === 'Enter' && runTrailerResolve()}
          />
          <Btn onClick={runTrailerResolve} disabled={resolving} className="shrink-0">
            <Film className="w-4 h-4" />
            {resolving ? '解析中...' : '解析预告片'}
          </Btn>
        </div>
        {trailerRes && (
          <div className="mt-3 text-xs space-y-2">
            {trailerRes.error ? (
              <div className="text-rose-500">{trailerRes.error}</div>
            ) : (
              <>
                <div className="rounded-lg bg-zinc-100 dark:bg-zinc-950 p-2.5 font-mono break-all">
                  签名流直链：{trailerRes.signed_stream_url || '无'}
                </div>
                <div className="text-zinc-500">
                  共 {trailerRes.candidates?.length || 0} 个候选源：
                  {(trailerRes.candidates || []).map((c: any) => `${c.provider}:${c.id}`).join(' , ')}
                </div>
              </>
            )}
          </div>
        )}
      </Card>

      {/* Emby Backfill & Cache Operations */}
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
        <Card title="Emby 存量老片一键维护" subtitle="新片已由 Webhook 自动处理；此处用于给历史老片批量补齐">
          <div className="space-y-3">
            <div className="flex items-center gap-3 text-xs">
              <Field label="最多处理部数 (0=全部)">
                <Input
                  type="number"
                  min={0}
                  className="!w-28"
                  value={enrichLimit}
                  onChange={(e) => setEnrichLimit(Number(e.target.value) || 0)}
                />
              </Field>
              <label className="inline-flex items-center gap-1.5 mt-4 text-zinc-600 dark:text-zinc-300">
                <input type="checkbox" checked={enrichForce} onChange={(e) => setEnrichForce(e.target.checked)} />
                覆盖已有剧照
              </label>
            </div>
            <div className="flex flex-wrap gap-2">
              <Btn variant="primary" onClick={runEnrich} disabled={busyAction !== ''}>
                <ImagePlus className="w-4 h-4" />
                {busyAction === 'enrich' ? '正在补图...' : '批量补 Emby 剧照'}
              </Btn>
              <Btn onClick={runGenerateTrailers} disabled={busyAction !== ''}>
                <Film className="w-4 h-4" />
                {busyAction === 'trailers' ? '执行中...' : '生成预告片 + 扫库'}
              </Btn>
              <Btn onClick={runSyncActors} disabled={busyAction !== ''}>
                <Users className="w-4 h-4" />
                {busyAction === 'actors' ? '补全中...' : '补缺失演员头像'}
              </Btn>
            </div>
            {actionSummary && (
              <div className="rounded-lg bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 px-3 py-2 text-xs">
                {actionSummary}
              </div>
            )}
          </div>
        </Card>

        <Card title="缓存与预告片冷却清理" subtitle="上游修复或更换代理后可按需清理缓存">
          <div className="flex flex-wrap gap-2">
            <Btn size="sm" onClick={() => clearCache('trailers', '预告片冷却与胜出缓存')} disabled={busyAction !== ''}>
              <Trash2 className="w-3.5 h-3.5" />清空预告片冷却
            </Btn>
            <Btn size="sm" onClick={() => clearCache('metadata', '元数据缓存')} disabled={busyAction !== ''}>
              <Trash2 className="w-3.5 h-3.5" />清空元数据缓存
            </Btn>
            <Btn size="sm" onClick={() => clearCache('translations', 'SQLite 翻译缓存')} disabled={busyAction !== ''}>
              <Trash2 className="w-3.5 h-3.5" />清空翻译缓存
            </Btn>
            <Btn size="sm" variant="danger" onClick={() => clearCache('all', '全部缓存')} disabled={busyAction !== ''}>
              <Trash2 className="w-3.5 h-3.5" />全部清空
            </Btn>
          </div>
        </Card>
      </div>
    </div>
  )
}

/* ==================== 3. Lite Settings View ==================== */

function LiteSettingsView({
  auth,
  onAuthReload,
  showToast,
}: {
  auth: AuthStatus
  onAuthReload: () => void
  showToast: (m: string) => void
}) {
  const [rt, setRt] = useState<RuntimeSettings | null>(null)
  const [wordsText, setWordsText] = useState('')
  const [regexText, setRegexText] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    api<RuntimeSettings>('/api/v1/settings').then((d) => {
      setRt(d)
      setWordsText((d.cleaner_words || []).join('\n'))
      setRegexText((d.cleaner_regexes || []).join('\n'))
    })
  }, [])

  if (!rt) {
    return <div className="text-sm text-zinc-500">正在加载配置...</div>
  }

  const save = async () => {
    setSaving(true)
    try {
      const payload: RuntimeSettings = {
        ...rt,
        cleaner_words: wordsText.split('\n').map((s) => s.trim()).filter(Boolean),
        cleaner_regexes: regexText.split('\n').map((s) => s.trim()).filter(Boolean),
      }
      const updated = await api<RuntimeSettings>('/api/v1/settings', {
        method: 'PUT',
        body: JSON.stringify(payload),
      })
      setRt(updated)
      showToast('配置已保存并热生效')
    } catch (err: any) {
      showToast('保存失败: ' + err.message)
    } finally {
      setSaving(false)
    }
  }

  const testMT = async () => {
    try {
      const res = await api('/api/v1/settings/test-metatube', {
        method: 'POST',
        body: JSON.stringify({ url: rt.metatube_url, token: rt.metatube_token, proxy_url: rt.proxy_url }),
      })
      showToast(`MetaTube 连通正常 (${res.info?.version || 'ok'})`)
    } catch (err: any) {
      showToast('MetaTube 连接失败: ' + err.message)
    }
  }

  const testMS = async () => {
    try {
      const res = await api('/api/v1/settings/test-mediaserver', { method: 'POST' })
      showToast(`Emby 连通正常: ${res.info?.ServerName || ''} ${res.info?.Version || ''}`)
    } catch (err: any) {
      showToast('Emby 连接失败: ' + err.message)
    }
  }

  const rotateKey = async () => {
    if (!confirm('确认轮换 API Key？轮换后需同步更新 Emby Webhook URL 中的 api_key。')) return
    try {
      await api('/api/v1/auth/rotate-key', { method: 'POST' })
      onAuthReload()
      showToast('API Key 已轮换')
    } catch (err: any) {
      showToast('轮换失败: ' + err.message)
    }
  }

  return (
    <div className="space-y-5">
      <div className="flex items-center justify-between">
        <div>
          <h2 className="text-base font-semibold">Lite 后端设置</h2>
          <p className="text-xs text-zinc-500">仅保留 Emby 增强后端所需的核心参数，保存后立即热生效</p>
        </div>
        <Btn variant="primary" onClick={save} disabled={saving}>
          {saving ? '保存中...' : '保存设置'}
        </Btn>
      </div>

      <Card
        title="上游 MetaTube 与网关地址"
        action={<Btn size="sm" onClick={testMT}>测试 MetaTube</Btn>}
      >
        <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          <Field label="上游 MetaTube URL">
            <Input value={rt.metatube_url} onChange={(e) => setRt({ ...rt, metatube_url: e.target.value })} />
          </Field>
          <Field label="上游 MetaTube Token">
            <Input type="password" value={rt.metatube_token} onChange={(e) => setRt({ ...rt, metatube_token: e.target.value })} />
          </Field>
          <Field label="出站网络代理" hint="用于拉取剧照与预告片流，如 socks5://192.168.1.16:7890">
            <Input value={rt.proxy_url} onChange={(e) => setRt({ ...rt, proxy_url: e.target.value })} />
          </Field>
          <Field label="对外访问地址 (PublicBaseURL)" hint="写入 Emby 预告片 .strm 的网关地址，如 http://192.168.1.164:9300">
            <Input value={rt.public_base_url} onChange={(e) => setRt({ ...rt, public_base_url: e.target.value })} />
          </Field>
        </div>
      </Card>

      <Card
        title="Emby / Jellyfin 联动"
        subtitle="用于 Webhook 自动上传高清剧照与联动 Generate Trailers"
        action={<Btn size="sm" onClick={testMS}>测试 Emby</Btn>}
      >
        <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
          <Field label="服务端类型">
            <Select value={rt.media_server_type} onChange={(e) => setRt({ ...rt, media_server_type: e.target.value })}>
              <option value="emby">Emby</option>
              <option value="jellyfin">Jellyfin</option>
              <option value="none">关闭联动</option>
            </Select>
          </Field>
          <Field label="Emby 地址">
            <Input value={rt.media_server_url} onChange={(e) => setRt({ ...rt, media_server_url: e.target.value })} />
          </Field>
          <Field label="Emby API Key">
            <Input type="password" value={rt.media_server_api_key} onChange={(e) => setRt({ ...rt, media_server_api_key: e.target.value })} />
          </Field>
        </div>
        <label className="mt-3 flex items-center gap-2 text-xs text-zinc-600 dark:text-zinc-300">
          <input
            type="checkbox"
            checked={rt.media_server_auto_actor_sync}
            onChange={(e) => setRt({ ...rt, media_server_auto_actor_sync: e.target.checked })}
          />
          收到 Emby library.new Webhook 时顺便自动补全缺失演员头像
        </label>
      </Card>

      <Card title="翻译缓存与引擎覆盖" subtitle="未启用独立引擎时自动透传并缓存 Emby 插件的翻译请求；启用后优先走下方引擎">
        <div className="grid grid-cols-1 md:grid-cols-3 gap-4 items-end">
          <label className="flex items-center gap-2 text-xs pb-2">
            <input
              type="checkbox"
              checked={rt.translate_enabled}
              onChange={(e) => setRt({ ...rt, translate_enabled: e.target.checked })}
            />
            启用网关独立翻译引擎
          </label>
          <Field label="主翻译引擎">
            <Select value={rt.translate_primary_engine} onChange={(e) => setRt({ ...rt, translate_primary_engine: e.target.value })}>
              <option value="googlefree">Google Free (免 Key)</option>
              <option value="google">Google Translate API</option>
              <option value="deepl">DeepL</option>
              <option value="openai">OpenAI / 兼容 LLM</option>
              <option value="baidu">百度翻译</option>
            </Select>
          </Field>
          <Field label="目标语言">
            <Input value={rt.translate_target_lang} onChange={(e) => setRt({ ...rt, translate_target_lang: e.target.value })} placeholder="zh-CN" />
          </Field>
        </div>
      </Card>

      <Card title="文件名去牛皮癣规则" subtitle="Emby 刮削搜索前自动剔除的广告域名词与正则（每行一条）">
        <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          <Field label="屏蔽词表">
            <textarea
              rows={6}
              value={wordsText}
              onChange={(e) => setWordsText(e.target.value)}
              className="w-full rounded-lg border border-zinc-300 dark:border-zinc-700 bg-white dark:bg-zinc-950 p-2.5 font-mono text-xs"
            />
          </Field>
          <Field label="正则表达式">
            <textarea
              rows={6}
              value={regexText}
              onChange={(e) => setRegexText(e.target.value)}
              className="w-full rounded-lg border border-zinc-300 dark:border-zinc-700 bg-white dark:bg-zinc-950 p-2.5 font-mono text-xs"
            />
          </Field>
        </div>
      </Card>

      <Card title="API Key 与翻译缓存" subtitle="API Key 用于 Emby Webhook 鉴权">
        <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3 text-xs">
          <div className="font-mono text-zinc-700 dark:text-zinc-300 break-all">
            当前 API Key：<strong>{auth.api_key || '未初始化'}</strong>
          </div>
          <Btn size="sm" variant="danger" onClick={rotateKey}>轮换 API Key</Btn>
        </div>
      </Card>
    </div>
  )
}
