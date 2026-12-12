package fleet

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate"
)

var (
	ErrMissing      = errors.New("certificate request not found")
	ErrInvalid      = errors.New("invalid certificate request")
	ErrConflict     = errors.New("certificate state changed")
	ErrUnauthorized = errors.New("invalid edge credentials")
)

const (
	Subject     = "edge.certificates.changed.v1"
	renewBefore = 10 * 24 * time.Hour
	warnBefore  = 5 * 24 * time.Hour
)

type Activation struct {
	Version    string
	Failure    bool
	RouteHash  string
	ReportedAt time.Time
}

type Node struct {
	ID       string
	PublicIP string
	Region   string
	Digest   []byte
	SeenAt   time.Time
}

type Registry interface {
	Enroll(context.Context, Node, bool) error
	Node(context.Context, string) (Node, error)
	Nodes(context.Context) ([]Node, error)
}

func ValidIdentity(id string) bool {
	if len(id) == 0 || len(id) > 63 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (s *Service) Enroll(ctx context.Context, id, credential, bootstrap string, location Location) error {
	if !ValidIdentity(id) || !validCredential(credential) {
		return ErrUnauthorized
	}
	digest := sha256.Sum256([]byte(credential))
	if subtle.ConstantTimeCompare(digest[:], s.bootstrap[:]) == 1 {
		return ErrUnauthorized
	}
	proof := sha256.Sum256([]byte(bootstrap))
	allowCreate := subtle.ConstantTimeCompare(proof[:], s.bootstrap[:]) == 1
	node := Node{ID: id, Digest: digest[:], SeenAt: s.now().UTC()}
	node.PublicIP, node.Region = location.PublicIP, location.Region
	if node.PublicIP != "" && !publicIPv4(node.PublicIP) {
		return fmt.Errorf("%w: public IP must be a publicly routable IPv4 address", ErrInvalid)
	}
	if node.Region != "" && !ValidIdentity(node.Region) {
		return fmt.Errorf("%w: invalid edge region", ErrInvalid)
	}
	return s.registry.Enroll(ctx, node, allowCreate)
}

func validCredential(value string) bool {
	_, err := hex.DecodeString(value)
	return len(value) == 64 && err == nil
}

func (s *Service) Authenticate(ctx context.Context, id, credential string) (Node, error) {
	if !ValidIdentity(id) || !validCredential(credential) {
		return Node{}, ErrUnauthorized
	}
	node, err := s.registry.Node(ctx, id)
	if err != nil {
		return Node{}, err
	}
	digest := sha256.Sum256([]byte(credential))
	if subtle.ConstantTimeCompare(digest[:], node.Digest) != 1 {
		return Node{}, ErrUnauthorized
	}
	return node, nil
}

const ReportTTL = 90 * time.Second

func (n Node) Online(now time.Time) bool {
	return now.Before(n.SeenAt.Add(ReportTTL))
}

type Job struct {
	Host                            string
	Status, Version                 string
	Expiry, PreviousExpiry, RetryAt time.Time
	Failures                        int
	Bundle                          []byte
	Applied                         map[string]Activation
	Lease                           string
}

type Store interface {
	Create(context.Context, Job) error
	Get(context.Context, string) (Job, error)
	List(context.Context) ([]Job, error)
	Claim(context.Context, Job, time.Time) error
	SaveAttempt(context.Context, Job, string) error
	Acknowledge(context.Context, string, Node, Activation) error
}

type Routes interface {
	Hash(context.Context, string) (string, error)
}
type Notify func(host, version string, edges []string) error

type Service struct {
	store     Store
	issuer    certificate.Issuer
	routes    Routes
	probe     PublicTLS
	registry  Registry
	bootstrap [sha256.Size]byte
	notify    Notify
	now       func() time.Time
}

func New(store Store, issuer certificate.Issuer, routes Routes, registry Registry, token string, notify Notify) *Service {
	return &Service{store: store, issuer: issuer, routes: routes, registry: registry, bootstrap: sha256.Sum256([]byte(token)), notify: notify, now: time.Now}
}

func (s *Service) Request(ctx context.Context, hostname string) error {
	hostname = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(hostname)), ".")
	if !validHost(hostname) {
		return ErrInvalid
	}
	hash, err := s.routes.Hash(ctx, hostname)
	if err != nil {
		return err
	}
	if hash == "" {
		return ErrInvalid
	}
	return s.store.Create(ctx, Job{Host: hostname, Status: "queued"})
}

