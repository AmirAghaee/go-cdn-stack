package httpserver

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFleetInstallsOverHTTPAndKeepsPreviousOnBadBundle(t *testing.T) {
	cert, key := writeTestTLSFiles(t)
	bundlePath := filepath.Join(t.TempDir(), "bundle.pem")
	writeFixture(t, bundlePath, cert, key)
	bundle, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	goodVersion := fmt.Sprintf("%x", sha256.Sum256(bundle))
	version := goodVersion
	delivered := bundle
	token := strings.Repeat("a", 64)
	bootstrap := strings.Repeat("b", 32)
	enrolled := false
	acks := make(chan bool, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/edge/v1/certificates/enroll" {
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 3 || body["credential"] != token || body["public_ip"] != "1.1.1.1" || body["region"] != "test-region" {
				t.Errorf("unexpected enrollment payload: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			auth := r.Header.Get("Authorization")
			if !enrolled && auth == "Bearer "+bootstrap {
				enrolled = true
			} else if auth != "" || !enrolled {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !enrolled || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("X-Edge-ID") != "edge-a" {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.URL.Path == "/edge/v1/certificates" {
			_ = json.NewEncoder(w).Encode([]certificateNotice{{Hostname: "app.cdn.test", Version: version}})
			return
		}
		if r.Method == http.MethodGet {
			_, _ = w.Write(delivered)
			return
		}
		var ack struct {
			Failure bool `json:"failure"`
		}
		if err := json.NewDecoder(r.Body).Decode(&ack); err != nil {
			t.Error(err)
		}
		acks <- ack.Failure
		w.WriteHeader(204)
	}))
	defer server.Close()
	cache := t.TempDir()
	service, config, err := NewCertificateFleet(server.URL, "edge-a", token, cache, cert, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ConfigureEnrollment(bootstrap, "1.1.1.1", "test-region", nil); err != nil {
		t.Fatal(err)
	}
	if err := service.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if <-acks {
		t.Fatal("successful activation reported failure")
	}
	hello := &tls.ClientHelloInfo{ServerName: "app.cdn.test"}
	prev, err := config.GetCertificate(hello)
	if err != nil {
		t.Fatal(err)
	}
	version, delivered = strings.Repeat("a", 64), []byte("invalid pem")
	if err := service.sync(t.Context()); err == nil {
		t.Fatal("invalid material was accepted")
	}
	if !<-acks {
		t.Fatal("failed activation reported success")
	}
	if got, err := config.GetCertificate(hello); err != nil || got != prev {
		t.Fatal("rejected rotation replaced the active pair")
	}
	_, restored, err := NewCertificateFleet(server.URL, "edge-a", token, cache, cert, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restored.GetCertificate(hello); err != nil {
		t.Fatal("last-known-good pair was not restored", err)
	}
}

func writeFixture(t *testing.T, path string, files ...string) {
	t.Helper()
	var data []byte
	for _, file := range files {
		contents, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, contents...)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
