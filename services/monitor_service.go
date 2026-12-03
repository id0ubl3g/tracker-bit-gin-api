package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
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
	minSlowAfterMs     = 100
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
	db           *mongo.Database
	collection   *mongo.Collection
	checker      *Checker
	checks       *CheckService
	maintenances *MaintenanceService
}

func NewMonitorService(db *mongo.Database, checker *Checker, checks *CheckService, maintenances *MaintenanceService) *MonitorService {
	return &MonitorService{db: db, collection: db.Collection(MonitorsCollection), checker: checker, checks: checks, maintenances: maintenances}
}

func (s *MonitorService) EnsureSchema(ctx context.Context) error {
	return ensureCollection(ctx, s.db, MonitorsCollection, []mongo.IndexModel{
		{Keys: bson.D{{Key: "created_at", Value: -1}}, Options: options.Index().SetName("created_at_desc")},
		{Keys: bson.D{{Key: "position", Value: 1}, {Key: "created_at", Value: -1}}, Options: options.Index().SetName("position_asc")},
	})
}

func (s *MonitorService) List(ctx context.Context) ([]models.Monitor, error) {
	cursor, err := s.collection.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "position", Value: 1}, {Key: "created_at", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("buscar monitores: %w", err)
	}

	monitors := []models.Monitor{}
	if err := cursor.All(ctx, &monitors); err != nil {
		return nil, fmt.Errorf("ler monitores: %w", err)
	}
	if err := s.annotate(ctx, monitors); err != nil {
		return nil, err
	}
	return monitors, nil
}

// annotate shows a monitor in a maintenance window with that status, keeping the status of its last check in measured_status.
func (s *MonitorService) annotate(ctx context.Context, monitors []models.Monitor) error {
	active, next, err := s.maintenances.Current(ctx)
	if err != nil {
		return err
	}
	for i := range monitors {
		m := &monitors[i]
		if window, ok := active[m.ID]; ok {
			m.Maintenance = &window
		}
		if window, ok := next[m.ID]; ok {
			m.NextMaintenance = &window
		}
		if m.Maintenance != nil {
			m.MeasuredStatus, m.Status = m.Status, models.MonitorStatusMaintenance
		}
	}
	return nil
}

// Get returns a monitor as the API shows it.
func (s *MonitorService) Get(ctx context.Context, id string) (*models.Monitor, error) {
	monitor, err := s.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	list := []models.Monitor{*monitor}
	if err := s.annotate(ctx, list); err != nil {
		return nil, err
	}
	return &list[0], nil
}

func (s *MonitorService) Create(ctx context.Context, input models.CreateMonitorInput) (*models.Monitor, error) {
	normalized, err := validateCreateInput(input)
	if err != nil {
		return nil, err
	}

	position, err := s.nextPosition(ctx)
	if err != nil {
		return nil, err
	}
	monitor := &models.Monitor{
		ID:          monitorIDPrefix + bson.NewObjectID().Hex(),
		Name:        normalized.Name,
		URL:         normalized.URL,
		Type:        normalized.Type,
		Color:       normalized.Color,
		SlowAfterMs: normalized.SlowAfterMs,
		Metric:      normalized.Metric,
		Position:    position,
		CreatedAt:   time.Now().UTC().Truncate(time.Millisecond),
	}
	// A new monitor learns its normal response time for its first days.
	learningEnds := monitor.CreatedAt.Add(models.LearningPeriod)
	monitor.LearningEndsAt = &learningEnds
	result := s.probe(ctx, monitor)

	if _, err := s.collection.InsertOne(ctx, monitor); err != nil {
		return nil, fmt.Errorf("inserir monitor: %w", err)
	}
	if err := s.checks.Record(ctx, monitor.ID, result); err != nil {
		return nil, err
	}
	return monitor, nil
}

