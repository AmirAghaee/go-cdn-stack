package mongodb

import (
	"context"
	"errors"
	"fmt"
	"time"

	purge "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cachepurge/application"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/mongo/readconcern"
	"go.mongodb.org/mongo-driver/mongo/writeconcern"
)

type Store struct{ collection *mongo.Collection }

type document struct {
	ID        string    `bson:"_id"`
	RouteID   string    `bson:"route_id"`
	Hostname  string    `bson:"hostname"`
	URI       string    `bson:"uri"`
	CreatedAt time.Time `bson:"created_at"`
	Targets   []target  `bson:"targets"`
}

type target struct {
	EdgeID string `bson:"edge_id"`
	State  string `bson:"state"`
}

func New(db *mongo.Database) *Store {
	return &Store{collection: db.Collection("cache_purges", options.Collection().
		SetReadConcern(readconcern.Majority()).
		SetWriteConcern(writeconcern.New(writeconcern.WMajority(), writeconcern.J(true))))}
}

func (s *Store) Initialize(ctx context.Context, active []string) error {
	_, err := s.collection.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "route_id", Value: 1}, {Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}},
		{Keys: bson.D{{Key: "targets.edge_id", Value: 1}, {Key: "targets.state", Value: 1}, {Key: "created_at", Value: 1}, {Key: "_id", Value: 1}}},
	})
	if err != nil {
		return fmt.Errorf("create cache purge indexes: %w", err)
	}
	unresolved := bson.M{"$in": []string{purge.Pending, purge.Failed}}
	inactive := bson.M{"$nin": active}
	_, err = s.collection.UpdateMany(ctx,
		bson.M{"targets": bson.M{"$elemMatch": bson.M{"edge_id": inactive, "state": unresolved}}},
		bson.M{"$set": bson.M{"targets.$[node].state": purge.Retired}},
		options.Update().SetArrayFilters(options.ArrayFilters{Filters: []interface{}{
			bson.M{"node.edge_id": inactive, "node.state": unresolved},
		}}))
	if err != nil {
		return fmt.Errorf("retire cache purge targets: %w", err)
	}
	return nil
}

func (s *Store) Create(ctx context.Context, op purge.Operation) error {
	item := document{ID: op.ID, RouteID: op.RouteID, Hostname: op.Hostname, URI: op.URI, CreatedAt: op.CreatedAt}
	for _, node := range op.Targets {
		item.Targets = append(item.Targets, target{EdgeID: node.EdgeID, State: node.State})
	}
	if _, err := s.collection.InsertOne(ctx, item); err != nil {
		return fmt.Errorf("insert cache purge: %w", err)
	}
	return nil
}

func (s *Store) Recent(ctx context.Context, routeID string) ([]purge.Operation, error) {
	return s.list(ctx, bson.M{"route_id": routeID}, -1, 50)
}

func (s *Store) Outstanding(ctx context.Context, edgeID string) ([]purge.Operation, error) {
	return s.list(ctx, bson.M{"targets": bson.M{"$elemMatch": bson.M{
		"edge_id": edgeID, "state": bson.M{"$in": []string{purge.Pending, purge.Failed}},
	}}}, 1, 16)
}

func (s *Store) Get(ctx context.Context, routeID, id string) (purge.Operation, error) {
	var item document
	err := s.collection.FindOne(ctx, bson.M{"_id": id, "route_id": routeID}).Decode(&item)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return purge.Operation{}, purge.ErrMissing
	}
	if err != nil {
		return purge.Operation{}, fmt.Errorf("get cache purge: %w", err)
	}
	return item.operation(), nil
}

func (s *Store) Acknowledge(ctx context.Context, edgeID, id, state string) error {
	match := bson.M{"edge_id": edgeID, "state": bson.M{"$in": []string{purge.Pending, purge.Failed}}}
	result, err := s.collection.UpdateOne(ctx, bson.M{"_id": id, "targets": bson.M{"$elemMatch": match}},
		bson.M{"$set": bson.M{"targets.$.state": state}})
	if err != nil {
		return fmt.Errorf("acknowledge cache purge: %w", err)
	}
	if result.MatchedCount != 0 {
		return nil
	}
	// A repeated report after the panel has recorded success is harmless.
	err = s.collection.FindOne(ctx, bson.M{"_id": id, "targets": bson.M{"$elemMatch": bson.M{
		"edge_id": edgeID, "state": bson.M{"$in": []string{purge.Applied, purge.Retired}},
	}}}).Err()
	if errors.Is(err, mongo.ErrNoDocuments) {
		return purge.ErrMissing
	}
	if err != nil {
		return fmt.Errorf("check cache purge acknowledgement: %w", err)
	}
	return nil
}

func (s *Store) list(ctx context.Context, filter bson.M, order int, limit int64) ([]purge.Operation, error) {
	cursor, err := s.collection.Find(ctx, filter,
		options.Find().SetSort(bson.D{{Key: "created_at", Value: order}, {Key: "_id", Value: order}}).SetLimit(limit))
	if err != nil {
		return nil, fmt.Errorf("find cache purges: %w", err)
	}
	defer cursor.Close(ctx)
	var items []document
	if err := cursor.All(ctx, &items); err != nil {
		return nil, fmt.Errorf("decode cache purges: %w", err)
	}
	result := make([]purge.Operation, 0, len(items))
	for _, item := range items {
		result = append(result, item.operation())
	}
	return result, nil
}

func (d document) operation() purge.Operation {
	op := purge.Operation{ID: d.ID, RouteID: d.RouteID, Hostname: d.Hostname, URI: d.URI, CreatedAt: d.CreatedAt}
	for _, node := range d.Targets {
		op.Targets = append(op.Targets, purge.Target{EdgeID: node.EdgeID, State: node.State})
	}
	return op
}
