package httpserver

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn"
)

type AppliedRoutes interface {
	FindByDomain(string) (cdn.CDN, bool)
}

func ObserveRoute(routes AppliedRoutes, token string) http.HandlerFunc {
	return requireServiceToken(token, func(w http.ResponseWriter, r *http.Request) {
		hash := appliedRouteHash(routes, r.URL.Query().Get("hostname"))
		if hash == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if _, err := fmt.Fprintf(w, `{"hash":"%s"}`, hash); err != nil {
			return
		}
	})
}

func appliedRouteHash(routes AppliedRoutes, host string) string {
	item, ok := routes.FindByDomain(host)
	if !ok || !item.IsActive() {
		return ""
	}
	// The panel computes the same tuple from its desired route.
	tuple := fmt.Sprintf("%q\n%q\n%q\n%t\n%d", item.ID(), item.Domain(), strings.TrimRight(item.Origin(), "/"), item.IsActive(), item.CacheTTL())
	if version := item.CachePolicyVersion(); version != "" {
		tuple += fmt.Sprintf("\n%q", version)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(tuple)))
}

func requireServiceToken(token string, handler http.HandlerFunc) http.HandlerFunc {
	expected := sha256.Sum256([]byte("Bearer " + token))
	return func(w http.ResponseWriter, r *http.Request) {
		candidate := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		if token == "" || subtle.ConstantTimeCompare(expected[:], candidate[:]) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		handler(w, r)
	}
}
