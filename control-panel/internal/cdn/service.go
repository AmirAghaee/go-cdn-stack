package cdn

import (
	"context"
	"errors"
	"log"
	"strings"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"
)

var ErrExists = errors.New("cdn already exists")
var ErrDNSProtected = errors.New("remove the published DNS record and wait for its previous TTL before retiring the CDN route")
var ErrDNSManaged = errors.New("edit this CDN route from its DNS record")
var ErrNotFound = errors.New("CDN route not found")

type Store interface {
	Create(context.Context, *CDN) error
	List(context.Context) ([]*CDN, error)
	Get(context.Context, string) (*CDN, error)
	Update(context.Context, string, *CDN) error
	Delete(context.Context, string) error
	EnsureActive(context.Context, *CDN) (bool, error)
}

type RefreshNotifier interface {
	NotifyRefresh(context.Context) error
}

type DNSProtection interface {
	WithRouteProtection(context.Context, string, func(retiring, managed bool) error) error
}

type Service struct {
	store      Store
	notifier   RefreshNotifier
	protection DNSProtection
}

func NewService(store Store, notifier RefreshNotifier, protection ...DNSProtection) *Service {
	service := &Service{store: store, notifier: notifier}
	if len(protection) != 0 {
		service.protection = protection[0]
	}
	return service
}

func (s *Service) Create(ctx context.Context, origin, hostname string, isActive bool, cacheTTL uint, settings ...domain.CacheSettings) error {
	item, err := newRoute(origin, hostname, isActive, cacheTTL, cacheSettings(settings))
	if err != nil {
		return err
	}
	if err := s.store.Create(ctx, item); err != nil {
		return err
	}
	s.notifyRefresh(ctx)
	return nil
}

// EnsureActive is used by DNS after recording the revision that owns the route.
func (s *Service) EnsureActive(ctx context.Context, hostname, origin string, cacheTTL uint, settings ...domain.CacheSettings) error {
	item, err := newRoute(origin, hostname, true, cacheTTL, cacheSettings(settings))
	if err != nil {
		return err
	}
	changed, err := s.store.EnsureActive(ctx, item)
	if err != nil {
		return err
	}
	if changed {
		s.notifyRefresh(ctx)
	}
	return nil
}

func cacheSettings(settings []domain.CacheSettings) domain.CacheSettings {
	if len(settings) == 0 {
		return domain.CacheSettings{}
	}
	return settings[0]
}

func (s *Service) List(ctx context.Context) ([]*CDN, error) {
	return s.store.List(ctx)
}

func (s *Service) Get(ctx context.Context, id string) (*CDN, error) {
	return s.store.Get(ctx, id)
}

func (s *Service) Update(ctx context.Context, id, origin, hostname string, isActive bool, cacheTTL uint, settings ...domain.CacheSettings) error {
	item, err := newRoute(origin, hostname, isActive, cacheTTL, cacheSettings(settings))
	if err != nil {
		return err
	}
	if err := s.mutateExisting(ctx, id, item, func() error { return s.store.Update(ctx, id, item) }); err != nil {
		return err
	}
	s.notifyRefresh(ctx)
	return nil
}

func (s *Service) Delete(ctx context.Context, id string) error {
	if err := s.mutateExisting(ctx, id, nil, func() error { return s.store.Delete(ctx, id) }); err != nil {
		return err
	}
	s.notifyRefresh(ctx)
	return nil
}

func (s *Service) mutateExisting(ctx context.Context, id string, replacement *CDN, mutate func() error) error {
	if s.protection == nil {
		return mutate()
	}
	current, err := s.store.Get(ctx, id)
	if err != nil {
		return err
	}
	return s.protection.WithRouteProtection(ctx, current.Domain, func(retiring, managed bool) error {
		latest, err := s.store.Get(ctx, id)
		if err != nil {
			return err
		}
		if !sameHostname(current.Domain, latest.Domain) {
			return ErrExists
		}
		if managed {
			return ErrDNSManaged
		}
		if latest.IsActive && (replacement == nil || !replacement.IsActive || !sameHostname(latest.Domain, replacement.Domain)) && retiring {
			return ErrDNSProtected
		}
		return mutate()
	})
}

func sameHostname(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(a), "."), strings.TrimSuffix(strings.TrimSpace(b), "."))
}

func (s *Service) Refresh(ctx context.Context) error {
	return s.notifier.NotifyRefresh(ctx)
}

func (s *Service) notifyRefresh(ctx context.Context) {
	if err := s.notifier.NotifyRefresh(ctx); err != nil {
		log.Printf("failed to publish CDN snapshot notification: %v", err)
	}
}
