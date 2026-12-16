import { useEffect, useState } from 'react'
import { Plus, RefreshCw, RotateCcw, Terminal, XCircle } from 'lucide-react'
import { api, Library, TaskItem } from '../api'
import { Badge, Btn, Card, Field, Input, Select, statusColor } from '../components/UI'

export function TasksView({
  sseTick,
  onToast,
}: {
  sseTick: number
  onToast: (msg: string) => void
}) {
  const [tasks, setTasks] = useState<TaskItem[]>([])
  const [total, setTotal] = useState(0)
  const [status, setStatus] = useState('all')
  const [query, setQuery] = useState('')
  const [expanded, setExpanded] = useState<number | null>(null)
  const [libs, setLibs] = useState<Library[]>([])
  const [showAdd, setShowAdd] = useState(false)
  const [form, setForm] = useState({ library_id: 0, source_path: '', manual_number: '', override_url: '', dry_run: false })

  const load = async () => {
    try {
      const p = new URLSearchParams({ status, q: query, page_size: '50' })
      const res = await api(`/api/v1/tasks?${p.toString()}`)
      setTasks(res.items || [])
      setTotal(res.total || 0)
    } catch (e: any) {
      onToast('加载任务失败: ' + e.message)
    }
  }

  useEffect(() => {
    api<Library[]>('/api/v1/libraries').then((ls) => {
      setLibs(ls)
      if (ls.length > 0) setForm((f) => ({ ...f, library_id: ls[0].id }))
    }).catch(() => {})
  }, [])

  useEffect(() => {
    load()
  }, [status, sseTick])

  const enqueue = async () => {
    try {
      await api('/api/v1/tasks/enqueue', { method: 'POST', body: JSON.stringify(form) })
      onToast('已加入整理队列')
      setShowAdd(false)
      setForm((f) => ({ ...f, source_path: '', manual_number: '', override_url: '' }))
      load()
    } catch (e: any) {
      onToast('入队失败: ' + e.message)
    }
  }

  const cancelTask = async (id: number) => {
    try {
      await api('/api/v1/tasks/cancel', { method: 'POST', body: JSON.stringify({ ids: [id] }) })
      onToast('已请求取消任务')
      load()
    } catch (e: any) {
      onToast('取消失败: ' + e.message)
    }
  }

  const retryTask = async (t: TaskItem) => {
    const manual = prompt('可选：指定手动修正番号（留空沿用原番号）', t.manual_number || t.parsed_number || '')
    if (manual === null) return
    try {
      await api(`/api/v1/tasks/${t.id}/retry`, { method: 'POST', body: JSON.stringify({ manual_number: manual }) })
      onToast('已重新入队')
      load()
    } catch (e: any) {
      onToast('重试失败: ' + e.message)
    }
  }

  return (
    <div className="space-y-4">
      <Card
        title={`任务队列 (${total})`}
        subtitle="实时接收 SSE 进度推送，同番号严格串行防竞争，跨番号并发处理"
        action={
          <div className="flex flex-wrap items-center gap-2">
            <Btn size="sm" variant="primary" onClick={() => setShowAdd(!showAdd)}>
              <Plus className="w-3.5 h-3.5" /> 手动入队
            </Btn>
            <Btn size="sm" onClick={load}>
              <RefreshCw className="w-3.5 h-3.5" /> 刷新
            </Btn>
          </div>
        }
      >
        {showAdd && (
          <div className="mb-4 p-3.5 rounded-lg border border-indigo-500/30 bg-indigo-500/5 space-y-3">
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <Field label="目标媒体库">
                <Select value={form.library_id} onChange={(e) => setForm({ ...form, library_id: Number(e.target.value) })}>
                  {libs.map((l) => <option key={l.id} value={l.id}>{l.name}</option>)}
                </Select>
              </Field>
              <Field label="源文件路径 (SourcePath)"><Input value={form.source_path} onChange={(e) => setForm({ ...form, source_path: e.target.value })} placeholder="/downloads/SSIS-001.mp4" /></Field>
              <Field label="手动指定番号 (可选)"><Input value={form.manual_number} onChange={(e) => setForm({ ...form, manual_number: e.target.value })} placeholder="SSIS-001" /></Field>
              <Field label="指定详情页 URL (可选)"><Input value={form.override_url} onChange={(e) => setForm({ ...form, override_url: e.target.value })} placeholder="https://www.dmm.co.jp/..." /></Field>
            </div>
            <div className="flex items-center justify-between">
              <label className="text-xs flex items-center gap-2">
                <input type="checkbox" checked={form.dry_run} onChange={(e) => setForm({ ...form, dry_run: e.target.checked })} /> Dry-Run 仅预览不落盘
              </label>
              <div className="flex gap-2">
                <Btn size="sm" onClick={() => setShowAdd(false)}>取消</Btn>
                <Btn size="sm" variant="primary" onClick={enqueue}>确认入队</Btn>
              </div>
            </div>
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2 mb-3">
          {['all', 'pending', 'running', 'success', 'skipped', 'failed', 'translation_failed'].map((st) => (
            <button
              key={st}
              onClick={() => setStatus(st)}
              className={`px-2.5 py-1 rounded-md text-xs font-medium transition ${
                status === st
                  ? 'bg-indigo-600 text-white'
                  : 'bg-zinc-100 dark:bg-zinc-800 text-zinc-600 dark:text-zinc-400 hover:bg-zinc-200 dark:hover:bg-zinc-700'
              }`}
            >
              {st}
            </button>
          ))}
          <div className="ml-auto flex items-center gap-2">
            <Input value={query} onChange={(e) => setQuery(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && load()} placeholder="搜索番号或路径..." className="w-48" />
            <Btn size="sm" onClick={load}>筛选</Btn>
          </div>
        </div>

        {tasks.length === 0 ? (
          <div className="text-center py-8 text-sm text-zinc-500">当前筛选条件下暂无任务。</div>
        ) : (
          <div className="space-y-2">
            {tasks.map((t) => (
              <div key={t.id} className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2 min-w-0">
                    <span className="font-mono text-xs text-zinc-400">#{t.id}</span>
                    <Badge color={statusColor(t.status)}>{t.status}</Badge>
                    {t.dry_run && <Badge color="sky">DRY-RUN</Badge>}
                    <span className="font-mono text-sm font-semibold">{t.manual_number || t.parsed_number || '未识别'}</span>
                    <span className="text-xs text-zinc-500 truncate max-w-md">{t.source_path}</span>
                  </div>
                  <div className="flex items-center gap-1.5">
                    {(t.status === 'pending' || t.status === 'running') && (
                      <Btn size="sm" variant="ghost" onClick={() => cancelTask(t.id)}>
                        <XCircle className="w-3.5 h-3.5 text-rose-500" /> 取消
                      </Btn>
                    )}
                    {(t.status === 'failed' || t.status === 'interrupted' || t.status === 'cancelled') && (
                      <Btn size="sm" onClick={() => retryTask(t)}>
                        <RotateCcw className="w-3 h-3" /> 重试/改番号
                      </Btn>
                    )}
                    <Btn size="sm" variant="ghost" onClick={() => setExpanded(expanded === t.id ? null : t.id)}>
                      <Terminal className="w-3.5 h-3.5" /> 日志
                    </Btn>
                  </div>
                </div>
                {t.target_path && <div className="text-[11px] font-mono text-zinc-500 mt-1 truncate">→ {t.target_path}</div>}
                {t.error_msg && <div className="text-xs text-rose-500 mt-1">{t.error_msg}</div>}
                {expanded === t.id && (
                  <pre className="mt-2 p-3 rounded-lg bg-zinc-950 text-zinc-200 text-[11px] font-mono overflow-x-auto max-h-60 whitespace-pre-wrap">
                    {t.log_text || '(暂无详细执行日志)'}
                  </pre>
                )}
              </div>
            ))}
          </div>
        )}
      </Card>
    </div>
  )
}
