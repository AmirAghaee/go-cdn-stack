package mongodb

import (
	"context"
	"errors"
	"fmt"
	"time"

	cdndomain "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/application"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/domain"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type Store struct {
	zones *mongo.Collection
}

type recordDocument struct {
	Owner  string         `bson:"owner"`
	Type   string         `bson:"type"`
	TTL    uint32         `bson:"ttl"`
	Values []string       `bson:"values"`
	Route  string         `bson:"route,omitempty"`
	Proxy  *proxyDocument `bson:"proxy,omitempty"`
}

type proxyDocument struct {
	Origin      string               `bson:"origin"`
	CacheTTL    uint                 `bson:"cache_ttl"`
	CacheMode   cdndomain.CacheMode  `bson:"cache_mode,omitempty"`
	CachePolicy *cachePolicyDocument `bson:"cache_policy,omitempty"`
}

type cachePolicyDocument struct {
	Path        string   `bson:"path,omitempty"`
	ContentType string   `bson:"content_type,omitempty"`
	Extensions  []string `bson:"extensions,omitempty"`
}

type revisionDocument struct {
	Number  int64            `bson:"number"`
	Records []recordDocument `bson:"records"`
}

type publicationDocument struct {
	Revision   revisionDocument `bson:"revision"`
	BaseSerial *uint32          `bson:"base_serial,omitempty"`
}

type challengeDocument struct {
	Owner string `bson:"owner"`
	Value string `bson:"value"`
}

type retirementDocument struct {
	Hostname string    `bson:"hostname"`
	Deadline time.Time `bson:"deadline"`
}

type document struct {
	Zone             string               `bson:"_id"`
	Generation       int64                `bson:"generation"`
	Desired          revisionDocument     `bson:"desired"`
	Published        revisionDocument     `bson:"published"`
	Previous         *revisionDocument    `bson:"previous,omitempty"`
	Pending          *publicationDocument `bson:"pending,omitempty"`
	Serial           uint32               `bson:"serial"`
	LastError        string               `bson:"last_error"`
	Challenges       []challengeDocument  `bson:"challenges"`
	ChallengeDirty   bool                 `bson:"challenge_dirty"`
	PublishedTargets map[string][]string  `bson:"published_targets"`
	Retirements      []retirementDocument `bson:"retirements,omitempty"`
	Preparing        bool                 `bson:"preparing,omitempty"`
	RestoreRoutes    bool                 `bson:"restore_routes,omitempty"`
}

func New(db *mongo.Database) *Store {
	return &Store{zones: db.Collection("dns_zones")}
}

func (s *Store) Purge(ctx context.Context, zone string) error {
	_, err := s.zones.DeleteOne(ctx, bson.M{"_id": zone})
	if err != nil {
		return fmt.Errorf("purge DNS zone revisions: %w", err)
	}
	return nil
}

func (s *Store) Load(ctx context.Context, zone string) (application.State, error) {
	var data document
	if err := s.zones.FindOne(ctx, bson.M{"_id": zone}).Decode(&data); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return application.State{}, application.ErrMissing
		}
		return application.State{}, fmt.Errorf("load DNS zone state: %w", err)
	}
	state := application.State{
		Generation: data.Generation, Desired: data.Desired.value(), Published: data.Published.value(),
		Serial: data.Serial, LastError: data.LastError, ChallengeDirty: data.ChallengeDirty, PublishedTargets: data.PublishedTargets,
		Preparing: data.Preparing, RestoreRoutes: data.RestoreRoutes,
	}
	if data.Previous != nil {
		previous := data.Previous.value()
		state.Previous = &previous
	}
	if data.Pending != nil {
		state.Pending = &application.Publication{Revision: data.Pending.Revision.value(), BaseSerial: data.Pending.BaseSerial}
	}
	for _, challenge := range data.Challenges {
		state.Challenges = append(state.Challenges, domain.Challenge(challenge))
	}
	if len(data.Retirements) != 0 {
		state.RetireAfter = make(map[string]time.Time, len(data.Retirements))
		for _, retired := range data.Retirements {
			state.RetireAfter[retired.Hostname] = retired.Deadline
		}
	}
	return state, nil
}

func (s *Store) Save(ctx context.Context, zone string, state application.State) error {
	data := document{
		Zone: zone, Generation: state.Generation + 1,
		Desired: revisionFrom(state.Desired), Published: revisionFrom(state.Published),
		Serial: state.Serial, LastError: state.LastError, ChallengeDirty: state.ChallengeDirty, PublishedTargets: state.PublishedTargets,
		Preparing: state.Preparing, RestoreRoutes: state.RestoreRoutes,
	}
	if state.Previous != nil {
		previous := revisionFrom(*state.Previous)
		data.Previous = &previous
	}
	if state.Pending != nil {
		data.Pending = &publicationDocument{Revision: revisionFrom(state.Pending.Revision), BaseSerial: state.Pending.BaseSerial}
	}
	for _, challenge := range state.Challenges {
		data.Challenges = append(data.Challenges, challengeDocument(challenge))
	}
	for host, deadline := range state.RetireAfter {
		data.Retirements = append(data.Retirements, retirementDocument{Hostname: host, Deadline: deadline})
	}
	result, err := s.zones.ReplaceOne(ctx, bson.M{"_id": zone, "generation": state.Generation}, data,
		options.Replace().SetUpsert(state.Generation == 0))
	if mongo.IsDuplicateKeyError(err) {
		return application.ErrConflict
	}
	if err != nil {
		return fmt.Errorf("persist DNS zone state: %w", err)
	}
	if result.MatchedCount+result.UpsertedCount != 1 {
		return application.ErrConflict
	}
	return nil
}

func revisionFrom(revision application.Revision) revisionDocument {
	records := make([]recordDocument, 0, len(revision.Records))
	for _, record := range revision.Records {
		doc := recordDocument{Owner: record.Owner, Type: record.Type, TTL: record.TTL, Values: record.Values, Route: record.Route}
		if record.Proxy != nil {
			doc.Proxy = &proxyDocument{Origin: record.Proxy.Origin, CacheTTL: record.Proxy.CacheTTL, CacheMode: record.Proxy.CacheMode, CachePolicy: (*cachePolicyDocument)(record.Proxy.CachePolicy)}
		}
		records = append(records, doc)
	}
	return revisionDocument{Number: revision.Number, Records: records}
}

func (revision revisionDocument) value() application.Revision {
	records := make([]domain.RecordSet, 0, len(revision.Records))
	for _, record := range revision.Records {
		item := domain.RecordSet{Owner: record.Owner, Type: record.Type, TTL: record.TTL, Values: record.Values, Route: record.Route}
		if record.Proxy != nil {
			item.Proxy = &domain.ProxyConfig{Origin: record.Proxy.Origin, CacheTTL: record.Proxy.CacheTTL, CacheMode: record.Proxy.CacheMode, CachePolicy: (*cdndomain.CachePolicy)(record.Proxy.CachePolicy)}
		}
		records = append(records, item)
	}
	return application.Revision{Number: revision.Number, Records: records}
}
