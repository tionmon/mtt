package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/gateway"
	mediaserver "github.com/mtt-project/mtt/internal/integration/media_server"
	"github.com/mtt-project/mtt/internal/liteserver"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/trailer"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Printf("mtt lite %s\n", liteserver.AppVersion)
			return
		case "healthcheck":
			runHealthcheck(os.Args[2:])
			return
		case "serve":
			runServe(os.Args[2:])
			return
		}
	}
	runServe(os.Args[1:])
}

func runHealthcheck(args []string) {
	fs := flag.NewFlagSet("healthcheck", flag.ExitOnError)
	target := fs.String("url", "http://127.0.0.1:9300/healthz", "healthz endpoint URL")
	_ = fs.Parse(args)

	hc := &http.Client{Timeout: 4 * time.Second}
	resp, err := hc.Get(*target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "healthcheck unexpected HTTP %d\n", resp.StatusCode)
		os.Exit(1)
	}
	os.Exit(0)
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", "", "path to optional bootstrap config.yaml")
	listen := fs.String("listen", "", "override gateway listen address (default :9300)")
	webuiListen := fs.String("webui-listen", "", "optional separate WebUI listen address (e.g. :9301; omit or 'off' to disable)")
	dataDir := fs.String("data-dir", "", "override data directory")
	devMock := fs.Bool("dev-mock-metatube", false, "start an embedded mock MetaTube server for local offline testing")
	_ = fs.Parse(args)

	boot, err := config.LoadBootstrap(*cfgPath)
	if err != nil {
		log.Fatalf("load bootstrap config: %v", err)
	}
	if strings.TrimSpace(*listen) != "" {
		boot.ListenAddr = strings.TrimSpace(*listen)
	}
	if strings.TrimSpace(*webuiListen) != "" {
		boot.WebUIListenAddr = strings.TrimSpace(*webuiListen)
	}
	if strings.TrimSpace(*dataDir) != "" {
		boot.DataDir = strings.TrimSpace(*dataDir)
	}

	if err := os.MkdirAll(boot.DataDir, 0o755); err != nil {
		log.Fatalf("create data dir %s: %v", boot.DataDir, err)
	}
	cacheDir := filepath.Join(boot.DataDir, "cache")
	backupDir := filepath.Join(boot.DataDir, "backups")
	localTmpDir := filepath.Join(boot.DataDir, "tmp")
	for _, d := range []string{cacheDir, backupDir, localTmpDir} {
		_ = os.MkdirAll(d, 0o755)
	}

	hmacSecret, err := config.EnsureHMACSecret(boot.DataDir)
	if err != nil {
		log.Fatalf("init HMAC secret: %v", err)
	}

	store, err := db.Open(filepath.Join(boot.DataDir, "mtt.db"), backupDir)
	if err != nil {
		log.Fatalf("open sqlite db: %v", err)
	}
	defer store.Close()

	var mockMT *metatube.MockServer
	if *devMock {
		mockMT = metatube.NewMockServer("mtt-dev-mock-token")
		defer mockMT.Close()
		boot.MetaTubeURL = mockMT.URL()
		boot.MetaTubeToken = "mtt-dev-mock-token"
		log.Printf("[mtt-lite] embedded mock metatube-server started at %s", mockMT.URL())
	}

	rt, err := store.LoadRuntimeSettings(boot)
	if err != nil {
		log.Printf("[mtt-lite] warn loading runtime settings, using defaults: %v", err)
		rt = config.DefaultRuntimeSettings(boot)
	}
	if *devMock {
		rt.MetaTubeURL = boot.MetaTubeURL
		rt.MetaTubeToken = boot.MetaTubeToken
	}

	var rtMu sync.RWMutex
	getRT := func() *config.RuntimeSettings {
		rtMu.RLock()
		defer rtMu.RUnlock()
		return rt
	}
	saveRT := func(next *config.RuntimeSettings) error {
		return store.SaveRuntimeSettings(next)
	}

	authMgr, err := gateway.NewAuthManager(store, boot, hmacSecret)
	if err != nil {
		log.Fatalf("init auth manager: %v", err)
	}

	// Minimal Emby-backend services ONLY (no organizer, watcher, washer, trash, subtitle, crop, audit, qb, notify)
	resilience := metatube.NewResilienceManager(cacheDir)
	mtClient := metatube.NewClient(rt.MetaTubeURL, rt.MetaTubeToken, rt.ProxyURL, store, resilience)
	trailerSvc := trailer.NewService(mtClient, hmacSecret, localTmpDir, rt)
	msSvc := mediaserver.NewService(mtClient, getRT, func(level, msg string) {
		store.AddEventLog("mediaserver", level, msg, nil)
	})

	srv := liteserver.New(liteserver.Deps{
		Bootstrap:   boot,
		Store:       store,
		Auth:        authMgr,
		MetaTube:    mtClient,
		Resilience:  resilience,
		Trailers:    trailerSvc,
		MediaServer: msSvc,
		SettingsMu:  &rtMu,
		Settings:    &rt,
		SaveRuntime: saveRT,
	})

	gwSrv := &http.Server{
		Addr:              boot.ListenAddr,
		Handler:           srv.GatewayHandler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	var webuiSrv *http.Server
	webuiEnabled := !config.IsWebUIDisabled(boot.WebUIListenAddr)
	if webuiEnabled {
		if strings.EqualFold(strings.TrimSpace(boot.WebUIListenAddr), strings.TrimSpace(boot.ListenAddr)) {
			log.Fatalf("MTT_WEBUI_LISTEN (%s) must differ from gateway MTT_LISTEN (%s)", boot.WebUIListenAddr, boot.ListenAddr)
		}
		webuiSrv = &http.Server{
			Addr:              boot.WebUIListenAddr,
			Handler:           srv.WebUIHandler(),
			ReadHeaderTimeout: 15 * time.Second,
		}
	}

	// Periodic maintenance goroutine: VACUUM INTO backup + prune old event logs (prevents unbounded DB growth)
	maintCtx, maintCancel := context.WithCancel(context.Background())
	go func() {
		ticker := time.NewTicker(12 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-maintCtx.Done():
				return
			case <-ticker.C:
				if p, err := store.BackupNow("daily", getRT().BackupRetentionCount); err == nil {
					store.AddEventLog("db", "info", "scheduled backup created: "+filepath.Base(p), nil)
				}
				if pruned, err := store.PruneEventLogs(5000); err == nil && pruned > 0 {
					store.AddEventLog("db", "info", fmt.Sprintf("pruned %d old event log rows", pruned), nil)
				}
			}
		}
	}()

	// Graceful shutdown for both gateway and optional WebUI servers
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		log.Printf("[mtt-lite] received %v, shutting down...", sig)
		maintCancel()
		msSvc.Stop()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if webuiSrv != nil {
			_ = webuiSrv.Shutdown(ctx)
		}
		_ = gwSrv.Shutdown(ctx)
	}()

	if webuiSrv != nil {
		go func() {
			log.Printf("[mtt-lite] optional WebUI listening on %s (expose this port in Docker/firewall to access)", boot.WebUIListenAddr)
			if err := webuiSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("[mtt-lite] webui server error: %v", err)
			}
		}()
	} else {
		log.Printf("[mtt-lite] WebUI disabled (set MTT_WEBUI_LISTEN=:9301 to enable on a separate port)")
	}

	log.Printf("[mtt-lite] v%s gateway listening on %s (data=%s, metatube=%s)", liteserver.AppVersion, boot.ListenAddr, boot.DataDir, rt.MetaTubeURL)
	store.AddEventLog("system", "info", fmt.Sprintf("mtt-lite v%s started on %s (webui=%v)", liteserver.AppVersion, boot.ListenAddr, webuiEnabled), nil)
	if err := gwSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("gateway server error: %v", err)
	}
	log.Printf("[mtt-lite] shutdown complete")
}
