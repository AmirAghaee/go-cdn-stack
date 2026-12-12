package application

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/domain"
)

type registryFake struct {
	zones []CatalogEntry
}

func (r *registryFake) Zones(context.Context) ([]CatalogEntry, error) {
	return slices.Clone(r.zones), nil
}

func (r *registryFake) AddZone(_ context.Context, zone domain.Zone) error {
	r.zones = append(r.zones, CatalogEntry{Zone: zone})
	return nil
}

func (r *registryFake) SetZoneStatus(_ context.Context, name string, status ZoneStatus) error {
	for i := range r.zones {
		if r.zones[i].Zone.Name == name {
			r.zones[i].Status = status
			return nil
		}
	}
	r.zones = append(r.zones, CatalogEntry{Zone: domain.Zone{Name: name}, Status: status})
	return nil
}

func (r *registryFake) RemoveZone(_ context.Context, name string) error {
	r.zones = slices.DeleteFunc(r.zones, func(entry CatalogEntry) bool { return entry.Zone.Name == name })
	return nil
}

type proxyFake struct {
	settings map[string]domain.ProxyConfig
}

func (p proxyFake) EnsureProxy(_ context.Context, host string, config domain.ProxyConfig) error {
	p.settings[host] = config
	return nil
}

func TestManagedZonesKeepIndependentRecordsAndResumeProxyPublication(t *testing.T) {
	ctx := t.Context()
	publishers := make(map[string]*testPublisher)
	factory := func(zone domain.Zone) (Publisher, error) {
		if publisher := publishers[zone.Name]; publisher != nil {
			return publisher, nil
		}
		answers, err := zone.Render(zone.Fixture(), nil, nil)
		if err != nil {
			return nil, err
		}
		publisher := &testPublisher{zone: ServedZone{Serial: 1, Answers: answers}}
		publishers[zone.Name] = publisher
		return publisher, nil
	}
	registry := &registryFake{}
	store := &testStore{}
	edge := &poolTargets{}
	routes := proxyFake{settings: make(map[string]domain.ProxyConfig)}
	newCatalog := func() *Catalog {
		t.Helper()
		catalog, err := NewCatalog(ctx, domain.LocalZone(), []string{"ns1.cdn.test", "ns2.cdn.test"}, store, registry, factory, func(context.Context, domain.Zone) error {
			return nil
		}, func(context.Context, domain.Zone) error {
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		catalog.SetProxy(edge, routes)
		return catalog
	}
	catalog := newCatalog()
	for _, name := range []string{"First.test", "second.test"} {
		if _, err := catalog.Create(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := catalog.Create(ctx, "FIRST.test."); !errors.Is(err, ErrZoneExists) {
		t.Fatalf("duplicate zone: %v", err)
	}
	first, err := catalog.Zone("first.test")
	if err != nil {
		t.Fatal(err)
	}
	second, err := catalog.Zone("second.test")
	if err != nil {
		t.Fatal(err)
	}
	firstRecord := domain.RecordSet{Owner: "www", Type: "A", TTL: 60, Values: []string{"192.0.2.10"}}
	secondRecord := domain.RecordSet{Owner: "www", Type: "A", TTL: 120, Values: []string{"192.0.2.20"}}
	if err := first.SaveRecords(ctx, 1, []domain.RecordSet{firstRecord}, true); err != nil {
		t.Fatal(err)
	}
	if err := second.SaveRecords(ctx, 1, []domain.RecordSet{secondRecord}, true); err != nil {
		t.Fatal(err)
	}
	firstRecord.Proxy = &domain.ProxyConfig{Origin: "https://origin.test", CacheTTL: 45}
	secondRecord.Proxy = &domain.ProxyConfig{Origin: "https://origin.test", CacheTTL: 0}
	if err := first.SaveRecords(ctx, 2, []domain.RecordSet{firstRecord}, true); !errors.Is(err, ErrPreparing) {
		t.Fatalf("queue first proxy: %v", err)
	}
	if err := second.SaveRecords(ctx, 2, []domain.RecordSet{secondRecord}, true); !errors.Is(err, ErrPreparing) {
		t.Fatalf("queue second proxy: %v", err)
	}

	catalog = newCatalog()
	for _, name := range []string{"first.test", "second.test"} {
		service, err := catalog.Zone(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := service.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		view, err := service.Get(ctx)
		if err != nil || !view.State.Preparing || view.State.Published.Number != 2 {
			t.Fatalf("waiting state for %s: %+v, %v", name, view.State, err)
		}
	}
	assertAddress := func(zone, address string) {
		t.Helper()
		records := publishers[zone].zone.Answers
		if !slices.ContainsFunc(records, func(answer domain.Answer) bool {
			return answer.Owner == "www."+zone && answer.Type == "A" && slices.Equal(answer.Values, []string{address})
		}) {
			t.Fatalf("%s did not serve %s: %v", zone, address, records)
		}
	}
	assertAddress("first.test.", "192.0.2.10")
	assertAddress("second.test.", "192.0.2.20")
	if routes.settings["www.first.test"] != *firstRecord.Proxy || routes.settings["www.second.test"] != *secondRecord.Proxy {
		t.Fatalf("proxy settings not isolated: %+v", routes.settings)
	}

	if err := catalog.SetChallenge(ctx, "www.second.test", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", true); err != nil {
		t.Fatal(err)
	}
	hasChallenge := func(answer domain.Answer) bool {
		return answer.Type == "TXT" && answer.Owner == "_acme-challenge.www.second.test."
	}
	if !slices.ContainsFunc(publishers["second.test."].zone.Answers, hasChallenge) || slices.ContainsFunc(publishers["first.test."].zone.Answers, hasChallenge) {
		t.Fatal("ACME challenge was not scoped to the owning zone")
	}

	edge.addresses = []string{"192.0.2.42"}
	first, err = catalog.Zone("first.test")
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	assertAddress("first.test.", "192.0.2.42")
	assertAddress("second.test.", "192.0.2.20")
	view, err := first.Get(ctx)
	if err != nil || view.State.Preparing || view.State.Published.Number != 3 {
		t.Fatalf("published state: %+v, %v", view.State, err)
	}
}

func TestDeleteZoneResumesAfterRestartAndFreesNameForRecreation(t *testing.T) {
	ctx := t.Context()
	primary := domain.LocalZone()
	store := &testStore{}
	registry := &registryFake{}
	publishers := make(map[string]*testPublisher)
	createPublisher := func(zone domain.Zone) (Publisher, error) {
		answers, err := zone.Render(zone.Fixture(), nil, nil)
		if err != nil {
			return nil, err
		}
		publisher := &testPublisher{zone: ServedZone{Serial: 1, Answers: answers}}
		publishers[zone.Name] = publisher
		return publisher, nil
	}
	dnsUnavailable := false
	var removed []string
	newCatalog := func() *Catalog {
		t.Helper()
		catalog, err := NewCatalog(ctx, primary, primary.Nameservers(), store, registry, createPublisher,
			func(context.Context, domain.Zone) error { return nil },
			func(_ context.Context, zone domain.Zone) error {
				if dnsUnavailable {
					return errors.New("PowerDNS unavailable")
				}
				removed = append(removed, zone.Name)
				return nil
			})
		if err != nil {
			t.Fatal(err)
		}
		return catalog
	}
	catalog := newCatalog()
	const victim, survivor = "delete.test.", "keep.test."
	for _, name := range []string{victim, survivor} {
		if _, err := catalog.Create(ctx, name); err != nil {
			t.Fatal(err)
		}
		service, err := catalog.Zone(name)
		if err != nil {
			t.Fatal(err)
		}
		records := []domain.RecordSet{{Owner: "www", Type: "A", TTL: 60, Values: []string{"192.0.2.20"}}}
		if err := service.SaveRecords(ctx, 1, records, true); err != nil {
			t.Fatal(err)
		}
	}
	stale, err := catalog.Zone(victim)
	if err != nil {
		t.Fatal(err)
	}
	dnsUnavailable = true
	if err := catalog.Delete(ctx, "DELETE.TEST"); !errors.Is(err, ErrDeletePending) {
		t.Fatalf("delete during PowerDNS outage: %v", err)
	}
	if err := stale.Edit(ctx, 2, nil); !errors.Is(err, ErrZoneDeleting) {
		t.Fatalf("stale edit during deletion: %v", err)
	}
	if catalog.OwnsHost("www.delete.test") {
		t.Fatal("a deleting zone must not accept ACME issuance")
	}
	if err := catalog.SetChallenge(ctx, "www.delete.test", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", false); err != nil {
		t.Fatalf("cleanup of ACME claim failed: %v", err)
	}
	if _, err := catalog.Create(ctx, victim); !errors.Is(err, ErrZoneExists) {
		t.Fatalf("recreate before deletion completed: %v", err)
	}
	catalog = newCatalog()
	if _, err := catalog.Zone(victim); !errors.Is(err, ErrZoneDeleting) {
		t.Fatalf("deletion did not survive restart: %v", err)
	}
	dnsUnavailable = false
	if err := catalog.Delete(ctx, victim); err != nil {
		t.Fatal(err)
	}
	if err := catalog.Delete(ctx, victim); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(removed, []string{victim}) {
		t.Fatalf("removed zones = %v", removed)
	}
	if _, err := store.Load(ctx, victim); !errors.Is(err, ErrMissing) {
		t.Fatalf("deleted revisions: %v", err)
	}
	if state, err := store.Load(ctx, survivor); err != nil || state.Published.Number != 2 {
		t.Fatalf("unrelated zone: %v, %v", state, err)
	}
	if _, err := catalog.Create(ctx, victim); err != nil {
		t.Fatal(err)
	}
	if err := catalog.delete(ctx, victim, stale); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.Zone(victim); err != nil {
		t.Fatalf("a stale deletion retry removed the recreated zone: %v", err)
	}
	if err := catalog.Delete(ctx, primary.Name); err != nil {
		t.Fatal(err)
	}
	catalog = newCatalog()
	if _, err := catalog.Zone(""); !errors.Is(err, ErrZoneMissing) {
		t.Fatalf("configured primary was restored on restart: %v", err)
	}
	if _, err := catalog.Create(ctx, primary.Name); err != nil {
		t.Fatalf("recreate primary: %v", err)
	}
}
