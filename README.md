# mtt — MetaTube 零侵入外围伴侣与 Emby 增强后端

`mtt` 是围绕官方原版 [`metatube-server`](https://metatube-community.github.io/) 打造的零侵入增强服务。**不修改原版 `metatube-server` 镜像本体**，提供 **Lite** 与 **Plus** 两个发行版本（共享同一套 SQLite `/data` 配置与缓存，随时可无痛互切）：

- **Docker 镜像（多架构 `linux/amd64`, `linux/arm64`）**：
  - `ghcr.io/tionmon/mtt:plus`（或 `:latest`）— 完整版
  - `ghcr.io/tionmon/mtt:lite` — 超轻量纯 Emby 增强后端版

---

## 版本对比：Lite vs Plus

| 特性 | `mtt Lite`（纯 Emby 增强后端） | `mtt Plus`（全功能媒体库伴侣 + SYMEDIA 中继） |
| :--- | :---: | :---: |
| **定位** | 专职 Emby/Jellyfin 的 MetaTube 增强网关 | 增强网关 + SYMEDIA 扫库中继 + `.strm`/本地整理全套工作流 |
| **去牛皮癣 + CID 解码 + 富源排序 + 跨源补图 + SQLite 翻译缓存** | ✅ | ✅ |
| **1080p/720p 自适应 `.strm` 预告片高速流代理（含失效 `r18.com` 救活）** | ✅ | ✅ |
| **Emby Webhook 自动补高清剧照 + 防抖联动 Generate Trailers** | ✅ | ✅ |
| **SYMEDIA 兼容 `/emby/*` 扫库中继 + `{letter}/{number}/{number}` `.strm` 归档** | ❌ | ✅ |
| **本地目录整理 / 硬链接 / 洗版 / 回收站 / 三源字幕 / 封面手裁 / 健康体检** | ❌（编译期物理剔除，无需挂载媒体盘） | ✅ |
| **WebUI** | **默认省去（仅暴露 `:9300` 纯后端）**；需要时在 Compose 取消注释 `- "9301:9301"` 即开启极简 3 页管理端 | 默认随 `:9300` 提供完整控制台（进阶整理菜单可折叠） |
| **Docker 镜像体积** | **超轻量（无 `ffmpeg`，~33 MB）** | 标准全量版（含 `ffmpeg`，~213 MB） |

---

## 快速开始

### 1. `mtt Lite`（纯 Emby / Jellyfin 增强后端）

```bash
cd deploy
docker compose -f compose.lite.yaml up -d
```

- **默认状态（无 WebUI）**：仅映射 `9300:9300` 纯无头后端（访问 `http://<宿主机>:9300/` 仅返回 JSON 状态，不暴露管理界面）。
- **按需打开 WebUI**：编辑 `deploy/compose.lite.yaml`，取消注释端口映射并重启容器即可访问 `http://<宿主机>:9301`（极简 3 页：观测台 / 工具箱 / 系统设置）：
  ```yaml
  ports:
    - "9300:9300"
    - "9301:9301" # 取消注释即开启独立 Lite WebUI
  ```
- 如希望连容器内部 `:9301` 监听也彻底关闭，设置环境变量 `MTT_WEBUI_LISTEN=off`。
- **Emby 侧对接**：
  1. Emby MetaTube 插件的 `Server` 地址填写 `http://<mtt宿主机>:9300`。
  2. Emby `Webhooks` 通知新增 `library.new` 事件，目标地址填写 `http://<mtt宿主机>:9300/api/v1/webhooks/mediaserver?api_key=<你的API_KEY>`。

### 2. `mtt Plus`（SYMEDIA `.strm` 整理中继 / 本地整理全功能版）

```bash
cd deploy
docker compose -f compose.plus.yaml up -d
```

打开浏览器访问 `http://<宿主机>:9300` 完成首次管理员初始化。

#### SYMEDIA → `mtt Plus` → Emby Server（神医助手）联动模式
1. 将 SYMEDIA 的 `.strm` 输出目录设为**目录 A**（如 `/media/imtt-raw`），并在 `mtt Plus` 中新建媒体库（源目录 = 目录 A，目标目录 = **目录 B** `/media/imtt-organized`，整理模式 = `strm`，命名模板如 `{letter}/{number}/{number}`）。
2. 将 SYMEDIA 中的 Emby 通知地址指向 `mtt Plus`（`http://<mtt宿主机>:9300`）—— `mtt` 原生兼容 `/emby/Library/SelectableMediaFolders`、`/emby/Items`、`/emby/Items/{id}/Refresh` 与 `/emby/Library/Media/Updated`。
3. 每次 SYMEDIA 生成 `.strm` 并通知扫库时，`mtt` 精准整理到目录 B（保留目录 A 原样防 4 点校验误删预告片），自动落盘中译 NFO、封面、高清剧照与 1080p 动态预告片，再 15 秒防抖定向通知真 Emby 扫库并交由神医助手提取云盘真实音轨与码率。

---

## 本地构建与开发

```powershell
# 同时编译 Plus & Lite 的 WebUI 与 Windows/Linux 双版本二进制，并运行全部单元测试
.\scripts\build.ps1

# 启动 mtt Lite（默认无 WebUI，仅监听 :9300）
.\dist\mtt-lite-windows-amd64.exe serve --dev-mock-metatube --listen :9300

# 启动 mtt Lite 并通过独立端口开启可选 WebUI
.\dist\mtt-lite-windows-amd64.exe serve --dev-mock-metatube --listen :9300 --webui-listen :9301

# 启动 mtt Plus（完整版）
.\dist\mtt-plus-windows-amd64.exe serve --dev-mock-metatube --listen :9300
```

## 主要环境变量

| 变量 | 适用版本 | 说明 | 默认值 |
| :--- | :--- | :--- | :--- |
| `MTT_LISTEN` | Plus / Lite | 主服务端口（Lite 下为纯无头后端） | `:9300` |
| `MTT_WEBUI_LISTEN` | Lite | 可选独立 WebUI 监听地址（CLI 默认空关闭；Docker 内默认 `:9301` 靠映射端口暴露；设 `off` 彻底禁用） | CLI: 空 / Docker: `:9301` |
| `MTT_DATA_DIR` | Plus / Lite | SQLite 数据库、缓存与密钥目录（Plus/Lite 通用） | `./data` |
| `MTT_SERVER_URL` | Plus / Lite | 上游官方 `metatube-server` 地址 | `http://127.0.0.1:8080` |
| `MTT_SERVER_TOKEN` | Plus / Lite | 上游 `metatube-server` Bearer Token | 空 |
| `MTT_PUBLIC_BASE_URL` | Plus / Lite | 写入 Emby 预告片 `.strm` 的外部可达网关地址 | `http://127.0.0.1:9300` |
| `MTT_ALLOWED_ROOTS` | Plus | 允许访问的目录白名单（逗号分隔） | 空 |
| `HTTP_PROXY` / `HTTPS_PROXY` | Plus / Lite | 出站代理（支持 `socks5://` / `http://`，内网与 Docker 服务名自动直连） | 空 |
| `PUID` / `PGID` / `UMASK` | Plus / Lite | Docker 容器运行权限与默认文件掩码 | `0` / `0` / `022` |
