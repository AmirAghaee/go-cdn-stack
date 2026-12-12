package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn"
	cdndomain "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate/fleet"
	dnsmongo "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/adapter/out/mongodb"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/adapter/out/powerdns"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/application"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/domain"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/platform/config"
	"go.mongodb.org/mongo-driver/mongo"
)

func configureDNS(ctx context.Context, cfg *config.Config, db *mongo.Database) (*application.Catalog, error) {
	if cfg.PowerDNSURL == "" {
		return nil, nil
	}
	zone := domain.LocalZone()
	if cfg.DNSZoneName != "" {
		configured, err := domain.ConfiguredZone(cfg.DNSZoneName, cfg.DNSZoneNameserver, cfg.DNSZoneHostmaster, cfg.DNSZoneNameserverAddress)
		if err != nil {
			return nil, err
		}
		zone = configured
	}
	client := &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	nameservers := zone.Nameservers()
	if cfg.DNSManagedNameservers != "" {
		nameservers = strings.Split(cfg.DNSManagedNameservers, ",")
		for i, ns := range nameservers {
			normalized, err := domain.ZoneName(ns)
			if err != nil {
				return nil, fmt.Errorf("invalid DNS_MANAGED_NAMESERVERS entry: %w", err)
			}
			nameservers[i] = normalized
		}
	}
	publisher := func(zone domain.Zone) (*powerdns.Client, error) {
		return powerdns.New(zone, cfg.PowerDNSURL, cfg.PowerDNSKey, cfg.PowerDNSAddress, client)
	}
	return application.NewCatalog(ctx, zone, nameservers, dnsmongo.New(db), dnsmongo.NewRegistry(db),
		func(zone domain.Zone) (application.Publisher, error) { return publisher(zone) },
		func(ctx context.Context, zone domain.Zone) error {
			client, err := publisher(zone)
			if err != nil {
				return err
			}
			return client.Provision(ctx)
		},
		func(ctx context.Context, zone domain.Zone) error {
			client, err := publisher(zone)
			if err != nil {
				return err
			}
			return client.Delete(ctx)
		})
}

type dnsProxyRoutes struct {
	cdn   *cdn.Service
	fleet *fleet.Service
}

func (r dnsProxyRoutes) EnsureProxy(ctx context.Context, host string, proxy domain.ProxyConfig) error {
	settings := cdndomain.CacheSettings{Mode: proxy.CacheMode, Policy: proxy.CachePolicy}
	if err := r.cdn.EnsureActive(ctx, host, proxy.Origin, proxy.CacheTTL, settings); err != nil {
		return err
	}
	return r.fleet.Request(ctx, host)
}
