package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	MonitorsCollection = "monitors"
	monitorIDPrefix    = "monitor_"
	maxNameLength      = 100
	maxURLLength       = 2048
)

var (
	ErrMonitorNotFound = errors.New("monitor não encontrado")
	hexColorPattern    = regexp.MustCompile(`^#[0-9a-f]{6}$`)
)

type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string {
	return "dados inválidos"
}

type MonitorService struct {
	db         *mongo.Database
	collection *mongo.Collection
	checker    *Checker
	checks     *CheckService
}

func NewMonitorService(db *mongo.Database, checker *Checker, checks *CheckService) *MonitorService {
	return &MonitorService{db: db, collection: db.Collection(MonitorsCollection), checker: checker, checks: checks}
}

func (s *MonitorService) EnsureSchema(ctx context.Context) error {
	return ensureCollection(ctx, s.db, MonitorsCollection, []mongo.IndexModel{
		{Keys: bson.D{{Key: "created_at", Value: -1}}, Options: options.Index().SetName("created_at_desc")},
	})
}

func (s *MonitorService) List(ctx context.Context) ([]models.Monitor, error) {
	cursor, err := s.collection.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("buscar monitores: %w", err)
	}

	monitors := []models.Monitor{}
	if err := cursor.All(ctx, &monitors); err != nil {
		return nil, fmt.Errorf("ler monitores: %w", err)
	}
	return monitors, nil
}

func (s *MonitorService) Create(ctx context.Context, input models.CreateMonitorInput) (*models.Monitor, error) {
	normalized, err := validateCreateInput(input)
	if err != nil {
		return nil, err
	}

	monitor := &models.Monitor{
		ID:        monitorIDPrefix + bson.NewObjectID().Hex(),
		Name:      normalized.Name,
		URL:       normalized.URL,
		Type:      normalized.Type,
		Color:     normalized.Color,
		CreatedAt: time.Now().UTC().Truncate(time.Millisecond),
	}
	result := s.probe(ctx, monitor)

	if _, err := s.collection.InsertOne(ctx, monitor); err != nil {
		return nil, fmt.Errorf("inserir monitor: %w", err)
	}
	if err := s.checks.Record(ctx, monitor.ID, result); err != nil {
		return nil, err
	}
	return monitor, nil
}

func (s *MonitorService) Update(ctx context.Context, id string, input models.UpdateMonitorInput) (*models.Monitor, error) {
	current, err := s.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	merged := models.CreateMonitorInput{Name: current.Name, URL: current.URL, Type: current.Type, Color: current.Color}
	if input.Name != nil {
		merged.Name = *input.Name
	}
	if input.URL != nil {
		merged.URL = *input.URL
	}
	if input.Type != nil {
		merged.Type = *input.Type
	}
	if input.Color != nil {
		merged.Color = *input.Color
	}
	normalized, err := validateCreateInput(merged)
	if err != nil {
		return nil, err
	}

	updated := *current
	updated.Name = normalized.Name
	updated.Color = normalized.Color
	recheck := normalized.URL != current.URL || normalized.Type != current.Type
	var result CheckResult
	if recheck {
		updated.URL = normalized.URL
		updated.Type = normalized.Type
		updated.HasSSL = nil
		result = s.probe(ctx, &updated)
	}

	set := bson.D{
		{Key: "name", Value: updated.Name},
		{Key: "url", Value: updated.URL},
		{Key: "type", Value: updated.Type},
		{Key: "status", Value: updated.Status},
		{Key: "response_time", Value: updated.ResponseTime},
		{Key: "last_checked", Value: updated.LastChecked},
	}
	unset := bson.D{}
	optional := []struct {
		key   string
		value any
		empty bool
	}{
		{"color", updated.Color, updated.Color == ""},
		{"status_code", updated.StatusCode, updated.StatusCode == 0},
		{"last_error", updated.LastError, updated.LastError == ""},
		{"has_ssl", updated.HasSSL, updated.HasSSL == nil},
	}
	for _, field := range optional {
		if field.empty {
			unset = append(unset, bson.E{Key: field.key, Value: ""})
		} else {
			set = append(set, bson.E{Key: field.key, Value: field.value})
		}
	}
	update := bson.D{{Key: "$set", Value: set}}
	if len(unset) > 0 {
		update = append(update, bson.E{Key: "$unset", Value: unset})
	}

	res, err := s.collection.UpdateOne(ctx, bson.D{{Key: "_id", Value: id}}, update)
	if err != nil {
		return nil, fmt.Errorf("atualizar monitor %s: %w", id, err)
	}
	if res.MatchedCount == 0 {
		return nil, ErrMonitorNotFound
	}
	if recheck {
		if err := s.checks.Record(ctx, id, result); err != nil {
			return nil, err
		}
	}
	return &updated, nil
}

func (s *MonitorService) probe(ctx context.Context, monitor *models.Monitor) CheckResult {
	var result CheckResult
	if monitor.Type != models.MonitorTypeDNS && !hasScheme(monitor.URL) {
		monitor.URL, result = s.checker.DetectScheme(ctx, monitor.URL)
	} else {
		result = s.checker.Check(ctx, *monitor)
	}
	if monitor.Type == models.MonitorTypeAuto {
		monitor.Type = detectType(result)
	}
	monitor.HasSSL = result.HasSSL
	monitor.Status = result.Status
	monitor.ResponseTime = result.ResponseTime
	monitor.StatusCode = result.StatusCode
	monitor.LastError = result.Error
	monitor.LastChecked = &result.CheckedAt
	return result
}

