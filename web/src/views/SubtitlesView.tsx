import { useEffect, useState } from 'react'
import { Download, RefreshCw, Search } from 'lucide-react'
import { api, MediaItem, SubtitleCandidate } from '../api'
import { Badge, Btn, Card, Input, Select } from '../components/UI'

export function SubtitlesView({ onToast }: { onToast: (msg: string) => void }) {
  const [number, setNumber] = useState('')
  const [part, setPart] = useState(0)
  const [cands, setCands] = useState<SubtitleCandidate[]>([])
  const [mediaList, setMediaList] = useState<MediaItem[]>([])
  const [targetMediaId, setTargetMediaId] = useState<number>(0)
  const [redrawBadge, setRedrawBadge] = useState(true)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api('/api/v1/media?page_size=100')
      .then((res) => {
        const list = res.items || []
        setMediaList(list)
        if (list.length > 0) {
          setTargetMediaId(list[0].id)
          setNumber(list[0].number_norm)
        }
      })
      .catch(() => {})
  }, [])

  const syncAll = async () => {
    setBusy(true)
    try {
      const res = await api('/api/v1/subtitles/sync', { method: 'POST' })
      onToast(`字幕索引同步完成：本地 ${res.local_indexed} 条 · GitHub ${res.github_indexed} 条`)
    } catch (e: any) {
      onToast('同步失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const search = async () => {
    if (!number.trim()) return
    setBusy(true)
    try {
      const res = await api<SubtitleCandidate[]>(
        `/api/v1/subtitles/search?number=${encodeURIComponent(number.trim())}&part=${part}&xunlei=true`
      )
      setCands(res || [])
      if (!res || res.length === 0) onToast('三源均未命中该番号字幕')
    } catch (e: any) {
      onToast('检索失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const applySub = async (cand: SubtitleCandidate) => {
    if (!targetMediaId) {
      onToast('请先选择要应用的目标影片')
      return
    }
    setBusy(true)
    try {
      const res = await api('/api/v1/subtitles/apply', {
        method: 'POST',
        body: JSON.stringify({ media_id: targetMediaId, candidate: cand, redraw_badge: redrawBadge }),
      })
      onToast(`字幕已转码 UTF-8 并写入: ${res.path}`)
    } catch (e: any) {
      onToast('应用字幕失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="space-y-5">
      <Card
        title="三源字幕中心 (本地目录 · GitHub 仓库 · 迅雷官方公开接口)"
        subtitle="自动统一转码 UTF-8 (兼容 GB18030/Big5/UTF-16)、剔除乱码与非中文对白、支持 CD1/CD2 分段精确匹配"
        action={
          <Btn size="sm" disabled={busy} onClick={syncAll}>
            <RefreshCw className="w-3.5 h-3.5" /> 同步本地 + GitHub 索引
          </Btn>
        }
      >
        <div className="grid grid-cols-1 md:grid-cols-4 gap-3 items-end">
          <div className="space-y-1">
            <span className="text-xs text-zinc-500">应用目标影片</span>
            <Select
              value={targetMediaId}
              onChange={(e) => {
                const id = Number(e.target.value)
                setTargetMediaId(id)
                const found = mediaList.find((m) => m.id === id)
                if (found) {
                  setNumber(found.number_norm)
                  setPart(found.part_index || 0)
                }
              }}
            >
              <option value={0}>-- 选择已入库影片 --</option>
              {mediaList.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.number_norm} {m.part_index > 0 ? `(CD${m.part_index})` : ''} · {m.sub_kind}
                </option>
              ))}
            </Select>
          </div>
          <div className="space-y-1">
            <span className="text-xs text-zinc-500">查询番号</span>
            <Input value={number} onChange={(e) => setNumber(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && search()} placeholder="例如 SSIS-001" />
          </div>
          <div className="space-y-1">
            <span className="text-xs text-zinc-500">分段 (0=单部, 1=CD1, 2=CD2)</span>
            <Input type="number" min={0} value={part} onChange={(e) => setPart(Number(e.target.value))} />
          </div>
          <Btn variant="primary" disabled={busy} onClick={search}>
            <Search className="w-4 h-4" /> 三源聚合检索
          </Btn>
        </div>

        <label className="mt-3 inline-flex items-center gap-2 text-xs text-zinc-500">
          <input type="checkbox" checked={redrawBadge} onChange={(e) => setRedrawBadge(e.target.checked)} /> 应用后从原图重绘中文字幕角标，并写入 NFO &lt;tag&gt;中文字幕&lt;/tag&gt;
        </label>

        <div className="mt-4 space-y-2">
          {cands.map((c, i) => (
            <div key={i} className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-3 flex flex-col sm:flex-row sm:items-center justify-between gap-2 text-xs">
              <div className="space-y-0.5 min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge color={c.source_type === 'local' ? 'green' : c.source_type === 'github' ? 'indigo' : 'sky'}>{c.source_type}</Badge>
                  <Badge>{c.format.toUpperCase()}</Badge>
                  <Badge>{c.lang}</Badge>
                  {c.part_index > 0 && <Badge color="amber">CD{c.part_index}</Badge>}
                  <span className="font-medium truncate">{c.source_name}</span>
                </div>
                <div className="font-mono text-[11px] text-zinc-500 truncate">{c.path_or_url}</div>
              </div>
              <Btn size="sm" variant="primary" disabled={busy} onClick={() => applySub(c)}>
                <Download className="w-3.5 h-3.5" /> 转码并应用
              </Btn>
            </div>
          ))}
        </div>
      </Card>
    </div>
  )
}