func validHost(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

type NodeStatus struct {
	ID       string
	PublicIP string
	Region   string
	SeenAt   time.Time
	Online   bool
}

type JobStatus struct {
	Job
	States  map[string]string
	Warning bool
}

type Status struct {
	Nodes        []NodeStatus
	Certificates []JobStatus
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	nodes, err := s.registry.Nodes(ctx)
	if err != nil {
		return Status{}, err
	}
	jobs, err := s.store.List(ctx)
	if err != nil {
		return Status{}, err
	}
	now := s.now()
	var status Status
	for _, node := range nodes {
		status.Nodes = append(status.Nodes, NodeStatus{ID: node.ID, PublicIP: node.PublicIP, Region: node.Region, SeenAt: node.SeenAt, Online: node.Online(now)})
	}
	for _, job := range jobs {
		states := map[string]string{}
		for _, node := range nodes {
			state := "pending"
			ack := job.Applied[node.ID]
			switch {
			case !node.Online(now):
				state = "offline"
			case job.Version != "" && ack.Version == job.Version && now.Before(ack.ReportedAt.Add(ReportTTL)):
				if ack.Failure {
					state = "failed"
				} else if ack.RouteHash != "" && now.Before(job.Expiry) {
					state = "active"
				}
			}
			states[node.ID] = state
		}
		status.Certificates = append(status.Certificates, JobStatus{Job: job, States: states, Warning: s.Warning(job, nodes)})
	}
	return status, nil
}

func (s *Service) Manifest(ctx context.Context) ([]Job, error) {
	jobs, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(jobs, func(job Job) bool { return job.Version == "" }), nil
}

func (s *Service) Bundle(ctx context.Context, host, version string) ([]byte, error) {
	job, err := s.store.Get(ctx, host)
	if err != nil {
		return nil, err
	}
	if job.Version == "" || job.Version != version {
		return nil, ErrMissing
	}
	return job.Bundle, nil
}

func (s *Service) Ack(ctx context.Context, edge Node, host string, value Activation) error {
	if value.RouteHash != "" && !validCredential(value.RouteHash) {
		return ErrInvalid
	}
	value.ReportedAt = s.now().UTC()
	return s.store.Acknowledge(ctx, host, edge, value)
}

func (s *Service) Warning(job Job, nodes []Node) bool {
	deadline := job.Expiry
	for _, node := range nodes {
		if ack := job.Applied[node.ID]; ack.Version != job.Version || ack.Failure || ack.RouteHash == "" {
			if !job.PreviousExpiry.IsZero() {
				deadline = job.PreviousExpiry
			}
			break
		}
	}
	return !deadline.IsZero() && !s.now().Before(deadline.Add(-warnBefore))
}

func (s *Service) Run(ctx context.Context, onError func(error)) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		s.reconcile(ctx, onError)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) reconcile(ctx context.Context, onError func(error)) {
	cleanupCtx, stop := context.WithTimeout(ctx, 12*time.Second)
	err := s.issuer.Cleanup(cleanupCtx)
	stop()
	if err != nil {
		if ctx.Err() == nil {
			onError(err)
		}
		return
	}
	listCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	jobs, err := s.store.List(listCtx)
	cancel()
	if err != nil {
		onError(err)
		return
	}
	for _, job := range jobs {
		now := s.now()
		if !due(job, now) {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if err := s.issue(ctx, job); err != nil && ctx.Err() == nil {
			onError(err)
		}
	}
}

func due(job Job, now time.Time) bool {
	return !now.Before(job.RetryAt) && (job.Expiry.IsZero() || !now.Before(job.Expiry.Add(-renewBefore)))
}

func (s *Service) issue(ctx context.Context, job Job) error {
	previous := job.Version
	job.Status = "validating_dns"
	job.Lease = cryptorand.Text()
	save := func() error {
		attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return s.store.SaveAttempt(attempt, job, previous)
	}
	claim, release := context.WithTimeout(ctx, 10*time.Second)
	err := s.store.Claim(claim, job, s.now())
	release()
	if errors.Is(err, ErrConflict) {
		return nil
	}
	if err != nil {
		return err
	}
	attempt, cancel := context.WithTimeout(ctx, 2*time.Minute)
	err = s.issuer.Cleanup(attempt)
	var material certificate.Material
	if err == nil {
		var hash string
		hash, err = s.routes.Hash(attempt, job.Host)
		if err == nil && hash == "" {
			cancel()
			job.Status = "paused"
			job.RetryAt = s.now().Add(5 * time.Minute)
			return save()
		}
		if err == nil {
			material, err = s.issuer.Issue(attempt, job.Host)
		}
	}
	cancel()
	if err == nil {
		var verifyErr error
		material.Expiry, verifyErr = certificate.VerifyTrustedBundle(material.Bundle, job.Host, material.Root)
		err = verifyErr
	}
	if err != nil {
		job.Status = "failed"
		job.Failures++
		backoff := min(time.Minute<<min(job.Failures-1, 8), 4*time.Hour)
		job.RetryAt = s.now().Add(backoff + rand.N(backoff/4))
		return errors.Join(errors.New("certificate issuance failed; check authoritative DNS and ACME configuration"), save())
	}
	job.Status, job.Failures = "issued", 0
	lookup, stop := context.WithTimeout(ctx, 5*time.Second)
	nodes, registryErr := s.registry.Nodes(lookup)
	stop()
	allApplied := registryErr == nil && slices.IndexFunc(nodes, func(node Node) bool {
		ack := job.Applied[node.ID]
		return ack.Version != job.Version || ack.Failure || ack.RouteHash == ""
	}) == -1
	if job.PreviousExpiry.IsZero() || allApplied {
		job.PreviousExpiry = job.Expiry
	}
	job.Expiry = material.Expiry
	job.Bundle = material.Bundle
	job.Version = fmt.Sprintf("%x", sha256.Sum256(material.Bundle))
	// Avoid consuming ACME orders continuously when a test CA issues short-lived certificates.
	job.RetryAt = s.now().Add(min(time.Hour, time.Until(job.Expiry)/2))
	if err := save(); err != nil {
		return err
	}
	if registryErr != nil {
		return registryErr
	}
	ids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		ids = append(ids, node.ID)
	}
	return s.notify(job.Host, job.Version, ids)
}
