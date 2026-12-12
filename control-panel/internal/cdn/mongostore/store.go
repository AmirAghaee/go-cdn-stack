package mongostore

import (
	"context"
	"errors"
	"fmt"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type Store struct {
	collection *mongo.Collection
}

type document struct {
	ID                 primitive.ObjectID `bson:"_id,omitempty"`
	Origin             string             `bson:"origin"`
	Domain             string             `bson:"domain"`
	IsActive           bool               `bson:"is_active"`
	CacheTTL           uint               `bson:"cache_ttl"`
	CacheMode          domain.CacheMode   `bson:"cache_mode,omitempty"`
	CachePolicy        *policyDocument    `bson:"cache_policy,omitempty"`
	CachePolicyVersion string             `bson:"cache_policy_version,omitempty"`
}

type policyDocument struct {
	Path        string   `bson:"path"`
	ContentType string   `bson:"content_type"`
	Extensions  []string `bson:"extensions"`
}

func New(db *mongo.Database) *Store {
	return &Store{collection: db.Collection("cdns")}
}

func (s *Store) Initialize(ctx context.Context) error {
	routes, err := s.List(ctx)
	if err != nil {
		return err
	}
	names := make(map[string]bool, len(routes))
	for _, route := range routes {
		name, err := domain.NormalizeHostname(route.Domain)
		if err != nil || names[name] {
			return fmt.Errorf("cannot normalize existing CDN hostname %q: invalid or duplicate", route.Domain)
		}
		names[name] = true
	}
	for _, route := range routes {
		name, _ := domain.NormalizeHostname(route.Domain)
		if name == route.Domain {
			continue
		}
		route.Domain = name
		route.CachePolicy = nil
		route.CacheMode = ""
		if err := s.Update(ctx, route.ID, route); err != nil {
			return fmt.Errorf("normalize existing CDN hostname: %w", err)
		}
	}
	_, err = s.collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "domain", Value: 1}}, Options: options.Index().SetUnique(true),
	})
	return err
}

func (s *Store) Create(ctx context.Context, item *cdn.CDN) error {
	_, err := s.collection.InsertOne(ctx, newDocument(item))
	return writeError("insert CDN route", err)
}

func (s *Store) EnsureActive(ctx context.Context, item *cdn.CDN) (bool, error) {
	result, err := s.collection.UpdateOne(ctx, bson.M{"domain": item.Domain}, routeUpdate(item), options.Update().SetUpsert(true))
	if err != nil {
		return false, writeError("ensure active CDN route", err)
	}
	return result.ModifiedCount+result.UpsertedCount != 0, nil
}

func writeError(operation string, err error) error {
	if mongo.IsDuplicateKeyError(err) {
		return cdn.ErrExists
	}
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return nil
}

func (s *Store) List(ctx context.Context) ([]*cdn.CDN, error) {
	cursor, err := s.collection.Find(ctx, bson.M{})
	if err != nil {
		return nil, fmt.Errorf("list CDN routes: %w", err)
	}
	defer cursor.Close(ctx)

	var items []*cdn.CDN
	for cursor.Next(ctx) {
		var doc document
		if err := cursor.Decode(&doc); err != nil {
			return nil, err
		}
		items = append(items, doc.toCDN())
	}
	if err := cursor.Err(); err != nil {
		return nil, fmt.Errorf("read CDN routes: %w", err)
	}
	return items, nil
}

func (s *Store) Get(ctx context.Context, id string) (*cdn.CDN, error) {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return nil, cdn.ErrNotFound
	}
	return s.find(ctx, bson.M{"_id": oid})
}

func (s *Store) FindByHostname(ctx context.Context, hostname string) (*cdn.CDN, error) {
	return s.find(ctx, bson.M{"domain": hostname})
}

