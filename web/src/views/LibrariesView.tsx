import { useEffect, useState } from 'react'
import { FolderPlus, Play, Sparkles, Trash2, Wand2 } from 'lucide-react'
import { api, Library } from '../api'
import { Badge, Btn, Card, Field, Input, Select } from '../components/UI'

const emptyLib = (): Partial<Library> => ({
  name: '',
  source_dir: '',
  target_dir: '',
  metadata_dir: '',
  organize_mode: 'strm',
  watch_mode: 'off',
  poll_interval_sec: 30,
  naming_template: '{letter}/{number}/{number}',
  min_video_size_mb: 50,
  trailer_mode: 'dynamic_strm',
  write_emby_backdrops: true,
  provider_filter: '',
  cleanup_junk: false,
  exclude_dirs: [],
  wash_whitelist: [],
  enabled: true,
  wash_policy: {
    enabled: true,
    auto_apply: false,
    inherit_subtitles: true,
    keep_versions: 1,
    weight_uncensored: 500,
    weight_embedded_sub: 400,
    weight_external_sub: 200,
    weight_4k: 160,
    weight_1080p: 100,
    weight_720p: 50,
    trash_dir_override: '',
  },
})

export function LibrariesView({ onToast }: { onToast: (msg: string) => void }) {
  const [libs, setLibs] = useState<Library[]>([])
  const [editing, setEditing] = useState<Partial<Library> | null>(null)
  const [testInput, setTestInput] = useState('[hhd800.com]@SSIS-001-4K60FPS-C.mp4\n【第一会所】200GANA-2348_1080p.mp4\nFC2-PPV-1234567-SP.mp4\n点击进入澳门赌场.url')
  const [testResults, setTestResults] = useState<any[]>([])

  const load = async () => {
    try {
      setLibs(await api('/api/v1/libraries'))
    } catch (e: any) {
      onToast('加载媒体库失败: ' + e.message)
    }
  }

  useEffect(() => {
    load()
  }, [])

  const saveLib = async () => {
    if (!editing) return
    try {
      if (editing.id) {
        await api(`/api/v1/libraries/${editing.id}`, { method: 'PUT', body: JSON.stringify(editing) })
        onToast('媒体库配置已更新')
      } else {
        await api('/api/v1/libraries', { method: 'POST', body: JSON.stringify(editing) })
        onToast('媒体库已创建')
      }
      setEditing(null)
      load()
    } catch (e: any) {
      onToast('保存失败: ' + e.message)
    }
  }

  const delLib = async (id: number) => {
    if (!confirm('确认删除该媒体库配置？（不会删除磁盘上的任何视频文件）')) return
    try {
      await api(`/api/v1/libraries/${id}`, { method: 'DELETE' })
      onToast('已删除媒体库')
      load()
    } catch (e: any) {
      onToast('删除失败: ' + e.message)
    }
  }

  const scanLib = async (id: number, dryRun: boolean) => {
    try {
      const res = await api(`/api/v1/libraries/${id}/scan`, { method: 'POST', body: JSON.stringify({ dry_run: dryRun }) })
      onToast(`${dryRun ? 'Dry-Run 预览' : '扫描'}完成：已入队 ${res.enqueued} 个文件`)
    } catch (e: any) {
      onToast('扫描失败: ' + e.message)
    }
  }

  const runCleanerTest = async () => {
    try {
      const filenames = testInput.split('\n').map((s) => s.trim()).filter(Boolean)
      const res = await api('/api/v1/cleaner/test', { method: 'POST', body: JSON.stringify({ filenames }) })
      setTestResults(res)
    } catch (e: any) {
      onToast('测试失败: ' + e.message)
    }
  }

  return (
    <div className="space-y-5">
      <Card
        title="媒体库管理 & SYMEDIA 扫库中继"
        subtitle="每个启用媒体库的源目录 (目录 A) 会自动通过 /emby/* 兼容接口暴露给 SYMEDIA；收到扫库请求后立即整理刮削到目标目录 (目录 B) 并定向刷新真 Emby"
        action={
          <Btn variant="primary" size="sm" onClick={() => setEditing(emptyLib())}>
            <FolderPlus className="w-3.5 h-3.5" /> 新建媒体库
          </Btn>
        }
      >
        {libs.length === 0 ? (
          <div className="text-center py-8 text-sm text-zinc-500">尚未配置任何媒体库，点击右上角「新建媒体库」开始。</div>
        ) : (
          <div className="space-y-3">
            {libs.map((l) => (
              <div key={l.id} className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-3.5 flex flex-col lg:flex-row lg:items-center justify-between gap-3">
                <div className="space-y-1 min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold text-sm">{l.name}</span>
                    <Badge color={l.enabled ? 'green' : 'zinc'}>{l.enabled ? '启用' : '停用'}</Badge>
                    <Badge color="indigo">{l.organize_mode}</Badge>
                    <Badge color="sky">监控: {l.watch_mode}</Badge>
                    <Badge>预告片: {l.trailer_mode}</Badge>
                    {l.cleanup_junk && <Badge color="amber">自动清理垃圾文件</Badge>}
                  </div>
                  <div className="text-xs font-mono text-zinc-500 truncate">
                    源: {l.source_dir} → 目标: {l.target_dir || '(原地)'} {l.metadata_dir ? `| 元数据: ${l.metadata_dir}` : ''}
                  </div>
                  <div className="text-[11px] text-zinc-400 font-mono">模板: {l.naming_template}</div>
                </div>
                <div className="flex flex-wrap items-center gap-2 shrink-0">
                  <Btn size="sm" variant="primary" onClick={() => scanLib(l.id, false)}>
                    <Play className="w-3 h-3" /> 立即扫描
                  </Btn>
                  <Btn size="sm" onClick={() => scanLib(l.id, true)}>
                    <Sparkles className="w-3 h-3" /> Dry-Run
                  </Btn>
                  <Btn size="sm" onClick={() => setEditing(l)}>编辑</Btn>
                  <Btn size="sm" variant="ghost" onClick={() => delLib(l.id)}>
                    <Trash2 className="w-3.5 h-3.5 text-rose-500" />
                  </Btn>
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>

      {/* Edit Modal / Inline Form */}
      {editing && (
        <Card
          title={editing.id ? `编辑媒体库: ${editing.name}` : '新建媒体库'}
          action={
            <div className="flex gap-2">
              <Btn size="sm" onClick={() => setEditing(null)}>取消</Btn>
              <Btn size="sm" variant="primary" onClick={saveLib}>保存</Btn>
            </div>
          }
        >
          <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-3.5">
            <Field label="名称"><Input value={editing.name || ''} onChange={(e) => setEditing({ ...editing, name: e.target.value })} placeholder="例如: 影视入库" /></Field>
            <Field label="整理模式">
              <Select value={editing.organize_mode || 'hardlink'} onChange={(e) => setEditing({ ...editing, organize_mode: e.target.value })}>
                <option value="hardlink">hardlink (硬链接·保种推荐)</option>
                <option value="symlink">symlink (软链接)</option>
                <option value="move">move (移动)</option>
                <option value="copy">copy (复制)</option>
                <option value="inplace">inplace (原地补全元数据)</option>
                <option value="strm">strm (生成 .strm 指针)</option>
              </Select>
            </Field>
            <Field label="监控方式">
              <Select value={editing.watch_mode || 'poll'} onChange={(e) => setEditing({ ...editing, watch_mode: e.target.value })}>
                <option value="fsnotify">fsnotify (本地盘实时监控)</option>
                <option value="poll">poll (网盘/FUSE 稳定轮询)</option>
                <option value="off">off (仅手动/Webhook触发)</option>
              </Select>
            </Field>
            <Field label="源目录 (SourceDir)"><Input value={editing.source_dir || ''} onChange={(e) => setEditing({ ...editing, source_dir: e.target.value })} placeholder="/downloads/av" /></Field>
            <Field label="目标目录 (TargetDir)"><Input value={editing.target_dir || ''} onChange={(e) => setEditing({ ...editing, target_dir: e.target.value })} placeholder="/media/av" /></Field>
            <Field label="独立元数据目录 (可选)" hint="留空与视频同目录"><Input value={editing.metadata_dir || ''} onChange={(e) => setEditing({ ...editing, metadata_dir: e.target.value })} placeholder="可留空" /></Field>
            <Field label="命名模板" hint="{letter} 首字母 · {number} 番号 · {first_actor} · {title}">
              <Input value={editing.naming_template || ''} onChange={(e) => setEditing({ ...editing, naming_template: e.target.value })} placeholder="{letter}/{number}/{number}" />
            </Field>
            <Field label="预告片策略">
              <Select value={editing.trailer_mode || 'dynamic_strm'} onChange={(e) => setEditing({ ...editing, trailer_mode: e.target.value })}>
                <option value="dynamic_strm">dynamic_strm (动态签名直链·推荐)</option>
                <option value="static_strm">static_strm (静态官方直链)</option>
                <option value="download_mp4">download_mp4 (下载本地 MP4)</option>
                <option value="off">off (关闭预告片)</option>
              </Select>
            </Field>
            <Field label="数据源过滤 (可选)" hint="如 FANZA,MGS,JavBus"><Input value={editing.provider_filter || ''} onChange={(e) => setEditing({ ...editing, provider_filter: e.target.value })} placeholder="留空表示全部 MetaTube 源" /></Field>
            <Field label="最小视频体积 (MB)" hint=".strm 自动豁免"><Input type="number" value={editing.min_video_size_mb ?? 50} onChange={(e) => setEditing({ ...editing, min_video_size_mb: Number(e.target.value) })} /></Field>
            <Field label="排除目录 (逗号分隔)"><Input value={(editing.exclude_dirs || []).join(',')} onChange={(e) => setEditing({ ...editing, exclude_dirs: e.target.value.split(',').map((x) => x.trim()).filter(Boolean) })} placeholder="temp,sample" /></Field>
            <Field label="洗版白名单 (逗号分隔)"><Input value={(editing.wash_whitelist || []).join(',')} onChange={(e) => setEditing({ ...editing, wash_whitelist: e.target.value.split(',').map((x) => x.trim()).filter(Boolean) })} placeholder="*-4K*,re:珍藏" /></Field>
          </div>
          <div className="mt-4 flex flex-wrap gap-5 text-xs">
            <label className="flex items-center gap-2"><input type="checkbox" checked={editing.enabled ?? true} onChange={(e) => setEditing({ ...editing, enabled: e.target.checked })} /> 启用媒体库</label>
            <label className="flex items-center gap-2"><input type="checkbox" checked={editing.write_emby_backdrops ?? true} onChange={(e) => setEditing({ ...editing, write_emby_backdrops: e.target.checked })} /> 同时写入 Emby backdrop1..N.jpg</label>
            <label className="flex items-center gap-2"><input type="checkbox" checked={editing.cleanup_junk ?? false} onChange={(e) => setEditing({ ...editing, cleanup_junk: e.target.checked })} /> 清理源目录垃圾/广告文件至回收站 (默认关闭，仅跳过)</label>
            <label className="flex items-center gap-2">
              <input
                type="checkbox"
                checked={editing.wash_policy?.enabled ?? true}
                onChange={(e) => setEditing({ ...editing, wash_policy: { ...editing.wash_policy!, enabled: e.target.checked } })}
              /> 启用智能洗版判定
            </label>
            <label className="flex items-center gap-2">
              <input
                type="checkbox"
                checked={editing.wash_policy?.auto_apply ?? false}
                onChange={(e) => setEditing({ ...editing, wash_policy: { ...editing.wash_policy!, auto_apply: e.target.checked } })}
              /> 洗版自动归档旧版至同盘回收站
            </label>
            <label className="flex items-center gap-2">
              <input
                type="checkbox"
                checked={editing.wash_policy?.inherit_subtitles ?? true}
                onChange={(e) => setEditing({ ...editing, wash_policy: { ...editing.wash_policy!, inherit_subtitles: e.target.checked } })}
              /> 洗版时无损继承旧版外挂字幕
            </label>
          </div>
        </Card>
      )}

      {/* Online Psoriasis Cleaner & Number Parser Tester */}
      <Card
        title="文件名「牛皮癣」清洗与番号解析在线测试器"
        subtitle="输入任意带广告网址/分辨率/分段/字幕标记的文件名，实时验证防误伤解析效果（每行一个）"
        action={
          <Btn variant="primary" size="sm" onClick={runCleanerTest}>
            <Wand2 className="w-3.5 h-3.5" /> 立即测试
          </Btn>
        }
      >
        <textarea
          rows={4}
          value={testInput}
          onChange={(e) => setTestInput(e.target.value)}
          className="w-full rounded-lg border border-zinc-300 dark:border-zinc-700 bg-zinc-50 dark:bg-zinc-950 p-3 font-mono text-xs focus:border-indigo-500 focus:outline-none"
        />
        {testResults.length > 0 && (
          <div className="mt-3 overflow-x-auto">
            <table className="w-full text-xs text-left">
              <thead className="text-zinc-500 border-b border-zinc-200 dark:border-zinc-800">
                <tr>
                  <th className="py-2 pr-3">原始文件名</th>
                  <th className="py-2 pr-3">分类</th>
                  <th className="py-2 pr-3">清洗后</th>
                  <th className="py-2 pr-3">提取番号</th>
                  <th className="py-2">标签 (字幕/分辨率/分段/花絮)</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-100 dark:divide-zinc-800/70 font-mono">
                {testResults.map((r, i) => (
                  <tr key={i}>
                    <td className="py-2 pr-3 text-zinc-700 dark:text-zinc-300">{r.input}</td>
                    <td className="py-2 pr-3">
                      <Badge color={r.classification.keep ? 'green' : 'amber'}>{r.classification.kind}</Badge>
                    </td>
                    <td className="py-2 pr-3 text-zinc-500">{r.parsed.cleaned_name}</td>
                    <td className="py-2 pr-3 font-semibold text-indigo-600 dark:text-indigo-400">{r.parsed.number || '-'}</td>
                    <td className="py-2 space-x-1">
                      {r.parsed.has_chinese_sub && <Badge color="green">中字</Badge>}
                      {r.parsed.is_uncensored && <Badge color="amber">无码</Badge>}
                      {r.parsed.resolution && <Badge color="sky">{r.parsed.resolution}</Badge>}
                      {r.parsed.part_index > 0 && <Badge>CD{r.parsed.part_index}</Badge>}
                      {r.parsed.is_extra && <Badge color="indigo">花絮</Badge>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  )
}
