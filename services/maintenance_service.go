package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	MaintenancesCollection = "maintenances"
	maintenanceIDPrefix    = "maintenance_"
	maxMaintenanceReason   = 200
	maxMaintenancesListed  = 500
)

var (
	ErrMaintenanceNotFound = errors.New("manutenção não encontrada")
	ErrMaintenanceFinished = errors.New("manutenção já encerrada")
)

type MaintenanceService struct {
	db         *mongo.Database
	collection *mongo.Collection
}

func NewMaintenanceService(db *mongo.Database) *MaintenanceService {
	return &MaintenanceService{db: db, collection: db.Collection(MaintenancesCollection)}
}

func (s *MaintenanceService) EnsureSchema(ctx context.Context) error {
	return ensureCollection(ctx, s.db, MaintenancesCollection, []mongo.IndexModel{
		{Keys: bson.D{{Key: "monitor_ids", Value: 1}, {Key: "starts_at", Value: 1}}, Options: options.Index().SetName("monitor_starts_at")},
		{Keys: bson.D{{Key: "ends_at", Value: 1}}, Options: options.Index().SetName("ends_at_ttl").SetExpireAfterSeconds(int32(models.CheckRetention.Seconds()))},
	})
}

func (s *MaintenanceService) Create(ctx context.Context, input models.CreateMaintenanceInput) (*models.Maintenance, error) {
	current := now()
	fields := map[string]string{}

	ids := uniqueIDs(input.MonitorIDs)
	if len(ids) == 0 {
		fields["monitor_ids"] = "Escolha pelo menos um monitor."
	} else {
		count, err := s.db.Collection(MonitorsCollection).CountDocuments(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}})
		if err != nil {
			return nil, fmt.Errorf("conferir monitores: %w", err)
		}
		if int(count) != len(ids) {
			fields["monitor_ids"] = "Algum monitor não existe mais. Recarregue a página."
		}
	}

	reason := strings.TrimSpace(input.Reason)
	if utf8.RuneCountInString(reason) > maxMaintenanceReason {
		fields["reason"] = fmt.Sprintf("Use até %d caracteres.", maxMaintenanceReason)
	}

	start := current
	if input.StartsAt != nil && input.StartsAt.After(current) {
		start = input.StartsAt.UTC().Truncate(time.Millisecond)
		if start.Sub(current) > models.MaxMaintenanceAhead {
			fields["starts_at"] = "Agende para no máximo 90 dias à frente."
		}
	}

	var end *time.Time
	switch {
	case input.DurationMinutes < 0:
		fields["duration_minutes"] = "Informe uma duração positiva."
	case input.DurationMinutes > 0:
		at := start.Add(time.Duration(input.DurationMinutes) * time.Minute)
		end = &at
	case input.EndsAt != nil:
		at := input.EndsAt.UTC().Truncate(time.Millisecond)
		end = &at
	}
	if end != nil {
		switch {
		case !end.After(start):
			fields["ends_at"] = "O fim precisa ser depois do início."
		case end.Sub(start) > models.MaxMaintenanceLength:
			fields["ends_at"] = "Uma janela com fim pode durar no máximo 7 dias. Para mais tempo, use \"Até eu encerrar\"."
		}
	}
	if len(fields) == 0 {
		conflict, err := s.overlapping(ctx, ids, start, end)
		if err != nil {
			return nil, err
		}
		if conflict != "" {
			fields["monitor_ids"] = conflict
		}
	}
	if len(fields) > 0 {
		return nil, &ValidationError{Fields: fields}
	}

	maintenance := &models.Maintenance{
		ID:         maintenanceIDPrefix + bson.NewObjectID().Hex(),
		MonitorIDs: ids,
		Reason:     reason,
		StartsAt:   start,
		EndsAt:     end,
		CreatedAt:  current,
	}
	if _, err := s.collection.InsertOne(ctx, maintenance); err != nil {
		return nil, fmt.Errorf("criar manutenção: %w", err)
	}
	maintenance.State = maintenance.StateAt(current)
	return maintenance, nil
}

