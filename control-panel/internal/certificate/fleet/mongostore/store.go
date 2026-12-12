package mongostore

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate/fleet"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type Store struct {
	jobs  *mongo.Collection
	nodes *mongo.Collection
	acme  *mongo.Collection
	key   cipher.AEAD
}
type document struct {
	Host                            string `bson:"_id"`
	Status, Version                 string
	Expiry, PreviousExpiry, RetryAt time.Time
	Failures                        int
	Bundle                          []byte
	Applied                         map[string]fleet.Activation
}

func New(db *mongo.Database, key []byte) (*Store, error) {
	if len(key) != 32 {
		return nil, errors.New("certificate storage encryption key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &Store{jobs: db.Collection("managed_certificates"), nodes: db.Collection("certificate_edges"), acme: db.Collection("certificate_acme_state"), key: box}, nil
}

func (s *Store) Create(ctx context.Context, job fleet.Job) error {
	_, err := s.jobs.InsertOne(ctx, document{Host: job.Host, Status: job.Status})
	if mongo.IsDuplicateKeyError(err) {
		return nil
	}
	return err
}

func (s *Store) Get(ctx context.Context, host string) (fleet.Job, error) {
	var data document
	err := s.jobs.FindOne(ctx, bson.M{"_id": host}).Decode(&data)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return fleet.Job{}, fleet.ErrMissing
	}
	if err != nil {
		return fleet.Job{}, err
	}
	job := data.job()
	if len(data.Bundle) != 0 {
		job.Bundle, err = s.key.Open(nil, nil, data.Bundle, []byte(host+"/"+data.Version))
	}
	return job, err
}

func (s *Store) List(ctx context.Context) ([]fleet.Job, error) {
	cursor, err := s.jobs.Find(ctx, bson.M{}, options.Find().SetSort(bson.M{"_id": 1}).SetProjection(bson.M{"bundle": 0}))
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)
	jobs := []fleet.Job{}
	for cursor.Next(ctx) {
		var data document
		if err := cursor.Decode(&data); err != nil {
			return nil, err
		}
		jobs = append(jobs, data.job())
	}
	return jobs, cursor.Err()
}

func (d document) job() fleet.Job {
	return fleet.Job{Host: d.Host, Status: d.Status, Version: d.Version, Expiry: d.Expiry, PreviousExpiry: d.PreviousExpiry, RetryAt: d.RetryAt, Failures: d.Failures, Applied: d.Applied}
}

func (s *Store) Claim(ctx context.Context, job fleet.Job, now time.Time) error {
	return s.update(ctx, bson.M{"_id": job.Host, "version": job.Version, "retryat": bson.M{"$lte": now}, "$or": bson.A{bson.M{"lease_until": bson.M{"$exists": false}}, bson.M{"lease_until": bson.M{"$lt": now}}}},
		bson.M{"$set": bson.M{"status": "validating_dns", "lease": job.Lease, "lease_until": now.Add(4 * time.Minute)}})
}

func (s *Store) SaveAttempt(ctx context.Context, job fleet.Job, base string) error {
	fields := bson.M{"status": job.Status, "failures": job.Failures, "retryat": job.RetryAt}
	if job.Status == "issued" {
		fields["version"], fields["expiry"], fields["previousexpiry"] = job.Version, job.Expiry, job.PreviousExpiry
		fields["bundle"] = s.key.Seal(nil, nil, job.Bundle, []byte(job.Host+"/"+job.Version))
	}
	return s.update(ctx, bson.M{"_id": job.Host, "version": base, "lease": job.Lease}, bson.M{"$set": fields, "$unset": bson.M{"lease": 1, "lease_until": 1}})
}

func (s *Store) Acknowledge(ctx context.Context, host string, edge fleet.Node, activation fleet.Activation) error {
	// Merge atomically so concurrent edge reports survive, including on jobs whose
	// applied map is null in MongoDB after the first issuance.
	update := mongo.Pipeline{bson.D{{Key: "$set", Value: bson.M{
		"applied": bson.M{"$mergeObjects": bson.A{"$applied", bson.M{"$literal": bson.M{edge.ID: activation}}}},
	}}}}
	return s.update(ctx, bson.M{"_id": host, "version": activation.Version}, update)
}

func (s *Store) update(ctx context.Context, filter bson.M, update any) error {
	result, err := s.jobs.UpdateOne(ctx, filter, update)
	if err != nil {
		return err
	}
	if result.MatchedCount != 1 {
		return fleet.ErrConflict
	}
	return nil
}

type nodeDocument struct {
	ID       string `bson:"_id"`
	Digest   []byte
	SeenAt   time.Time
	PublicIP string
	Region   string
}

func (d nodeDocument) node() fleet.Node {
	return fleet.Node{ID: d.ID, Digest: d.Digest, PublicIP: d.PublicIP, Region: d.Region, SeenAt: d.SeenAt}
}

func (s *Store) Enroll(ctx context.Context, node fleet.Node, allowCreate bool) error {
	filter := bson.M{"_id": node.ID, "digest": node.Digest}
	// The unique _id prevents a second credential from claiming an existing node.
	update := bson.M{"$max": bson.M{"seenat": node.SeenAt}, "$set": bson.M{"publicip": node.PublicIP, "region": node.Region}}
	result, err := s.nodes.UpdateOne(ctx, filter, update, options.Update().SetUpsert(allowCreate))
	if mongo.IsDuplicateKeyError(err) {
		return fleet.ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if result.MatchedCount+result.UpsertedCount != 1 {
		return fleet.ErrUnauthorized
	}
	return nil
}

func (s *Store) Node(ctx context.Context, id string) (fleet.Node, error) {
	var data nodeDocument
	err := s.nodes.FindOne(ctx, bson.M{"_id": id}).Decode(&data)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return fleet.Node{}, fleet.ErrUnauthorized
	}
	return data.node(), err
}

func (s *Store) Nodes(ctx context.Context) ([]fleet.Node, error) {
	cursor, err := s.nodes.Find(ctx, bson.M{}, options.Find().SetSort(bson.M{"_id": 1}).SetProjection(bson.M{"digest": 0}))
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)
	nodes := []fleet.Node{}
	for cursor.Next(ctx) {
		var data nodeDocument
		if err := cursor.Decode(&data); err != nil {
			return nil, err
		}
		nodes = append(nodes, data.node())
	}
	return nodes, cursor.Err()
}
