package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	IncidentsCollection  = "incidents"
	migrationsCollection = "migrations"
	incidentIDPrefix     = "incident_"
	maxIncidentsPerPage  = 5000
	incidentsBackfillKey = "incidents_from_checks_v2"
	backfillBatchSize    = 500
)

type IncidentService struct {
	db         *mongo.Database
	collection *mongo.Collection
}

func NewIncidentService(db *mongo.Database) *IncidentService {
	return &IncidentService{db: db, collection: db.Collection(IncidentsCollection)}
}

func (s *IncidentService) EnsureSchema(ctx context.Context) error {
	return ensureCollection(ctx, s.db, IncidentsCollection, []mongo.IndexModel{
		{Keys: bson.D{{Key: "monitor_id", Value: 1}, {Key: "ended_at", Value: 1}}, Options: options.Index().SetName("monitor_open")},
		{Keys: bson.D{{Key: "started_at", Value: -1}}, Options: options.Index().SetName("started_at_desc")},
		{Keys: bson.D{{Key: "ended_at", Value: 1}}, Options: options.Index().SetName("ended_at_ttl").SetExpireAfterSeconds(int32(models.CheckRetention.Seconds()))},
	})
}

func (s *IncidentService) Track(ctx context.Context, check models.Check) error {
	var open models.Incident
	err := s.collection.FindOne(ctx, bson.D{{Key: "monitor_id", Value: check.MonitorID}, {Key: "ended_at", Value: nil}}).Decode(&open)
	hasOpen := err == nil
	if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return fmt.Errorf("buscar incidente aberto: %w", err)
	}

	// A maintenance window closes what was open: what happens during it is
	// expected, and a problem still there after it opens a new incident.
	if check.Status == models.MonitorStatusMaintenance {
		if hasOpen {
			return s.close(ctx, open.ID, endOf(open, check.CheckedAt))
		}
		return nil
	}

	bad := models.IsIncidentStatus(check.Status)
	if hasOpen && !bad && open.Status == models.MonitorStatusDegraded {
		return s.recover(ctx, open, check.CheckedAt)
	}
	if hasOpen && (!bad || open.Status != check.Status) {
		if err := s.close(ctx, open.ID, endOf(open, check.CheckedAt)); err != nil {
			return err
		}
		hasOpen = false
	}
	if !bad {
		return nil
	}
	if hasOpen {
		return s.extend(ctx, open.ID, check)
	}
	_, err = s.collection.InsertOne(ctx, newIncident(check))
	if err != nil {
		return fmt.Errorf("abrir incidente: %w", err)
	}
	return nil
}

func newIncident(check models.Check) models.Incident {
	return models.Incident{
		ID:                incidentIDPrefix + bson.NewObjectID().Hex(),
		MonitorID:         check.MonitorID,
		Status:            check.Status,
		StartedAt:         check.CheckedAt,
		LastCheckedAt:     check.CheckedAt,
		Checks:            1,
		Error:             check.Error,
		LastError:         check.Error,
		MinResponseTime:   check.ResponseTime,
		MaxResponseTime:   check.ResponseTime,
		TotalResponseTime: check.ResponseTime,
	}
}

// endOf is when an incident ends if it is closed by a check at the given time:
// a degraded incident that was already recovering ended when it recovered.
func endOf(incident models.Incident, at time.Time) time.Time {
	if incident.RecoveringSince != nil {
		return *incident.RecoveringSince
	}
	return at
}

// recover handles a normal check on an open degraded incident: the first one
// starts the recovery window, and the incident closes once the window passes.
func (s *IncidentService) recover(ctx context.Context, open models.Incident, at time.Time) error {
	if open.RecoveringSince == nil {
		if _, err := s.collection.UpdateByID(ctx, open.ID, bson.D{{Key: "$set", Value: bson.D{{Key: "recovering_since", Value: at}}}}); err != nil {
			return fmt.Errorf("atualizar incidente %s: %w", open.ID, err)
		}
		return nil
	}
	if at.Sub(*open.RecoveringSince) < models.InstabilityRecoveryWindow {
		return nil
	}
	return s.close(ctx, open.ID, *open.RecoveringSince)
}

// CloseForMaintenance closes the open incident of a monitor when a
// maintenance window starts: nothing is checked during it, and a problem still
// there after it opens a new incident.
func (s *IncidentService) CloseForMaintenance(ctx context.Context, monitorID string, at time.Time) error {
	var open models.Incident
	err := s.collection.FindOne(ctx, bson.D{{Key: "monitor_id", Value: monitorID}, {Key: "ended_at", Value: nil}}).Decode(&open)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("buscar incidente aberto: %w", err)
	}
	end := endOf(open, at)
	if end.Before(open.StartedAt) {
		end = open.StartedAt
	}
	return s.close(ctx, open.ID, end)
}

