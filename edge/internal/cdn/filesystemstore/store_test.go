package filesystemstore

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn"
)

func TestSaveAndLoadSnapshot(t *testing.T) {
	item, err := cdn.New("id", "CDN.Example", "http://origin.example", true, 60)
	if err != nil {
		t.Fatal(err)
	}
	item, err = item.WithCachePolicy(cdn.CachePolicy{Path: "/media/*", ContentType: "image/*", Extensions: []string{".jpg"}}, "test-version")
	if err != nil {
		t.Fatal(err)
	}
	store := New(filepath.Join(t.TempDir(), "snapshots", "cdns.json"))
	if err := store.Save(context.Background(), []cdn.CDN{item}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	items, err := store.Load(context.Background())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(items) != 1 || items[0].Domain() != "cdn.example" || items[0].Origin() != item.Origin() {
		t.Fatalf("Load() = %#v", items)
	}
	loaded := items[0]
	if loaded.CachePolicyVersion() != "test-version" || !loaded.MatchesCachePath("/media/sample.JPG?x=1") ||
		loaded.MatchesCachePath("/sample.jpg") || loaded.MatchesCachePath("/media/sample.png") ||
		!loaded.MatchesContentType("image/jpeg") || loaded.MatchesContentType("text/css") {
		t.Fatalf("unexpected restored cache policy: %+v", loaded.CachePolicy())
	}
}

func TestCacheModesSurviveSnapshotRestart(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "cdns.json")
	data := []byte(`[
		{"id":"legacy-proxy","domain":"proxy.example","origin":"https://origin.example","is_active":true,"cache_ttl":0},
		{"id":"legacy-cache","domain":"cache.example","origin":"https://origin.example","is_active":true,"cache_ttl":60},
		{"id":"explicit","domain":"explicit.example","origin":"https://origin.example","is_active":true,"cache_ttl":90,"cache_mode":"proxy_only","cache_policy_version":"new-version"}
	]`)
	if err := os.WriteFile(filename, data, 0600); err != nil {
		t.Fatal(err)
	}
	store := New(filename)
	items, err := store.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(t.Context(), items); err != nil {
		t.Fatal(err)
	}
	items, err = New(filename).Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || !items[0].ProxyOnly() || items[1].ProxyOnly() ||
		!items[2].ProxyOnly() || items[2].CacheTTL() != 90 || items[2].CacheMode() != cdn.CacheModeProxyOnly {
		t.Fatalf("effective modes changed on restart: %+v", items)
	}
}
