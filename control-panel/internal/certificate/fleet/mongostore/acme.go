package mongostore

import (
	"context"
	"errors"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

const pendingChallengeID = "dns-challenge"

type acmeAccount struct {
	ID  string `bson:"_id"`
	Key []byte `bson:"key"`
}

func (s *Store) LoadAccount(ctx context.Context, directory string) ([]byte, error) {
	id := "account:" + directory
	var account acmeAccount
	err := s.acme.FindOne(ctx, bson.M{"_id": id}).Decode(&account)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.key.Open(nil, nil, account.Key, []byte("acme-account/"+id))
}

func (s *Store) SaveAccount(ctx context.Context, directory string, key []byte) ([]byte, error) {
	id := "account:" + directory
	encrypted := s.key.Seal(nil, nil, key, []byte("acme-account/"+id))
	_, err := s.acme.InsertOne(ctx, acmeAccount{ID: id, Key: encrypted})
	if mongo.IsDuplicateKeyError(err) {
		return s.LoadAccount(ctx, directory)
	}
	if err != nil {
		return nil, err
	}
	return key, nil
}

type acmeChallenge struct {
	ID       string `bson:"_id"`
	Hostname string `bson:"hostname"`
	Value    string `bson:"value"`
}

func (s *Store) PendingChallenge(ctx context.Context) (certificate.ACMEChallenge, error) {
	var pending acmeChallenge
	err := s.acme.FindOne(ctx, bson.M{"_id": pendingChallengeID}).Decode(&pending)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return certificate.ACMEChallenge{}, nil
	}
	return certificate.ACMEChallenge{Hostname: pending.Hostname, Value: pending.Value}, err
}

func (s *Store) SaveChallenge(ctx context.Context, entry certificate.ACMEChallenge) error {
	_, err := s.acme.InsertOne(ctx, acmeChallenge{ID: pendingChallengeID, Hostname: entry.Hostname, Value: entry.Value})
	return err
}

func (s *Store) ClearChallenge(ctx context.Context, entry certificate.ACMEChallenge) error {
	// Match the exact DNS change so a repeated cleanup cannot erase a newer entry.
	_, err := s.acme.DeleteOne(ctx, bson.M{"_id": pendingChallengeID, "hostname": entry.Hostname, "value": entry.Value})
	return err
}
