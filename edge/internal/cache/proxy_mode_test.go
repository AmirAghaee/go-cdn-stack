package cache

import (
	"net/http"
	"testing"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn"
)

func TestExplicitProxyOnlyBypassesWarmCache(t *testing.T) {
	item := mustCDN(t, 60)
	store := &fakeCacheStore{items: make(map[string]Entry)}
	redirect := originResponse("redirect response")
	redirect.StatusCode = http.StatusTemporaryRedirect
	redirect.Header["Location"] = []string{"/redirected"}
	origin := &fakeOrigin{responses: []OriginResponse{
		originResponse("cached response"), originResponse("fresh response"), redirect, originResponse("after proxy mode"),
	}}
	service := NewService(fakeCDNStore{item: item}, store, origin, fakeMetrics{}, 0)
	request := Request{Method: http.MethodGet, Host: item.Domain(), URI: "/image.jpg"}

	warm := service.Handle(t.Context(), request)
	_ = readResponseBody(t, warm)
	if warm.CacheStatus != StatusMiss || len(store.items) != 1 {
		t.Fatalf("warm request returned %s and stored %d entries", warm.CacheStatus, len(store.items))
	}
	gets, begins := store.gets, store.begins

	proxy := cacheModeRoute(t, item, cdn.CacheModeProxyOnly, "proxy-version")
	service.cdns = fakeCDNStore{item: proxy}
	for _, want := range []struct {
		status int
		body   string
	}{
		{http.StatusOK, "fresh response"},
		{http.StatusTemporaryRedirect, "redirect response"},
	} {
		response := service.Handle(t.Context(), request)
		body := readResponseBody(t, response)
		if response.CacheStatus != StatusBypass || response.StatusCode != want.status || body != want.body {
			t.Fatalf("proxy response = %d %s %q", response.StatusCode, response.CacheStatus, body)
		}
		if want.status == http.StatusTemporaryRedirect && firstHeader(response.Header, "Location") != "/redirected" {
			t.Fatal("proxy dropped the origin redirect location")
		}
	}
	cacheOnly := request
	cacheOnly.Header = map[string][]string{"Cache-Control": {"only-if-cached"}}
	response := service.Handle(t.Context(), cacheOnly)
	_ = readResponseBody(t, response)
	if response.StatusCode != http.StatusGatewayTimeout || origin.calls != 3 || store.gets != gets || store.begins != begins {
		t.Fatalf("proxy-only mode touched cache or forwarded only-if-cached: status=%d, origin=%d, gets=%d, begins=%d",
			response.StatusCode, origin.calls, store.gets, store.begins)
	}

	service.cdns = fakeCDNStore{item: cacheModeRoute(t, item, cdn.CacheModeStandard, "standard-version")}
	response = service.Handle(t.Context(), request)
	body := readResponseBody(t, response)
	if response.CacheStatus != StatusMiss || body != "after proxy mode" {
		t.Fatalf("returning to standard cache returned %s %q", response.CacheStatus, body)
	}
}

func TestStandardCacheKeepsSelectiveFiltersDormant(t *testing.T) {
	item := mustCDN(t, 60)
	item, err := item.WithCachePolicy(cdn.CachePolicy{Path: "/media/*", ContentType: "image/jpeg"}, "policy-version")
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeCacheStore{items: make(map[string]Entry)}
	request := Request{Method: http.MethodGet, Host: item.Domain(), URI: "/logo.png"}
	service := NewService(fakeCDNStore{item: cacheModeRoute(t, item, cdn.CacheModeStandard, "standard-version")}, store, &fakeOrigin{}, fakeMetrics{}, 0)
	response := service.Handle(t.Context(), request)
	_ = readResponseBody(t, response)
	if response.CacheStatus != StatusMiss || store.begins != 1 {
		t.Fatalf("standard cache applied selective filters, response = %s", response.CacheStatus)
	}
	service.cdns = fakeCDNStore{item: cacheModeRoute(t, item, cdn.CacheModeSelective, "selective-version")}
	response = service.Handle(t.Context(), request)
	_ = readResponseBody(t, response)
	if response.CacheStatus != StatusBypass || store.begins != 1 {
		t.Fatalf("selective cache failed to restore saved filters, response = %s", response.CacheStatus)
	}
}

func cacheModeRoute(t *testing.T, item cdn.CDN, mode cdn.CacheMode, version string) cdn.CDN {
	t.Helper()
	item, err := item.WithCachePolicy(item.CachePolicy(), version)
	if err != nil {
		t.Fatal(err)
	}
	item, err = item.WithCacheMode(mode)
	if err != nil {
		t.Fatal(err)
	}
	return item
}
