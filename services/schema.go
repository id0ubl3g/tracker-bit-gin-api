package services

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

func ensureCollection(ctx context.Context, db *mongo.Database, name string, indexes []mongo.IndexModel) error {
	names, err := db.ListCollectionNames(ctx, bson.D{{Key: "name", Value: name}})
	if err != nil {
		return fmt.Errorf("listar coleções: %w", err)
	}
	if len(names) == 0 {
		if err := db.CreateCollection(ctx, name); err != nil {
			return fmt.Errorf("criar coleção %s: %w", name, err)
		}
	}
	if _, err := db.Collection(name).Indexes().CreateMany(ctx, indexes); err != nil {
		return fmt.Errorf("criar índices de %s: %w", name, err)
	}
	return nil
}
