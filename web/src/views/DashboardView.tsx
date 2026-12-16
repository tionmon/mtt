import { useEffect, useState } from 'react'
import { Activity, Database, Film, HardDrive, Image, PlayCircle, RefreshCw, ShieldCheck, Subtitles } from 'lucide-react'
import { api, fmtBytes } from '../api'
import { Badge, Btn, Card } from '../components/UI'

export function DashboardView({ onToast }: { onToast: (msg: string) => void }) {
  const [stats, setStats] = useState<any>(null)
  const [metaHealth, setMetaHealth] = useState<any>(null)
  const [loading, setLoading] = useState(true)

  const load = async () => {
    setLoading(true)
    try {
      const [st, mh] = await Promise.all([api('/api/v1/stats/overview'), api('/api/v1/meta/health')])
      setStats(st)
      setMetaHealth(mh)
    } catch (e: any) {
      onToast('加载概览失败: ' + e.message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    load()
  }, [])

  const backupNow = async () => {
    try {
      const res = await api('/api/v1/db/backup', { method: 'POST' })
      onToast(`数据库备份完成: ${res.path} (${fmtBytes(res.size_bytes)})`)
    } catch (e: any) {
      onToast('备份失败: ' + e.message)
    }
  }

  if (loading && !stats) {
    return <div className="text-sm text-zinc-500 py-10 text-center">加载统计数据中...</div>
  }

  const maxBar = Math.max(1, ...(stats?.trend_30d || []).map((d: any) => d.success + d.failed))

  return (
    <div className="space-y-5">
      {/* MetaTube Connection Banner */}
      <Card
        title="MetaTube Server 联动状态"
        subtitle={metaHealth?.metatube_url || '未配置'}
        action={
          <div className="flex items-center gap-2">
            <Btn size="sm" onClick={backupNow}>
              <Database className="w-3.5 h-3.5" /> 立即备份 DB
            </Btn>
            <Btn size="sm" onClick={load}>
              <RefreshCw className="w-3.5 h-3.5" /> 刷新
            </Btn>
          </div>
        }
      >
        <div className="flex flex-wrap items-center gap-3 text-sm">
          {metaHealth?.connected ? (
            <>
              <Badge color="green">在线 · {metaHealth.info?.version || 'connected'}</Badge>
              <span className="text-xs text-zinc-500">延迟 {metaHealth.info?.latency_ms ?? '-'} ms</span>
              <span className="text-xs text-zinc-500">
                影片源: {Object.keys(metaHealth.providers?.movie_providers || {}).length} 个 · 演员源:{' '}
                {Object.keys(metaHealth.providers?.actor_providers || {}).length} 个
              </span>
            </>
          ) : (
            <Badge color="red">离线 · {metaHealth?.error || '无法连接 metatube-server'}</Badge>
          )}
        </div>
      </Card>

      {/* KPI Grid */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        <KpiCard icon={<Film className="w-4 h-4 text-indigo-500" />} label="已入库影片" value={stats?.total_media ?? 0} sub={`4K: ${stats?.four_k_count ?? 0} · 无码: ${stats?.uncensored_count ?? 0}`} />
        <KpiCard icon={<HardDrive className="w-4 h-4 text-sky-500" />} label="媒体总占用" value={fmtBytes(stats?.total_size_bytes || 0)} sub={`媒体库: ${stats?.total_libraries ?? 0} · 回收站: ${stats?.trash_count ?? 0}`} />
        <KpiCard icon={<Subtitles className="w-4 h-4 text-emerald-500" />} label="中文字幕覆盖率" value={`${(stats?.sub_coverage_pct || 0).toFixed(1)}%`} sub={`内嵌 ${stats?.sub_embedded_count ?? 0} · 外挂 ${stats?.sub_external_count ?? 0}`} />
        <KpiCard icon={<Image className="w-4 h-4 text-amber-500" />} label="高清剧照 / 预告片" value={`${(stats?.stills_coverage_pct || 0).toFixed(0)}% / ${(stats?.trailer_coverage_pct || 0).toFixed(0)}%`} sub={`翻译缓存 ${stats?.translation_cached ?? 0} 条`} />
      </div>

      {/* Task Queue Summary & 30d Activity */}
      <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
        <Card title="近 30 天刮削趋势" className="lg:col-span-2">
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

      {/* Rankings */}
      <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
        <RankCard title="Top 演员" items={stats?.top_actors || []} />
        <RankCard title="Top 片商" items={stats?.top_makers || []} />
        <RankCard title="元数据来源分布" items={stats?.provider_hits || []} />
      </div>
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
      <span className="flex items-center gap-2 text-zinc-600 dark:text-zinc-400">{icon}{label}</span>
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
