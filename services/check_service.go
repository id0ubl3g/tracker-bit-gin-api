package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	ChecksCollection = "checks"
	checkIDPrefix    = "check_"
	maxChecksPerPage = 20000
)

var ErrInvalidRange = errors.New("período inválido")

type CheckService struct {
	db         *mongo.Database
	collection *mongo.Collection
	incidents  *IncidentService
	pauses     *PauseService
}

func NewCheckService(db *mongo.Database, incidents *IncidentService) *CheckService {
	return &CheckService{db: db, collection: db.Collection(ChecksCollection), incidents: incidents, pauses: NewPauseService(db)}
}

func (s *CheckService) EnsureSchema(ctx context.Context) error {
	if err := s.pauses.EnsureSchema(ctx); err != nil {
		return err
	}
	return ensureCollection(ctx, s.db, ChecksCollection, []mongo.IndexModel{
		{Keys: bson.D{{Key: "monitor_id", Value: 1}, {Key: "checked_at", Value: -1}}, Options: options.Index().SetName("monitor_checked_at")},
		{Keys: bson.D{{Key: "checked_at", Value: 1}}, Options: options.Index().SetName("checked_at_ttl").SetExpireAfterSeconds(int32(models.CheckRetention.Seconds()))},
	})
}

func (s *CheckService) Record(ctx context.Context, monitorID string, result CheckResult) error {
	check := models.Check{
		ID:             checkIDPrefix + bson.NewObjectID().Hex(),
		MonitorID:      monitorID,
		Status:         result.Status,
		MeasuredStatus: result.MeasuredStatus,
		ResponseTime:   result.ResponseTime,
		StatusCode:     result.StatusCode,
		Error:          result.Error,
		Timings:        result.Timings,
		Measures:       result.Measures,
		Retried:        result.Retried,
		CheckedAt:      result.CheckedAt,
	}
	if _, err := s.collection.InsertOne(ctx, check); err != nil {
		return fmt.Errorf("registrar verificação: %w", err)
	}
	return s.incidents.Track(ctx, check)
}

