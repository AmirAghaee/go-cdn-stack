package main

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/platform/config"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/platform/httpserver"
)

func configureFleet(cfg *config.Config) (*httpserver.CertificateFleet, *tls.Config, error) {
	if !cfg.CertificateManagementEnabled {
		return nil, nil, nil
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Timeout: 8 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	identity, err := loadEdgeIdentity(cfg.CertificateCacheDir, cfg.CertificateEdgeID)
	if err != nil {
		return nil, nil, err
	}
	return httpserver.NewCertificateFleet(cfg.ControlPanelURL, identity.ID, identity.Credential, cfg.CertificateCacheDir, cfg.CertificateIssuingCA, client)
}

type edgeIdentity struct {
	ID         string `json:"id"`
	Credential string `json:"credential"`
}

func loadEdgeIdentity(dir, configuredID string) (edgeIdentity, error) {
	if dir == "" {
		return edgeIdentity{}, errors.New("certificate cache directory is required for edge identity")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return edgeIdentity{}, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return edgeIdentity{}, err
	}
	path := filepath.Join(dir, "identity.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := createEdgeIdentity(dir, path, configuredID); err != nil {
			return edgeIdentity{}, err
		}
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return edgeIdentity{}, err
	}
	var identity edgeIdentity
	if err := json.Unmarshal(data, &identity); err != nil {
		return edgeIdentity{}, errors.New("invalid persisted edge identity")
	}
	_, err = hex.DecodeString(identity.Credential)
	if identity.ID == "" || len(identity.Credential) != 64 || err != nil || configuredID != "" && configuredID != identity.ID {
		return edgeIdentity{}, errors.New("persisted edge identity is invalid or does not match the configured edge ID")
	}
	return identity, nil
}

func createEdgeIdentity(dir, path, id string) error {
	if id == "" {
		id = "edge-" + rand.Text()
	}
	var secret [32]byte
	rand.Read(secret[:])
	file, err := os.CreateTemp(dir, ".edge-identity-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(edgeIdentity{ID: id, Credential: hex.EncodeToString(secret[:])})
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	// Publish only a complete identity, preserving a concurrent writer's identity.
	if err := os.Link(file.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}