// overlapping tells which monitors already have a window that overlaps
// [start, end), where a nil end never ends. It returns "" when none does.
func (s *MaintenanceService) overlapping(ctx context.Context, ids []string, start time.Time, end *time.Time) (string, error) {
	filter := bson.D{
		{Key: "monitor_ids", Value: bson.D{{Key: "$in", Value: ids}}},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "ends_at", Value: nil}},
			bson.D{{Key: "ends_at", Value: bson.D{{Key: "$gt", Value: start}}}},
		}},
	}
	if end != nil {
		filter = append(filter, bson.E{Key: "starts_at", Value: bson.D{{Key: "$lt", Value: *end}}})
	}
	cursor, err := s.collection.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "starts_at", Value: 1}}))
	if err != nil {
		return "", fmt.Errorf("conferir manutenções: %w", err)
	}
	var found []models.Maintenance
	if err := cursor.All(ctx, &found); err != nil {
		return "", fmt.Errorf("ler manutenções: %w", err)
	}
	if len(found) == 0 {
		return "", nil
	}

	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	var clashing []string
	seen := map[string]bool{}
	for _, m := range found {
		for _, id := range m.MonitorIDs {
			if wanted[id] && !seen[id] {
				seen[id] = true
				clashing = append(clashing, id)
			}
		}
	}
	names := make([]string, 0, len(clashing))
	cursor, err = s.db.Collection(MonitorsCollection).Find(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: clashing}}}}, options.Find().SetProjection(bson.D{{Key: "name", Value: 1}}))
	if err != nil {
		return "", fmt.Errorf("buscar nomes dos monitores: %w", err)
	}
	var monitors []models.Monitor
	if err := cursor.All(ctx, &monitors); err != nil {
		return "", fmt.Errorf("ler nomes dos monitores: %w", err)
	}
	for _, m := range monitors {
		names = append(names, m.Name)
	}
	if len(names) == 1 {
		return fmt.Sprintf("%s já tem uma manutenção nesse período. Encerre ou cancele a outra, ou escolha outro horário.", names[0]), nil
	}
	return fmt.Sprintf("Já têm manutenção nesse período: %s. Encerre ou cancele as outras, ou escolha outro horário.", strings.Join(names, ", ")), nil
}

// List returns the windows that are scheduled, active or finished, the most
// recent start first. An empty state returns all of them.
func (s *MaintenanceService) List(ctx context.Context, state, monitorID string) (*models.MaintenanceList, error) {
	current := now()
	filter := bson.D{}
	if monitorID != "" {
		filter = append(filter, bson.E{Key: "monitor_ids", Value: monitorID})
	}
	switch state {
	case "":
	case models.MaintenanceScheduled:
		filter = append(filter, bson.E{Key: "starts_at", Value: bson.D{{Key: "$gt", Value: current}}})
	case models.MaintenanceActive:
		filter = append(filter, activeFilter(current)...)
	case models.MaintenanceFinished:
		filter = append(filter, bson.E{Key: "ends_at", Value: bson.D{{Key: "$lte", Value: current}}})
	default:
		return nil, &ValidationError{Fields: map[string]string{"state": "Use scheduled, active ou finished."}}
	}
	cursor, err := s.collection.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "starts_at", Value: -1}}).SetLimit(maxMaintenancesListed))
	if err != nil {
		return nil, fmt.Errorf("buscar manutenções: %w", err)
	}
	list := []models.Maintenance{}
	if err := cursor.All(ctx, &list); err != nil {
		return nil, fmt.Errorf("ler manutenções: %w", err)
	}
	for i := range list {
		list[i].State = list[i].StateAt(current)
	}
	return &models.MaintenanceList{Maintenances: list}, nil
}