func (s *IncidentService) close(ctx context.Context, id string, at time.Time) error {
	if _, err := s.collection.UpdateByID(ctx, id, bson.D{{Key: "$set", Value: bson.D{{Key: "ended_at", Value: at}}}}); err != nil {
		return fmt.Errorf("encerrar incidente %s: %w", id, err)
	}
	return nil
}

func (s *IncidentService) extend(ctx context.Context, id string, check models.Check) error {
	set := bson.D{{Key: "last_checked_at", Value: check.CheckedAt}}
	if check.Error != "" {
		set = append(set, bson.E{Key: "last_error", Value: check.Error})
	}
	update := bson.D{
		{Key: "$set", Value: set},
		{Key: "$unset", Value: bson.D{{Key: "recovering_since", Value: ""}}},
		{Key: "$inc", Value: bson.D{{Key: "checks", Value: 1}, {Key: "total_response_time", Value: check.ResponseTime}}},
		{Key: "$min", Value: bson.D{{Key: "min_response_time", Value: check.ResponseTime}}},
		{Key: "$max", Value: bson.D{{Key: "max_response_time", Value: check.ResponseTime}}},
	}
	if _, err := s.collection.UpdateByID(ctx, id, update); err != nil {
		return fmt.Errorf("atualizar incidente %s: %w", id, err)
	}
	return nil
}

func (s *IncidentService) List(ctx context.Context, rangeKey models.CheckRange, monitorID string, state models.IncidentStateFilter) (*models.IncidentList, error) {
	duration, ok := rangeKey.Duration()
	if !ok {
		return nil, ErrInvalidRange
	}
	to := time.Now().UTC().Truncate(time.Millisecond)
	return s.between(ctx, rangeKey, to.Add(-duration), to, monitorID, state)
}

func (s *IncidentService) ListBetween(ctx context.Context, from, to time.Time, monitorID string, state models.IncidentStateFilter) (*models.IncidentList, error) {
	from = from.UTC().Truncate(time.Millisecond)
	to = to.UTC().Truncate(time.Millisecond)
	if !to.After(from) || to.Sub(from) > models.MaxCustomRange {
		return nil, ErrInvalidRange
	}
	return s.between(ctx, models.CheckRangeCustom, from, to, monitorID, state)
}

func (s *IncidentService) between(ctx context.Context, rangeKey models.CheckRange, from, to time.Time, monitorID string, state models.IncidentStateFilter) (*models.IncidentList, error) {
	filter := bson.D{
		{Key: "started_at", Value: bson.D{{Key: "$lte", Value: to}}},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "ended_at", Value: nil}},
			bson.D{{Key: "ended_at", Value: bson.D{{Key: "$gte", Value: from}}}},
		}},
	}
	if monitorID != "" {
		filter = append(filter, bson.E{Key: "monitor_id", Value: monitorID})
	}
	summary, err := s.summary(ctx, filter, from, to)
	if err != nil {
		return nil, err
	}
	switch state {
	case models.IncidentStateOpen:
		filter = append(filter, bson.E{Key: "ended_at", Value: nil})
	case models.IncidentStateResolved:
		filter = append(filter, bson.E{Key: "ended_at", Value: bson.D{{Key: "$ne", Value: nil}}})
	}

	cursor, err := s.collection.Find(ctx, filter, options.Find().
		SetSort(bson.D{{Key: "started_at", Value: -1}}).
		SetLimit(maxIncidentsPerPage+1))
	if err != nil {
		return nil, fmt.Errorf("buscar incidentes: %w", err)
	}
	incidents := []models.Incident{}
	if err := cursor.All(ctx, &incidents); err != nil {
		return nil, fmt.Errorf("ler incidentes: %w", err)
	}
	truncated := len(incidents) > maxIncidentsPerPage
	if truncated {
		incidents = incidents[:maxIncidentsPerPage]
	}
	return &models.IncidentList{Range: rangeKey, From: from, To: to, Truncated: truncated, Summary: summary, Incidents: incidents}, nil
}

// summary reads only the fields the summary needs, of every incident of the
// period, so it does not depend on the page limit.
func (s *IncidentService) summary(ctx context.Context, filter bson.D, from, to time.Time) (models.IncidentSummary, error) {
	cursor, err := s.collection.Find(ctx, filter, options.Find().SetProjection(bson.D{
		{Key: "status", Value: 1}, {Key: "started_at", Value: 1}, {Key: "ended_at", Value: 1}, {Key: "recovering_since", Value: 1},
	}))
	if err != nil {
		return models.IncidentSummary{}, fmt.Errorf("resumir incidentes: %w", err)
	}
	var incidents []models.Incident
	if err := cursor.All(ctx, &incidents); err != nil {
		return models.IncidentSummary{}, fmt.Errorf("ler resumo de incidentes: %w", err)
	}
	return summarize(incidents, from, to, time.Now()), nil
}

