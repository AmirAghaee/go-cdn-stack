package cache

import (
	"net/http"
	"testing"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn"
)

func TestSelectiveCacheAdmission(t *testing.T) {
	for name, tc := range map[string]struct {
		policy   cdn.CachePolicy
		uri      string
		mime     string
		request  map[string][]string
		response map[string][]string
		want     string
	}{
		"images anywhere":            {policy: cdn.CachePolicy{ContentType: "image/*"}, uri: "/image/123", mime: "IMAGE/JPEG; charset=utf-8", want: StatusMiss},
		"CSS excluded":               {policy: cdn.CachePolicy{ContentType: "image/*"}, uri: "/app.css", mime: "text/css", want: StatusBypass},
		"path and extension match":   {policy: cdn.CachePolicy{Path: "/media/*", ContentType: "image/*", Extensions: []string{".jpg"}}, uri: "/media/photo.JPG?v=2", mime: "image/jpeg", want: StatusMiss},
		"other image type excluded":  {policy: cdn.CachePolicy{ContentType: "image/jpeg"}, uri: "/photo.JPG", mime: "image/png", want: StatusBypass},
		"path prefix boundary":       {policy: cdn.CachePolicy{Path: "/media/*", ContentType: "image/*"}, uri: "/media-old/photo.jpg", mime: "image/jpeg", want: StatusBypass},
		"path dot segments excluded": {policy: cdn.CachePolicy{Path: "/media/*", ContentType: "image/*"}, uri: "/media/%2e%2e/photo.jpg", mime: "image/jpeg", want: StatusBypass},
		"wrong extension":            {policy: cdn.CachePolicy{Extensions: []string{".jpg", ".jpeg"}}, uri: "/logo.png", mime: "image/png", want: StatusBypass},
		"ignore query extension":     {policy: cdn.CachePolicy{Extensions: []string{".jpg"}}, uri: "/image/123?name=photo.jpg", mime: "image/jpeg", want: StatusBypass},
		"reject HTML":                {policy: cdn.CachePolicy{Extensions: []string{".jpg"}}, uri: "/photo.jpg", mime: "text/html", want: StatusBypass},
		"reject malformed type":      {policy: cdn.CachePolicy{ContentType: "image/*"}, uri: "/photo.jpg", mime: "image/jpeg; broken", want: StatusBypass},
		"private response":           {policy: cdn.CachePolicy{ContentType: "image/*"}, uri: "/photo.jpg", mime: "image/jpeg", response: map[string][]string{"Cache-Control": {"private"}}, want: StatusBypass},
		"response cookie":            {policy: cdn.CachePolicy{ContentType: "image/*"}, uri: "/photo.jpg", mime: "image/jpeg", response: map[string][]string{"Set-Cookie": {"key=value"}}, want: StatusBypass},
		"unsupported vary":           {policy: cdn.CachePolicy{ContentType: "image/*"}, uri: "/photo.jpg", mime: "image/jpeg", response: map[string][]string{"Vary": {"Accept"}}, want: StatusBypass},
		"request authorization":      {policy: cdn.CachePolicy{ContentType: "image/*"}, uri: "/photo.jpg", mime: "image/jpeg", request: map[string][]string{"Authorization": {"Bearer test"}}, want: StatusBypass},
		"request cookie":             {policy: cdn.CachePolicy{ContentType: "image/*"}, uri: "/photo.jpg", mime: "image/jpeg", request: map[string][]string{"Cookie": {"key=value"}}, want: StatusBypass},
	} {
		t.Run(name, func(t *testing.T) {
			item, err := mustCDN(t, 60).WithCachePolicy(tc.policy, "test-version")
			if err != nil {
				t.Fatal(err)
			}
			store := &fakeCacheStore{items: make(map[string]Entry)}
			upstream := originResponse("response")
			upstream.Header["Content-Type"] = []string{tc.mime}
			for name, values := range tc.response {
				upstream.Header[name] = values
			}
			origin := &fakeOrigin{responses: []OriginResponse{upstream}}
			service := NewService(fakeCDNStore{item: item}, store, origin, fakeMetrics{}, 0)
			request := Request{Method: http.MethodGet, Host: item.Domain(), URI: tc.uri, Header: tc.request}
			response := service.Handle(t.Context(), request)
			_ = readResponseBody(t, response)
			if response.CacheStatus != tc.want {
				t.Fatalf("cache outcome = %s, want %s", response.CacheStatus, tc.want)
			}
			if tc.want == StatusBypass {
				if store.begins != 0 {
					t.Fatal("ineligible response was stored")
				}
				return
			}
			cached := service.Handle(t.Context(), request)
			_ = readResponseBody(t, cached)
			if cached.CacheStatus != StatusHit || origin.calls != 1 {
				t.Fatalf("repeated request = %s, origin calls = %d", cached.CacheStatus, origin.calls)
			}
		})
	}
}

func TestCachePolicyVersionsIsolateOldEntries(t *testing.T) {
	item := mustCDN(t, 60)
	service := NewService(fakeCDNStore{item: item}, &fakeCacheStore{items: make(map[string]Entry)}, &fakeOrigin{}, fakeMetrics{}, 0)
	request := Request{Method: http.MethodGet, Host: item.Domain(), URI: "/photo.jpg?v=2"}
	for _, step := range []struct {
		version    string
		filter     string
		wantStatus string
	}{
		{version: "first", filter: "image/*", wantStatus: StatusMiss},
		{version: "second", filter: "text/css", wantStatus: StatusBypass},
		{version: "third", filter: "image/*", wantStatus: StatusMiss},
		{version: "third", filter: "image/*", wantStatus: StatusHit},
	} {
		config, err := item.WithCachePolicy(cdn.CachePolicy{ContentType: step.filter}, step.version)
		if err != nil {
			t.Fatal(err)
		}
		service.cdns = fakeCDNStore{item: config}
		response := service.Handle(t.Context(), request)
		_ = readResponseBody(t, response)
		if response.CacheStatus != step.wantStatus {
			t.Fatalf("policy %s returned %s, want %s", step.version, response.CacheStatus, step.wantStatus)
		}
	}
}
