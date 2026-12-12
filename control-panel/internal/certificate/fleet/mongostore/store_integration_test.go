package mongostore

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate/acmeissuer"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate/fleet"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate/fleet/httpapi"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func TestEncryptedCertificateActivation(t *testing.T) {
	uri := os.Getenv("CERTIFICATE_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("requires a disposable MongoDB instance")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = client.Disconnect(ctx)
	})
	db := client.Database("certificate_test_" + rand.Text())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := db.Drop(ctx); err != nil {
			t.Error(err)
		}
	})
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	store, err := New(db, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("restore ACME account and recover pending TXT cleanup", func(t *testing.T) {
		const directory = "https://acme.example.test/directory"
		offline := errors.New("DNS unavailable")
		first, err := acmeissuer.New(ctx, directory, "", store, nil, challengeDNS(func(context.Context, string, string, bool) error {
			return offline
		}), nil)
		if err != nil {
			t.Fatal(err)
		}
		account, err := store.LoadAccount(ctx, directory)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := x509.ParseECPrivateKey(account); err != nil {
			t.Fatalf("stored key is not a valid account key: %v", err)
		}
		var persisted acmeAccount
		if err := store.acme.FindOne(ctx, bson.M{"_id": "account:" + directory}).Decode(&persisted); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(persisted.Key, account) {
			t.Fatal("account key is stored in plaintext")
		}
		if winner, err := store.SaveAccount(ctx, directory, []byte("different")); err != nil || !bytes.Equal(winner, account) {
			t.Fatalf("second writer changed account key: %v", err)
		}

		entry := certificate.ACMEChallenge{Hostname: "app.example.org", Value: strings.Repeat("x", 43)}
		if err := store.SaveChallenge(ctx, entry); err != nil {
			t.Fatal(err)
		}
		if err := first.Cleanup(ctx); !errors.Is(err, offline) {
			t.Fatalf("cleanup with unavailable DNS returned %v", err)
		}
		readback, err := New(db, key)
		if err != nil {
			t.Fatal(err)
		}
		if pending, err := readback.PendingChallenge(ctx); err != nil || pending != entry {
			t.Fatalf("pending cleanup was lost: %+v, %v", pending, err)
		}
		dns := challengeDNS(func(_ context.Context, host, value string, present bool) error {
			if host != entry.Hostname || value != entry.Value || present {
				t.Fatalf("unexpected DNS recovery operation: %q, %q, %t", host, value, present)
			}
			return nil
		})
		restarted, err := acmeissuer.New(ctx, directory, "", readback, nil, dns, nil)
		if err != nil {
			t.Fatal(err)
		}
		if loaded, err := readback.LoadAccount(ctx, directory); err != nil || !bytes.Equal(loaded, account) {
			t.Fatalf("account key changed after restart: %v", err)
		}
		if err := restarted.Cleanup(ctx); err != nil {
			t.Fatal(err)
		}
		if pending, err := readback.PendingChallenge(ctx); err != nil || pending != (certificate.ACMEChallenge{}) {
			t.Fatalf("cleanup was not cleared: %+v, %v", pending, err)
		}
	})
	t.Run("enroll and authenticate with MongoDB", func(t *testing.T) {
		bootstrap := strings.Repeat("a", 64)
		wrongToken := strings.Repeat("b", 64)
		credential := strings.Repeat("1", 64)
		impostor := strings.Repeat("2", 64)
		service := fleet.New(store, nil, nil, store, bootstrap, nil)
		if err := service.Enroll(ctx, "east", credential, wrongToken, fleet.Location{}); !errors.Is(err, fleet.ErrUnauthorized) {
			t.Fatalf("wrong bootstrap accepted: %v", err)
		}
		if err := service.Enroll(ctx, "east", credential, bootstrap, fleet.Location{}); err != nil {
			t.Fatal(err)
		}
		if err := service.Enroll(ctx, "east", credential, "", fleet.Location{}); err != nil {
			t.Fatalf("existing node could not reconnect: %v", err)
		}
		if err := service.Enroll(ctx, "east", impostor, bootstrap, fleet.Location{}); !errors.Is(err, fleet.ErrUnauthorized) {
			t.Fatalf("existing identity taken over: %v", err)
		}
		// A persisted node from the grouped release reconnects after token rotation.
		if _, err := store.nodes.UpdateOne(ctx, bson.M{"_id": "east"}, bson.M{"$set": bson.M{"group": "legacy"}}); err != nil {
			t.Fatal(err)
		}
		rotated := fleet.New(store, nil, nil, store, wrongToken, nil)
		if err := rotated.Enroll(ctx, "east", credential, "", fleet.Location{}); err != nil {
			t.Fatalf("existing node failed after token rotation: %v", err)
		}
		if err := rotated.Enroll(ctx, "west", impostor, bootstrap, fleet.Location{}); !errors.Is(err, fleet.ErrUnauthorized) {
			t.Fatalf("previous token could still add a node: %v", err)
		}
		if err := rotated.Enroll(ctx, "west", impostor, wrongToken, fleet.Location{PublicIP: "1.1.1.1", Region: "test-west"}); err != nil {
			t.Fatalf("new token could not add a node: %v", err)
		}
		if _, err := service.Authenticate(ctx, "east", impostor); !errors.Is(err, fleet.ErrUnauthorized) {
			t.Fatalf("wrong node credential accepted: %v", err)
		}
		got, err := service.Authenticate(ctx, "east", credential)
		if err != nil || got.ID != "east" || bytes.Equal(got.Digest, []byte(credential)) {
			t.Fatalf("unexpected node or credential storage: %v", err)
		}
		if err := rotated.Enroll(ctx, "west", impostor, "", fleet.Location{PublicIP: "10.0.0.2"}); !errors.Is(err, fleet.ErrInvalid) {
			t.Fatalf("private address was accepted: %v", err)
		}
		if err := rotated.Enroll(ctx, "west", impostor, "", fleet.Location{PublicIP: "8.8.8.8", Region: "test-west"}); err != nil {
			t.Fatalf("registered edge failed to update its public IP: %v", err)
		}
		status, err := service.Status(ctx)
		if err != nil || len(status.Nodes) != 2 || !status.Nodes[0].Online || status.Nodes[1].PublicIP != "8.8.8.8" || status.Nodes[1].Region != "test-west" {
			t.Fatalf("expected a registered online node, got %+v: %v", status.Nodes, err)
		}
	})
	job := fleet.Job{Host: "app.example.org", Status: "queued", Lease: "lease"}
	if err := store.Create(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := store.Claim(ctx, job, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.Claim(ctx, job, time.Now()); !errors.Is(err, fleet.ErrConflict) {
		t.Fatalf("second worker claimed current job: %v", err)
	}
	job.Version, job.Status, job.Bundle = "first", "issued", []byte("test private material")
	if err := store.SaveAttempt(ctx, job, ""); err != nil {
		t.Fatal(err)
	}
	var persisted document
	if err := store.jobs.FindOne(ctx, bson.M{"_id": job.Host}).Decode(&persisted); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(persisted.Bundle, job.Bundle) {
		t.Fatal("bundle stored as plaintext")
	}
	got, err := store.Get(ctx, job.Host)
	if err != nil || !bytes.Equal(got.Bundle, job.Bundle) {
		t.Fatalf("cannot load issued bundle: %v", err)
	}
	// Old group metadata must not prevent current fleet members acknowledging the certificate.
	if _, err := store.jobs.UpdateOne(ctx, bson.M{"_id": job.Host}, bson.M{"$set": bson.M{"groups": bson.A{"legacy"}}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Acknowledge(ctx, job.Host, fleet.Node{ID: "east"}, fleet.Activation{Version: "stale"}); !errors.Is(err, fleet.ErrConflict) {
		t.Fatalf("stale activation accepted: %v", err)
	}
	if err := store.Acknowledge(ctx, job.Host, fleet.Node{ID: "west"}, fleet.Activation{Version: "first"}); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.List(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].Applied["west"].Version != "first" || len(jobs[0].Bundle) != 0 {
		t.Fatalf("unexpected public job projection: %v", err)
	}

	panel := gin.New()
	service := fleet.New(store, nil, nil, store, strings.Repeat("b", 64), nil)
	httpapi.Register(panel.Group("/api"), panel.Group("/edge/v1/certificates"), service)
	for _, entry := range []struct {
		id, token string
		want      int
	}{
		{"east", strings.Repeat("1", 64), http.StatusOK},
		{"west", strings.Repeat("2", 64), http.StatusOK},
		{"west", strings.Repeat("b", 64), http.StatusUnauthorized},
	} {
		request := httptest.NewRequest(http.MethodGet, "/edge/v1/certificates/"+job.Host+"/"+job.Version, nil)
		request.Header.Set("X-Edge-ID", entry.id)
		request.Header.Set("Authorization", "Bearer "+entry.token)
		response := httptest.NewRecorder()
		panel.ServeHTTP(response, request)
		if response.Code != entry.want || entry.want == http.StatusOK && !bytes.Equal(response.Body.Bytes(), job.Bundle) {
			t.Fatalf("delivery for %s returned %d, want %d", entry.id, response.Code, entry.want)
		}
	}

}

type challengeDNS func(context.Context, string, string, bool) error

func (f challengeDNS) SetChallenge(ctx context.Context, name, value string, present bool) error {
	return f(ctx, name, value, present)
}
