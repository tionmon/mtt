import { useEffect, useState } from 'react'
import {
  Activity,
  Check,
  Copy,
  Database,
  Download,
  Film,
  HardDrive,
  Image,
  ImagePlus,
  PlayCircle,
  RefreshCw,
  Search,
  ShieldCheck,
  Subtitles,
} from 'lucide-react'
import { api, fmtBytes } from '../api'
import { Badge, Btn, Card, Input, Select } from '../components/UI'

interface LogEntry {
  id: number
  module: string
  level: string
  message: string
  created_at: string
}

export function DashboardView({ apiKey, onToast }: { apiKey: string; onToast: (msg: string) => void }) {
  const [stats, setStats] = useState<any>(null)
  const [metaHealth, setMetaHealth] = useState<any>(null)
  const [logs, setLogs] = useState<LogEntry[]>([])
  const [logModule, setLogModule] = useState('')
  const [autoRefresh, setAutoRefresh] = useState(true)
  const [loading, setLoading] = useState(true)
  const [busyAction, setBusyAction] = useState('')
  const [copied, setCopied] = useState('')

  // Quick gateway diagnostic state
  const [diagInput, setDiagInput] = useState('4k2.me@juvr00294_1_8k.strm')
  const [diagBusy, setDiagBusy] = useState(false)
  const [diagRes, setDiagRes] = useState<any>(null)

  const loadAll = async (forceRefresh = false) => {
    if (forceRefresh) setLoading(true)
    try {
      const q = forceRefresh ? '?refresh=1' : ''
      const logQ = logModule ? `&module=${encodeURIComponent(logModule)}` : ''
      const [st, mh, lg] = await Promise.all([
        api('/api/v1/stats/overview'),
        api(`/api/v1/meta/health${q}`),
        api<LogEntry[]>(`/api/v1/logs?limit=40${logQ}`),
      ])
      setStats(st)
      setMetaHealth(mh)
      setLogs(lg)
    } catch (e: any) {
      onToast('加载概览失败: ' + e.message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    loadAll(false)
  }, [logModule])

  useEffect(() => {
    if (!autoRefresh) return
    const timer = setInterval(() => {
      const logQ = logModule ? `&module=${encodeURIComponent(logModule)}` : ''
      api<LogEntry[]>(`/api/v1/logs?limit=40${logQ}`).then(setLogs).catch(() => {})
    }, 5000)
    return () => clearInterval(timer)
  }, [autoRefresh, logModule])

  const copyText = (key: string, val: string) => {
    navigator.clipboard?.writeText(val)
    setCopied(key)
    onToast('已复制到剪贴板')
    setTimeout(() => setCopied(''), 1800)
  }

  const backupNow = async () => {
    setBusyAction('backup')
    try {
      const res = await api('/api/v1/db/backup', { method: 'POST' })
      onToast(`数据库备份完成: ${res.path} (${fmtBytes(res.size_bytes)})`)
    } catch (e: any) {
      onToast('备份失败: ' + e.message)
    } finally {
      setBusyAction('')
    }
  }

  const enrichEmbyStills = async () => {
    setBusyAction('enrich')
    try {
      onToast('正在并发补全 Emby 缺失的高清剧照...')
      const res = await api('/api/v1/mediaserver/enrich', {
        method: 'POST',
        body: JSON.stringify({ max_stills: 8, limit: 100, force: false }),
      })
      onToast(`Emby 补剧照完成：检查 ${res.checked} 部 · 补全 ${res.enriched} 部（上传 ${res.stills_uploaded} 张）`)
      loadAll(true)
    } catch (e: any) {
      onToast('补剧照失败: ' + e.message)
    } finally {
      setBusyAction('')
    }
  }

  const generateEmbyTrailers = async () => {
    setBusyAction('trailers')
    try {
      const res = await api('/api/v1/mediaserver/trailers/generate', { method: 'POST' })
      onToast(res.triggered ? '已触发 Emby Generate Trailers 并自动扫库！' : '未在 Emby 找到 Generate Trailers 计划任务')
      loadAll(true)
    } catch (e: any) {
      onToast('触发预告片任务失败: ' + e.message)
    } finally {
      setBusyAction('')
    }
  }

  const runDiagnose = async () => {
    if (!diagInput.trim()) return
    setDiagBusy(true)
    try {
      const res = await api('/api/v1/gateway/diagnose', {
        method: 'POST',
        body: JSON.stringify({ filename: diagInput.trim(), resolve_trailer: true }),
      })
      setDiagRes(res)
    } catch (e: any) {
      onToast('诊断失败: ' + e.message)
    } finally {
      setDiagBusy(false)
    }
  }

  if (loading && !metaHealth) {
    return <div className="text-sm text-zinc-500 py-10 text-center">加载状态数据中...</div>
  }

  const ms = metaHealth?.mediaserver
  const hasLocalMedia = (stats?.total_media ?? 0) > 0
  const embyTotal = ms?.total_movies ?? 0
  const embyStillsPct = embyTotal > 0 ? Math.round(((ms?.with_stills_count ?? 0) / embyTotal) * 100) : 0
  const embyTrailerPct = embyTotal > 0 ? Math.round(((ms?.with_trailer_count ?? 0) / embyTotal) * 100) : 0
  const cooldownCount = Object.keys(metaHealth?.trailer_cooldowns || {}).length
  const baseURL = (metaHealth?.public_base_url || window.location.origin).replace(/\/$/, '')
  const webhookURL = `${baseURL}/api/v1/webhooks/mediaserver?api_key=${apiKey || '<API_KEY>'}`
  const maxBar = Math.max(1, ...(stats?.trend_30d || []).map((d: any) => d.success + d.failed))

  return (
    <div className="space-y-5">
      {/* Unified MetaTube + Emby Gateway Status Banner */}
      <Card
        title="MetaTube 增强网关与 Emby 联动状态"
        subtitle={`上游: ${metaHealth?.metatube_url || '未配置'} · 对外网关: ${baseURL}`}
        action={
          <div className="flex flex-wrap items-center gap-2">
            {ms?.connected && (
              <>
                <Btn size="sm" variant="primary" onClick={enrichEmbyStills} disabled={busyAction !== ''}>
                  <ImagePlus className="w-3.5 h-3.5" /> {busyAction === 'enrich' ? '补图中...' : '补存量剧照'}
                </Btn>
                <Btn size="sm" onClick={generateEmbyTrailers} disabled={busyAction !== ''}>
                  <Film className="w-3.5 h-3.5" /> {busyAction === 'trailers' ? '生成中...' : '生成预告片 + 扫库'}
                </Btn>
              </>
            )}
            <Btn size="sm" onClick={backupNow} disabled={busyAction !== ''}>
              <Database className="w-3.5 h-3.5" /> 备份 DB
            </Btn>
            <Btn size="sm" onClick={() => loadAll(true)}>
              <RefreshCw className="w-3.5 h-3.5" /> 刷新
            </Btn>
          </div>
        }
      >
        <div className="space-y-3">
          <div className="flex flex-wrap items-center gap-2.5 text-xs">
            {metaHealth?.connected ? (
              <Badge color="green">
                MetaTube 在线 · {metaHealth.info?.version || 'ok'} ({metaHealth.info?.latency_ms ?? '-'}ms)
              </Badge>
            ) : (
              <Badge color="red">MetaTube 离线 · {metaHealth?.error || '连接失败'}</Badge>
            )}

            {ms?.connected ? (
              <Badge color="indigo">
                Emby 已连通 · {ms.server_name} {ms.version}
              </Badge>
            ) : (
              <Badge color="amber">Emby {ms?.error || '未配置'}</Badge>
            )}

            <Badge color="zinc">
              影片源 {Object.keys(metaHealth?.providers?.movie_providers || {}).length} · 演员源{' '}
              {Object.keys(metaHealth?.providers?.actor_providers || {}).length}
            </Badge>
            <Badge color={cooldownCount === 0 ? 'green' : 'amber'}>
              预告片冷却 {cooldownCount} 项
            </Badge>
          </div>

          {/* Quick copy bar for Emby pairing */}
          <div className="grid grid-cols-1 md:grid-cols-2 gap-2.5 text-xs">
            <div className="rounded-lg border border-zinc-200/80 dark:border-zinc-800 px-3 py-2 flex items-center justify-between gap-2 bg-zinc-50/70 dark:bg-zinc-950/60">
              <div className="min-w-0">
                <span className="text-zinc-400 mr-2">MetaTube 插件地址:</span>
                <span className="font-mono text-zinc-800 dark:text-zinc-200">{baseURL}</span>
              </div>
              <Btn size="sm" variant="ghost" onClick={() => copyText('gw', baseURL)}>
                {copied === 'gw' ? <Check className="w-3.5 h-3.5 text-emerald-500" /> : <Copy className="w-3.5 h-3.5" />}
              </Btn>
            </div>
            <div className="rounded-lg border border-zinc-200/80 dark:border-zinc-800 px-3 py-2 flex items-center justify-between gap-2 bg-zinc-50/70 dark:bg-zinc-950/60">
              <div className="min-w-0 truncate">
                <span className="text-zinc-400 mr-2">Emby Webhook:</span>
                <span className="font-mono text-zinc-800 dark:text-zinc-200">{webhookURL}</span>
              </div>
              <Btn size="sm" variant="ghost" onClick={() => copyText('wh', webhookURL)}>
                {copied === 'wh' ? <Check className="w-3.5 h-3.5 text-emerald-500" /> : <Copy className="w-3.5 h-3.5" />}
              </Btn>
            </div>
          </div>
        </div>
      </Card>

      {/* Real Emby Gateway KPIs (always live when Emby is connected!) */}
      {ms?.connected && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          <KpiCard
            icon={<Film className="w-4 h-4 text-indigo-500" />}
            label="Emby 媒体库影片"
            value={embyTotal}
            sub={`MetaTube 已匹配 ${ms.with_metatube_count ?? 0} 部`}
          />
          <KpiCard
            icon={<Image className="w-4 h-4 text-emerald-500" />}
            label="Emby 高清多剧照覆盖"
            value={`${embyStillsPct}%`}
            sub={`${ms.with_stills_count ?? 0} / ${embyTotal} 部已含多张高清剧照`}
          />
          <KpiCard
            icon={<PlayCircle className="w-4 h-4 text-sky-500" />}
            label="Emby 本地预告片覆盖"
            value={`${embyTrailerPct}%`}
            sub={`${ms.with_trailer_count ?? 0} / ${embyTotal} 部可直接点播预告片`}
          />
          <KpiCard
            icon={<Activity className="w-4 h-4 text-amber-500" />}
            label="24h 网关 / 翻译缓存"
            value={`${metaHealth?.gateway_events_24h ?? 0} / ${metaHealth?.translation_cache ?? 0}`}
            sub={`24h Emby 自动联动 ${metaHealth?.mediaserver_events_24h ?? 0} 次`}
          />
        </div>
      )}

      {/* Quick Inline Gateway & Trailer Diagnostic */}
      <Card
        title="网关去牛皮癣 & 预告片在线诊断"
        subtitle="输入任意带网址前缀、CID 或分卷后缀的文件名，一步验证清洗番号、上游排序命中与签名预告片"
      >
        <div className="flex flex-col sm:flex-row gap-2">
          <Input
            value={diagInput}
            onChange={(e) => setDiagInput(e.target.value)}
            placeholder="例如：4k2.me@juvr00294_1_8k.strm 或 [hhd800.com]@SONE-400.strm"
            onKeyDown={(e) => e.key === 'Enter' && runDiagnose()}
          />
          <Btn variant="primary" onClick={runDiagnose} disabled={diagBusy} className="shrink-0">
            <Search className="w-4 h-4" /> {diagBusy ? '诊断中...' : '实时诊断'}
          </Btn>
        </div>

        {diagRes && (
          <div className="mt-3 space-y-2.5 text-xs">
            <div className="rounded-lg bg-zinc-100 dark:bg-zinc-950 p-2.5 flex flex-wrap items-center gap-3">
              <span>
                识别番号：<strong className="font-mono text-indigo-600 dark:text-indigo-400">{diagRes.parsed?.number || '(未识别)'}</strong>
              </span>
              <span>
                清洗名称：<code className="font-mono">{diagRes.parsed?.cleaned_name}</code>
              </span>
              {diagRes.parsed?.part_index > 0 && <Badge color="sky">CD{diagRes.parsed.part_index}</Badge>}
              {diagRes.parsed?.is_uncensored && <Badge color="amber">无码</Badge>}
            </div>

            {diagRes.search_error && <div className="text-rose-500">上游搜索失败：{diagRes.search_error}</div>}

            {Array.isArray(diagRes.hits) && diagRes.hits.length > 0 && (
              <div className="space-y-1">
                {diagRes.hits.map((h: any, idx: number) => (
                  <div
                    key={`${h.provider}-${h.id}-${idx}`}
                    className="rounded-lg border border-zinc-200 dark:border-zinc-800 px-3 py-1.5 flex items-center justify-between gap-2"
                  >
                    <div className="min-w-0 truncate">
                      <Badge color={idx === 0 ? 'green' : 'zinc'}>
                        #{idx + 1} {h.provider}
                      </Badge>
                      <span className="ml-2 font-mono text-zinc-400">{h.id}</span>
                      <span className="ml-2 text-zinc-800 dark:text-zinc-200">{h.title}</span>
                    </div>
                    <span className="font-mono text-zinc-400 shrink-0">{h.number}</span>
                  </div>
                ))}
              </div>
            )}

            {diagRes.signed_stream_url && (
              <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/5 px-3 py-2 font-mono break-all text-emerald-700 dark:text-emerald-300">
                动态高清预告片直链：{diagRes.signed_stream_url}
              </div>
            )}
          </div>
        )}
      </Card>

      {/* Live Gateway & Emby Activity Feed */}
      <Card
        title="实时网关刮削与 Emby 联动流水"
        subtitle="新片入库 Emby 后的清洗、刮削、补剧照与自动生成预告片记录将实时出现在此处"
        action={
          <div className="flex flex-wrap items-center gap-2">
            <Select
              className="!w-32 !py-1 !text-xs"
              value={logModule}
              onChange={(e) => setLogModule(e.target.value)}
            >
              <option value="">全部模块</option>
              <option value="emby-relay">SYMEDIA 中继</option>
              <option value="gateway">网关刮削</option>
              <option value="mediaserver">Emby 联动</option>
              <option value="settings">系统设置</option>
              <option value="db">维护备份</option>
            </Select>
            <Btn size="sm" variant={autoRefresh ? 'primary' : 'secondary'} onClick={() => setAutoRefresh(!autoRefresh)}>
              <RefreshCw className={`w-3.5 h-3.5 ${autoRefresh ? 'animate-spin' : ''}`} />
              {autoRefresh ? '5s 自动' : '已暂停'}
            </Btn>
            <a href="/api/v1/logs/export" download>
              <Btn size="sm">
                <Download className="w-3.5 h-3.5" /> 导出脱敏日志
              </Btn>
            </a>
          </div>
        }
      >
        <div className="max-h-72 overflow-y-auto divide-y divide-zinc-200/70 dark:divide-zinc-800/70 font-mono text-xs">
          {logs.length === 0 ? (
            <div className="py-8 text-center text-zinc-400">暂无日志记录</div>
          ) : (
            logs.map((l) => (
              <div key={l.id} className="py-1.5 flex items-start gap-2.5">
                <span className="text-zinc-400 shrink-0">{new Date(l.created_at).toLocaleTimeString()}</span>
                <Badge
                  color={
                    l.module === 'emby-relay'
                      ? 'sky'
                      : l.module === 'gateway'
                        ? 'indigo'
                        : l.module === 'mediaserver'
                          ? 'green'
                          : 'zinc'
                  }
                >
                  {l.module}
                </Badge>
                <span className="text-zinc-800 dark:text-zinc-200 break-all">{l.message}</span>
              </div>
            ))
          )}
        </div>
      </Card>

      {/* Local Organizer Stats (shown automatically when local media libraries are in use, or when Emby is unconfigured) */}
      {(hasLocalMedia || !ms?.connected) && (
        <>
          <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
            <KpiCard icon={<Film className="w-4 h-4 text-indigo-500" />} label="本地整理影片" value={stats?.total_media ?? 0} sub={`4K: ${stats?.four_k_count ?? 0} · 无码: ${stats?.uncensored_count ?? 0}`} />
            <KpiCard icon={<HardDrive className="w-4 h-4 text-sky-500" />} label="媒体总占用" value={fmtBytes(stats?.total_size_bytes || 0)} sub={`媒体库: ${stats?.total_libraries ?? 0} · 回收站: ${stats?.trash_count ?? 0}`} />
            <KpiCard icon={<Subtitles className="w-4 h-4 text-emerald-500" />} label="中文字幕覆盖率" value={`${(stats?.sub_coverage_pct || 0).toFixed(1)}%`} sub={`内嵌 ${stats?.sub_embedded_count ?? 0} · 外挂 ${stats?.sub_external_count ?? 0}`} />
            <KpiCard icon={<Image className="w-4 h-4 text-amber-500" />} label="本地剧照 / 预告片" value={`${(stats?.stills_coverage_pct || 0).toFixed(0)}% / ${(stats?.trailer_coverage_pct || 0).toFixed(0)}%`} sub={`翻译缓存 ${stats?.translation_cached ?? 0} 条`} />
          </div>

          <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
            <Card title="近 30 天本地整理趋势" className="lg:col-span-2">
              <div className="h-36 flex items-end gap-1 pt-2">
                {(stats?.trend_30d || []).map((d: any) => {
                  const okH = Math.round((d.success / maxBar) * 100)
                  const errH = Math.round((d.failed / maxBar) * 100)
                  return (
                    <div key={d.day} title={`${d.day}: 成功 ${d.success} / 失败 ${d.failed}`} className="flex-1 flex flex-col justify-end h-full gap-0.5 group">
                      {errH > 0 && <div style={{ height: `${Math.max(4, errH)}%` }} className="w-full rounded-t bg-rose-500/80" />}
                      <div style={{ height: `${Math.max(d.success > 0 ? 6 : 2, okH)}%` }} className={`w-full rounded-t ${d.success > 0 ? 'bg-indigo-500 group-hover:bg-indigo-400' : 'bg-zinc-200 dark:bg-zinc-800'}`} />
                    </div>
                  )
                })}
              </div>
              <div className="flex justify-between text-[11px] text-zinc-400 mt-2 font-mono">
                <span>{stats?.trend_30d?.[0]?.day}</span>
                <span>{stats?.trend_30d?.[stats?.trend_30d?.length - 1]?.day}</span>
              </div>
            </Card>

            <Card title="任务与体检状态">
              <div className="space-y-2.5 text-sm">
                <Row icon={<Activity className="w-3.5 h-3.5 text-indigo-500" />} label="进行中 / 排队" value={`${stats?.tasks_running ?? 0} / ${stats?.tasks_pending ?? 0}`} />
                <Row icon={<PlayCircle className="w-3.5 h-3.5 text-emerald-500" />} label="整理成功" value={stats?.tasks_success ?? 0} />
                <Row icon={<ShieldCheck className="w-3.5 h-3.5 text-amber-500" />} label="低优跳过 (洗版)" value={stats?.tasks_skipped ?? 0} />
                <Row icon={<Activity className="w-3.5 h-3.5 text-rose-500" />} label="失败 / 中断" value={stats?.tasks_failed ?? 0} />
                <Row icon={<ShieldCheck className="w-3.5 h-3.5 text-sky-500" />} label="待处理体检问题" value={stats?.open_audit_issues ?? 0} />
              </div>
            </Card>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
            <RankCard title="Top 演员" items={stats?.top_actors || []} />
            <RankCard title="Top 片商" items={stats?.top_makers || []} />
            <RankCard title="元数据来源分布" items={stats?.provider_hits || []} />
          </div>
        </>
      )}
    </div>
  )
}

