package main

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/application"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/platform/config"
)

func TestFleetEncryptionKeyFromEnvironment(t *testing.T) {
	t.Setenv("CERTIFICATE_MANAGEMENT_ENABLED", "true")
	t.Setenv("EDGE_SERVICE_TOKEN", strings.Repeat("b", 32))
	t.Setenv("JWT_SECRET", strings.Repeat("c", 32))
	t.Setenv("CERTIFICATE_ACME_DIRECTORY_URL", "http://acme.example.test/directory")

	for _, tc := range []struct {
		name, encoded, want string
	}{
		{"missing", "", "CERTIFICATE_ENCRYPTION_KEY"},
		{"malformed", "not-base64", "CERTIFICATE_ENCRYPTION_KEY"},
		{"wrong length", base64.StdEncoding.EncodeToString(make([]byte, 31)), "CERTIFICATE_ENCRYPTION_KEY"},
		{"32 bytes", base64.StdEncoding.EncodeToString(make([]byte, 32)), "certificate authority endpoints must use HTTPS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CERTIFICATE_ENCRYPTION_KEY", tc.encoded)
			_, err := configureFleet(t.Context(), config.Load(), nil, &application.Service{}, nil, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected startup error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestSharedServiceTokenDoesNotEnableCertificateManagement(t *testing.T) {
	t.Setenv("CERTIFICATE_MANAGEMENT_ENABLED", "false")
	t.Setenv("EDGE_SERVICE_TOKEN", strings.Repeat("a", 32))
	service, err := configureFleet(t.Context(), config.Load(), nil, nil, nil, nil)
	if err != nil || service != nil {
		t.Fatalf("certificate management enabled without its flag: %v", err)
	}
}