// nextPosition puts a new monitor after all the others.
func (s *MonitorService) nextPosition(ctx context.Context) (int, error) {
	var last models.Monitor
	err := s.collection.FindOne(ctx, bson.D{}, options.FindOne().SetSort(bson.D{{Key: "position", Value: -1}}).SetProjection(bson.D{{Key: "position", Value: 1}})).Decode(&last)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("buscar posição dos monitores: %w", err)
	}
	return last.Position + 1, nil
}

// Reorder saves the order of the monitors. ids must list every monitor exactly
// once, so a client with an outdated list cannot lose or duplicate positions.
func (s *MonitorService) Reorder(ctx context.Context, ids []string) ([]models.Monitor, error) {
	current, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(current))
	for _, m := range current {
		known[m.ID] = true
	}
	seen := make(map[string]bool, len(ids))
	valid := len(ids) == len(current)
	for _, id := range ids {
		if !known[id] || seen[id] {
			valid = false
			break
		}
		seen[id] = true
	}
	if !valid {
		return nil, &ValidationError{Fields: map[string]string{"ids": "Envie todos os monitores, cada um uma vez. A lista pode estar desatualizada: recarregue e tente de novo."}}
	}

	writes := make([]mongo.WriteModel, len(ids))
	for i, id := range ids {
		writes[i] = mongo.NewUpdateOneModel().SetFilter(bson.D{{Key: "_id", Value: id}}).SetUpdate(bson.D{{Key: "$set", Value: bson.D{{Key: "position", Value: i}}}})
	}
	if len(writes) > 0 {
		if _, err := s.collection.BulkWrite(ctx, writes); err != nil {
			return nil, fmt.Errorf("ordenar monitores: %w", err)
		}
	}
	return s.List(ctx)
}

func (s *MonitorService) Update(ctx context.Context, id string, input models.UpdateMonitorInput) (*models.Monitor, error) {
	current, err := s.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	merged := models.CreateMonitorInput{Name: current.Name, URL: current.URL, Type: current.Type, Color: current.Color, SlowAfterMs: current.SlowAfterMs, Metric: current.Metric}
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
	if input.SlowAfterMs != nil {
		merged.SlowAfterMs = *input.SlowAfterMs
	}
	if input.Metric != nil {
		merged.Metric = *input.Metric
	}
	normalized, err := validateCreateInput(merged)
	if err != nil {
		return nil, err
	}

	updated := *current
	updated.Name = normalized.Name
	updated.Color = normalized.Color
	updated.SlowAfterMs = normalized.SlowAfterMs
	updated.Metric = normalized.Metric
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
		{"slow_after_ms", updated.SlowAfterMs, updated.SlowAfterMs == 0},
		{"status_code", updated.StatusCode, updated.StatusCode == 0},
		{"last_error", updated.LastError, updated.LastError == ""},
		{"has_ssl", updated.HasSSL, updated.HasSSL == nil},
		{"redirects_to", updated.RedirectsTo, updated.RedirectsTo == ""},
		{"metric", updated.Metric, updated.Metric == ""},
		{"measures", updated.Measures, updated.Measures == nil},
		{"detected_provider", updated.DetectedProvider, updated.DetectedProvider == ""},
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
		active, _, err := s.maintenances.Current(ctx)
		if err != nil {
			return nil, err
		}
		if _, ok := active[id]; ok {
			return s.Get(ctx, id)
		}
		if err := s.checks.Record(ctx, id, result); err != nil {
			return nil, err
		}
	}
	return s.Get(ctx, id)
}

