package application

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/domain"
)

var (
	ErrZoneMissing   = errors.New("DNS zone not found")
	ErrZoneExists    = errors.New("DNS zone already exists or overlaps a managed zone")
	ErrZoneDeleting  = errors.New("DNS zone deletion is in progress")
	ErrDeletePending = errors.New("DNS zone deletion is pending reconciliation")
)

type ZoneStatus string

const (
	ZoneActive   ZoneStatus = ""
	ZoneDeleting ZoneStatus = "deleting"
	ZoneDeleted  ZoneStatus = "deleted"
)

type CatalogEntry struct {
	Zone   domain.Zone
	Status ZoneStatus
}

type ZoneRegistry interface {
	Zones(context.Context) ([]CatalogEntry, error)
	AddZone(context.Context, domain.Zone) error
	SetZoneStatus(context.Context, string, ZoneStatus) error
	RemoveZone(context.Context, string) error
}

type ZonePublisherFactory func(domain.Zone) (Publisher, error)
type ZoneProvisioner func(context.Context, domain.Zone) error
type ZoneRemover func(context.Context, domain.Zone) error

type Catalog struct {
	primary     domain.Zone
	store       Store
	registry    ZoneRegistry
	publisher   ZonePublisherFactory
	provision   ZoneProvisioner
	remove      ZoneRemover
	nameservers []string

	// Serialize zone creation and deletion without blocking catalog readers.
	writeGate chan struct{}
	mu        sync.RWMutex
	zones     map[string]*Service
	edge      EdgeTargets
	proxy     ProxyRoutes
}

func NewCatalog(ctx context.Context, primary domain.Zone, nameservers []string, store Store, registry ZoneRegistry, publisher ZonePublisherFactory, provision ZoneProvisioner, remove ZoneRemover) (*Catalog, error) {
	entries, err := registry.Zones(ctx)
	if err != nil {
		return nil, err
	}
	c := &Catalog{
		primary: primary, store: store, registry: registry, publisher: publisher, provision: provision, remove: remove, nameservers: slices.Clone(nameservers),
		writeGate: make(chan struct{}, 1), zones: make(map[string]*Service),
	}
	if !slices.ContainsFunc(entries, func(entry CatalogEntry) bool { return entry.Zone.Name == primary.Name }) {
		entries = append(entries, CatalogEntry{Zone: primary})
	}
	for _, entry := range entries {
		if entry.Status == ZoneDeleted {
			continue
		}
		zone := entry.Zone
		if zone.Name == primary.Name {
			zone = primary
		}
		if c.overlaps(zone.Name) {
			return nil, fmt.Errorf("%w: %s", ErrZoneExists, zone.Name)
		}
		service, err := c.newService(zone)
		if err != nil {
			return nil, err
		}
		service.deleting.Store(entry.Status == ZoneDeleting)
		c.zones[zone.Name] = service
	}
	return c, nil
}

func (c *Catalog) newService(zone domain.Zone) (*Service, error) {
	publisher, err := c.publisher(zone)
	if err != nil {
		return nil, err
	}
	service := New(zone, c.store, publisher, c.edge)
	service.proxy = c.proxy
	return service, nil
}

// SetProxy wires dependencies before HTTP and background workers start.
func (c *Catalog) SetProxy(edge EdgeTargets, proxy ProxyRoutes) {
	c.edge, c.proxy = edge, proxy
	for _, service := range c.zones {
		service.edge, service.proxy = edge, proxy
	}
}

