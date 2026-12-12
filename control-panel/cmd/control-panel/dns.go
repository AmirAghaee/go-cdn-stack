package main

import (
	"net/http"
	"time"

	dnsmongo "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/adapter/out/mongodb"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/adapter/out/powerdns"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/application"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/domain"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/platform/config"
	"go.mongodb.org/mongo-driver/mongo"
)

func configureDNS(cfg *config.Config, db *mongo.Database) (*application.Service, error) {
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
	publisher, err := powerdns.New(zone, cfg.PowerDNSURL, cfg.PowerDNSKey, cfg.PowerDNSAddress, client)
	if err != nil {
		return nil, err
	}
	return application.New(zone, dnsmongo.New(db), publisher, nil), nil
}
