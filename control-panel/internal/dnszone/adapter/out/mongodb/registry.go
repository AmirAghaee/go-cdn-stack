package mongodb

import (
	"context"
	"fmt"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/application"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/domain"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type Registry struct {
	zones *mongo.Collection
}

type zoneDefinition struct {
	Name        string                 `bson:"_id"`
	Nameservers []string               `bson:"nameservers,omitempty"`
	Status      application.ZoneStatus `bson:"status,omitempty"`
}

func NewRegistry(db *mongo.Database) *Registry {
	return &Registry{zones: db.Collection("dns_zone_catalog")}
}

func (r *Registry) Zones(ctx context.Context) ([]application.CatalogEntry, error) {
	cursor, err := r.zones.Find(ctx, bson.D{})
	if err != nil {
		return nil, fmt.Errorf("list DNS zone definitions: %w", err)
	}
	defer cursor.Close(ctx)
	var definitions []zoneDefinition
	if err := cursor.All(ctx, &definitions); err != nil {
		return nil, fmt.Errorf("read DNS zone definitions: %w", err)
	}
	result := make([]application.CatalogEntry, 0, len(definitions))
	for _, definition := range definitions {
		zone := domain.Zone{Name: definition.Name}
		if definition.Status == application.ZoneActive || len(definition.Nameservers) != 0 {
			zone, err = domain.ManagedZone(definition.Name, definition.Nameservers)
			if err != nil {
				return nil, fmt.Errorf("load DNS zone definition %q: %w", definition.Name, err)
			}
		}
		result = append(result, application.CatalogEntry{Zone: zone, Status: definition.Status})
	}
	return result, nil
}

func (r *Registry) SetZoneStatus(ctx context.Context, name string, status application.ZoneStatus) error {
	_, err := r.zones.UpdateOne(ctx, bson.M{"_id": name}, bson.M{"$set": bson.M{"status": status}}, options.Update().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("save DNS zone status: %w", err)
	}
	return nil
}

func (r *Registry) RemoveZone(ctx context.Context, name string) error {
	_, err := r.zones.DeleteOne(ctx, bson.M{"_id": name})
	if err != nil {
		return fmt.Errorf("remove DNS zone definition: %w", err)
	}
	return nil
}

func (r *Registry) AddZone(ctx context.Context, zone domain.Zone) error {
	definition := zoneDefinition{Name: zone.Name, Nameservers: zone.Nameservers()}
	_, err := r.zones.ReplaceOne(ctx, definition, definition, options.Replace().SetUpsert(true))
	if mongo.IsDuplicateKeyError(err) {
		return application.ErrZoneExists
	}
	if err != nil {
		return fmt.Errorf("save DNS zone definition: %w", err)
	}
	return nil
}
