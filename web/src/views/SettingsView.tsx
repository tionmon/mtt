import { useEffect, useState } from 'react'
import { Copy, Film, KeyRound, Plus, Save, Send, TestTube2, Trash2, Users } from 'lucide-react'
import { api, NotifyChannel, RuntimeSettings } from '../api'
import { Badge, Btn, Card, Field, Input, Select } from '../components/UI'

type Tab = 'core' | 'translate' | 'assets' | 'cleaner' | 'subtitles' | 'integrations' | 'notify' | 'security'

export function SettingsView({
  apiKey,
  onAPIKeyChange,
  onToast,
}: {
  apiKey: string
  onAPIKeyChange: (k: string) => void
  onToast: (msg: string) => void
}) {
  // Settings state is strictly local & never overwritten by SSE events!
  const [cfg, setCfg] = useState<RuntimeSettings | null>(null)
  const [tab, setTab] = useState<Tab>('core')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    api<RuntimeSettings>('/api/v1/settings')
      .then(setCfg)
      .catch((e) => onToast('加载设置失败: ' + e.message))
  }, [])

  const save = async () => {
    if (!cfg) return
    setSaving(true)
    try {
      const updated = await api<RuntimeSettings>('/api/v1/settings', { method: 'PUT', body: JSON.stringify(cfg) })
      setCfg(updated)
      onToast('系统设置已保存并热生效（无需重启）')
    } catch (e: any) {
      onToast('保存失败: ' + e.message)
    } finally {
      setSaving(false)
    }
  }

  const testMT = async () => {
    if (!cfg) return
    try {
      const res = await api('/api/v1/settings/test-metatube', {
        method: 'POST',
        body: JSON.stringify({ url: cfg.metatube_url, token: cfg.metatube_token, proxy_url: cfg.proxy_url }),
      })
      onToast(`MetaTube 连接成功！版本 ${res.info?.version} · 延迟 ${res.info?.latency_ms}ms`)
    } catch (e: any) {
      onToast('MetaTube 连接失败: ' + e.message)
    }
  }

  const testMS = async () => {
    try {
      const res = await api('/api/v1/settings/test-mediaserver', { method: 'POST' })
      onToast(`媒体服务器连接成功: ${res.info?.ServerName} (${res.info?.Version})`)
    } catch (e: any) {
      onToast('连接失败: ' + e.message)
    }
  }

  const testQB = async () => {
    try {
      const res = await api('/api/v1/settings/test-qb', { method: 'POST' })
      onToast(`qBittorrent 连接成功: ${res.version}`)
    } catch (e: any) {
      onToast('连接失败: ' + e.message)
    }
  }

  const syncActors = async () => {
    try {
      const res = await api('/api/v1/mediaserver/actors/backfill?limit=50', { method: 'POST' })
      onToast(`演员头像补全完成：检查 ${res.checked} · 补全 ${res.updated} · 跳过 ${res.skipped}`)
    } catch (e: any) {
      onToast('补全失败: ' + e.message)
    }
  }

  const enrichStills = async () => {
    try {
      onToast('正在并发扫描 Emby 缺剧照影片并注入高清剧照...')
      const res = await api('/api/v1/mediaserver/enrich', { method: 'POST', body: JSON.stringify({ max_stills: 8, limit: 100, force: false }) })
      onToast(`Emby 剧照注入完成：检查 ${res.checked} 部 · 补全 ${res.enriched} 部 (共上传 ${res.stills_uploaded} 张剧照)`)
    } catch (e: any) {
      onToast('补全剧照失败: ' + e.message)
    }
  }

  const generateTrailers = async () => {
    try {
      const res = await api('/api/v1/mediaserver/trailers/generate', { method: 'POST' })
      onToast(res.triggered ? '已触发 Emby Generate Trailers 并自动扫库！' : '未找到 Generate Trailers 计划任务')
    } catch (e: any) {
      onToast('触发预告片任务失败: ' + e.message)
    }
  }

  const rotateKey = async () => {
    if (!confirm('轮换 API Key 后，原有 qB/Emby Webhook 与外部桥接调用需更新密钥，确认？')) return
    try {
      const res = await api('/api/v1/auth/rotate-key', { method: 'POST' })
      onAPIKeyChange(res.api_key)
      onToast('API Key 已轮换')
    } catch (e: any) {
      onToast('轮换失败: ' + e.message)
    }
  }

  if (!cfg) return <div className="text-sm text-zinc-500 py-10 text-center">加载配置中...</div>

  const tabs: { id: Tab; label: string }[] = [
    { id: 'core', label: 'MetaTube & 代理' },
    { id: 'translate', label: '双引擎翻译' },
    { id: 'assets', label: '三件套 & 角标' },
    { id: 'cleaner', label: '牛皮癣词库' },
    { id: 'subtitles', label: '三源字幕' },
    { id: 'integrations', label: 'Emby & qB' },
    { id: 'notify', label: '通知推送' },
    { id: 'security', label: 'API Key & 安全' },
  ]

  return (
    <Card
      title="系统设置"
      subtitle="配置项落盘至 SQLite，保存后立即热更新生效"
      action={
        <Btn variant="primary" size="sm" disabled={saving} onClick={save}>
          <Save className="w-3.5 h-3.5" /> 保存设置
        </Btn>
      }
    >
      <div className="flex flex-wrap gap-1.5 pb-4 mb-4 border-b border-zinc-200 dark:border-zinc-800">
        {tabs.map((t) => (
          <button
            key={t.id}
            onClick={() => setTab(t.id)}
            className={`px-3 py-1.5 rounded-lg text-xs font-medium transition ${
              tab === t.id
                ? 'bg-indigo-600 text-white'
                : 'bg-zinc-100 dark:bg-zinc-800 text-zinc-600 dark:text-zinc-400 hover:bg-zinc-200 dark:hover:bg-zinc-700'
            }`}
          >
            {t.label}
          </button>
        ))}
      </div>

      {tab === 'core' && (
        <div className="space-y-4">
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <Field label="MetaTube Server 地址"><Input value={cfg.metatube_url} onChange={(e) => setCfg({ ...cfg, metatube_url: e.target.value })} placeholder="http://metatube:8080" /></Field>
            <Field label="MetaTube Bearer Token"><Input type="password" value={cfg.metatube_token} onChange={(e) => setCfg({ ...cfg, metatube_token: e.target.value })} placeholder="留空表示无 Token" /></Field>
            <Field label="外网代理地址 (SOCKS5 / HTTP)" hint="内网与 Docker 服务名自动直连绕过"><Input value={cfg.proxy_url} onChange={(e) => setCfg({ ...cfg, proxy_url: e.target.value })} placeholder="socks5://192.168.1.16:7890" /></Field>
            <Field label="mtt 对外访问地址 (用于动态预告片 .strm)" hint="Emby 容器能访问到的地址"><Input value={cfg.public_base_url} onChange={(e) => setCfg({ ...cfg, public_base_url: e.target.value })} placeholder="http://192.168.1.164:9300" /></Field>
            <Field label="并发工作协程数 (Workers)"><Input type="number" min={1} max={16} value={cfg.worker_count} onChange={(e) => setCfg({ ...cfg, worker_count: Number(e.target.value) })} /></Field>
            <Field label="回收站保留天数 / 数据库备份保留份数">
              <div className="grid grid-cols-2 gap-2">
                <Input type="number" value={cfg.trash_retention_days} onChange={(e) => setCfg({ ...cfg, trash_retention_days: Number(e.target.value) })} />
                <Input type="number" value={cfg.backup_retention_count} onChange={(e) => setCfg({ ...cfg, backup_retention_count: Number(e.target.value) })} />
              </div>
            </Field>
          </div>
          <Btn size="sm" onClick={testMT}><TestTube2 className="w-3.5 h-3.5" /> 测试 MetaTube 连通性</Btn>
        </div>
      )}

      {tab === 'translate' && (
        <div className="space-y-4">
          <div className="flex flex-wrap gap-5 text-xs">
            <label className="flex items-center gap-2"><input type="checkbox" checked={cfg.translate_enabled} onChange={(e) => setCfg({ ...cfg, translate_enabled: e.target.checked })} /> 启用刮削后并发翻译（命中缓存不消耗额度）</label>
            <label className="flex items-center gap-2"><input type="checkbox" checked={cfg.translate_title} onChange={(e) => setCfg({ ...cfg, translate_title: e.target.checked })} /> 翻译标题</label>
            <label className="flex items-center gap-2"><input type="checkbox" checked={cfg.translate_summary} onChange={(e) => setCfg({ ...cfg, translate_summary: e.target.checked })} /> 翻译简介</label>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
            <Field label="目标语言"><Input value={cfg.translate_target_lang} onChange={(e) => setCfg({ ...cfg, translate_target_lang: e.target.value })} placeholder="zh-CN" /></Field>
            <Field label="主翻译引擎">
              <Select value={cfg.translate_primary_engine} onChange={(e) => setCfg({ ...cfg, translate_primary_engine: e.target.value })}>
                <option value="googlefree">googlefree (经 MetaTube 免费)</option>
                <option value="openai">openai (OpenAI / DeepSeek / 兼容 API)</option>
                <option value="deepl">deepl (经 MetaTube)</option>
                <option value="google">google (官方 Key)</option>
                <option value="baidu">baidu (经 MetaTube)</option>
              </Select>
            </Field>
            <Field label="备用降级引擎">
              <Select value={cfg.translate_fallback_engine} onChange={(e) => setCfg({ ...cfg, translate_fallback_engine: e.target.value })}>
                <option value="">不降级</option>
                <option value="googlefree">googlefree</option>
                <option value="openai">openai</option>
                <option value="deepl">deepl</option>
              </Select>
            </Field>
            <Field label="OpenAI 兼容 Base URL"><Input value={cfg.translate_openai_url} onChange={(e) => setCfg({ ...cfg, translate_openai_url: e.target.value })} placeholder="https://api.openai.com/v1" /></Field>
            <Field label="OpenAI API Key"><Input type="password" value={cfg.translate_openai_key} onChange={(e) => setCfg({ ...cfg, translate_openai_key: e.target.value })} /></Field>
            <Field label="模型名 (自动剥离 thinking 标签)"><Input value={cfg.translate_openai_model} onChange={(e) => setCfg({ ...cfg, translate_openai_model: e.target.value })} placeholder="gpt-4o-mini / deepseek-chat" /></Field>
          </div>
        </div>
      )}

      {tab === 'assets' && (
        <div className="space-y-4">
          <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
            <Field label="单部最大保存剧照张数"><Input type="number" value={cfg.max_stills_count} onChange={(e) => setCfg({ ...cfg, max_stills_count: Number(e.target.value) })} /></Field>
            <Field label="预告片空闲超时 (秒)"><Input type="number" value={cfg.trailer_idle_timeout_sec} onChange={(e) => setCfg({ ...cfg, trailer_idle_timeout_sec: Number(e.target.value) })} /></Field>
            <Field label="地区不可达源冷却 (分钟)"><Input type="number" value={cfg.trailer_cooldown_minutes} onChange={(e) => setCfg({ ...cfg, trailer_cooldown_minutes: Number(e.target.value) })} /></Field>
            <Field label="自定义字幕角标 URL / 内置名" hint="默认 zimu.png"><Input value={cfg.badge_url} onChange={(e) => setCfg({ ...cfg, badge_url: e.target.value })} placeholder="zimu.png" /></Field>
          </div>
          <div className="flex flex-wrap gap-5 text-xs">
            <label className="flex items-center gap-2"><input type="checkbox" checked={cfg.badge_enabled} onChange={(e) => setCfg({ ...cfg, badge_enabled: e.target.checked })} /> 中文字幕作品自动绘制角标</label>
            <label className="flex items-center gap-2"><input type="checkbox" checked={cfg.trailer_proxy_mode} onChange={(e) => setCfg({ ...cfg, trailer_proxy_mode: e.target.checked })} /> 动态预告片走 mtt 流式代理 (支持 Range 拖动 & HLS 重写；关闭为 302 直连)</label>
            <label className="flex items-center gap-2"><input type="checkbox" checked={cfg.preview_sheet_enabled} onChange={(e) => setCfg({ ...cfg, preview_sheet_enabled: e.target.checked })} /> 启用 WebUI 三源预览大图 (javfree/projectjav/javstore，默认关闭)</label>
          </div>
        </div>
      )}

      {tab === 'cleaner' && (
        <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          <Field label="牛皮癣清洗词表 (每行一条)">
            <textarea
              rows={8}
              value={(cfg.cleaner_words || []).join('\n')}
              onChange={(e) => setCfg({ ...cfg, cleaner_words: e.target.value.split('\n').map((x) => x.trim()).filter(Boolean) })}
              className="w-full rounded-lg border border-zinc-300 dark:border-zinc-700 bg-zinc-50 dark:bg-zinc-950 p-2.5 font-mono text-xs"
            />
          </Field>
          <Field label="牛皮癣正则规则 (每行一条)">
            <textarea
              rows={8}
              value={(cfg.cleaner_regexes || []).join('\n')}
              onChange={(e) => setCfg({ ...cfg, cleaner_regexes: e.target.value.split('\n').map((x) => x.trim()).filter(Boolean) })}
              className="w-full rounded-lg border border-zinc-300 dark:border-zinc-700 bg-zinc-50 dark:bg-zinc-950 p-2.5 font-mono text-xs"
            />
          </Field>
        </div>
      )}

      {tab === 'subtitles' && (
        <div className="space-y-4">
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <Field label="本地字幕库目录 (每行一个)">
              <textarea
                rows={4}
                value={(cfg.subtitle_local_dirs || []).join('\n')}
                onChange={(e) => setCfg({ ...cfg, subtitle_local_dirs: e.target.value.split('\n').map((x) => x.trim()).filter(Boolean) })}
                className="w-full rounded-lg border border-zinc-300 dark:border-zinc-700 bg-zinc-50 dark:bg-zinc-950 p-2.5 font-mono text-xs"
                placeholder="/subtitles/chs"
              />
            </Field>
            <Field label="GitHub 字幕仓库 (owner/repo 或 owner/repo@branch，每行一个)">
              <textarea
                rows={4}
                value={(cfg.subtitle_github_repos || []).join('\n')}
                onChange={(e) => setCfg({ ...cfg, subtitle_github_repos: e.target.value.split('\n').map((x) => x.trim()).filter(Boolean) })}
                className="w-full rounded-lg border border-zinc-300 dark:border-zinc-700 bg-zinc-50 dark:bg-zinc-950 p-2.5 font-mono text-xs"
                placeholder="owner/jav-subtitles@main"
              />
            </Field>
            <Field label="GitHub Token (可选，提升 API 限额至 5000/h)"><Input type="password" value={cfg.subtitle_github_token} onChange={(e) => setCfg({ ...cfg, subtitle_github_token: e.target.value })} /></Field>
          </div>
          <label className="flex items-center gap-2 text-xs">
            <input type="checkbox" checked={cfg.subtitle_xunlei_enabled} onChange={(e) => setCfg({ ...cfg, subtitle_xunlei_enabled: e.target.checked })} /> 启用迅雷官方公开字幕 API 在线检索
          </label>
        </div>
      )}

      {tab === 'integrations' && (
        <div className="space-y-5">
          <div className="space-y-3">
            <div className="flex items-center justify-between">
              <h4 className="text-sm font-semibold">Emby / Jellyfin 联动</h4>
              <div className="flex flex-wrap gap-2">
                <Btn size="sm" onClick={testMS}><TestTube2 className="w-3.5 h-3.5" /> 测试连接</Btn>
                <Btn size="sm" variant="primary" onClick={enrichStills}>补全 Emby 剧照</Btn>
                <Btn size="sm" onClick={generateTrailers}><Film className="w-3.5 h-3.5" /> 生成预告片 + 扫库</Btn>
                <Btn size="sm" onClick={syncActors}><Users className="w-3.5 h-3.5" /> 补全缺失演员头像</Btn>
              </div>
            </div>
            <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-4 gap-3">
              <Field label="服务器类型">
                <Select value={cfg.media_server_type} onChange={(e) => setCfg({ ...cfg, media_server_type: e.target.value })}>
                  <option value="none">关闭</option>
                  <option value="emby">Emby</option>
                  <option value="jellyfin">Jellyfin</option>
                </Select>
              </Field>
              <Field label="地址"><Input value={cfg.media_server_url} onChange={(e) => setCfg({ ...cfg, media_server_url: e.target.value })} placeholder="http://192.168.1.164:8096" /></Field>
              <Field label="API Key"><Input type="password" value={cfg.media_server_api_key} onChange={(e) => setCfg({ ...cfg, media_server_api_key: e.target.value })} /></Field>
              <Field label="防抖合并刷新窗口 (秒)"><Input type="number" value={cfg.media_server_debounce_sec} onChange={(e) => setCfg({ ...cfg, media_server_debounce_sec: Number(e.target.value) })} /></Field>
            </div>
            <label className="flex items-center gap-2 text-xs">
              <input type="checkbox" checked={cfg.media_server_auto_actor_sync} onChange={(e) => setCfg({ ...cfg, media_server_auto_actor_sync: e.target.checked })} /> 收到 Emby/Jellyfin library.new Webhook 时自动补全缺失演员头像
            </label>
            <div className="rounded-lg border border-zinc-200 dark:border-zinc-800 bg-zinc-50 dark:bg-zinc-950 p-3 flex items-center justify-between gap-2 text-xs">
              <div className="min-w-0">
                <div className="text-zinc-500 mb-0.5">Emby Webhook 回调地址（事件选 library.new，自动补剧照 + 生成预告片）：</div>
                <div className="font-mono truncate text-zinc-800 dark:text-zinc-200">
                  {`${(cfg.public_base_url || window.location.origin).replace(/\/$/, '')}/api/v1/webhooks/mediaserver?api_key=${apiKey || '<API_KEY>'}`}
                </div>
              </div>
              <Btn
                size="sm"
                onClick={() => {
                  const u = `${(cfg.public_base_url || window.location.origin).replace(/\/$/, '')}/api/v1/webhooks/mediaserver?api_key=${apiKey || ''}`
                  navigator.clipboard?.writeText(u)
                  onToast('Webhook 地址已复制')
                }}
              >
                <Copy className="w-3.5 h-3.5" /> 复制
              </Btn>
            </div>
          </div>

          <div className="pt-4 border-t border-zinc-200 dark:border-zinc-800 space-y-3">
            <div className="flex items-center justify-between">
              <h4 className="text-sm font-semibold">qBittorrent 下载联动</h4>
              <Btn size="sm" onClick={testQB}><TestTube2 className="w-3.5 h-3.5" /> 测试 qB 连接</Btn>
            </div>
            <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
              <Field label="qB WebUI 地址"><Input value={cfg.qb_url} onChange={(e) => setCfg({ ...cfg, qb_url: e.target.value })} placeholder="http://192.168.1.164:8085" /></Field>
              <Field label="用户名"><Input value={cfg.qb_username} onChange={(e) => setCfg({ ...cfg, qb_username: e.target.value })} /></Field>
              <Field label="密码"><Input type="password" value={cfg.qb_password} onChange={(e) => setCfg({ ...cfg, qb_password: e.target.value })} /></Field>
              <Field label="监听分类 (Category)"><Input value={cfg.qb_category} onChange={(e) => setCfg({ ...cfg, qb_category: e.target.value })} placeholder="av" /></Field>
              <Field label="完成后自动打标 (Tag)"><Input value={cfg.qb_done_tag} onChange={(e) => setCfg({ ...cfg, qb_done_tag: e.target.value })} placeholder="mtt-done" /></Field>
              <Field label="轮询间隔 (秒)"><Input type="number" value={cfg.qb_poll_interval_sec} onChange={(e) => setCfg({ ...cfg, qb_poll_interval_sec: Number(e.target.value) })} /></Field>
            </div>
          </div>
        </div>
      )}

      {tab === 'notify' && (
        <div className="space-y-3">
          <div className="flex justify-between items-center">
            <span className="text-xs text-zinc-500">支持 Telegram / 飞书 / 企业微信 / Bark / 通用 Webhook，每个渠道独立切换逐条或批量汇总推送</span>
            <Btn
              size="sm"
              onClick={() => {
                const next: NotifyChannel = {
                  id: `ch_${Date.now()}`,
                  name: '新通知渠道',
                  type: 'telegram',
                  enabled: true,
                  batch_mode: false,
                  endpoint: '',
                  token: '',
                  chat_id: '',
                  send_poster: false,
                }
                setCfg({ ...cfg, notify_channels: [...(cfg.notify_channels || []), next] })
              }}
            >
              <Plus className="w-3.5 h-3.5" /> 添加渠道
            </Btn>
          </div>
          {(cfg.notify_channels || []).map((ch, idx) => (
            <div key={ch.id || idx} className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-3 space-y-2.5">
              <div className="grid grid-cols-1 md:grid-cols-4 gap-2.5">
                <Input value={ch.name} onChange={(e) => updateCh(cfg, setCfg, idx, { name: e.target.value })} placeholder="名称" />
                <Select value={ch.type} onChange={(e) => updateCh(cfg, setCfg, idx, { type: e.target.value })}>
                  <option value="telegram">Telegram</option>
                  <option value="feishu">飞书机器人</option>
                  <option value="wecom">企业微信</option>
                  <option value="bark">Bark</option>
                  <option value="webhook">通用 Webhook</option>
                </Select>
                <Input value={ch.endpoint} onChange={(e) => updateCh(cfg, setCfg, idx, { endpoint: e.target.value })} placeholder="Webhook / Bark / API 地址" />
                <Input value={ch.type === 'telegram' ? ch.chat_id : ch.token} onChange={(e) => updateCh(cfg, setCfg, idx, ch.type === 'telegram' ? { chat_id: e.target.value } : { token: e.target.value })} placeholder={ch.type === 'telegram' ? 'Chat ID' : 'Token (可选)'} />
              </div>
              {ch.type === 'telegram' && (
                <Input type="password" value={ch.token} onChange={(e) => updateCh(cfg, setCfg, idx, { token: e.target.value })} placeholder="Telegram Bot Token" />
              )}
              <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                <div className="flex gap-4">
                  <label className="flex items-center gap-1.5"><input type="checkbox" checked={ch.enabled} onChange={(e) => updateCh(cfg, setCfg, idx, { enabled: e.target.checked })} /> 启用</label>
                  <label className="flex items-center gap-1.5"><input type="checkbox" checked={ch.batch_mode} onChange={(e) => updateCh(cfg, setCfg, idx, { batch_mode: e.target.checked })} /> 批量汇总模式 (20s 防刷屏)</label>
                </div>
                <div className="flex gap-2">
                  <Btn
                    size="sm"
                    onClick={async () => {
                      try {
                        await api('/api/v1/settings/test-notify', { method: 'POST', body: JSON.stringify(ch) })
                        onToast(`测试消息已发送至 ${ch.name}`)
                      } catch (e: any) {
                        onToast('发送失败: ' + e.message)
                      }
                    }}
                  >
                    <Send className="w-3 h-3" /> 测试
                  </Btn>
                  <Btn size="sm" variant="ghost" onClick={() => setCfg({ ...cfg, notify_channels: cfg.notify_channels.filter((_, i) => i !== idx) })}>
                    <Trash2 className="w-3.5 h-3.5 text-rose-500" />
                  </Btn>
                </div>
              </div>
            </div>
          ))}
        </div>
      )}

      {tab === 'security' && (
        <div className="space-y-4">
          <div className="rounded-lg border border-zinc-200 dark:border-zinc-800 p-4 space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-sm font-semibold flex items-center gap-2"><KeyRound className="w-4 h-4 text-indigo-500" /> 自动化 API Key</span>
              <Btn size="sm" onClick={rotateKey}>轮换密钥</Btn>
            </div>
            <p className="text-xs text-zinc-500">用于 qBittorrent / Emby Webhook 回调与上游查重桥接接口 (`GET /api/v1/bridge/check?number=SSIS-001`)。</p>
            <div className="flex items-center gap-2 font-mono text-xs bg-zinc-100 dark:bg-zinc-900 px-3 py-2 rounded-lg">
              <span className="break-all">{apiKey || '(未启用鉴权或暂无 Key)'}</span>
              {apiKey && <Badge color="green">Header: X-API-Key</Badge>}
            </div>
          </div>
        </div>
      )}
    </Card>
  )
}

function updateCh(
  cfg: RuntimeSettings,
  setCfg: (v: RuntimeSettings) => void,
  idx: number,
  patch: Partial<NotifyChannel>
) {
  const next = cfg.notify_channels.map((c, i) => (i === idx ? { ...c, ...patch } : c))
  setCfg({ ...cfg, notify_channels: next })
}
