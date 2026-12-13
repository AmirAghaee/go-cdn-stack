package application

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

var (
	ErrInvalid = errors.New("invalid purge target")
	ErrMissing = errors.New("purge operation or edge target not found")
	ErrNoEdges = errors.New("no cache purge edges are configured")
)

const (
	Pending = "pending"
	Applied = "applied"
	Failed  = "failed"
	Retired = "retired"
)

type Target struct {
	EdgeID string
	State  string
}

type Operation struct {
	ID, RouteID, Hostname, URI string
	CreatedAt                  time.Time
	Targets                    []Target
}

type Store interface {
	Create(context.Context, Operation) error
	Recent(ctx context.Context, routeID string) ([]Operation, error)
	Get(ctx context.Context, routeID, id string) (Operation, error)
	Outstanding(ctx context.Context, edgeID string) ([]Operation, error)
	Acknowledge(ctx context.Context, edgeID, id, state string) error
}

type HostnameLookup func(context.Context, string) (string, error)
type Notify func() error

type Service struct {
	store         Store
	lookup        HostnameLookup
	edges         []string
	notify        Notify
	onNotifyError func(error)
}

func New(store Store, lookup HostnameLookup, edges []string, notify Notify, onNotifyError func(error)) *Service {
	return &Service{store: store, lookup: lookup, edges: append([]string(nil), edges...), notify: notify, onNotifyError: onNotifyError}
}

func (s *Service) Create(ctx context.Context, routeID, exactURL string) (Operation, error) {
	if len(s.edges) == 0 {
		return Operation{}, ErrNoEdges
	}
	host, err := s.lookup(ctx, routeID)
	if err != nil {
		return Operation{}, err
	}
	uri, err := targetURI(host, exactURL)
	if err != nil {
		return Operation{}, err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Operation{}, fmt.Errorf("generate purge operation ID: %w", err)
	}
	op := Operation{ID: hex.EncodeToString(id[:]), RouteID: routeID, Hostname: host, URI: uri, CreatedAt: time.Now().UTC()}
	for _, edge := range s.edges {
		op.Targets = append(op.Targets, Target{EdgeID: edge, State: Pending})
	}
	if err := s.store.Create(ctx, op); err != nil {
		return Operation{}, err
	}
	if err := s.notify(); err != nil {
		s.onNotifyError(err)
	}
	return op, nil
}

func targetURI(host, exactURL string) (string, error) {
	if exactURL == "" {
		return "", nil
	}
	u, err := url.Parse(exactURL)
	if err != nil || len(exactURL) > 8192 || strings.Contains(exactURL, "#") ||
		u.Opaque != "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") ||
		!strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), host) {
		return "", ErrInvalid
	}
	uri := u.RequestURI()
	if len(uri) > 8192 {
		return "", ErrInvalid
	}
	return uri, nil
}

func (s *Service) Recent(ctx context.Context, routeID string) ([]Operation, error) {
	return s.store.Recent(ctx, routeID)
}

func (s *Service) Get(ctx context.Context, routeID, id string) (Operation, error) {
	return s.store.Get(ctx, routeID, id)
}

func (s *Service) Outstanding(ctx context.Context, edgeID string) ([]Operation, error) {
	if !slices.Contains(s.edges, edgeID) {
		return nil, nil
	}
	return s.store.Outstanding(ctx, edgeID)
}

func (s *Service) Acknowledge(ctx context.Context, edgeID, id, state string) error {
	if !slices.Contains(s.edges, edgeID) {
		return ErrMissing
	}
	if state != Applied && state != Failed {
		return ErrInvalid
	}
	return s.store.Acknowledge(ctx, edgeID, id, state)
}
