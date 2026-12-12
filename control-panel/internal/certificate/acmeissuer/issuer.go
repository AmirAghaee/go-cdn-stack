package acmeissuer

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate"
	"golang.org/x/crypto/acme"
)

type DNS interface {
	SetChallenge(context.Context, string, string, bool) error
}

type Visibility interface {
	WaitTXT(context.Context, string, string) error
}

type Issuer struct {
	client     *acme.Client
	dns        DNS
	visibility Visibility
	state      State
	rootURL    string
	registered bool
}

type State interface {
	LoadAccount(context.Context, string) ([]byte, error)
	// SaveAccount returns the committed key, which may have been created by another caller.
	SaveAccount(context.Context, string, []byte) ([]byte, error)
	PendingChallenge(context.Context) (certificate.ACMEChallenge, error)
	SaveChallenge(context.Context, certificate.ACMEChallenge) error
	ClearChallenge(context.Context, certificate.ACMEChallenge) error
}

func New(ctx context.Context, directory, rootURL string, state State, httpClient *http.Client, dns DNS, visibility Visibility) (*Issuer, error) {
	key, err := loadAccountKey(ctx, directory, state)
	if err != nil {
		return nil, err
	}
	return &Issuer{
		client: &acme.Client{DirectoryURL: directory, Key: key, HTTPClient: httpClient},
		dns:    dns, visibility: visibility, state: state, rootURL: rootURL,
	}, nil
}

func loadAccountKey(ctx context.Context, directory string, state State) (*ecdsa.PrivateKey, error) {
	data, err := state.LoadAccount(ctx, directory)
	if err != nil {
		return nil, fmt.Errorf("load ACME account key: %w", err)
	}
	if len(data) == 0 {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		candidate, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			return nil, err
		}
		data, err = state.SaveAccount(ctx, directory, candidate)
		if err != nil {
			return nil, fmt.Errorf("persist ACME account key: %w", err)
		}
	}
	key, err := x509.ParseECPrivateKey(data)
	if err != nil {
		return nil, fmt.Errorf("parse ACME account key: %w", err)
	}
	return key, nil
}

func (i *Issuer) Cleanup(ctx context.Context) error {
	entry, err := i.state.PendingChallenge(ctx)
	if err != nil {
		return fmt.Errorf("read ACME cleanup journal: %w", err)
	}
	if entry == (certificate.ACMEChallenge{}) {
		return nil
	}
	return i.clearChallenge(ctx, entry)
}

func (i *Issuer) clearChallenge(ctx context.Context, entry certificate.ACMEChallenge) error {
	if err := i.dns.SetChallenge(ctx, entry.Hostname, entry.Value, false); err != nil {
		return fmt.Errorf("remove ACME TXT value: %w", err)
	}
	if err := i.state.ClearChallenge(ctx, entry); err != nil {
		return fmt.Errorf("clear ACME cleanup journal: %w", err)
	}
	return nil
}

func (i *Issuer) Issue(ctx context.Context, host string) (material certificate.Material, returnErr error) {
	if !i.registered {
		_, err := i.client.Register(ctx, &acme.Account{}, acme.AcceptTOS)
		if err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
			return material, fmt.Errorf("register ACME account: %w", err)
		}
		i.registered = true
	}
	order, err := i.client.AuthorizeOrder(ctx, acme.DomainIDs(host))
	if err != nil {
		return material, fmt.Errorf("create ACME order: %w", err)
	}
	if len(order.AuthzURLs) != 1 {
		return material, fmt.Errorf("expected one ACME authorization")
	}
	entry, err := i.authorize(ctx, host, order.AuthzURLs[0])
	if entry != (certificate.ACMEChallenge{}) {
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
			defer cancel()
			returnErr = errors.Join(returnErr, i.clearChallenge(cleanup, entry))
		}()
	}
	if err != nil {
		return material, err
	}
	ready, err := i.client.WaitOrder(ctx, order.URI)
	if err != nil {
		return material, fmt.Errorf("wait for ACME order: %w", err)
	}
	if ready.FinalizeURL == "" {
		return material, fmt.Errorf("ready ACME order has no finalization URL")
	}
	return i.finalize(ctx, host, ready)
}

func (i *Issuer) authorize(ctx context.Context, host, authorizationURL string) (certificate.ACMEChallenge, error) {
	auth, err := i.client.GetAuthorization(ctx, authorizationURL)
	if err != nil {
		return certificate.ACMEChallenge{}, fmt.Errorf("read ACME authorization: %w", err)
	}
	if auth.Identifier.Type != "dns" || auth.Identifier.Value != host || auth.Wildcard {
		return certificate.ACMEChallenge{}, fmt.Errorf("unexpected ACME authorization identifier")
	}
	if auth.Status == acme.StatusValid {
		return certificate.ACMEChallenge{}, nil
	}
	index := slices.IndexFunc(auth.Challenges, func(challenge *acme.Challenge) bool { return challenge.Type == "dns-01" })
	if index < 0 {
		return certificate.ACMEChallenge{}, fmt.Errorf("ACME authorization has no DNS-01 challenge")
	}
	challenge := auth.Challenges[index]
	value, err := i.client.DNS01ChallengeRecord(challenge.Token)
	if err != nil {
		return certificate.ACMEChallenge{}, fmt.Errorf("compute ACME DNS proof: %w", err)
	}
	entry := certificate.ACMEChallenge{Hostname: host, Value: value}
	if err := i.state.SaveChallenge(ctx, entry); err != nil {
		return certificate.ACMEChallenge{}, fmt.Errorf("persist ACME cleanup journal: %w", err)
	}
	if err := i.dns.SetChallenge(ctx, host, value, true); err != nil {
		return entry, fmt.Errorf("publish ACME TXT value: %w", err)
	}
	if err := i.visibility.WaitTXT(ctx, host, value); err != nil {
		return entry, fmt.Errorf("verify authoritative ACME TXT value: %w", err)
	}
	if _, err := i.client.Accept(ctx, challenge); err != nil {
		return entry, fmt.Errorf("request ACME DNS validation: %w", err)
	}
	if _, err := i.client.WaitAuthorization(ctx, authorizationURL); err != nil {
		return entry, fmt.Errorf("wait for ACME validation: %w", err)
	}
	return entry, nil
}

func (i *Issuer) finalize(ctx context.Context, host string, order *acme.Order) (certificate.Material, error) {
	var material certificate.Material
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return material, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{host}}, key)
	if err != nil {
		return material, err
	}
	chain, _, err := i.client.CreateCertFromOrder(ctx, order, csr, true)
	if err != nil {
		return material, fmt.Errorf("finalize ACME order: %w", err)
	}
	for _, der := range chain {
		material.Bundle = append(material.Bundle, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return material, err
	}
	material.Bundle = append(material.Bundle, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})...)
	if i.rootURL != "" {
		material.Root, err = i.readRoot(ctx)
		if err != nil {
			return material, err
		}
	}
	pair, err := certificate.VerifyBundle(material.Bundle, host, material.Root)
	if err != nil {
		return material, err
	}
	material.Expiry = pair.Leaf.NotAfter.UTC()
	return material, nil
}

func (i *Issuer) readRoot(ctx context.Context) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, i.rootURL, nil)
	if err != nil {
		return nil, err
	}
	response, err := i.client.HTTPClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("read local ACME root: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("local ACME root returned HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil || len(data) == 0 {
		return nil, fmt.Errorf("local ACME server returned no readable root certificate")
	}
	return data, nil
}