func (c *Catalog) Zone(name string) (*Service, error) {
	if name == "" {
		name = c.primary.Name
	}
	name, err := domain.ZoneName(name)
	if err != nil {
		return nil, err
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	service, ok := c.zones[name]
	if !ok {
		return nil, ErrZoneMissing
	}
	if service.deleting.Load() {
		return nil, ErrZoneDeleting
	}
	return service, nil
}

func (c *Catalog) Definitions() []CatalogEntry {
	services := c.services()
	result := make([]CatalogEntry, 0, len(services))
	for _, service := range services {
		zone := service.zone
		zone.AdditionalNameservers = slices.Clone(zone.AdditionalNameservers)
		entry := CatalogEntry{Zone: zone}
		if service.deleting.Load() {
			entry.Status = ZoneDeleting
		}
		result = append(result, entry)
	}
	return result
}

func (c *Catalog) Create(ctx context.Context, name string) (domain.Zone, error) {
	name, err := domain.ZoneName(name)
	if err != nil {
		return domain.Zone{}, err
	}
	select {
	case <-ctx.Done():
		return domain.Zone{}, ctx.Err()
	case c.writeGate <- struct{}{}:
		defer func() { <-c.writeGate }()
	}
	c.mu.RLock()
	overlap := c.overlaps(name)
	c.mu.RUnlock()
	if overlap {
		return domain.Zone{}, ErrZoneExists
	}
	zone := c.primary
	if name != c.primary.Name {
		zone, err = domain.ManagedZone(name, c.nameservers)
		if err != nil {
			return domain.Zone{}, err
		}
	}
	service, err := c.newService(zone)
	if err != nil {
		return domain.Zone{}, err
	}
	if err := c.provision(ctx, zone); err != nil {
		return domain.Zone{}, err
	}
	if err := service.Reconcile(ctx); err != nil {
		return domain.Zone{}, err
	}
	if name == c.primary.Name {
		err = c.registry.RemoveZone(ctx, name)
	} else {
		err = c.registry.AddZone(ctx, zone)
	}
	if err != nil {
		return domain.Zone{}, err
	}
	c.mu.Lock()
	c.zones[zone.Name] = service
	c.mu.Unlock()
	return zone, nil
}

func (c *Catalog) Delete(ctx context.Context, name string) error {
	name, err := domain.ZoneName(name)
	if err != nil {
		return err
	}
	return c.delete(ctx, name, nil)
}

func (c *Catalog) delete(ctx context.Context, name string, retry *Service) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case c.writeGate <- struct{}{}:
		defer func() { <-c.writeGate }()
	}
	c.mu.RLock()
	service := c.zones[name]
	c.mu.RUnlock()
	if service == nil || (retry != nil && retry != service) {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case service.gate <- struct{}{}:
		defer func() { <-service.gate }()
	}
	if !service.deleting.Load() {
		if err := c.registry.SetZoneStatus(ctx, name, ZoneDeleting); err != nil {
			return err
		}
		service.deleting.Store(true)
	}
	if err := c.remove(ctx, service.zone); err != nil {
		return errors.Join(ErrDeletePending, err)
	}
	if err := c.store.Purge(ctx, name); err != nil {
		return errors.Join(ErrDeletePending, err)
	}
	var err error
	if name == c.primary.Name {
		// The configured zone is normally implied by configuration. Keep a tombstone
		// until the operator explicitly adds the zone again.
		err = c.registry.SetZoneStatus(ctx, name, ZoneDeleted)
	} else {
		err = c.registry.RemoveZone(ctx, name)
	}
	if err != nil {
		return errors.Join(ErrDeletePending, err)
	}
	c.mu.Lock()
	delete(c.zones, name)
	c.mu.Unlock()
	return nil
}

func (c *Catalog) overlaps(name string) bool {
	for other := range c.zones {
		if other == name || strings.HasSuffix(other, "."+name) || strings.HasSuffix(name, "."+other) {
			return true
		}
	}
	return false
}

func (c *Catalog) serviceForHost(host string) *Service {
	name, err := domain.ZoneName(host)
	if err != nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for name != "" {
		if service := c.zones[name]; service != nil {
			return service
		}
		_, name, _ = strings.Cut(name, ".")
	}
	return nil
}

func (c *Catalog) OwnsHost(host string) bool {
	service := c.serviceForHost(host)
	return service != nil && !service.deleting.Load()
}

func (c *Catalog) SetChallenge(ctx context.Context, host, value string, present bool) error {
	service := c.serviceForHost(host)
	if service == nil {
		if !present {
			return nil
		}
		return ErrZoneMissing
	}
	err := service.SetChallenge(ctx, host, value, present)
	if !present && errors.Is(err, ErrZoneDeleting) {
		return nil
	}
	return err
}

func (c *Catalog) WithRouteProtection(ctx context.Context, host string, change func(retiring, managed bool) error) error {
	service := c.serviceForHost(host)
	if service == nil {
		return change(false, false)
	}
	return service.withRouteProtection(ctx, host, change)
}

func (c *Catalog) services() []*Service {
	c.mu.RLock()
	services := make([]*Service, 0, len(c.zones))
	for _, service := range c.zones {
		services = append(services, service)
	}
	c.mu.RUnlock()
	slices.SortFunc(services, func(a, b *Service) int { return strings.Compare(a.zone.Name, b.zone.Name) })
	return services
}

func (c *Catalog) Run(ctx context.Context, interval time.Duration, onError func(error)) {
	type retry struct {
		at    time.Time
		delay time.Duration
	}
	retries := make(map[string]retry)
	var mu sync.Mutex
	for ctx.Err() == nil {
		queue := make(chan *Service)
		var workers sync.WaitGroup
		for range 4 {
			workers.Go(func() {
				for service := range queue {
					name := service.zone.Name
					mu.Lock()
					next := retries[name]
					mu.Unlock()
					if ctx.Err() != nil || time.Now().Before(next.at) {
						continue
					}
					attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
					var err error
					if service.deleting.Load() {
						err = c.delete(attempt, name, service)
					} else {
						err = service.Reconcile(attempt)
					}
					cancel()
					if err != nil && ctx.Err() == nil {
						onError(fmt.Errorf("reconcile DNS zone %s: %w", name, err))
						next.delay = min(max(interval, next.delay*2), time.Minute)
						next.at = time.Now().Add(next.delay + rand.N(max(time.Nanosecond, next.delay/4)))
					} else {
						next = retry{}
					}
					mu.Lock()
					if next.delay == 0 {
						delete(retries, name)
					} else {
						retries[name] = next
					}
					mu.Unlock()
				}
			})
		}
		for _, service := range c.services() {
			if ctx.Err() != nil {
				break
			}
			queue <- service
		}
		close(queue)
		workers.Wait()
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
