package application

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cdndomain "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/domain"
)

type testStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (s *testStore) Load(_ context.Context, zone string) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result State
	if s.data[zone] == nil {
		return result, ErrMissing
	}
	err := json.Unmarshal(s.data[zone], &result)
	return result, err
}

func (s *testStore) Save(_ context.Context, zone string, value State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	value.Generation++
	data, err := json.Marshal(value)
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	s.data[zone] = data
	return err
}

func (s *testStore) Purge(_ context.Context, zone string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, zone)
	return nil
}

type testPublisher struct {
	zone              ServedZone
	writes            int
	unable            bool
	timeoutAfterWrite bool
}

func (p *testPublisher) Read(context.Context) (ServedZone, error) { return p.zone, nil }
func (p *testPublisher) Replace(_ context.Context, current ServedZone, records []domain.Answer) error {
	p.writes++
	if p.unable {
		return errors.New("unavailable")
	}
	p.zone = ServedZone{Serial: current.Serial + 1, Answers: records}
	if p.timeoutAfterWrite {
		return context.DeadlineExceeded
	}
	return nil
}
func (p *testPublisher) AuthoritativeSerial(context.Context) (uint32, error) {
	return p.zone.Serial, nil
}

type testEdge struct{ ready bool }

func (e testEdge) ReadyAddresses(_ context.Context, hosts []string) (map[string][]string, error) {
	out := make(map[string][]string)
	if e.ready {
		for _, host := range hosts {
			out[host] = []string{"192.0.2.1"}
		}
	}
	return out, nil
}

func fixture(t *testing.T, ready bool) (*Service, *testPublisher) {
	t.Helper()
	zone := domain.LocalZone()
	answers, err := zone.Render(zone.Fixture(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &testPublisher{zone: ServedZone{Serial: 1, Answers: answers}}
	return New(zone, &testStore{}, p, testEdge{ready}), p
}

func TestConcurrentPublishReconcilesUncertainWriteOnce(t *testing.T) {
	ctx := t.Context()
	s, p := fixture(t, true)
	p.timeoutAfterWrite = true
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			if err := s.Publish(ctx, 1); err != nil {
				t.Errorf("publish: %v", err)
			}
		})
	}
	workers.Wait()
	view, err := s.Get(ctx)
	if err != nil || view.State.Published.Number != 1 || view.State.Serial != 2 || p.writes != 1 {
		t.Fatalf("served state=%+v writes=%d error=%v", view.State, p.writes, err)
	}
}

func TestReconcileAndRollbackPreserveChallengeValues(t *testing.T) {
	ctx := t.Context()
	s, p := fixture(t, true)
	valueA, valueB := strings.Repeat("a", 43), strings.Repeat("b", 43)
	for _, value := range []string{valueA, valueB} {
		if err := s.SetChallenge(ctx, "app.cdn.test", value, true); err != nil {
			t.Fatal(err)
		}
	}
	records := []domain.RecordSet{{Owner: "_acme-challenge.app.cdn.test", Type: "TXT", TTL: 90, Values: []string{"admin value"}}}
	if err := s.Edit(ctx, 1, records); err != nil {
		t.Fatal(err)
	}
	p.unable = true
	if err := s.Publish(ctx, 2); !errors.Is(err, ErrPublish) {
		t.Fatalf("publish error: %v", err)
	}
	if p.zone.Serial != 3 {
		t.Fatalf("serial after failed publish: %d", p.zone.Serial)
	}
	p.unable = false
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.SetChallenge(ctx, "app.cdn.test", valueA, false); err != nil {
		t.Fatal(err)
	}
	assertTXT(t, p.zone, `"admin value"`, `"`+valueB+`"`)
	if err := s.Rollback(ctx, 2); err != nil {
		t.Fatal(err)
	}
	assertTXT(t, p.zone, `"`+valueB+`"`)
	if p.zone.Serial != 6 {
		t.Fatalf("serial after rollback: %d", p.zone.Serial)
	}
}

func assertTXT(t *testing.T, served ServedZone, values ...string) {
	t.Helper()
	for _, set := range served.Answers {
		if set.Type == "TXT" && len(set.Values) == len(values) {
			for i := range values {
				if set.Values[i] != values[i] {
					t.Fatalf("TXT values %v, want %v", set.Values, values)
				}
			}
			return
		}
	}
	t.Fatalf("TXT answers %+v, want %v", served.Answers, values)
}

