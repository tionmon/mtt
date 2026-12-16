import { useEffect, useState } from 'react'
import { Crop, Film, Image as ImgIcon, Languages, Play, RefreshCw, RotateCw, Search, Sparkles, Upload, X } from 'lucide-react'
import { api, fmtBytes, MediaItem, StillItem } from '../api'
import { Badge, Btn, Card, Input } from '../components/UI'

export function MediaView({ blurNSFW, onToast }: { blurNSFW: boolean; onToast: (msg: string) => void }) {
  const [items, setItems] = useState<MediaItem[]>([])
  const [total, setTotal] = useState(0)
  const [query, setQuery] = useState('')
  const [missingSub, setMissingSub] = useState(false)
  const [missingArt, setMissingArt] = useState(false)
  const [selected, setSelected] = useState<MediaItem | null>(null)
  const [stills, setStills] = useState<StillItem[]>([])
  const [imgBust, setImgBust] = useState(Date.now())

  // Crop Studio state
  const [cropPos, setCropPos] = useState(0.5)
  const [cropCustomURL, setCropCustomURL] = useState('')
  const [cropBadge, setCropBadge] = useState(false)
  const [rotateDeg, setRotateDeg] = useState(0)
  const [busy, setBusy] = useState(false)

  // Trailer & Preview Sheet state
  const [trailerURL, setTrailerURL] = useState<string | null>(null)
  const [previewSheets, setPreviewSheets] = useState<any[]>([])

  const load = async () => {
    try {
      const p = new URLSearchParams({ q: query, page_size: '48' })
      if (missingSub) p.set('missing_sub', 'true')
      if (missingArt) p.set('missing_art', 'true')
      const res = await api(`/api/v1/media?${p.toString()}`)
      setItems(res.items || [])
      setTotal(res.total || 0)
    } catch (e: any) {
      onToast('加载媒体库失败: ' + e.message)
    }
  }

  useEffect(() => {
    load()
  }, [missingSub, missingArt])

  const openDetail = async (m: MediaItem) => {
    setSelected(m)
    setCropPos(m.crop_pos >= 0 ? m.crop_pos : 0.5)
    setCropCustomURL('')
    setCropBadge(m.sub_kind !== 'none')
    setRotateDeg(0)
    setTrailerURL(null)
    setPreviewSheets([])
    try {
      const res = await api(`/api/v1/media/${m.id}`)
      setSelected(res.media)
      setStills(res.stills || [])
    } catch (e: any) {
      onToast('加载详情失败: ' + e.message)
    }
  }

  const applyCrop = async () => {
    if (!selected) return
    setBusy(true)
    try {
      const updated = await api<MediaItem>(`/api/v1/media/${selected.id}/crop/apply`, {
        method: 'POST',
        body: JSON.stringify({ pos: cropPos, ratio: 0.6667, url: cropCustomURL, with_badge: cropBadge }),
      })
      setSelected(updated)
      setImgBust(Date.now())
      onToast('海报裁剪已覆盖保存并触发媒体服务器刷新')
      load()
    } catch (e: any) {
      onToast('应用裁剪失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const setLocalStillAsPoster = async (stillName: string) => {
    if (!selected) return
    setBusy(true)
    try {
      const updated = await api<MediaItem>(`/api/v1/media/${selected.id}/crop/still`, {
        method: 'POST',
        body: JSON.stringify({ still_name: stillName, pos: cropPos, rotate_deg: rotateDeg }),
      })
      setSelected(updated)
      setImgBust(Date.now())
      onToast(`已将剧照 ${stillName} 设为海报`)
      load()
    } catch (e: any) {
      onToast('设为海报失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const uploadPosterFile = async (file: File) => {
    if (!selected) return
    setBusy(true)
    try {
      const fd = new FormData()
      fd.append('file', file)
      fd.append('pos', String(cropPos))
      fd.append('rotate_deg', String(rotateDeg))
      fd.append('crop23', 'true')
      const updated = await api<MediaItem>(`/api/v1/media/${selected.id}/crop/upload`, { method: 'POST', body: fd })
      setSelected(updated)
      setImgBust(Date.now())
      onToast('自定义上传/粘贴封面已生效')
      load()
    } catch (e: any) {
      onToast('上传失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const retranslate = async () => {
    if (!selected) return
    setBusy(true)
    try {
      const updated = await api<MediaItem>(`/api/v1/media/${selected.id}/retranslate`, { method: 'POST' })
      setSelected(updated)
      onToast('已仅重新翻译标题/简介并原子写回 NFO')
      load()
    } catch (e: any) {
      onToast('重新翻译失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const backfill = async (targets: string[]) => {
    if (!selected) return
    setBusy(true)
    try {
      const updated = await api<MediaItem>(`/api/v1/media/${selected.id}/backfill`, {
        method: 'POST',
        body: JSON.stringify({ targets, force: true }),
      })
      setSelected(updated)
      setImgBust(Date.now())
      const detail = await api(`/api/v1/media/${selected.id}`)
      setStills(detail.stills || [])
      onToast(`定向补全完成 (${targets.join(', ')})`)
      load()
    } catch (e: any) {
      onToast('定向补全失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const resolveTrailer = async () => {
    if (!selected) return
    setBusy(true)
    try {
      const res = await api(`/api/v1/trailers/resolve/${encodeURIComponent(selected.number_norm)}?provider=${encodeURIComponent(selected.provider)}&id=${encodeURIComponent(selected.provider_id)}`)
      const first = res.candidates?.[0]
      if (!first) {
        onToast('未找到可用预告片')
        return
      }
      setTrailerURL(`/api/v1/trailers/stream/${encodeURIComponent(selected.number_norm)}?provider=${encodeURIComponent(first.provider)}&id=${encodeURIComponent(first.id)}&mode=proxy`)
    } catch (e: any) {
      onToast('解析预告片失败: ' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const loadPreviewSheet = async () => {
    if (!selected) return
    setBusy(true)
    try {
      const res = await api(`/api/v1/media/${selected.id}/preview-sheet`)
      setPreviewSheets(res || [])
      if (!res || res.length === 0) onToast('三源预览大图未命中该番号')
    } catch (e: any) {
      onToast(e.message)
    } finally {
      setBusy(false)
    }
  }

  const previewQuery = selected
    ? `/api/v1/media/${selected.id}/crop/preview?pos=${cropPos.toFixed(2)}&ratio=0.6667&badge=${cropBadge ? 'zimu.png' : ''}&url=${encodeURIComponent(cropCustomURL)}`
    : ''

  return (
    <div className="space-y-4">
      <Card
        title={`已入库媒体 (${total})`}
        subtitle="点击任意影片打开高清剧照画廊、可视化海报裁剪工作室、定向补全与预告片预览"
        action={
          <div className="flex flex-wrap items-center gap-2">
            <label className="text-xs flex items-center gap-1.5">
              <input type="checkbox" checked={missingSub} onChange={(e) => setMissingSub(e.target.checked)} /> 仅看缺字幕
            </label>
            <label className="text-xs flex items-center gap-1.5">
              <input type="checkbox" checked={missingArt} onChange={(e) => setMissingArt(e.target.checked)} /> 仅看缺图
            </label>
            <Input value={query} onChange={(e) => setQuery(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && load()} placeholder="搜索番号/标题/演员..." className="w-48" />
            <Btn size="sm" onClick={load}><Search className="w-3.5 h-3.5" /></Btn>
          </div>
        }
      >
        {items.length === 0 ? (
          <div className="text-center py-12 text-sm text-zinc-500">暂无匹配影片记录。</div>
        ) : (
          <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 xl:grid-cols-6 gap-3.5">
            {items.map((m) => (
              <div
                key={m.id}
                onClick={() => openDetail(m)}
                className="group cursor-pointer rounded-xl border border-zinc-200 dark:border-zinc-800 overflow-hidden bg-zinc-50 dark:bg-zinc-950 hover:border-indigo-500/70 transition"
              >
                <div className="aspect-[2/3] relative overflow-hidden bg-zinc-200 dark:bg-zinc-900">
                  {m.poster_path ? (
                    <img
                      src={`/api/v1/media/${m.id}/image/poster?t=${imgBust}`}
                      alt={m.number_norm}
                      className={`w-full h-full object-cover ${blurNSFW ? 'nsfw-blur' : ''}`}
                      loading="lazy"
                    />
                  ) : (
                    <div className="w-full h-full flex items-center justify-center text-zinc-400">
                      <Film className="w-8 h-8" />
                    </div>
                  )}
                  <div className="absolute top-1.5 left-1.5 flex flex-wrap gap-1">
                    {m.sub_kind !== 'none' && <Badge color="green">中字</Badge>}
                    {m.resolution && <Badge color="sky">{m.resolution}</Badge>}
                  </div>
                  <div className="absolute bottom-1.5 right-1.5 flex gap-1">
                    {m.still_count > 0 && <Badge>{m.still_count}剧照</Badge>}
                    {m.has_trailer && <Badge color="indigo">预告</Badge>}
                  </div>
                </div>
                <div className="p-2.5 space-y-0.5">
                  <div className="font-mono text-xs font-semibold text-indigo-600 dark:text-indigo-400 truncate">{m.number_norm}</div>
                  <div className="text-xs text-zinc-700 dark:text-zinc-300 line-clamp-2 leading-snug">{m.title || m.original_title}</div>
                  <div className="text-[11px] text-zinc-400 truncate">{(m.actors || []).join(', ') || m.maker}</div>
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>

      {/* Movie Detail + Crop Studio + Gallery Modal */}
      {selected && (
        <div
          className="fixed inset-0 z-50 bg-black/70 backdrop-blur-sm flex items-center justify-center p-3 sm:p-6"
          onPaste={(e) => {
            const file = Array.from(e.clipboardData.files).find((f) => f.type.startsWith('image/'))
            if (file) uploadPosterFile(file)
          }}
        >
          <div className="w-full max-w-5xl max-h-[92vh] overflow-y-auto rounded-2xl border border-zinc-200 dark:border-zinc-800 bg-white dark:bg-zinc-950 shadow-2xl">
            <div className="sticky top-0 z-10 flex items-center justify-between px-5 py-3.5 border-b border-zinc-200 dark:border-zinc-800 bg-white/95 dark:bg-zinc-950/95 backdrop-blur">
              <div className="flex items-center gap-2.5 min-w-0">
                <span className="font-mono font-bold text-indigo-600 dark:text-indigo-400">{selected.number_norm}</span>
                <Badge>{selected.provider}</Badge>
                <span className="text-sm font-medium truncate">{selected.title}</span>
              </div>
              <button onClick={() => setSelected(null)} className="p-1.5 rounded-lg hover:bg-zinc-100 dark:hover:bg-zinc-800">
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-5 space-y-6">
              {/* Top Action Bar */}
              <div className="flex flex-wrap gap-2">
                <Btn size="sm" disabled={busy} onClick={retranslate}><Languages className="w-3.5 h-3.5" /> 仅重译 NFO</Btn>
                <Btn size="sm" disabled={busy} onClick={() => backfill(['poster', 'fanart'])}><RefreshCw className="w-3.5 h-3.5" /> 补全封面</Btn>
                <Btn size="sm" disabled={busy} onClick={() => backfill(['stills'])}><ImgIcon className="w-3.5 h-3.5" /> 补全剧照</Btn>
                <Btn size="sm" disabled={busy} onClick={() => backfill(['trailer'])}><Play className="w-3.5 h-3.5" /> 补全预告片</Btn>
                <Btn size="sm" variant="primary" disabled={busy} onClick={resolveTrailer}><Play className="w-3.5 h-3.5" /> 播放预告片</Btn>
                <Btn size="sm" disabled={busy} onClick={loadPreviewSheet}><Sparkles className="w-3.5 h-3.5" /> 三源预览大图</Btn>
              </div>

              {/* Metadata Info */}
              <div className="grid grid-cols-1 md:grid-cols-3 gap-4 text-xs">
                <div className="md:col-span-2 space-y-1.5">
                  <div className="text-zinc-500">原始标题: <span className="text-zinc-800 dark:text-zinc-200">{selected.original_title}</span></div>
                  <div className="text-zinc-500">演员: <span className="text-zinc-800 dark:text-zinc-200">{(selected.actors || []).join('、') || '-'}</span></div>
                  <div className="text-zinc-500">片商 / 系列 / 发行日: <span className="text-zinc-800 dark:text-zinc-200">{selected.maker || '-'} / {selected.series || '-'} / {selected.release_date || '-'}</span></div>
                  <div className="text-zinc-500 font-mono break-all">视频路径: {selected.video_path} ({fmtBytes(selected.file_size)})</div>
                  {selected.summary && <p className="text-zinc-600 dark:text-zinc-400 pt-1 leading-relaxed">{selected.summary}</p>}
                </div>
                <div className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-3 space-y-1 bg-zinc-50 dark:bg-zinc-900/50">
                  <div>质量评分: <strong className="font-mono">{selected.quality_score}</strong></div>
                  <div>字幕类型: <Badge color={selected.sub_kind !== 'none' ? 'green' : 'zinc'}>{selected.sub_kind}</Badge></div>
                  <div>高清剧照: <strong className="font-mono">{selected.still_count} 张</strong></div>
                  <div>预告片: <Badge color={selected.has_trailer ? 'indigo' : 'zinc'}>{selected.has_trailer ? '已配置' : '无'}</Badge></div>
                </div>
              </div>

              {/* Trailer Player */}
              {trailerURL && (
                <div className="rounded-xl overflow-hidden border border-zinc-200 dark:border-zinc-800 bg-black">
                  <video src={trailerURL} controls autoPlay className="w-full max-h-80 mx-auto" />
                </div>
              )}

              {/* Visual Poster Crop Studio */}
              <div className="rounded-xl border border-zinc-200 dark:border-zinc-800 p-4 space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <h4 className="text-sm font-semibold flex items-center gap-2"><Crop className="w-4 h-4 text-indigo-500" /> 可视化海报裁剪工作室 (实时 MetaTube 裁切 · 支持 Ctrl+V 粘贴图片)</h4>
                  <div className="flex items-center gap-2">
                    <Btn size="sm" onClick={() => setRotateDeg((d) => (d + 90) % 360)}><RotateCw className="w-3.5 h-3.5" /> 旋转 ({rotateDeg}°)</Btn>
                    <label className="cursor-pointer inline-flex items-center gap-1.5 rounded-lg border border-zinc-300 dark:border-zinc-700 px-2.5 py-1 text-xs font-medium hover:bg-zinc-100 dark:hover:bg-zinc-800">
                      <Upload className="w-3.5 h-3.5" /> 上传封面
                      <input type="file" accept="image/*" className="hidden" onChange={(e) => e.target.files?.[0] && uploadPosterFile(e.target.files[0])} />
                    </label>
                  </div>
                </div>

                <div className="grid grid-cols-1 md:grid-cols-3 gap-4 items-center">
                  <div className="flex flex-col items-center gap-2">
                    <span className="text-[11px] text-zinc-400">当前 poster.jpg</span>
                    <img
                      src={`/api/v1/media/${selected.id}/image/poster?t=${imgBust}`}
                      className={`h-52 rounded-lg border border-zinc-200 dark:border-zinc-800 object-cover ${blurNSFW ? 'nsfw-blur' : ''}`}
                    />
                  </div>
                  <div className="flex flex-col items-center gap-2">
                    <span className="text-[11px] text-indigo-500">裁剪实时预览 (pos={cropPos.toFixed(2)})</span>
                    <img
                      src={previewQuery}
                      className={`h-52 rounded-lg border-2 border-indigo-500/60 object-cover ${blurNSFW ? 'nsfw-blur' : ''}`}
                    />
                  </div>
                  <div className="space-y-3">
                    <div>
                      <div className="flex justify-between text-xs mb-1">
                        <span>水平裁切偏移 (pos)</span>
                        <span className="font-mono">{cropPos.toFixed(2)}</span>
                      </div>
                      <input type="range" min={0} max={1} step={0.02} value={cropPos} onChange={(e) => setCropPos(Number(e.target.value))} className="w-full accent-indigo-600" />
                    </div>
                    <label className="text-xs flex items-center gap-2">
                      <input type="checkbox" checked={cropBadge} onChange={(e) => setCropBadge(e.target.checked)} /> 从原图重绘中文字幕角标 (绝不叠水印)
                    </label>
                    <Input value={cropCustomURL} onChange={(e) => setCropCustomURL(e.target.value)} placeholder="可选：自定义封面/剧照 URL" />
                    <Btn variant="primary" className="w-full" disabled={busy} onClick={applyCrop}>确认裁剪并覆盖 poster.jpg</Btn>
                  </div>
                </div>
              </div>

              {/* HD Stills Gallery */}
              <div className="space-y-2.5">
                <h4 className="text-sm font-semibold">高清剧照画廊 ({stills.length})</h4>
                {stills.length === 0 ? (
                  <p className="text-xs text-zinc-500">暂无剧照，可点击上方「补全剧照」尝试跨源拉取。</p>
                ) : (
                  <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 gap-2.5">
                    {stills.map((st) => (
                      <div key={st.index} className="group relative rounded-lg overflow-hidden border border-zinc-200 dark:border-zinc-800 bg-zinc-100 dark:bg-zinc-900">
                        <img
                          src={st.kind === 'local' ? st.local_url : st.remote_url}
                          alt={st.name}
                          className={`w-full aspect-video object-cover ${blurNSFW ? 'nsfw-blur' : ''}`}
                          loading="lazy"
                        />
                        <div className="absolute inset-x-0 bottom-0 p-1.5 bg-gradient-to-t from-black/80 to-transparent flex items-center justify-between opacity-0 group-hover:opacity-100 transition">
                          <span className="text-[10px] text-white font-mono">{st.kind}</span>
                          {st.kind === 'local' ? (
                            <button onClick={() => setLocalStillAsPoster(st.name)} className="px-2 py-0.5 rounded bg-indigo-600 text-[10px] text-white hover:bg-indigo-500">设为海报</button>
                          ) : (
                            <button onClick={() => setCropCustomURL(st.remote_url || '')} className="px-2 py-0.5 rounded bg-indigo-600 text-[10px] text-white hover:bg-indigo-500">载入裁剪</button>
                          )}
                        </div>
                      </div>
                    ))}
                  </div>
                )}
              </div>

              {/* Optional 3-Source Preview Sheets */}
              {previewSheets.length > 0 && (
                <div className="space-y-2.5">
                  <h4 className="text-sm font-semibold">三源预览大图 (仅 WebUI 浏览)</h4>
                  {previewSheets.map((ps, idx) => (
                    <div key={idx} className="space-y-1.5">
                      <Badge color="indigo">{ps.source}</Badge>
                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                        {(ps.image_urls || []).map((u: string, i: number) => (
                          <img key={i} src={u} className={`w-full rounded-lg border border-zinc-800 ${blurNSFW ? 'nsfw-blur' : ''}`} loading="lazy" />
                        ))}
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
