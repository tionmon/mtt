export interface AuthStatus {
  needs_setup: boolean
  authenticated: boolean
  username: string
  auth_disabled: boolean
  edition?: 'plus' | 'lite'
  version: string
  gateway_addr?: string
  webui_addr?: string
  api_key?: string
}

export interface WashPolicy {
  enabled: boolean
  auto_apply: boolean
  inherit_subtitles: boolean
  keep_versions: number
  weight_uncensored: number
  weight_embedded_sub: number
  weight_external_sub: number
  weight_4k: number
  weight_1080p: number
  weight_720p: number
  trash_dir_override: string
}

export interface Library {
  id: number
  name: string
  source_dir: string
  target_dir: string
  metadata_dir: string
  organize_mode: string
  watch_mode: string
  poll_interval_sec: number
  naming_template: string
  min_video_size_mb: number
  trailer_mode: string
  write_emby_backdrops: boolean
  provider_filter: string
  cleanup_junk: boolean
  exclude_dirs: string[]
  wash_whitelist: string[]
  wash_policy: WashPolicy
  enabled: boolean
}

export interface TaskItem {
  id: number
  library_id: number
  media_item_id: number
  task_type: string
  status: string
  parsed_number: string
  manual_number: string
  override_url: string
  source_path: string
  target_path: string
  dry_run: boolean
  plan_diff_json: string
  log_text: string
  error_msg: string
  created_at: string
  finished_at: string
}

export interface MediaItem {
  id: number
  library_id: number
  parsed_number: string
  manual_number: string
  number_norm: string
  provider: string
  provider_id: string
  title: string
  original_title: string
  translated_title: string
  summary: string
  original_summary: string
  maker: string
  series: string
  label: string
  director: string
  release_date: string
  runtime: number
  score: number
  actors: string[]
  genres: string[]
  video_path: string
  nfo_path: string
  poster_path: string
  fanart_path: string
  thumb_path: string
  trailer_path: string
  part_index: number
  resolution: string
  sub_kind: string
  is_uncensored: boolean
  file_size: number
  still_count: number
  has_trailer: boolean
  crop_pos: number
  quality_score: number
  updated_at: string
}

export interface StillItem {
  index: number
  kind: 'local' | 'remote'
  name: string
  local_url?: string
  remote_url?: string
}

export interface TrashRecord {
  id: number
  media_item_id: number
  number_norm: string
  original_path: string
  trash_path: string
  hardlink_count: number
  reason: string
  expire_at: string
  restored: boolean
  created_at: string
}

export interface SubtitleCandidate {
  id?: number
  source_type: string
  source_name: string
  number_norm: string
  part_index: number
  lang: string
  format: string
  path_or_url: string
  score: number
}

export interface AuditIssue {
  id: number
  media_item_id: number
  issue_type: string
  severity: string
  target_path: string
  detail_json: string
  status: string
  detected_at: string
}

export interface NotifyChannel {
  id: string
  name: string
  type: string
  enabled: boolean
  batch_mode: boolean
  endpoint: string
  token: string
  chat_id: string
  send_poster: boolean
}

export interface RuntimeSettings {
  metatube_url: string
  metatube_token: string
  proxy_url: string
  public_base_url: string
  worker_count: number
  translate_enabled: boolean
  translate_title: boolean
  translate_summary: boolean
  translate_target_lang: string
  translate_primary_engine: string
  translate_fallback_engine: string
  translate_timeout_sec: number
  translate_openai_url: string
  translate_openai_key: string
  translate_openai_model: string
  translate_openai_prompt: string
  translate_deepl_key: string
  translate_deepl_url: string
  translate_google_key: string
  translate_baidu_app_id: string
  translate_baidu_app_key: string
  badge_enabled: boolean
  badge_url: string
  image_min_long_edge: number
  image_min_short_edge: number
  max_stills_count: number
  trailer_proxy_mode: boolean
  trailer_idle_timeout_sec: number
  trailer_cooldown_minutes: number
  trailer_quality_order: string[]
  preview_sheet_enabled: boolean
  subtitle_local_dirs: string[]
  subtitle_github_repos: string[]
  subtitle_github_token: string
  subtitle_xunlei_enabled: boolean
  subtitle_auto_backfill: boolean
  trash_retention_days: number
  backup_retention_count: number
  cleaner_words: string[]
  cleaner_regexes: string[]
  junk_extensions: string[]
  junk_keywords: string[]
  genre_substitutions: Record<string, string>
  media_server_type: string
  media_server_url: string
  media_server_api_key: string
  media_server_debounce_sec: number
  media_server_auto_actor_sync: boolean
  qb_url: string
  qb_username: string
  qb_password: string
  qb_category: string
  qb_done_tag: string
  qb_poll_interval_sec: number
  notify_channels: NotifyChannel[]
}

export async function api<T = any>(path: string, init?: RequestInit): Promise<T> {
  const headers: Record<string, string> = { ...(init?.headers as Record<string, string>) }
  if (init?.body && !(init.body instanceof FormData) && !headers['Content-Type']) {
    headers['Content-Type'] = 'application/json'
  }
  const resp = await fetch(path, { credentials: 'include', ...init, headers })
  const ct = resp.headers.get('content-type') || ''
  if (!resp.ok) {
    let msg = `HTTP ${resp.status}`
    if (ct.includes('application/json')) {
      const errData = await resp.json().catch(() => ({}))
      if (errData.error) msg = errData.error
    } else {
      const txt = await resp.text().catch(() => '')
      if (txt) msg = txt.slice(0, 200)
    }
    throw new Error(msg)
  }
  if (ct.includes('application/json')) {
    return resp.json()
  }
  return (await resp.text()) as unknown as T
}

export function fmtBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let v = bytes
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`
}
