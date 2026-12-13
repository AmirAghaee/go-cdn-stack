package application

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

type recordingStore struct {
	Store
	saved Operation
	err   error
}

func (s *recordingStore) Create(_ context.Context, op Operation) error {
	s.saved = op
	return s.err
}

func TestCreatePreservesRequestURIAndPersistsBeforePublishing(t *testing.T) {
	store := &recordingStore{}
	brokerError := errors.New("broker unavailable")
	var logged error
	published := 0
	lookup := func(context.Context, string) (string, error) { return "cdn.example", nil }
	service := New(store, lookup, []string{"east", "west"}, func() error {
		published++
		if store.saved.ID == "" {
			t.Fatal("notification sent before the operation was stored")
		}
		return brokerError
	}, func(err error) { logged = err })
	op, err := service.Create(t.Context(), "route", "https://CDN.example:8443/path%2fasset?b=1&a=2&a=3")
	if err != nil {
		t.Fatal(err)
	}
	if op.URI != "/path%2fasset?b=1&a=2&a=3" || op.Hostname != "cdn.example" || op.RouteID != "route" ||
		!reflect.DeepEqual(op.Targets, []Target{{"east", Pending}, {"west", Pending}}) || !reflect.DeepEqual(op, store.saved) {
		t.Fatalf("unexpected operation: %+v", op)
	}
	if logged != brokerError || published != 1 {
		t.Fatalf("publication failures: %d / %v", published, logged)
	}
	store.err = errors.New("database unavailable")
	if _, err := service.Create(t.Context(), "route", ""); !errors.Is(err, store.err) || published != 1 {
		t.Fatalf("failed persistence: %v, %d notifications", err, published)
	}
}

func TestExactTargetValidation(t *testing.T) {
	for _, raw := range []string{
		"/asset", "https://other.example/asset", "ftp://cdn.example/asset",
		"https://user@cdn.example/", "https://cdn.example/#fragment", "https://cdn.example/#",
	} {
		if _, err := targetURI("cdn.example", raw); !errors.Is(err, ErrInvalid) {
			t.Errorf("targetURI(%q) = %v", raw, err)
		}
	}
	for raw, expected := range map[string]string{
		"": "", "https://cdn.example": "/", "https://cdn.example./path?": "/path?",
		"https://cdn.example/path?a=1&b=2": "/path?a=1&b=2",
		"https://cdn.example/path?b=2&a=1": "/path?b=2&a=1",
	} {
		if got, err := targetURI("cdn.example", raw); err != nil || got != expected {
			t.Errorf("targetURI(%q) = %q, %v", raw, got, err)
		}
	}
}

func TestUnlistedEdgeCannotReadOrAcknowledgeTargets(t *testing.T) {
	service := New(nil, nil, []string{"east"}, nil, nil)
	operations, err := service.Outstanding(t.Context(), "west")
	if err != nil || len(operations) != 0 {
		t.Fatalf("outstanding for unlisted edge = %v, %v", operations, err)
	}
	if err := service.Acknowledge(t.Context(), "west", "operation", Applied); !errors.Is(err, ErrMissing) {
		t.Fatalf("acknowledge for unlisted edge = %v", err)
	}
}
