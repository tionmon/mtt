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

	"github.com/mtt-project/mtt/internal/audit"
	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/crop"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	mediaserver "github.com/mtt-project/mtt/internal/integration/media_server"
	"github.com/mtt-project/mtt/internal/integration/notify"
	"github.com/mtt-project/mtt/internal/integration/qbittorrent"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/organizer"
	"github.com/mtt-project/mtt/internal/preview"
	"github.com/mtt-project/mtt/internal/scheduler"
	"github.com/mtt-project/mtt/internal/server"
	"github.com/mtt-project/mtt/internal/subtitle"
	"github.com/mtt-project/mtt/internal/trailer"
	"github.com/mtt-project/mtt/internal/trash"
	"github.com/mtt-project/mtt/internal/washer"
	"github.com/mtt-project/mtt/internal/watcher"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Printf("mtt plus %s\n", server.AppVersion)
			return
		case "healthcheck":
			runHealthcheck(os.Args[2:])
			return
		case "serve":
			runServe(os.Args[2:])
			return
		}
	}
	// Default command is serve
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
	listen := fs.String("listen", "", "override listen address (e.g. :9300)")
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
	if strings.TrimSpace(*dataDir) != "" {
		boot.DataDir = strings.TrimSpace(*dataDir)
	}

	if err := os.MkdirAll(boot.DataDir, 0o755); err != nil {
		log.Fatalf("create data dir %s: %v", boot.DataDir, err)
	}
	cacheDir := filepath.Join(boot.DataDir, "cache")
	backupDir := filepath.Join(boot.DataDir, "backups")
	localTmpDir := filepath.Join(boot.DataDir, "tmp")
	defaultTrashDir := filepath.Join(boot.DataDir, "trash")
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

	// Optional embedded mock MetaTube server for zero-dependency offline demos
	var mockMT *metatube.MockServer
	if *devMock {
		mockMT = metatube.NewMockServer("mtt-dev-mock-token")
		defer mockMT.Close()
		boot.MetaTubeURL = mockMT.URL()
		boot.MetaTubeToken = "mtt-dev-mock-token"
		log.Printf("[mtt] embedded mock metatube-server started at %s", mockMT.URL())
	}

	// Load or initialize RuntimeSettings from SQLite settings table
	rt, err := store.LoadRuntimeSettings(boot)
	if err != nil {
		log.Printf("[mtt] warn loading runtime settings, using defaults: %v", err)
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

	authMgr, err := server.NewAuthManager(store, boot, hmacSecret)
	if err != nil {
		log.Fatalf("init auth manager: %v", err)
	}

	// Assemble domain services
	resilience := metatube.NewResilienceManager(cacheDir)
	mtClient := metatube.NewClient(rt.MetaTubeURL, rt.MetaTubeToken, rt.ProxyURL, store, resilience)
	trailerSvc := trailer.NewService(mtClient, hmacSecret, localTmpDir, rt)
	locker := fsutil.NewPathLocker()
	orgSvc := organizer.NewService(store, mtClient, trailerSvc, locker, localTmpDir, getRT)
	trashSvc := trash.NewService(store, defaultTrashDir, func() int { return getRT().TrashRetentionDays })
	washSvc := washer.NewService(store, trashSvc, orgSvc, getRT)
	bus := scheduler.NewEventBus()
	sched := scheduler.New(store, orgSvc, washSvc, bus, getRT)
	watchSvc := watcher.NewService(store, sched, getRT)
	cropSvc := crop.NewService(store, mtClient, locker, localTmpDir, getRT)
	subSvc := subtitle.NewService(store, locker, cropSvc, localTmpDir, getRT)
	prevSvc := preview.NewService(getRT)

	logFn := func(mod string) func(level, msg string) {
		return func(level, msg string) {
			store.AddEventLog(mod, level, msg, nil)
		}
	}
	msSvc := mediaserver.NewService(mtClient, getRT, logFn("mediaserver"))
	notifySvc := notify.NewDispatcher(getRT, logFn("notify"))
	auditSvc := audit.NewService(store, orgSvc, trashSvc)

	// Wire cross-module event hooks
	orgSvc.SetOnSuccessHook(func(targetPath string, media *db.MediaItem) {
		msSvc.ScheduleRefresh(targetPath)
	})
	cropSvc.SetOnUpdatedHook(func(media *db.MediaItem) {
		if media != nil {
			msSvc.ScheduleRefresh(media.VideoPath)
		}
	})
	subSvc.SetOnAppliedHook(func(media *db.MediaItem) {
		if media != nil {
			msSvc.ScheduleRefresh(media.VideoPath)
		}
	})
	sched.SetOnTaskDone(func(task *db.Task, media *db.MediaItem) {
		if task.DryRun {
			return
		}
		switch task.Status {
		case "success", "translation_failed":
			title := task.ParsedNumber
			if media != nil && media.Title != "" {
				title = fmt.Sprintf("%s %s", media.NumberNorm, media.Title)
			}
			notifySvc.Publish(notify.Message{
				Event:  "organize_ok",
				Title:  "入库完成: " + title,
				Body:   fmt.Sprintf("目标: %s", task.TargetPath),
				Number: task.ParsedNumber,
			})
		case "failed":
			notifySvc.Publish(notify.Message{
				Event:  "organize_fail",
				Title:  "整理失败: " + filepath.Base(task.SourcePath),
				Body:   task.ErrorMsg,
				Number: task.ParsedNumber,
			})
		}
	})

	qbSvc := qbittorrent.NewService(getRT, func(category string, paths []string, hash string) int {
		libs, err := store.ListLibraries()
		if err != nil || len(libs) == 0 {
			return 0
		}
		enqueued := 0
		for _, p := range paths {
			// Match path against enabled libraries' source_dir, or fallback to first enabled library
			var targetLib *db.Library
			for i := range libs {
				if !libs[i].Enabled {
					continue
				}
				if strings.HasPrefix(strings.ToLower(filepath.Clean(p)), strings.ToLower(filepath.Clean(libs[i].SourceDir))) {
					targetLib = &libs[i]
					break
				}
			}
			if targetLib == nil {
				for i := range libs {
					if libs[i].Enabled {
						targetLib = &libs[i]
						break
					}
				}
			}
			if targetLib != nil {
				if _, err := sched.EnqueueOrganize(targetLib.ID, p, "", "", false); err == nil {
					enqueued++
				}
			}
		}
		return enqueued
	}, logFn("qbittorrent"))

	// Start background workers
	sched.Start()
	watchSvc.Start()
	qbSvc.StartPoller()

	// Daily maintenance goroutine: VACUUM INTO SQLite backup + expired trash purge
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
				if n, err := trashSvc.Purge(false); err == nil && n > 0 {
					store.AddEventLog("trash", "info", fmt.Sprintf("auto-purged %d expired trash records", n), nil)
				}
				if pruned, err := store.PruneEventLogs(5000); err == nil && pruned > 0 {
					store.AddEventLog("db", "info", fmt.Sprintf("pruned %d old event log rows", pruned), nil)
				}
			}
		}
	}()

	srv := server.New(server.Deps{
		Bootstrap:   boot,
		Store:       store,
		Auth:        authMgr,
		MetaTube:    mtClient,
		Resilience:  resilience,
		Trailers:    trailerSvc,
		Organizer:   orgSvc,
		Trash:       trashSvc,
		Washer:      washSvc,
		Scheduler:   sched,
		EventBus:    bus,
		Watcher:     watchSvc,
		Crop:        cropSvc,
		Subtitle:    subSvc,
		Preview:     prevSvc,
		QB:          qbSvc,
		MediaServer: msSvc,
		Notify:      notifySvc,
		Audit:       auditSvc,
		SettingsMu:  &rtMu,
		Settings:    &rt,
		SaveRuntime: saveRT,
	})

	httpSrv := &http.Server{
		Addr:              boot.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	// Graceful shutdown on SIGINT / SIGTERM
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		log.Printf("[mtt] received %v, initiating graceful drain...", sig)
		maintCancel()
		watchSvc.Stop()
		qbSvc.Stop()
		msSvc.Stop()
		notifySvc.Stop()

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
		sched.Stop()
	}()

	log.Printf("[mtt-plus] v%s listening on %s (data=%s, metatube=%s)", server.AppVersion, boot.ListenAddr, boot.DataDir, rt.MetaTubeURL)
	store.AddEventLog("system", "info", fmt.Sprintf("mtt-plus v%s started on %s", server.AppVersion, boot.ListenAddr), nil)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("http server error: %v", err)
	}
	log.Printf("[mtt-plus] shutdown complete")
}
