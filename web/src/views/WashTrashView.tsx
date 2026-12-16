import { useEffect, useState } from 'react'
import { CheckCircle2, RefreshCw, RotateCcw, Sparkles, Trash2 } from 'lucide-react'
import { api, fmtBytes, TrashRecord } from '../api'
import { Badge, Btn, Card } from '../components/UI'

export function WashTrashView({ onToast }: { onToast: (msg: string) => void }) {
  const [plan, setPlan] = useState<any>(null)
  const [trash, setTrash] = useState<TrashRecord[]>([])
  const [busy, setBusy] = useState(false)

  const loadTrash = async () => {
    try {
      setTrash(await api('/api/v1/trash'))
    } catch (e: any) {
      onToast('加载回收站失败: ' + e.message)
    }
  }

  useEffect(() => {
    loadTrash()
  }, [])

  const generatePlan = async () => {
    setBusy(true)
    try {
      const p = await api('/api/v1/wash/plan', { method: 'POST', body: JSON.stringify({ library_id: 0 }) })
      setPlan(p)
      onToast(`Dry-Run 洗版分析完成：共发现 ${p.items?.length || 0} 组重复项`)
    } catch (e: any) {
      onToast('生成计划失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const applyPlan = async () => {
    if (!plan?.plan_id) return
    if (!confirm(`确认执行洗版计划？将被替换的旧版本会安全移入同盘 .mtt-trash 回收站，随时可一键恢复。`)) return
    setBusy(true)
    try {
      const res = await api('/api/v1/wash/apply', { method: 'POST', body: JSON.stringify({ plan_id: plan.plan_id }) })
      onToast(`洗版执行完成：已安全归档 ${res.applied} 项旧版本`)
      setPlan(null)
      loadTrash()
    } catch (e: any) {
      onToast('执行失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const restore = async (id: number, mode: 'original' | 'coexist') => {
    try {
      const res = await api(`/api/v1/trash/${id}/restore`, { method: 'POST', body: JSON.stringify({ mode }) })
      onToast(`恢复成功: ${res.restored_path}`)
      loadTrash()
    } catch (e: any) {
      onToast('恢复失败: ' + e.message)
    }
  }

  const delPerm = async (id: number) => {
    if (!confirm('永久删除后无法恢复，确认？')) return
    try {
      await api(`/api/v1/trash/${id}`, { method: 'DELETE' })
      onToast('已永久删除')
      loadTrash()
    } catch (e: any) {
      onToast('删除失败: ' + e.message)
    }
  }

  const purge = async (all: boolean) => {
    if (all && !confirm('确认清空全部回收站记录与文件？')) return
    try {
      const res = await api('/api/v1/trash/purge', { method: 'POST', body: JSON.stringify({ all }) })
      onToast(`已清理 ${res.purged} 条回收站记录`)
      loadTrash()
    } catch (e: any) {
      onToast('清理失败: ' + e.message)
    }
  }

  return (
    <div className="space-y-5">
      <Card
        title="智能洗版与去重 (Dry-Run 预览)"
        subtitle="区分内嵌/外挂字幕权重、硬链接 nlink 安全提示、外挂字幕无损继承、白名单保护"
        action={
          <div className="flex gap-2">
            <Btn variant="primary" size="sm" disabled={busy} onClick={generatePlan}>
              <Sparkles className="w-3.5 h-3.5" /> 生成去重洗版计划
            </Btn>
            {plan && plan.summary?.upgrade_count > 0 && (
              <Btn variant="danger" size="sm" disabled={busy} onClick={applyPlan}>
                <CheckCircle2 className="w-3.5 h-3.5" /> 确认执行 ({plan.summary.upgrade_count})
              </Btn>
            )}
          </div>
        }
      >
        {!plan ? (
          <div className="text-sm text-zinc-500 py-6 text-center">点击「生成去重洗版计划」预览库内重复番号与优胜劣汰方案（只读不改文件）。</div>
        ) : (plan.items || []).length === 0 ? (
          <div className="text-sm text-emerald-500 py-6 text-center">太棒了！当前媒体库没有重复番号需要洗版。</div>
        ) : (
          <div className="space-y-2.5">
            {(plan.items || []).map((it: any, idx: number) => (
              <div key={idx} className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-3 text-xs space-y-1.5">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-mono font-bold text-sm">{it.number}</span>
                  <Badge color={it.action === 'upgrade' ? 'indigo' : it.action === 'protected' ? 'amber' : 'zinc'}>{it.action}</Badge>
                  <span className="text-zinc-500">{it.reason}</span>
                </div>
                <div className="grid grid-cols-1 md:grid-cols-2 gap-2 font-mono text-[11px]">
                  <div className="p-2 rounded bg-emerald-500/5 border border-emerald-500/20">
                    <div className="text-emerald-600 dark:text-emerald-400 font-semibold">保留 (分={it.incoming.score}) · {it.incoming.resolution || '-'} · {it.incoming.sub_kind} · {fmtBytes(it.incoming.file_size)}</div>
                    <div className="truncate text-zinc-500">{it.incoming.path}</div>
                  </div>
                  <div className="p-2 rounded bg-rose-500/5 border border-rose-500/20">
                    <div className="text-rose-600 dark:text-rose-400 font-semibold">回收 (分={it.existing.score}) · {it.existing.resolution || '-'} · {it.existing.sub_kind} · {fmtBytes(it.existing.file_size)}</div>
                    <div className="truncate text-zinc-500">{it.existing.path}</div>
                  </div>
                </div>
                {(it.warnings || []).map((w: string, i: number) => (
                  <div key={i} className="text-amber-600 dark:text-amber-400">⚠ {w}</div>
                ))}
                {(it.inherit_subtitles || []).length > 0 && (
                  <div className="text-emerald-600 dark:text-emerald-400">✓ 将自动无损继承外挂字幕: {it.inherit_subtitles.join(', ')}</div>
                )}
              </div>
            ))}
          </div>
        )}
      </Card>

      <Card
        title={`同盘原子回收站 (${trash.length})`}
        subtitle="被洗版或清理的文件均以同盘零拷贝方式暂存在 .mtt-trash，到期前可随时一键还原"
        action={
          <div className="flex gap-2">
            <Btn size="sm" onClick={() => purge(false)}>清理过期</Btn>
            <Btn size="sm" variant="danger" onClick={() => purge(true)}>清空回收站</Btn>
            <Btn size="sm" onClick={loadTrash}><RefreshCw className="w-3.5 h-3.5" /></Btn>
          </div>
        }
      >
        {trash.length === 0 ? (
          <div className="text-sm text-zinc-500 py-8 text-center">回收站为空。</div>
        ) : (
          <div className="space-y-2">
            {trash.map((r) => (
              <div key={r.id} className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-3 flex flex-col md:flex-row md:items-center justify-between gap-2 text-xs">
                <div className="space-y-0.5 min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="font-mono font-semibold text-sm">{r.number_norm}</span>
                    <Badge>{r.reason}</Badge>
                    {r.hardlink_count > 1 && <Badge color="amber">硬链接 nlink={r.hardlink_count}</Badge>}
                  </div>
                  <div className="font-mono text-zinc-500 truncate">原路径: {r.original_path}</div>
                  <div className="text-[11px] text-zinc-400">过期时间: {new Date(r.expire_at).toLocaleString()}</div>
                </div>
                <div className="flex items-center gap-1.5 shrink-0">
                  <Btn size="sm" onClick={() => restore(r.id, 'coexist')}><RotateCcw className="w-3 h-3" /> 并存恢复</Btn>
                  <Btn size="sm" onClick={() => restore(r.id, 'original')}>原路径恢复</Btn>
                  <Btn size="sm" variant="ghost" onClick={() => delPerm(r.id)}><Trash2 className="w-3.5 h-3.5 text-rose-500" /></Btn>
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>
    </div>
  )
}
