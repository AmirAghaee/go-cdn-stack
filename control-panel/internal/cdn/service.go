package cdn

import (
	"context"
	"errors"
	"log"
	"strings"
)

var ErrExists = errors.New("cdn already exists")
var ErrDNSProtected = errors.New("remove the published DNS record and wait for its previous TTL before retiring the CDN route")

type Store interface {
	Create(context.Context, *CDN) error
	List(context.Context) ([]*CDN, error)
	Get(context.Context, string) (*CDN, error)
	Update(context.Context, string, *CDN) error
	Delete(context.Context, string) error
	FindByOrigin(context.Context, string) (*CDN, error)
}

type RefreshNotifier interface {
	NotifyRefresh(context.Context) error
}

type DNSProtection interface {
	WithCDNProtection(context.Context, func(blocked func(string) bool) error) error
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

func (s *Service) Create(ctx context.Context, origin, domain string, isActive bool, cacheTTL uint) error {
	if _, err := s.store.FindByOrigin(ctx, origin); err == nil {
		return ErrExists
	}

	item := &CDN{Origin: origin, Domain: domain, IsActive: isActive, CacheTTL: cacheTTL}
	if err := s.store.Create(ctx, item); err != nil {
		return err
	}
	s.notifyRefresh(ctx)
	return nil
}

func (s *Service) List(ctx context.Context) ([]*CDN, error) {
	return s.store.List(ctx)
}

func (s *Service) Get(ctx context.Context, id string) (*CDN, error) {
	return s.store.Get(ctx, id)
}

func (s *Service) Update(ctx context.Context, id, origin, domain string, isActive bool, cacheTTL uint) error {
	item := &CDN{Origin: origin, Domain: domain, IsActive: isActive, CacheTTL: cacheTTL}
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
	return s.protection.WithCDNProtection(ctx, func(blocked func(string) bool) error {
		current, err := s.store.Get(ctx, id)
		if err != nil {
			return err
		}
		if current.IsActive && (replacement == nil || !replacement.IsActive || !sameHostname(current.Domain, replacement.Domain)) && blocked(current.Domain) {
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