func (s *Store) find(ctx context.Context, filter bson.M) (*cdn.CDN, error) {
	var doc document
	if err := s.collection.FindOne(ctx, filter).Decode(&doc); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, cdn.ErrNotFound
		}
		return nil, fmt.Errorf("get CDN route: %w", err)
	}
	return doc.toCDN(), nil
}

func (s *Store) Update(ctx context.Context, id string, item *cdn.CDN) error {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return cdn.ErrNotFound
	}

	result, err := s.collection.UpdateOne(ctx, bson.M{"_id": oid}, routeUpdate(item))
	if err != nil {
		return writeError("update CDN route", err)
	}
	if result.MatchedCount != 1 {
		return cdn.ErrNotFound
	}
	return nil
}

func (s *Store) Delete(ctx context.Context, id string) error {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return cdn.ErrNotFound
	}

	result, err := s.collection.DeleteOne(ctx, bson.M{"_id": oid})
	if err != nil {
		return fmt.Errorf("delete CDN route: %w", err)
	}
	if result.DeletedCount == 0 {
		return cdn.ErrNotFound
	}
	return nil
}

func newDocument(item *cdn.CDN) document {
	doc := document{Origin: item.Origin, Domain: item.Domain, IsActive: item.IsActive, CacheTTL: item.CacheTTL, CacheMode: item.CacheMode}
	if item.ID != "" {
		doc.ID, _ = primitive.ObjectIDFromHex(item.ID)
	}
	if item.CachePolicy != nil && !item.CachePolicy.Equal(domain.CachePolicy{}) {
		policy := policyDocument(*item.CachePolicy)
		doc.CachePolicy = &policy
	}
	if doc.CachePolicy != nil || doc.CacheMode != "" {
		doc.CachePolicyVersion = primitive.NewObjectID().Hex()
	}
	return doc
}

func routeUpdate(item *cdn.CDN) mongo.Pipeline {
	fields := bson.M{
		"origin": bson.M{"$literal": item.Origin}, "domain": bson.M{"$literal": item.Domain},
		"is_active": item.IsActive, "cache_ttl": item.CacheTTL,
	}

	// Compare and replace in one write so concurrent updates never reuse a version.
	// Use the new TTL as the fallback on a new document with no previous entries.
	oldTTL := bson.M{"$ifNull": bson.A{"$cache_ttl", item.CacheTTL}}
	unchanged := bson.A{
		bson.M{"$eq": bson.A{bson.M{"$eq": bson.A{oldTTL, 0}}, item.CacheTTL == 0}},
	}
	if item.CacheMode != "" {
		fields["cache_mode"] = item.CacheMode
		unchanged = append(unchanged, bson.M{"$eq": bson.A{
			bson.M{"$ifNull": bson.A{"$cache_mode", ""}}, item.CacheMode,
		}})
	}
	if item.CachePolicy != nil {
		policy := bson.M{"$literal": policyDocument(*item.CachePolicy)}
		fields["cache_policy"] = policy
		unchanged = append(unchanged, bson.M{"$eq": bson.A{
			bson.M{"$ifNull": bson.A{"$cache_policy", bson.M{"$literal": policyDocument{}}}}, policy,
		}})
	}
	fields["cache_policy_version"] = bson.M{"$cond": bson.A{
		bson.M{"$and": unchanged},
		bson.M{"$ifNull": bson.A{"$cache_policy_version", "$$REMOVE"}},
		primitive.NewObjectID().Hex(),
	}}
	return mongo.Pipeline{bson.D{{Key: "$set", Value: fields}}}
}

func (d document) toCDN() *cdn.CDN {
	item := &cdn.CDN{
		ID: d.ID.Hex(), Origin: d.Origin, Domain: d.Domain, IsActive: d.IsActive, CacheTTL: d.CacheTTL,
		CacheMode: d.CacheMode, CachePolicyVersion: d.CachePolicyVersion,
	}
	if d.CachePolicy != nil {
		policy := domain.CachePolicy(*d.CachePolicy)
		item.CachePolicy = &policy
	}
	return item
}
