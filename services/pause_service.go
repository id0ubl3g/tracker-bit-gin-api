package services

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	PausesCollection    = "pauses"
	HeartbeatCollection = "scheduler"
	heartbeatID         = "heartbeat"
	pauseIDPrefix       = "pause_"
	maxPausesListed     = 2000
	maxPauseDetail      = 300
)

// PauseService keeps the periods in which TrackerBit itself could not check:
// its network was down or slow, or it was not running.
type PauseService struct {
	db         *mongo.Database
	collection *mongo.Collection
}

func NewPauseService(db *mongo.Database) *PauseService {
	return &PauseService{db: db, collection: db.Collection(PausesCollection)}
}

func (s *PauseService) EnsureSchema(ctx context.Context) error {
	return ensureCollection(ctx, s.db, PausesCollection, []mongo.IndexModel{
		{Keys: bson.D{{Key: "starts_at", Value: 1}}, Options: options.Index().SetName("starts_at")},
		{Keys: bson.D{{Key: "ends_at", Value: 1}}, Options: options.Index().SetName("ends_at_ttl").SetExpireAfterSeconds(int32(models.CheckRetention.Seconds()))},
	})
}

// Discarded records a round discarded at `at`, covering one interval. Rounds
// in a row become one pause.
func (s *PauseService) Discarded(ctx context.Context, at time.Time, interval time.Duration, detail string) error {
	at = at.UTC().Truncate(time.Millisecond)
	end := at.Add(interval)
	if len(detail) > maxPauseDetail {
		detail = detail[:maxPauseDetail]
	}
	// The pause of the last rounds, when it ended about when this one starts.
	filter := bson.D{
		{Key: "reason", Value: models.PauseNetwork},
		{Key: "ends_at", Value: bson.D{{Key: "$gte", Value: at.Add(-interval / 2)}}},
	}
	update := bson.D{
		{Key: "$max", Value: bson.D{{Key: "ends_at", Value: end}}},
		{Key: "$set", Value: bson.D{{Key: "detail", Value: detail}}},
		{Key: "$inc", Value: bson.D{{Key: "rounds", Value: 1}}},
	}
	res, err := s.collection.UpdateOne(ctx, filter, update)
	if err != nil {
		return fmt.Errorf("estender pausa: %w", err)
	}
	if res.MatchedCount > 0 {
		return nil
	}
	pause := models.Pause{ID: pauseIDPrefix + bson.NewObjectID().Hex(), Reason: models.PauseNetwork, Detail: detail, StartsAt: at, EndsAt: end, Rounds: 1}
	if _, err := s.collection.InsertOne(ctx, pause); err != nil {
		return fmt.Errorf("registrar pausa: %w", err)
	}
	return nil
}

// Resumed records, when the checks start, the time TrackerBit was not
// running: from one interval after its last round to now. A gap shorter than
// two intervals is a normal restart and is not recorded.
func (s *PauseService) Resumed(ctx context.Context, lastRound, now time.Time, interval time.Duration) error {
	if lastRound.IsZero() || now.Sub(lastRound) < 2*interval {
		return nil
	}
	pause := models.Pause{
		ID:       pauseIDPrefix + bson.NewObjectID().Hex(),
		Reason:   models.PauseStopped,
		StartsAt: lastRound.Add(interval).UTC().Truncate(time.Millisecond),
		EndsAt:   now.UTC().Truncate(time.Millisecond),
	}
	if _, err := s.collection.InsertOne(ctx, pause); err != nil {
		return fmt.Errorf("registrar pausa: %w", err)
	}
	return nil
}

// Beat marks a round done at `at`, even one with nothing to check, so the
// next start knows how long TrackerBit was away.
func (s *PauseService) Beat(ctx context.Context, at time.Time) error {
	_, err := s.db.Collection(HeartbeatCollection).UpdateOne(ctx,
		bson.D{{Key: "_id", Value: heartbeatID}},
		bson.D{{Key: "$max", Value: bson.D{{Key: "at", Value: at.UTC().Truncate(time.Millisecond)}}}},
		options.UpdateOne().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("registrar rodada: %w", err)
	}
	return nil
}

// LastRound is when TrackerBit last did a round. Before the first beat it
// falls back to the last check stored.
func (s *PauseService) LastRound(ctx context.Context) (time.Time, error) {
	var beat struct {
		At time.Time `bson:"at"`
	}
	err := s.db.Collection(HeartbeatCollection).FindOne(ctx, bson.D{{Key: "_id", Value: heartbeatID}}).Decode(&beat)
	if err == nil {
		return beat.At, nil
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return time.Time{}, fmt.Errorf("última rodada: %w", err)
	}
	var check models.Check
	err = s.db.Collection(ChecksCollection).FindOne(ctx, bson.D{}, options.FindOne().SetSort(bson.D{{Key: "checked_at", Value: -1}})).Decode(&check)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("última verificação: %w", err)
	}
	return check.CheckedAt, nil
}

// Between lists the pauses that touch [from, to], oldest first.
func (s *PauseService) Between(ctx context.Context, from, to time.Time) ([]models.Pause, error) {
	filter := bson.D{
		{Key: "starts_at", Value: bson.D{{Key: "$lte", Value: to}}},
		{Key: "ends_at", Value: bson.D{{Key: "$gte", Value: from}}},
	}
	cursor, err := s.collection.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "starts_at", Value: 1}}).SetLimit(maxPausesListed))
	if err != nil {
		return nil, fmt.Errorf("buscar pausas: %w", err)
	}
	pauses := []models.Pause{}
	if err := cursor.All(ctx, &pauses); err != nil {
		return nil, fmt.Errorf("ler pausas: %w", err)
	}
	return pauses, nil
}