func summarize(incidents []models.Incident, from, to, now time.Time) models.IncidentSummary {
	var sum models.IncidentSummary
	for _, inc := range incidents {
		open := inc.EndedAt == nil
		if inc.Status == models.MonitorStatusOffline {
			switch {
			case open:
				sum.Outages.Open++
			case !inc.EndedAt.Before(from) && !inc.EndedAt.After(to):
				sum.Outages.Resolved++
			}
			continue
		}
		if inc.Status != models.MonitorStatusDegraded {
			continue
		}
		if open {
			sum.Instability.Active++
			if inc.RecoveringSince != nil {
				sum.Instability.Stabilizing++
			}
		}
		if !inc.StartedAt.Before(from) && !inc.StartedAt.After(to) {
			sum.Instability.Alerts++
		}
		// The recovery window does not count as instability.
		end := now
		switch {
		case !open:
			end = *inc.EndedAt
		case inc.RecoveringSince != nil:
			end = *inc.RecoveringSince
		}
		start := inc.StartedAt
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		if end.After(start) {
			sum.Instability.UnstableMs += end.Sub(start).Milliseconds()
		}
	}
	return sum
}

func (s *IncidentService) DeleteByMonitor(ctx context.Context, monitorID string) error {
	if _, err := s.collection.DeleteMany(ctx, bson.D{{Key: "monitor_id", Value: monitorID}}); err != nil {
		return fmt.Errorf("excluir incidentes do monitor %s: %w", monitorID, err)
	}
	return nil
}

func (s *IncidentService) BackfillFromChecks(ctx context.Context) error {
	migrations := s.db.Collection(migrationsCollection)
	err := migrations.FindOne(ctx, bson.D{{Key: "_id", Value: incidentsBackfillKey}}).Err()
	if err == nil {
		return nil
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return fmt.Errorf("ler migrações: %w", err)
	}

	if _, err := s.collection.DeleteMany(ctx, bson.D{}); err != nil {
		return fmt.Errorf("limpar incidentes: %w", err)
	}
	cursor, err := s.db.Collection(ChecksCollection).Find(ctx, bson.D{}, options.Find().
		SetSort(bson.D{{Key: "monitor_id", Value: -1}, {Key: "checked_at", Value: 1}}).
		SetProjection(bson.D{{Key: "monitor_id", Value: 1}, {Key: "status", Value: 1}, {Key: "response_time", Value: 1}, {Key: "error", Value: 1}, {Key: "checked_at", Value: 1}}))
	if err != nil {
		return fmt.Errorf("ler verificações: %w", err)
	}
	defer cursor.Close(ctx)

	var batch []any
	var current *models.Incident
	total := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if _, err := s.collection.InsertMany(ctx, batch); err != nil {
			return fmt.Errorf("gravar incidentes: %w", err)
		}
		total += len(batch)
		batch = batch[:0]
		return nil
	}
	finish := func(end *time.Time) error {
		if current == nil {
			return nil
		}
		current.EndedAt = end
		batch = append(batch, *current)
		current = nil
		if len(batch) >= backfillBatchSize {
			return flush()
		}
		return nil
	}

	for cursor.Next(ctx) {
		var check models.Check
		if err := cursor.Decode(&check); err != nil {
			return fmt.Errorf("ler verificação: %w", err)
		}
		if current != nil && current.MonitorID != check.MonitorID {
			if err := finish(nil); err != nil {
				return err
			}
		}
		bad := models.IsIncidentStatus(check.Status)
		if current != nil && !bad && current.Status == models.MonitorStatusDegraded {
			if current.RecoveringSince == nil {
				at := check.CheckedAt
				current.RecoveringSince = &at
				continue
			}
			if check.CheckedAt.Sub(*current.RecoveringSince) < models.InstabilityRecoveryWindow {
				continue
			}
			at := *current.RecoveringSince
			current.RecoveringSince = nil
			if err := finish(&at); err != nil {
				return err
			}
			continue
		}
		if current != nil && (!bad || current.Status != check.Status) {
			at := endOf(*current, check.CheckedAt)
			current.RecoveringSince = nil
			if err := finish(&at); err != nil {
				return err
			}
		}
		if !bad {
			continue
		}
		if current == nil {
			incident := newIncident(check)
			current = &incident
			continue
		}
		current.Checks++
		current.RecoveringSince = nil
		current.LastCheckedAt = check.CheckedAt
		current.TotalResponseTime += check.ResponseTime
		current.MinResponseTime = min(current.MinResponseTime, check.ResponseTime)
		current.MaxResponseTime = max(current.MaxResponseTime, check.ResponseTime)
		if check.Error != "" {
			current.LastError = check.Error
		}
	}
	if err := cursor.Err(); err != nil {
		return fmt.Errorf("ler verificações: %w", err)
	}
	if err := finish(nil); err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}

	if _, err := migrations.InsertOne(ctx, bson.D{{Key: "_id", Value: incidentsBackfillKey}, {Key: "done_at", Value: time.Now().UTC()}}); err != nil {
		return fmt.Errorf("registrar migração: %w", err)
	}
	log.Printf("incidentes reconstruídos a partir do histórico: %d", total)
	return nil
}
