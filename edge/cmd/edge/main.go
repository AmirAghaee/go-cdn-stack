package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cache"
	cachecli "github.com/AmirAghaee/go-cdn-stack/edge/internal/cache/cli"
	cachefilesystem "github.com/AmirAghaee/go-cdn-stack/edge/internal/cache/filesystemstore"
	cachehttp "github.com/AmirAghaee/go-cdn-stack/edge/internal/cache/httpapi"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cache/originhttp"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn/controlpanelclient"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn/filesystemstore"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn/memorystore"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn/natshandler"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/edgehealth"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/edgehealth/natspublisher"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/platform/config"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/platform/httpserver"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/platform/natsbroker"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/platform/observability"
	"github.com/gin-gonic/gin"
)

const appVersion = "v1.0.0"

func main() {
	cfg := config.Load()

	// Maintenance commands use the same configuration without starting the edge.
	if len(os.Args) > 1 {
		if os.Args[1] != "purge-cache" {
			log.Fatalf("unknown command %q", os.Args[1])
		}
		if err := purgeCache(cfg.CacheDir, os.Args[2:]); err != nil {
			log.Fatalf("purge cache: %v", err)
		}
		return
	}
	fleet, publicTLS, err := configureFleet(cfg)
	if err != nil {
		log.Fatalf("configure edge certificate delivery: %v", err)
	}
	gin.SetMode(cfg.GinMode)

	// Restore cache metadata before accepting requests.
	metrics := observability.NewMetrics()
	cacheStore, err := cachefilesystem.New(cfg.CacheDir, cfg.CleanerIntervalDuration, metrics)
	if err != nil {
		log.Fatalf("initialize cache store: %v", err)
	}
	defer cacheStore.Close()
	recoverCtx, cancelRecovery := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err = cacheStore.RecoverPurge(recoverCtx)
	cancelRecovery()
	if err != nil {
		log.Fatalf("recover interrupted cache purge: %v", err)
	}
	if err := cacheStore.Load(); err != nil {
		log.Printf("load cache metadata: %v", err)
	}

	// Control-plane synchronization and origin proxying have separate HTTP limits.
	controlPanelHTTPClient := &http.Client{
		Timeout:   30 * time.Second,
		Transport: http.DefaultTransport.(*http.Transport).Clone(),
	}
	defer controlPanelHTTPClient.CloseIdleConnections()

	originHTTPClient, err := originhttp.New(originhttp.Options{
		DialTimeout:           cfg.OriginDialTimeoutDuration,
		ResponseHeaderTimeout: cfg.OriginResponseHeaderTimeoutDuration,
		IdleConnTimeout:       cfg.OriginIdleConnTimeoutDuration,
		MaxIdleConns:          cfg.OriginMaxIdleConns,
		MaxIdleConnsPerHost:   cfg.OriginMaxIdlePerHost,
		MaxConcurrent:         cfg.OriginMaxConcurrent,
	}, cfg.OriginAllowedCIDRs)
	if err != nil {
		log.Fatalf("initialize origin HTTP client: %v", err)
	}
	defer originHTTPClient.CloseIdleConnections()

	cdnStore := memorystore.New()
	instance := cfg.AppName
	if fleet != nil {
		if err := fleet.ConfigureEnrollment(cfg.EdgeServiceToken, cfg.EdgePublicIP, cfg.EdgeRegion, cdnStore); err != nil {
			log.Fatalf("configure certificate enrollment: %v", err)
		}
		instance = fleet.ID()
	}
	snapshotService := cdn.NewService(
		controlpanelclient.New(cfg.ControlPanelURL, cfg.EdgeServiceToken, controlPanelHTTPClient),
		cdnStore,
		filesystemstore.New(cfg.SnapshotFile),
		cfg.SyncIntervalDuration,
	)
	// A local snapshot remains usable if the first control-panel fetch fails.
	if err := snapshotService.LoadLocal(context.Background()); err != nil {
		log.Printf("load last-known-good CDN snapshot: %v", err)
	}
	initialCtx, initialCancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := snapshotService.Sync(initialCtx); err != nil {
		log.Printf("initial CDN synchronization failed; using last-known-good snapshot: %v", err)
	}
	initialCancel()

	cacheService := cache.NewService(
		cdnStore,
		cacheStore,
		originHTTPClient,
		metrics,
		cfg.CacheMaxObjectSizeBytes,
	)
	handler, err := cachehttp.NewWithTrustedProxies(cacheService, cfg.TrustedProxies)
	if err != nil {
		log.Fatalf("initialize proxy trust policy: %v", err)
	}

	httpLimits := httpserver.Limits{
		ReadHeaderTimeout:     cfg.HTTPReadHeaderTimeoutDuration,
		IdleTimeout:           cfg.HTTPIdleTimeoutDuration,
		MaxHeaderBytes:        cfg.HTTPMaxHeaderBytes,
		MaxConnections:        cfg.HTTPMaxConnections,
		MaxConcurrentRequests: cfg.HTTPMaxConcurrent,
	}
	publicServer := httpserver.NewPublic(cfg.AppCacheURL, handler, httpLimits)
	publicServer.TLSConfig = publicTLS
	observations := httpserver.Observations{Route: httpserver.ObserveRoute(cdnStore, cfg.EdgeServiceToken)}
	if fleet != nil {
		observations.HostnameReadiness = fleet.ObserveReadiness(cdnStore, cfg.EdgeServiceToken)
	}
	internalServer := httpserver.NewInternal(cfg.AppInternalURL, snapshotService, httpLimits, observations)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go cacheStore.RunCleaner(ctx)
	certificateDone := make(chan struct{})
	if fleet == nil {
		close(certificateDone)
	}

	// Periodic synchronization also recovers from missed NATS notifications.
	go snapshotService.RunPeriodic(ctx, func(err error) {
		log.Printf("periodic CDN synchronization failed: %v", err)
	})

	// Messaging can reconnect without blocking HTTP service or periodic sync.
	broker, err := natsbroker.New(cfg.NATSURL)
	if err != nil {
		log.Fatalf("initialize NATS client: %v", err)
	}
	defer broker.Close()
	if fleet != nil {
		if err := broker.Subscribe(httpserver.CertificateChangeSubject+"."+instance, fleet.Notice); err != nil {
			log.Printf("subscribe to certificate changes: %v", err)
		}
		go func() {
			defer close(certificateDone)
			fleet.Run(ctx, func(err error) { log.Printf("operation=sync_certificates error=%q", err) })
		}()
	}
	initiallyConnected := broker.Connected()
	if !initiallyConnected {
		log.Printf("NATS unavailable; retrying while periodic CDN sync continues")
	}
	if err := natshandler.New(broker, snapshotService).Register(ctx); err != nil {
		log.Printf("register CDN snapshot subscriber: %v", err)
	}
	go runHealthPublisher(ctx, broker, snapshotService, instance, initiallyConnected)
	purgeDone, err := startCachePurge(ctx, cfg, broker, cacheService, cacheStore, controlPanelHTTPClient)
	if err != nil {
		log.Fatalf("configure cache purge: %v", err)
	}

	serverErrors := make(chan error, 2)
	go serve(publicServer, "public", serverErrors)
	go serve(internalServer, "internal", serverErrors)

	select {
	case <-ctx.Done():
	case err := <-serverErrors:
		log.Printf("edge server stopped unexpectedly: %v", err)
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := publicServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("shut down public server: %v", err)
	}
	if err := internalServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("shut down internal server: %v", err)
	}
	<-certificateDone
	<-purgeDone
}

func purgeCache(directory string, args []string) error {
	purger, err := cachefilesystem.NewPurger(directory)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return cachecli.NewPurgeCacheCommand(cache.NewPurgeService(purger)).Run(ctx, args)
}

func runHealthPublisher(ctx context.Context, broker *natsbroker.Broker, readiness edgehealth.Readiness, instance string, initiallyConnected bool) {
	if err := broker.WaitForConnection(ctx); err != nil {
		return
	}
	if !initiallyConnected {
		log.Printf("NATS connection recovered; messaging is active")
	}
	edgehealth.NewService(natspublisher.New(broker), readiness, "edge", instance, appVersion, 10*time.Second).Run(ctx)
}

func serve(server *http.Server, name string, errorsChannel chan<- error) {
	var err error
	if server.TLSConfig != nil {
		log.Printf("%s edge server listening on %s (HTTPS)", name, server.Addr)
		err = server.ListenAndServeTLS("", "")
	} else {
		log.Printf("%s edge server listening on %s (HTTP)", name, server.Addr)
		err = server.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		errorsChannel <- fmt.Errorf("%s server: %w", name, err)
	}
}