func (s *MonitorService) GetByID(ctx context.Context, id string) (*models.Monitor, error) {
	var monitor models.Monitor
	err := s.collection.FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&monitor)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrMonitorNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("buscar monitor %s: %w", id, err)
	}
	return &monitor, nil
}

func (s *MonitorService) Delete(ctx context.Context, id string) error {
	result, err := s.collection.DeleteOne(ctx, bson.D{{Key: "_id", Value: id}})
	if err != nil {
		return fmt.Errorf("excluir monitor %s: %w", id, err)
	}
	if result.DeletedCount == 0 {
		return ErrMonitorNotFound
	}
	return s.checks.DeleteByMonitor(ctx, id)
}

func (s *MonitorService) ApplyResult(ctx context.Context, id string, result CheckResult) (bool, error) {
	set := bson.D{
		{Key: "status", Value: result.Status},
		{Key: "response_time", Value: result.ResponseTime},
		{Key: "last_checked", Value: result.CheckedAt},
	}
	unset := bson.D{}
	if result.StatusCode > 0 {
		set = append(set, bson.E{Key: "status_code", Value: result.StatusCode})
	} else {
		unset = append(unset, bson.E{Key: "status_code", Value: ""})
	}
	if result.Error != "" {
		set = append(set, bson.E{Key: "last_error", Value: result.Error})
	} else {
		unset = append(unset, bson.E{Key: "last_error", Value: ""})
	}
	if result.HasSSL != nil {
		set = append(set, bson.E{Key: "has_ssl", Value: *result.HasSSL})
	}

	update := bson.D{{Key: "$set", Value: set}}
	if len(unset) > 0 {
		update = append(update, bson.E{Key: "$unset", Value: unset})
	}
	res, err := s.collection.UpdateOne(ctx, bson.D{{Key: "_id", Value: id}}, update)
	if err != nil {
		return false, fmt.Errorf("atualizar monitor %s: %w", id, err)
	}
	return res.MatchedCount > 0, nil
}

func validateCreateInput(input models.CreateMonitorInput) (models.CreateMonitorInput, error) {
	fields := map[string]string{}

	input.Name = strings.TrimSpace(input.Name)
	input.URL = strings.TrimSpace(input.URL)
	input.Type = models.MonitorType(strings.ToLower(strings.TrimSpace(string(input.Type))))
	input.Color = strings.ToLower(strings.TrimSpace(input.Color))
	if input.Type == "" {
		input.Type = models.MonitorTypeAuto
	}

	switch {
	case input.Name == "":
		fields["name"] = "O nome é obrigatório."
	case utf8.RuneCountInString(input.Name) > maxNameLength:
		fields["name"] = fmt.Sprintf("O nome deve ter no máximo %d caracteres.", maxNameLength)
	}

	if input.Color != "" && !hexColorPattern.MatchString(input.Color) {
		fields["color"] = "Use uma cor no formato #RRGGBB, ex.: #338ced."
	}

	if !input.Type.IsValid() && input.Type != models.MonitorTypeAuto {
		fields["type"] = "Tipo inválido. Use auto, http, api ou dns."
	}

	switch {
	case input.URL == "":
		fields["url"] = "A URL é obrigatória."
	case len(input.URL) > maxURLLength:
		fields["url"] = fmt.Sprintf("A URL deve ter no máximo %d caracteres.", maxURLLength)
	case input.Type == models.MonitorTypeDNS:
		host, ok := normalizeHostname(input.URL)
		if !ok {
			fields["url"] = "Informe um domínio ou subdomínio válido, ex.: api.exemplo.com."
		}
		input.URL = host
	case input.Type.IsValid() || input.Type == models.MonitorTypeAuto:
		address, ok := normalizeHTTPAddress(input.URL)
		if !ok {
			fields["url"] = "Informe um site ou URL válido, ex.: exemplo.com ou https://exemplo.com/health."
		}
		input.URL = address
	}

	if len(fields) > 0 {
		return input, &ValidationError{Fields: fields}
	}
	return input, nil
}

func hasScheme(raw string) bool {
	return strings.Contains(raw, "://")
}

func normalizeHTTPAddress(raw string) (string, bool) {
	if hasScheme(raw) {
		u, err := url.ParseRequestURI(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return "", false
		}
		return raw, true
	}

	u, err := url.ParseRequestURI("https://" + raw)
	if err != nil || u.User != nil {
		return "", false
	}
	if _, ok := normalizeHostname(u.Hostname()); !ok {
		return "", false
	}
	return raw, true
}

func normalizeHostname(raw string) (string, bool) {
	host := raw
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", false
		}
		host = u.Hostname()
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")

	if net.ParseIP(host) != nil || len(host) > 253 || !strings.Contains(host, ".") {
		return "", false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return "", false
			}
		}
	}
	return host, true
}

func detectType(result CheckResult) models.MonitorType {
	contentType := strings.ToLower(result.ContentType)
	if strings.Contains(contentType, "json") || strings.Contains(contentType, "xml") && !strings.Contains(contentType, "html") {
		return models.MonitorTypeAPI
	}
	return models.MonitorTypeHTTP
}
