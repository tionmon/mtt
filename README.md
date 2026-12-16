# mtt — MetaTube 零侵入外围伴侣服务

`mtt` 是围绕官方原版 [`metatube-server`](https://metatube-community.github.io/) 打造的轻量级外围编排与媒体库增强工具。**不修改原版 `metatube-server` 镜像本体**，仅通过其 OpenAPI 3.1.1 REST 接口通信，以单 Go 二进制 + 内嵌极简 React WebUI + SQLite WAL 交付。

## 核心能力

1. **文件名「牛皮癣」清洗与防误伤番号解析**
   - 内置常开清洗词库与正则（可在线测试与自定义），去除论坛网址、分辨率与干扰标签；保护 `T28`/`200GANA`/`1997`/`091` 等特殊前缀与 `H.264`/`xxch` 防误判；支持多段 `CD1..CD10` 主从协同与 `FC2 SP` 花絮自动入 `extras/`。
   - **垃圾文件处理开关（每库独立，默认关闭）**：默认仅跳过不碰目录；开启后将广告 `.url`/`.txt`/`.html` 等安全移入同盘回收站。
2. **高清三件套（封面 + 剧照画廊 + 动态签名预告片）**
   - **高清封面**：优先 `big_cover_url`，二进制魔数 + 像素门槛防 HTML 错误页/占位图。
   - **高清剧照画廊**：自动拉取 `preview_images` 并跨源补图（如主源无剧照自动从 `FANZA` 等补齐），SHA-256 去重写入 `extrafanart/` 与可选 Emby `backdrop1..N.jpg`。
   - **高清预告片**：默认生成带 HMAC 签名的动态 `.strm` 指向 `mtt` 本地流式接口，支持多源降级、30 分钟地区冷却、MP4 `Range` 拖动透传、HLS `.m3u8` 分片签名重写与空闲超时控制；亦支持静态 `.strm` 与下载本地 `.mp4`。
3. **6 种整理模式、智能洗版与同盘原子回收站**
   - 支持 `hardlink` / `symlink` / `move` / `copy` / `inplace` / `strm` 与独立元数据目录（预告片始终留在视频目录 `trailers/` 确保 Emby 识别）。
   - 区分内嵌/外挂字幕权重，低优版本刮削前零网络短路跳过；高优升级支持无损继承旧版外挂字幕，并把旧版原子移入同盘 `.mtt-trash/`（含硬链接 `nlink` 提醒与原路径/并存一键还原）。
4. **可视化裁剪工作室、仅重译、定向补全与三源字幕中心**
   - 实时拖动 `pos` 预览裁切、剧照一键设为海报、支持 `Ctrl+V` 粘贴/上传与 90°/180°/270° 旋转，重绘角标永远基于纯净原图不叠水印。
   - 独立「仅重新翻译（只写 NFO）」「定向补全（封面/剧照/预告片）」。
   - 三源字幕中心（本地目录 + GitHub 仓库 + 迅雷公开接口），自动统一转码 UTF-8、剔除乱码与非中文对白、支持 CD1/CD2 匹配。
5. **生态联动与可观测运维**
   - qBittorrent Webhook + 分类轮询（完成后打 `mtt-done` 标签）。
   - Emby / Jellyfin 防抖合并刷新（默认 15s）+ Webhook 接收 + 缺失演员头像自动补全。
   - 上游查重桥接接口 `GET /api/v1/bridge/check?number=SSIS-001`。
   - 多渠道通知（Telegram / 飞书 / 企微 / Bark / Webhook，独立逐条/批量汇总模式）。
   - 媒体库健康体检 + 一键修复、5 域缓存面板、每日 `VACUUM INTO` 自动备份、一键脱敏日志导出。

## 快速开始

### Docker Compose（与原版 metatube-server 零侵入联动）

```bash
cd deploy
cp compose.yaml docker-compose.yml
# 按需修改 METATUBE_TOKEN / PROXY_URL / DOWNLOADS_DIR / MEDIA_DIR
docker compose up -d
```

打开浏览器访问 `http://<你的IP>:9300` 完成首次管理员初始化。

### 本地单二进制开发与离线 Demo

```powershell
# 编译 WebUI 并交叉编译 Windows/Linux 二进制
.\scripts\build.ps1

# 启动内置 Mock MetaTube 的离线演示模式（零外部依赖）
.\mtt.exe serve --dev-mock-metatube --listen :9300
```

## 主要环境变量

| 变量 | 说明 | 默认值 |
| --- | --- | --- |
| `MTT_LISTEN` | 监听地址 | `:9300` |
| `MTT_DATA_DIR` | 数据库/缓存/密钥落盘目录 | `./data` |
| `MTT_SERVER_URL` | `metatube-server` 地址 | `http://127.0.0.1:8080` |
| `MTT_SERVER_TOKEN` | `metatube-server` Bearer Token | 空 |
| `MTT_PUBLIC_BASE_URL` | 动态预告片 `.strm` 指向的 `mtt` 外部可达地址 | `http://127.0.0.1:9300` |
| `MTT_ALLOWED_ROOTS` | 允许访问的路径白名单（逗号分隔，防越权遍历） | 空（不限） |
| `HTTP_PROXY` / `HTTPS_PROXY` | 外网代理（支持 `socks5://` / `http://`，内网与 Docker 服务名自动直连） | 空 |
| `PUID` / `PGID` / `UMASK` | 容器内运行权限（Docker 镜像） | `0` / `0` / `022` |
