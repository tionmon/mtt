import { useEffect, useState } from 'react'
import { Download, RefreshCw, ShieldAlert, Trash2, Wrench } from 'lucide-react'
import { api, AuditIssue, fmtBytes } from '../api'
import { Badge, Btn, Card } from '../components/UI'

export function AuditOpsView({ onToast }: { onToast: (msg: string) => void }) {
  const [issues, setIssues] = useState<AuditIssue[]>([])
  const [cacheInfo, setCacheInfo] = useState<any>(null)
  const [logs, setLogs] = useState<any[]>([])
  const [busy, setBusy] = useState(false)

  const loadAll = async () => {
    try {
      const [iss, cd, lg] = await Promise.all([
        api<AuditIssue[]>('/api/v1/audit/issues?status=open'),
        api('/api/v1/cache/domains'),
        api('/api/v1/logs?limit=100'),
      ])
      setIssues(iss || [])
      setCacheInfo(cd)
      setLogs(lg || [])
    } catch (e: any) {
      onToast('加载运维状态失败: ' + e.message)
    }
  }

  useEffect(() => {
    loadAll()
  }, [])

  const runAudit = async () => {
    setBusy(true)
    try {
      const res = await api('/api/v1/audit/scan', { method: 'POST' })
      onToast(`体检完成：共检测到 ${res.total_issues} 项待处理问题`)
      loadAll()
    } catch (e: any) {
      onToast('体检失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const fixIssue = async (id: number) => {
    setBusy(true)
    try {
      await api(`/api/v1/audit/issues/${id}/fix`, { method: 'POST' })
      onToast('问题已自动修复')
      loadAll()
    } catch (e: any) {
      onToast('修复失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const ignoreIssue = async (id: number) => {
    await api(`/api/v1/audit/issues/${id}/ignore`, { method: 'POST' })
    loadAll()
  }

  const clearDomain = async (dom: string) => {
    try {
      const res = await api(`/api/v1/cache/domains/${dom}`, { method: 'DELETE' })
      onToast(`已清空 ${dom} 缓存域 (移除 ${res.cleared} 条)`)
      loadAll()
    } catch (e: any) {
      onToast('清理缓存失败: ' + e.message)
    }
  }

  return (
    <div className="space-y-5">
      {/* Health Audit */}
      <Card
        title={`媒体库健康体检 (${issues.length} 项待处理)`}
        subtitle="检测死链 STRM、缺失海报/剧照/预告片、重复番号、Unicode NFD 路径与 SQLite 完整性"
        action={
          <Btn variant="primary" size="sm" disabled={busy} onClick={runAudit}>
            <ShieldAlert className="w-3.5 h-3.5" /> 立即运行体检
          </Btn>
        }
      >
        {issues.length === 0 ? (
          <div className="text-sm text-emerald-500 py-5 text-center">当前无待处理的健康问题。</div>
        ) : (
          <div className="space-y-2">
            {issues.map((it) => (
              <div key={it.id} className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-3 flex flex-col md:flex-row md:items-center justify-between gap-2 text-xs">
                <div className="space-y-0.5 min-w-0">
                  <div className="flex items-center gap-2">
                    <Badge color={it.severity === 'error' ? 'red' : it.severity === 'warning' ? 'amber' : 'sky'}>{it.issue_type}</Badge>
                    <span className="font-mono text-zinc-700 dark:text-zinc-300 truncate">{it.target_path}</span>
                  </div>
                  <div className="text-[11px] font-mono text-zinc-500 break-all">{it.detail_json}</div>
                </div>
                <div className="flex items-center gap-1.5 shrink-0">
                  <Btn size="sm" variant="primary" disabled={busy} onClick={() => fixIssue(it.id)}>
                    <Wrench className="w-3 h-3" /> 一键修复
                  </Btn>
                  <Btn size="sm" variant="ghost" onClick={() => ignoreIssue(it.id)}>忽略</Btn>
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>

      {/* 5-Domain Cache Manager */}
      <Card
        title="5 域独立缓存与限流冷却面板"
        subtitle="分域精细清理元数据、图片磁盘代理、预告片候选、字幕索引与 SQLite 翻译缓存"
        action={
          <div className="flex gap-2">
            <Btn size="sm" variant="danger" onClick={() => clearDomain('all')}>清空全部缓存</Btn>
            <Btn size="sm" onClick={loadAll}><RefreshCw className="w-3.5 h-3.5" /></Btn>
          </div>
        }
      >
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-5 gap-3">
          {(cacheInfo?.domains || []).map((d: any) => (
            <div key={d.domain} className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-3 flex flex-col justify-between gap-2">
              <div>
                <div className="text-xs font-mono font-semibold uppercase text-indigo-500">{d.domain}</div>
                <div className="text-lg font-semibold mt-1">{d.entries} 条</div>
                <div className="text-[11px] text-zinc-400">{d.bytes > 0 ? fmtBytes(d.bytes) : '内存 / SQLite'}</div>
              </div>
              <Btn size="sm" onClick={() => clearDomain(d.domain)}><Trash2 className="w-3 h-3" /> 清空</Btn>
            </div>
          ))}
        </div>
      </Card>

      {/* System Logs & Sanitized Export */}
      <Card
        title="系统事件日志与一键脱敏导出"
        subtitle="导出文件会自动隐藏 Token、API Key、密码、代理凭证与私网 IP，安全用于反馈排障"
        action={
          <a
            href="/api/v1/logs/export"
            className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500"
          >
            <Download className="w-3.5 h-3.5" /> 导出脱敏日志 (.txt)
          </a>
        }
      >
        <div className="max-h-72 overflow-y-auto font-mono text-[11px] space-y-1 bg-zinc-950 text-zinc-300 rounded-lg p-3">
          {logs.length === 0 ? (
            <div className="text-zinc-500">暂无日志记录</div>
          ) : (
            logs.map((l) => (
              <div key={l.id} className="flex gap-2">
                <span className="text-zinc-500 shrink-0">{new Date(l.created_at).toLocaleTimeString()}</span>
                <span className={`shrink-0 ${l.level === 'error' ? 'text-rose-400' : l.level === 'warn' ? 'text-amber-400' : 'text-emerald-400'}`}>[{l.module}]</span>
                <span className="break-all">{l.message}</span>
              </div>
            ))
          )}
        </div>
      </Card>
    </div>
  )
}