// RecentResponseTimes returns the response times of the last checks of a
// monitor that got an answer, oldest first.
func (s *CheckService) RecentResponseTimes(ctx context.Context, monitorID string, limit int) ([]int64, error) {
	cursor, err := s.collection.Find(ctx,
		bson.D{{Key: "monitor_id", Value: monitorID}, {Key: "status", Value: bson.D{{Key: "$nin", Value: bson.A{models.MonitorStatusOffline, models.MonitorStatusMaintenance}}}}},
		options.Find().SetSort(bson.D{{Key: "checked_at", Value: -1}}).SetLimit(int64(limit)).SetProjection(bson.D{{Key: "response_time", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("buscar tempos de resposta: %w", err)
	}
	var rows []struct {
		ResponseTime int64 `bson:"response_time"`
	}
	if err := cursor.All(ctx, &rows); err != nil {
		return nil, fmt.Errorf("ler tempos de resposta: %w", err)
	}
	times := make([]int64, len(rows))
	for i, r := range rows {
		times[len(rows)-1-i] = r.ResponseTime
	}
	return times, nil
}

// NormalResponseTimes is the median response time of each monitor since a
// moment, and how many checks it came from. Offline checks and maintenance
// tell nothing about the speed of a site and are left out.
func (s *CheckService) NormalResponseTimes(ctx context.Context, since time.Time) (map[string]NormalResponse, error) {
	cursor, err := s.collection.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{
			{Key: "checked_at", Value: bson.D{{Key: "$gte", Value: since}}},
			{Key: "status", Value: bson.D{{Key: "$nin", Value: bson.A{models.MonitorStatusOffline, models.MonitorStatusMaintenance}}}},
		}}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$monitor_id"},
			{Key: "checks", Value: bson.D{{Key: "$sum", Value: 1}}},
			{Key: "first", Value: bson.D{{Key: "$min", Value: "$checked_at"}}},
			{Key: "median", Value: bson.D{{Key: "$median", Value: bson.D{{Key: "input", Value: "$response_time"}, {Key: "method", Value: "approximate"}}}}},
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("calcular tempo normal: %w", err)
	}
	var rows []struct {
		MonitorID string    `bson:"_id"`
		Checks    int       `bson:"checks"`
		Median    float64   `bson:"median"`
		First     time.Time `bson:"first"`
	}
	if err := cursor.All(ctx, &rows); err != nil {
		return nil, fmt.Errorf("ler tempo normal: %w", err)
	}
	normals := make(map[string]NormalResponse, len(rows))
	for _, r := range rows {
		normals[r.MonitorID] = NormalResponse{Median: time.Duration(r.Median) * time.Millisecond, Checks: r.Checks, First: r.First}
	}
	return normals, nil
}

type NormalResponse struct {
	Median time.Duration
	Checks int
	// First is the oldest check in the window: how far the history goes.
	First time.Time
}

func (s *CheckService) History(ctx context.Context, rangeKey models.CheckRange, monitorID string) (*models.CheckHistory, error) {
	duration, ok := rangeKey.Duration()
	if !ok {
		return nil, ErrInvalidRange
	}
	to := time.Now().UTC().Truncate(time.Millisecond)
	return s.between(ctx, rangeKey, to.Add(-duration), to, monitorID)
}

func (s *CheckService) HistoryBetween(ctx context.Context, from, to time.Time, monitorID string) (*models.CheckHistory, error) {
	from = from.UTC().Truncate(time.Millisecond)
	to = to.UTC().Truncate(time.Millisecond)
	if !to.After(from) || to.Sub(from) > models.MaxCustomRange {
		return nil, ErrInvalidRange
	}
	return s.between(ctx, models.CheckRangeCustom, from, to, monitorID)
}

func (s *CheckService) between(ctx context.Context, rangeKey models.CheckRange, from, to time.Time, monitorID string) (*models.CheckHistory, error) {
	filter := bson.D{{Key: "checked_at", Value: bson.D{{Key: "$gte", Value: from}, {Key: "$lte", Value: to}}}}
	if monitorID != "" {
		filter = append(filter, bson.E{Key: "monitor_id", Value: monitorID})
	}

	cursor, err := s.collection.Find(ctx, filter, options.Find().
		SetSort(bson.D{{Key: "checked_at", Value: -1}}).
		SetLimit(maxChecksPerPage+1))
	if err != nil {
		return nil, fmt.Errorf("buscar verificações: %w", err)
	}

	checks := []models.Check{}
	if err := cursor.All(ctx, &checks); err != nil {
		return nil, fmt.Errorf("ler verificações: %w", err)
	}
	truncated := len(checks) > maxChecksPerPage
	if truncated {
		checks = checks[:maxChecksPerPage]
	}
	slices.Reverse(checks)
	pauses, err := s.pauses.Between(ctx, from, to)
	if err != nil {
		return nil, err
	}
	return &models.CheckHistory{Range: rangeKey, From: from, To: to, Truncated: truncated, Checks: checks, Pauses: pauses}, nil
}

func (s *CheckService) DeleteByMonitor(ctx context.Context, monitorID string) error {
	if _, err := s.collection.DeleteMany(ctx, bson.D{{Key: "monitor_id", Value: monitorID}}); err != nil {
		return fmt.Errorf("excluir verificações do monitor %s: %w", monitorID, err)
	}
	return s.incidents.DeleteByMonitor(ctx, monitorID)
}

func (s *CheckService) BackfillFromMonitors(ctx context.Context, monitors []models.Monitor) error {
	for _, m := range monitors {
		if m.LastChecked == nil {
			continue
		}
		count, err := s.collection.CountDocuments(ctx, bson.D{{Key: "monitor_id", Value: m.ID}}, options.Count().SetLimit(1))
		if err != nil {
			return fmt.Errorf("contar verificações: %w", err)
		}
		if count > 0 {
			continue
		}
		err = s.Record(ctx, m.ID, CheckResult{
			Status:       m.Status,
			ResponseTime: m.ResponseTime,
			StatusCode:   m.StatusCode,
			Error:        m.LastError,
			CheckedAt:    *m.LastChecked,
		})
		if err != nil {
			return err
		}
	}
	return nil
}
