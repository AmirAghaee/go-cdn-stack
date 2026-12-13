package cache

import (
	"errors"
	"testing"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn"
)

func TestPurgeDetachesOnlyMatchingFlights(t *testing.T) {
	cdnRoute, err := cdn.New("route", "cdn.example", "https://origin.example", true, 60)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{}
	matchingKey := cacheKey(cdnRoute, "/asset?a=1", nil)
	unrelatedKey := cacheKey(cdnRoute, "/asset?a=2", nil)
	old, _ := service.flights.join(matchingKey)
	unrelated, _ := service.flights.join(unrelatedKey)
	if err := service.InvalidateFills("cdn.example", "/asset?a=1", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-old.done:
	default:
		t.Fatal("purged flight still blocks requests")
	}
	select {
	case <-unrelated.done:
		t.Fatal("purge detached an unrelated query")
	default:
	}
	fresh, leader := service.flights.join(matchingKey)
	if !leader {
		t.Fatal("purged flight still owns the cache key")
	}
	store := &fakeCacheStore{}
	pending := flightEntry{PendingEntry: &fakePendingEntry{store: store}, group: &service.flights, key: matchingKey, flight: old}
	if err := pending.Commit(); !errors.Is(err, errFillPurged) || store.aborts != 1 {
		t.Fatalf("pre-purge fill commit: %v, aborts: %d", err, store.aborts)
	}
	service.flights.finish(matchingKey, old)
	if got, leader := service.flights.join(matchingKey); leader || got != fresh {
		t.Fatal("finishing an old flight released a fresh flight")
	}
}
