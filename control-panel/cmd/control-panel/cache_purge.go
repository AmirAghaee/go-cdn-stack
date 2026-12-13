package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	purgehttp "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cachepurge/adapter/in/http"
	purgemongo "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cachepurge/adapter/out/mongodb"
	purge "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cachepurge/application"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/platform/config"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/mongo"
)

var purgeEdgeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,63}$`)

type purgeRoutes interface {
	Get(context.Context, string) (*cdn.CDN, error)
}

func purgeEdgeNames(inventory string) ([]string, error) {
	ids := []string{}
	if inventory == "" {
		return ids, nil
	}
	if strings.HasPrefix(inventory, "{") {
		// Preserve the inventory and pending operations from the old setting.
		var legacy map[string]string
		if err := json.Unmarshal([]byte(inventory), &legacy); err != nil {
			return nil, errors.New("invalid CACHE_PURGE_EDGES inventory")
		}
		for id := range legacy {
			ids = append(ids, id)
		}
	} else if err := json.Unmarshal([]byte(inventory), &ids); err != nil || ids == nil {
		return nil, errors.New("CACHE_PURGE_EDGES must be a JSON array of edge APP_NAME values")
	}
	if len(ids) > 1024 {
		return nil, errors.New("CACHE_PURGE_EDGES supports up to 1024 edges")
	}
	slices.Sort(ids)
	for i, id := range ids {
		if !purgeEdgeID.MatchString(id) || (i > 0 && id == ids[i-1]) {
			return nil, errors.New("CACHE_PURGE_EDGES requires valid, unique APP_NAME values")
		}
	}
	return ids, nil
}

func configureCachePurge(ctx context.Context, cfg *config.Config, db *mongo.Database, routes purgeRoutes, bus fleetPublisher, admin, edge *gin.RouterGroup) error {
	inventory := strings.TrimSpace(cfg.CachePurgeEdges)
	ids, err := purgeEdgeNames(inventory)
	if err != nil {
		return err
	}
	store := purgemongo.New(db)
	if inventory != "" {
		if err := store.Initialize(ctx, ids); err != nil {
			return err
		}
	}
	lookup := func(ctx context.Context, id string) (string, error) {
		route, err := routes.Get(ctx, id)
		if err != nil {
			return "", err
		}
		return route.Domain, nil
	}
	notify := func() error { return bus.Publish("edge.cache.purge.v1", "{}") }
	service := purge.New(store, lookup, ids, notify, func(err error) {
		slog.Warn("publish cache purge hint", "error", err)
	})
	purgehttp.Register(admin, edge, service)
	return nil
}