func (s *MonitorService) probe(ctx context.Context, monitor *models.Monitor) CheckResult {
	var result CheckResult
	if monitor.Type.IsWeb() && !hasScheme(monitor.URL) {
		monitor.URL, result = s.checker.DetectScheme(ctx, *monitor)
		result.DNSProvider = s.checker.dns.provider(ctx, monitorHost(*monitor))
	} else {
		result = s.checker.Check(ctx, *monitor)
	}
	if monitor.Type == models.MonitorTypeAuto {
		monitor.Type = detectType(result)
	}
	if result.FinalURL != "" && sameAddress(monitor.URL, result.FinalURL) {
		monitor.URL = result.FinalURL
		result.FinalURL = ""
	}
	monitor.RedirectsTo = result.FinalURL
	monitor.HasSSL = result.HasSSL
	monitor.Status = result.Status
	monitor.ResponseTime = result.ResponseTime
	monitor.StatusCode = result.StatusCode
	monitor.LastError = result.Error
	monitor.Measures = result.Measures
	if result.Provider != "" {
		monitor.DetectedProvider = result.Provider
	}
	if result.DNSProvider != "" {
		monitor.DNSProvider = result.DNSProvider
	}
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
	if err := s.maintenances.RemoveMonitor(ctx, id); err != nil {
		return err
	}
	return s.checks.DeleteByMonitor(ctx, id)
}

