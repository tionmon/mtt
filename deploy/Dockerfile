# mtt Plus — Full Edition (Emby Enhanced Gateway + Local Organizer + Wash/Trash + Subtitles + Crop Studio + ffmpeg)
# Stage 1: Build embedded React WebUI (Full 8-page Plus UI)
FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder
ARG NPM_REGISTRY=https://registry.npmjs.org
WORKDIR /src/web
RUN npm install -g pnpm@9 --registry="${NPM_REGISTRY}"
COPY web/package.json web/pnpm-lock.yaml* ./
RUN pnpm install --registry="${NPM_REGISTRY}"
COPY web/ ./
RUN pnpm build

# Stage 2: Build static Go single binary (pure Go SQLite, CGO_ENABLED=0)
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web-builder /src/internal/server/dist ./internal/server/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/mtt ./cmd/mtt

# Stage 3: Minimal Alpine runtime (includes ffmpeg for HLS trailer download)
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata su-exec ffmpeg
COPY --from=go-builder /out/mtt /usr/local/bin/mtt
COPY deploy/entrypoint.sh /entrypoint.sh
RUN chmod +x /usr/local/bin/mtt /entrypoint.sh && sed -i 's/\r$//' /entrypoint.sh

ENV MTT_LISTEN=":9300" \
    MTT_DATA_DIR="/data" \
    TZ="Asia/Shanghai"

VOLUME ["/data"]
EXPOSE 9300

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/mtt", "healthcheck", "--url", "http://127.0.0.1:9300/healthz"]

ENTRYPOINT ["/entrypoint.sh"]
CMD ["serve"]