function KpiCard({ icon, label, value, sub }: { icon: React.ReactNode; label: string; value: any; sub: string }) {
  return (
    <div className="rounded-xl border border-zinc-200 dark:border-zinc-800 bg-white dark:bg-zinc-900/70 p-4">
      <div className="flex items-center justify-between text-xs text-zinc-500 dark:text-zinc-400">
        <span>{label}</span>
        {icon}
      </div>
      <div className="mt-2 text-2xl font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">{value}</div>
      <div className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">{sub}</div>
    </div>
  )
}

function Row({ icon, label, value }: { icon: React.ReactNode; label: string; value: any }) {
  return (
    <div className="flex items-center justify-between py-1 border-b border-zinc-100 dark:border-zinc-800/70 last:border-0">
      <span className="flex items-center gap-2 text-zinc-600 dark:text-zinc-400">
        {icon}
        {label}
      </span>
      <span className="font-mono font-medium text-zinc-900 dark:text-zinc-100">{value}</span>
    </div>
  )
}

function RankCard({ title, items }: { title: string; items: { name: string; count: number }[] }) {
  return (
    <Card title={title}>
      {items.length === 0 ? (
        <p className="text-xs text-zinc-400">暂无数据</p>
      ) : (
        <div className="space-y-1.5">
          {items.slice(0, 8).map((it) => (
            <div key={it.name} className="flex items-center justify-between text-xs">
              <span className="truncate text-zinc-700 dark:text-zinc-300 pr-2">{it.name}</span>
              <Badge>{it.count}</Badge>
            </div>
          ))}
        </div>
      )}
    </Card>
  )
}