func (s *MonitorService) ApplyResult(ctx context.Context, id string, result CheckResult) (bool, error) {
	set := bson.D{
		{Key: "status", Value: result.measured()},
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
	if result.Measures != nil {
		set = append(set, bson.E{Key: "measures", Value: result.Measures})
	} else {
		unset = append(unset, bson.E{Key: "measures", Value: ""})
	}
	if result.Provider != "" {
		set = append(set, bson.E{Key: "detected_provider", Value: result.Provider})
	}
	if result.DNSProvider != "" {
		set = append(set, bson.E{Key: "dns_provider", Value: result.DNSProvider})
	}
	if result.FinalURL != "" {
		set = append(set, bson.E{Key: "redirects_to", Value: result.FinalURL})
	} else if result.responded() {
		unset = append(unset, bson.E{Key: "redirects_to", Value: ""})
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

	if input.SlowAfterMs != 0 && (input.SlowAfterMs < minSlowAfterMs || input.SlowAfterMs >= checkTimeout.Milliseconds()) {
		fields["slow_after_ms"] = fmt.Sprintf("Use um valor de %d a %d ms, ou deixe vazio para o padrão de %d ms.", minSlowAfterMs, checkTimeout.Milliseconds()-1, models.DefaultSlowAfter.Milliseconds())
	}

	if !input.Type.IsValid() && input.Type != models.MonitorTypeAuto {
		fields["type"] = "Tipo inválido. Use auto, http, api, dns, ping ou port."
	}

	input.Metric = models.ResponseMetric(strings.ToLower(strings.TrimSpace(string(input.Metric))))
	switch {
	case !input.Type.IsWeb():
		input.Metric = ""
	case input.Metric == models.MetricServer:
		input.Metric = ""
	case input.Metric != "" && !slices.Contains(models.ResponseMetrics, input.Metric):
		fields["metric"] = "Métrica inválida. Use server, first_visit ou latency."
	}

	switch {
	case input.URL == "":
		fields["url"] = "A URL é obrigatória."
	case len(input.URL) > maxURLLength:
		fields["url"] = fmt.Sprintf("A URL deve ter no máximo %d caracteres.", maxURLLength)
	case input.Type == models.MonitorTypePing:
		host, ok := normalizeHostOrIP(input.URL)
		if !ok {
			fields["url"] = "Informe um host ou IP, ex.: servidor.exemplo.com ou 203.0.113.10."
		}
		input.URL = host
	case input.Type == models.MonitorTypePort:
		address, ok := normalizeHostPort(input.URL)
		if !ok {
			fields["url"] = "Informe host e porta, ex.: db.exemplo.com:5432 ou 203.0.113.10:22."
		}
		input.URL = address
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

// sameAddress tells whether a redirect only moved to another form of the same
// address: http to https, or adding or removing www, with the same path and
// query. Such a final URL is saved in place of the registered one, so the check
// does not pay a second connection on every round. Any other redirect, such as
// to a login page, is only reported in redirects_to.
func sameAddress(from, to string) bool {
	a, errA := url.Parse(from)
	b, errB := url.Parse(to)
	if errA != nil || errB != nil {
		return false
	}
	host := func(u *url.URL) string { return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") }
	path := func(u *url.URL) string { return strings.TrimSuffix(u.EscapedPath(), "/") }
	return host(a) == host(b) && path(a) == path(b) && a.RawQuery == b.RawQuery
}

// normalizeHostOrIP accepts a hostname, an IPv4 address or a URL, and keeps
// only the host.
func normalizeHostOrIP(raw string) (string, bool) {
	host := raw
	if hasScheme(raw) {
		u, err := url.Parse(raw)
		if err != nil {
			return "", false
		}
		host = u.Hostname()
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String(), ip.To4() != nil
	}
	return normalizeHostname(host)
}

// normalizeHostPort accepts host:port, with a hostname or an IPv4 address and
// a port from 1 to 65535.
func normalizeHostPort(raw string) (string, bool) {
	host, port, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return "", false
	}
	normalized, ok := normalizeHostOrIP(host)
	if !ok {
		return "", false
	}
	return net.JoinHostPort(normalized, strconv.Itoa(number)), true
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

// RefreshNormals saves, for each monitor, its normal response time over the
// last models.NormalWindow and the automatic slow limit drawn from it. A
// monitor with fewer than models.MinNormalChecks checks keeps none, and uses
// the default limit; one with less than models.LearningPeriod of history is
// still learning, and its limit eases down to the automatic one.
func (s *MonitorService) RefreshNormals(ctx context.Context, now time.Time) error {
	normals, err := s.checks.NormalResponseTimes(ctx, now.Add(-models.NormalWindow))
	if err != nil {
		return err
	}
	monitors, err := s.List(ctx)
	if err != nil {
		return err
	}
	for _, m := range monitors {
		normal, ok := normals[m.ID]
		var update bson.D
		if ok && normal.Checks >= models.MinNormalChecks && normal.Median > 0 {
			history := now.Sub(normal.First)
			set := bson.D{
				{Key: "normal_ms", Value: normal.Median.Milliseconds()},
				{Key: "auto_slow_after_ms", Value: models.LearningSlowAfter(normal.Median, history).Milliseconds()},
				{Key: "learned_slow_after_ms", Value: models.AutoSlowAfter(normal.Median).Milliseconds()},
			}
			if history < models.LearningPeriod {
				set = append(set, bson.E{Key: "learning_ends_at", Value: normal.First.Add(models.LearningPeriod)})
				update = bson.D{{Key: "$set", Value: set}}
			} else {
				update = bson.D{{Key: "$set", Value: set}, {Key: "$unset", Value: bson.D{{Key: "learning_ends_at", Value: ""}}}}
			}
		} else if ok && now.Sub(normal.First) < models.LearningPeriod {
			// Too few checks for a normal time yet: still learning, on the
			// default limit.
			update = bson.D{
				{Key: "$set", Value: bson.D{{Key: "learning_ends_at", Value: normal.First.Add(models.LearningPeriod)}}},
				{Key: "$unset", Value: bson.D{{Key: "normal_ms", Value: ""}, {Key: "auto_slow_after_ms", Value: ""}, {Key: "learned_slow_after_ms", Value: ""}}},
			}
		} else {
			update = bson.D{{Key: "$unset", Value: bson.D{{Key: "normal_ms", Value: ""}, {Key: "auto_slow_after_ms", Value: ""}, {Key: "learning_ends_at", Value: ""}, {Key: "learned_slow_after_ms", Value: ""}}}}
		}
		if _, err := s.collection.UpdateByID(ctx, m.ID, update); err != nil {
			return fmt.Errorf("salvar tempo normal: %w", err)
		}
	}
	return nil
}
