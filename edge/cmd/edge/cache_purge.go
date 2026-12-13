package main

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cache"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cache/filesystemstore"
	panelhttp "github.com/AmirAghaee/go-cdn-stack/edge/internal/cachepurge/adapter/out/http"
	purge "github.com/AmirAghaee/go-cdn-stack/edge/internal/cachepurge/application"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cachepurge/domain"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/platform/config"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/platform/natsbroker"
)

func startCachePurge(ctx context.Context, cfg *config.Config, bus *natsbroker.Broker, service *cache.Service, store *filesystemstore.Store, client *http.Client) (<-chan struct{}, error) {
	done := make(chan struct{})
	if cfg.EdgeServiceToken == "" {
		close(done)
		return done, nil
	}
	purgeClient := &http.Client{Transport: client.Transport, Timeout: client.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	panel, err := panelhttp.New(cfg.ControlPanelURL, cfg.AppName, cfg.EdgeServiceToken, purgeClient)
	if err != nil {
		return nil, err
	}
	apply := func(ctx context.Context, op domain.Operation) error {
		return service.InvalidateFills(op.Hostname, op.URI, func() error { return store.ApplyPurge(ctx, op) })
	}
	worker := purge.New(panel, store, apply)
	if err := bus.Subscribe(domain.Subject, worker.Notice); err != nil {
		slog.Warn("subscribe to cache purge hints", "error", err)
	}
	go func() {
		defer close(done)
		worker.Run(ctx, cfg.SyncIntervalDuration, bus.ConnectionEvents(), func(err error) {
			slog.Warn("reconcile cache purges", "edge_id", cfg.AppName, "error", err)
		})
	}()
	return done, nil
}
