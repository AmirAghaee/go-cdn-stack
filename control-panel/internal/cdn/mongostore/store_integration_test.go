package mongostore

import (
	"context"
	"crypto/rand"
	"os"
	"testing"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func TestCachePolicyMigrationAndVersioning(t *testing.T) {
	uri := os.Getenv("CDN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("requires a disposable MongoDB instance")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	db := client.Database("cdn_test_" + rand.Text())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := db.Drop(ctx); err != nil {
			t.Error(err)
		}
		if err := client.Disconnect(ctx); err != nil {
			t.Error(err)
		}
	})
	store := New(db)
	base := cdn.CDN{Domain: "cdn.example.test", Origin: "https://origin.example.test", IsActive: true, CacheTTL: 90}
	if _, err := store.EnsureActive(ctx, &base); err != nil {
		t.Fatal(err)
	}
	lookup := func() *cdn.CDN {
		t.Helper()
		item, err := store.FindByHostname(ctx, base.Domain)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	legacy := lookup()
	if legacy.CachePolicy != nil || legacy.CachePolicyVersion != "" {
		t.Fatal("legacy route should start with the default policy")
	}

	images := domain.CachePolicy{ContentType: "image/*"}
	configured := base
	configured.CachePolicy = &images
	if err := store.Update(ctx, legacy.ID, &configured); err != nil {
		t.Fatal(err)
	}
	first := lookup()
	if first.CachePolicy == nil || !first.CachePolicy.Equal(images) || first.CachePolicyVersion == "" {
		t.Fatalf("unexpected stored policy: %+v", first)
	}

	base.CacheTTL++
	if _, err := store.EnsureActive(ctx, &base); err != nil {
		t.Fatal(err)
	}
	configured.CacheTTL = base.CacheTTL
	if _, err := store.EnsureActive(ctx, &configured); err != nil {
		t.Fatal(err)
	}
	unchanged := lookup()
	if unchanged.CachePolicyVersion != first.CachePolicyVersion || unchanged.CacheTTL != base.CacheTTL {
		t.Fatalf("DNS update changed an existing policy version: %+v", unchanged)
	}

	cleared := base
	cleared.CachePolicy = &domain.CachePolicy{}
	if _, err := store.EnsureActive(ctx, &cleared); err != nil {
		t.Fatal(err)
	}
	second := lookup()
	if second.CachePolicy == nil || !second.CachePolicy.Equal(domain.CachePolicy{}) || second.CachePolicyVersion == first.CachePolicyVersion {
		t.Fatalf("clearing the policy did not create a new version: %+v", second)
	}
	if _, err := store.EnsureActive(ctx, &configured); err != nil {
		t.Fatal(err)
	}
	restored := lookup()
	if restored.CachePolicyVersion == first.CachePolicyVersion || restored.CachePolicyVersion == second.CachePolicyVersion {
		t.Fatalf("restoring an earlier policy reused its version: %+v", restored)
	}

	configured.CacheMode = domain.CacheModeProxyOnly
	configured.CachePolicy = nil
	if err := store.Update(ctx, legacy.ID, &configured); err != nil {
		t.Fatal(err)
	}
	proxy := lookup()
	if proxy.CacheMode != domain.CacheModeProxyOnly || proxy.CachePolicyVersion == restored.CachePolicyVersion {
		t.Fatalf("explicit proxy-only mode reused an older policy version: %+v", proxy)
	}
	if _, err := store.EnsureActive(ctx, &base); err != nil {
		t.Fatal(err)
	}
	unchangedProxy := lookup()
	if unchangedProxy.CacheMode != domain.CacheModeProxyOnly || unchangedProxy.CachePolicyVersion != proxy.CachePolicyVersion {
		t.Fatalf("legacy update changed the proxy-only setting: %+v", unchangedProxy)
	}
	configured.CacheMode = domain.CacheModeSelective
	if err := store.Update(ctx, legacy.ID, &configured); err != nil {
		t.Fatal(err)
	}
	back := lookup()
	if back.CachePolicyVersion == proxy.CachePolicyVersion || back.CachePolicyVersion == restored.CachePolicyVersion {
		t.Fatalf("switching out of proxy-only mode reused an older version: %+v", back)
	}
}
