package filesystemstore

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cache"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cachepurge/domain"
)

func TestFleetPurgeExactVariantsAndRestart(t *testing.T) {
	dir := t.TempDir()
	store, err := New(dir, time.Hour, fakeStorageMetrics{})
	if err != nil {
		t.Fatal(err)
	}
	uri := "/a%2fb?a=1&b=2"
	selected := []string{
		purgeTestKey("cdn.example", uri, ""),
		purgeTestKey("cdn.example", uri, "gzip"),
		purgeTestKey("cdn.example", uri, "br"),
	}
	unaffected := []string{
		purgeTestKey("cdn.example", "/a%2fb?b=2&a=1", ""),
		purgeTestKey("other.example", uri, ""),
	}
	for _, key := range append(selected, unaffected...) {
		writePurgeObject(t, store, key)
	}
	op := domain.Operation{ID: strings.Repeat("a", 32), Hostname: "cdn.example", URI: uri}
	if err := store.ApplyPurge(t.Context(), op); err != nil {
		t.Fatal(err)
	}
	for _, key := range selected {
		assertPurgeObject(t, store, key, false)
	}
	for _, key := range unaffected {
		assertPurgeObject(t, store, key, true)
	}
	// A duplicate received before the acknowledgement must preserve a fresh fill.
	writePurgeObject(t, store, selected[0])
	store.Close()
	reopened, err := New(dir, time.Hour, fakeStorageMetrics{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.RecoverPurge(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Load(); err != nil {
		t.Fatal(err)
	}
	if err := reopened.ApplyPurge(t.Context(), op); err != nil {
		t.Fatal(err)
	}
	assertPurgeObject(t, reopened, selected[0], true)
	for _, key := range selected[1:] {
		assertPurgeObject(t, reopened, key, false)
	}
	previous, applied, err := reopened.PurgeReceipt()
	if err != nil || !applied || previous != op {
		t.Fatalf("receipt = %+v, %v, %v", previous, applied, err)
	}
}

func TestFleetPurgeRecoversBeforeLoadingCache(t *testing.T) {
	dir := t.TempDir()
	store, err := New(dir, time.Hour, fakeStorageMetrics{})
	if err != nil {
		t.Fatal(err)
	}
	selected := purgeTestKey("cdn.example", "/asset?q=1", "gzip")
	unaffected := purgeTestKey("other.example", "/asset?q=1", "gzip")
	writePurgeObject(t, store, selected)
	writePurgeObject(t, store, unaffected)
	if err := store.savePurgeReceipt(purgeReceipt{ID: strings.Repeat("b", 32), Hostname: "cdn.example"}); err != nil {
		t.Fatal(err)
	}
	store.Close()
	reopened, err := New(dir, time.Hour, fakeStorageMetrics{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.RecoverPurge(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Load(); err != nil {
		t.Fatal(err)
	}
	assertPurgeObject(t, reopened, selected, false)
	assertPurgeObject(t, reopened, unaffected, true)
}

func writePurgeObject(t *testing.T, store *Store, key string) {
	t.Helper()
	pending, err := store.Begin(key, cache.EntryMetadata{StoredAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour), StatusCode: 200})
	if err != nil {
		t.Fatal(err)
	}
	defer pending.Abort()
	if _, err := fmt.Fprint(pending, "asset"); err != nil {
		t.Fatal(err)
	}
	if err := pending.Commit(); err != nil {
		t.Fatal(err)
	}
}

func assertPurgeObject(t *testing.T, store *Store, key string, expected bool) {
	t.Helper()
	entry, found := store.Get(key)
	if found {
		_ = entry.Body.Close()
	}
	if found != expected {
		t.Errorf("Get(%q): found %v, want %v", key, found, expected)
	}
}