// End finishes an active window now. A window that has not started yet is
// canceled, so it leaves no trace.
func (s *MaintenanceService) End(ctx context.Context, id string) (*models.Maintenance, error) {
	var maintenance models.Maintenance
	err := s.collection.FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&maintenance)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrMaintenanceNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("buscar manutenção: %w", err)
	}
	current := now()
	switch maintenance.StateAt(current) {
	case models.MaintenanceFinished:
		return nil, ErrMaintenanceFinished
	case models.MaintenanceScheduled:
		if _, err := s.collection.DeleteOne(ctx, bson.D{{Key: "_id", Value: id}}); err != nil {
			return nil, fmt.Errorf("cancelar manutenção: %w", err)
		}
		maintenance.EndsAt = &current
		maintenance.StartsAt = current
		maintenance.State = "canceled"
		return &maintenance, nil
	}
	if _, err := s.collection.UpdateOne(ctx, bson.D{{Key: "_id", Value: id}}, bson.D{{Key: "$set", Value: bson.D{
		{Key: "ends_at", Value: current},
		{Key: "ended_early", Value: true},
	}}}); err != nil {
		return nil, fmt.Errorf("encerrar manutenção: %w", err)
	}
	maintenance.EndsAt = &current
	maintenance.EndedEarly = true
	maintenance.State = models.MaintenanceFinished
	return &maintenance, nil
}

// Current returns, for each monitor, its active window and the next scheduled
// one.
func (s *MaintenanceService) Current(ctx context.Context) (active, next map[string]models.Maintenance, err error) {
	current := now()
	filter := bson.D{{Key: "$or", Value: bson.A{
		bson.D{{Key: "ends_at", Value: nil}},
		bson.D{{Key: "ends_at", Value: bson.D{{Key: "$gt", Value: current}}}},
	}}}
	cursor, err := s.collection.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "starts_at", Value: 1}}))
	if err != nil {
		return nil, nil, fmt.Errorf("buscar manutenções: %w", err)
	}
	var list []models.Maintenance
	if err := cursor.All(ctx, &list); err != nil {
		return nil, nil, fmt.Errorf("ler manutenções: %w", err)
	}
	active, next = map[string]models.Maintenance{}, map[string]models.Maintenance{}
	for _, m := range list {
		m.State = m.StateAt(current)
		for _, id := range m.MonitorIDs {
			if m.State == models.MaintenanceActive {
				if _, ok := active[id]; !ok {
					active[id] = m
				}
			} else if _, ok := next[id]; !ok {
				next[id] = m
			}
		}
	}
	return active, next, nil
}

// RemoveMonitor takes a deleted monitor out of every window, and deletes the
// windows left with no monitor.
func (s *MaintenanceService) RemoveMonitor(ctx context.Context, monitorID string) error {
	if _, err := s.collection.UpdateMany(ctx, bson.D{{Key: "monitor_ids", Value: monitorID}}, bson.D{{Key: "$pull", Value: bson.D{{Key: "monitor_ids", Value: monitorID}}}}); err != nil {
		return fmt.Errorf("retirar monitor das manutenções: %w", err)
	}
	if _, err := s.collection.DeleteMany(ctx, bson.D{{Key: "monitor_ids", Value: bson.D{{Key: "$size", Value: 0}}}}); err != nil {
		return fmt.Errorf("apagar manutenções vazias: %w", err)
	}
	return nil
}

func activeFilter(at time.Time) bson.D {
	return bson.D{
		{Key: "starts_at", Value: bson.D{{Key: "$lte", Value: at}}},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "ends_at", Value: nil}},
			bson.D{{Key: "ends_at", Value: bson.D{{Key: "$gt", Value: at}}}},
		}},
	}
}

func uniqueIDs(ids []string) []string {
	seen := map[string]bool{}
	result := []string{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			result = append(result, id)
		}
	}
	return result
}
