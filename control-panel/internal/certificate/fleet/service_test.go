package fleet

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate"
)

type testStore struct {
	Store
	job Job
}

func (s *testStore) Get(context.Context, string) (Job, error) { return s.job, nil }
func (s *testStore) Create(_ context.Context, j Job) error    { s.job = j; return nil }

type testRoutes string

func (r testRoutes) Hash(context.Context, string) (string, error) { return string(r), nil }

type testRegistry struct {
	Registry
	nodes []Node
}

func (r *testRegistry) Nodes(context.Context) ([]Node, error) { return r.nodes, nil }

type testProbe func(netip.Addr) error

func (p testProbe) Check(_ context.Context, _ string, addr netip.Addr, _ []byte) error {
	return p(addr)
}

func TestReadyAddressesExcludeUnreachableAndUnreadyEdges(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	store := &testStore{}
	east := Node{ID: "east", PublicIP: "1.1.1.1", SeenAt: now}
	west := Node{ID: "west", PublicIP: "8.8.8.8", SeenAt: now}
	registry := &testRegistry{nodes: []Node{east, west, {ID: "private", PublicIP: "10.0.0.1", SeenAt: now}}}
	s := New(store, nil, testRoutes("current-route"), registry, "bootstrap", nil)
	s.now = func() time.Time { return now }
	if err := s.Request(ctx, "App.Example.org."); err != nil {
		t.Fatal(err)
	}
	host := store.job.Host
	store.job.Version = "2"
	store.job.Expiry = now.Add(48 * time.Hour)
	report := Activation{Version: "1", RouteHash: "current-route", ReportedAt: now}
	store.job.Applied = map[string]Activation{"east": report, "west": report, "private": report}
	probe := testProbe(func(addr netip.Addr) error {
		switch addr.String() {
		case west.PublicIP:
			return errors.New("unreachable")
		case east.PublicIP:
			return nil
		default:
			t.Errorf("probed unexpected address %s", addr)
			return errors.New("invalid target")
		}
	})
	s.SetPublicTLS(probe)
	results, err := s.ReadyAddresses(ctx, []string{host})
	if err != nil || !slices.Equal(results[host], []string{east.PublicIP}) {
		t.Fatalf("ready addresses: %v, %v", results, err)
	}
	store.job.Applied["east"] = Activation{Version: "2", RouteHash: "stale-route", ReportedAt: now}
	results, err = s.ReadyAddresses(ctx, []string{host})
	if err != nil || len(results) != 0 {
		t.Fatalf("unexpected ready addresses: %v, %v", results, err)
	}
}
func TestRenewalWindowAndRetrySchedule(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	job := Job{Expiry: now.Add(renewBefore)}
	if due(job, now.Add(-time.Second)) || !due(job, now) {
		t.Fatal("wrong renewal boundary")
	}
	job.RetryAt = now.Add(time.Minute)
	if due(job, now) || !due(job, job.RetryAt) {
		t.Fatal("retry delay was ignored")
	}
	if !due(Job{}, now) {
		t.Fatal("admin request without a certificate is not scheduled")
	}
}

type emptyJobStore struct {
	Store
}

func (emptyJobStore) List(context.Context) ([]Job, error) { return nil, nil }

type cleanupIssuer struct {
	certificate.Issuer
	cleaned bool
}

func (i *cleanupIssuer) Cleanup(context.Context) error {
	i.cleaned = true
	return nil
}

func TestReconcileCleansUpPendingChallengeWithoutQueuedJobs(t *testing.T) {
	issuer := &cleanupIssuer{}
	service := New(emptyJobStore{}, issuer, nil, nil, "", nil)
	service.reconcile(t.Context(), func(err error) { t.Fatal(err) })
	if !issuer.cleaned {
		t.Fatal("pending ACME cleanup was skipped with no queued jobs")
	}
}