func TestUnreadyRouteDoesNotReplaceServedZone(t *testing.T) {
	ctx := t.Context()
	s, p := fixture(t, false)
	if err := s.Edit(ctx, 1, []domain.RecordSet{{Owner: "app", Type: "A", TTL: 60, Route: "app.cdn.test"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Publish(ctx, 2); !errors.Is(err, ErrUnready) {
		t.Fatalf("publish error: %v", err)
	}
	view, err := s.Get(ctx)
	if err != nil || view.State.Pending != nil || view.State.LastError == "" || p.writes != 0 {
		t.Fatalf("state=%+v writes=%d error=%v", view.State, p.writes, err)
	}
}

func TestDNSOnlyPublicationWithoutCertificateFleet(t *testing.T) {
	ctx := t.Context()
	service, publisher := fixture(t, false)
	service.edge = nil
	if err := service.Publish(ctx, 1); err != nil {
		t.Fatalf("publish DNS-only fixture: %v", err)
	}
	if err := service.Edit(ctx, 1, []domain.RecordSet{{Owner: "app", Type: "A", TTL: 60, Route: "app.cdn.test"}}); err != nil {
		t.Fatal(err)
	}
	if err := service.Publish(ctx, 2); !errors.Is(err, ErrUnready) {
		t.Fatalf("publish proxied record without fleet: %v", err)
	}
	if publisher.writes != 1 {
		t.Fatalf("unexpected publisher writes: %d", publisher.writes)
	}
}

func TestRetirementWaitsForPriorLongerTTL(t *testing.T) {
	ctx := t.Context()
	s, _ := fixture(t, true)
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	proxied := domain.RecordSet{Owner: "app", Type: "A", TTL: 120, Route: "app.cdn.test"}
	for i, records := range [][]domain.RecordSet{{proxied}, {{Owner: "app", Type: "A", TTL: 30, Route: "app.cdn.test"}}, {}} {
		if err := s.Edit(ctx, int64(i+1), records); err != nil {
			t.Fatal(err)
		}
		if err := s.Publish(ctx, int64(i+2)); err != nil {
			t.Fatal(err)
		}
	}
	for _, check := range []struct {
		offset  time.Duration
		blocked bool
	}{{60 * time.Second, true}, {120 * time.Second, false}} {
		start := now
		now = now.Add(check.offset)
		if err := s.withRouteProtection(ctx, "app.cdn.test", func(blocked, _ bool) error {
			if blocked != check.blocked {
				t.Fatalf("unexpected retirement result after %s", check.offset)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		now = start
	}
}

type poolTargets struct{ addresses []string }

func (p *poolTargets) ReadyAddresses(_ context.Context, hosts []string) (map[string][]string, error) {
	out := make(map[string][]string)
	for _, host := range hosts {
		if len(p.addresses) > 0 {
			out[host] = slices.Clone(p.addresses)
		}
	}
	return out, nil
}

func TestReconcileUpdatesPublishedEdgePoolWithoutChangingRevision(t *testing.T) {
	ctx := t.Context()
	service, publisher := fixture(t, true)
	pool := &poolTargets{addresses: []string{"192.0.2.1", "192.0.2.2"}}
	service.edge = pool
	const host = "app.cdn.test"
	if err := service.Edit(ctx, 1, []domain.RecordSet{{Owner: "app", Type: "A", TTL: 60, Route: host}}); err != nil {
		t.Fatal(err)
	}
	if err := service.Publish(ctx, 2); err != nil {
		t.Fatal(err)
	}
	for _, addresses := range [][]string{{"192.0.2.1", "192.0.2.2"}, {"192.0.2.2"}, nil, {"192.0.2.3"}} {
		pool.addresses = addresses
		if err := service.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		if err := service.SetChallenge(ctx, host, strings.Repeat("x", 43), true); err != nil {
			t.Fatal(err)
		}
		view, err := service.Get(ctx)
		if err != nil || view.State.Published.Number != 2 || !slices.Equal(view.State.PublishedTargets[host], addresses) {
			t.Fatalf("unexpected state after target change: %+v, %v", view.State, err)
		}
		var actual []string
		for _, answer := range publisher.zone.Answers {
			if answer.Owner == host+"." {
				actual = answer.Values
			}
		}
		if !slices.Equal(actual, addresses) {
			t.Fatalf("served IPs %v, want %v", actual, addresses)
		}
	}
}

func TestDNSProxyEditsPreserveOmittedCacheSettings(t *testing.T) {
	s, _ := fixture(t, true)
	routes := proxyFake{settings: make(map[string]domain.ProxyConfig)}
	s.proxy = routes
	ctx := t.Context()
	if err := s.Publish(ctx, 1); err != nil {
		t.Fatal(err)
	}
	view, err := s.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	record := domain.RecordSet{Owner: "media", Type: "A", TTL: 60, Proxy: &domain.ProxyConfig{
		Origin: "https://origin.example.test", CacheTTL: 90, CacheMode: cdndomain.CacheModeSelective,
		CachePolicy: &cdndomain.CachePolicy{Path: "/media/*", ContentType: "IMAGE/*", Extensions: []string{".JPG"}},
	}}
	if err := s.SaveRecords(ctx, view.State.Desired.Number, []domain.RecordSet{record}, true); !errors.Is(err, ErrPreparing) {
		t.Fatalf("publish new route: %v", err)
	}
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	host := "media." + strings.TrimSuffix(s.zone.Name, ".")
	want := cdndomain.CachePolicy{Path: "/media/*", ContentType: "image/*", Extensions: []string{".jpg"}}
	if policy := routes.settings[host].CachePolicy; policy == nil || !policy.Equal(want) {
		t.Fatalf("provisioned policy = %+v, want %+v", policy, want)
	}

	view, err = s.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	record.Proxy.CachePolicy = nil
	record.Proxy.CacheMode = ""
	record.Proxy.CacheTTL = 120
	if err := s.SaveRecords(ctx, view.State.Desired.Number, []domain.RecordSet{record}, true); !errors.Is(err, ErrPreparing) {
		t.Fatalf("publish TTL change: %v", err)
	}
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if config := routes.settings[host]; config.CacheTTL != 120 || config.CacheMode != cdndomain.CacheModeSelective || config.CachePolicy == nil || !config.CachePolicy.Equal(want) {
		t.Fatalf("provisioned proxy settings after TTL change: %+v", config)
	}

	view, err = s.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	record.Proxy.CacheMode = cdndomain.CacheModeProxyOnly
	if err := s.SaveRecords(ctx, view.State.Desired.Number, []domain.RecordSet{record}, true); !errors.Is(err, ErrPreparing) {
		t.Fatalf("publish mode-only change: %v", err)
	}
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if config := routes.settings[host]; config.CacheMode != cdndomain.CacheModeProxyOnly || config.CacheTTL != 120 {
		t.Fatalf("provisioned proxy settings after mode change: %+v", config)
	}
}
