package models

import "time"

type MonitorType string

const (
	MonitorTypeHTTP MonitorType = "http"
	MonitorTypeAPI  MonitorType = "api"
	MonitorTypeDNS  MonitorType = "dns"
	MonitorTypePing MonitorType = "ping"
	MonitorTypePort MonitorType = "port"
	MonitorTypeAuto MonitorType = "auto"
)

var MonitorTypes = []MonitorType{MonitorTypeHTTP, MonitorTypeAPI, MonitorTypeDNS, MonitorTypePing, MonitorTypePort}

func (t MonitorType) IsWeb() bool {
	return t == MonitorTypeHTTP || t == MonitorTypeAPI || t == MonitorTypeAuto
}

// ResponseMetric chooses which measure of an http or api check becomes its
// response_time, drives the slow limit and is shown first on the dashboard.
type ResponseMetric string

const (
	// MetricServer is the wait from the request sent to the first byte of the
	// answer: how fast the site answers a visitor already connected to it.
	MetricServer ResponseMetric = "server"
	// MetricFirstVisit is the whole request from scratch: DNS, connection, TLS
	// and server, as for a visitor arriving for the first time.
	MetricFirstVisit ResponseMetric = "first_visit"
	// MetricLatency is the TCP connection time, the network latency, like ping.
	MetricLatency ResponseMetric = "latency"
)

var ResponseMetrics = []ResponseMetric{MetricServer, MetricFirstVisit, MetricLatency}

// Measures holds the three measures of a check, in milliseconds. For ping and
// port only latency is set.
type Measures struct {
	Server     int64 `json:"server" bson:"server"`
	FirstVisit int64 `json:"first_visit" bson:"first_visit"`
	Latency    int64 `json:"latency" bson:"latency"`
}

func (m Measures) Pick(metric ResponseMetric) int64 {
	switch metric {
	case MetricFirstVisit:
		return m.FirstVisit
	case MetricLatency:
		return m.Latency
	default:
		return m.Server
	}
}

func (t MonitorType) IsValid() bool {
	for _, valid := range MonitorTypes {
		if t == valid {
			return true
		}
	}
	return false
}

type MonitorStatus string

const (
	MonitorStatusUnknown  MonitorStatus = "unknown"
	MonitorStatusOnline   MonitorStatus = "online"
	MonitorStatusDegraded MonitorStatus = "degraded"
	MonitorStatusOffline  MonitorStatus = "offline"
	// A monitor in a maintenance window, and its checks in that window: they
	// keep the status they measured in measured_status.
	MonitorStatusMaintenance MonitorStatus = "maintenance"
)

type Monitor struct {
	ID          string         `json:"id" bson:"_id"`
	Name        string         `json:"name" bson:"name"`
	URL         string         `json:"url" bson:"url"`
	Type        MonitorType    `json:"type" bson:"type"`
	Color       string         `json:"color,omitempty" bson:"color,omitempty"`
	Position    int            `json:"position" bson:"position"`
	SlowAfterMs int64          `json:"slow_after_ms,omitempty" bson:"slow_after_ms,omitempty"`
	RedirectsTo string         `json:"redirects_to,omitempty" bson:"redirects_to,omitempty"`
	Metric      ResponseMetric `json:"metric,omitempty" bson:"metric,omitempty"`
	// DetectedProvider is where the site is hosted, read by the checks from
	// the answer.
	DetectedProvider string `json:"detected_provider,omitempty" bson:"detected_provider,omitempty"`
	// DNSProvider answers the DNS of the domain, read from its name servers.
	DNSProvider string `json:"dns_provider,omitempty" bson:"dns_provider,omitempty"`
	// NormalMs is the median response time of the last NormalWindow, and
	// AutoSlowAfterMs the slow limit drawn from it, used when the monitor sets
	// no slow_after_ms. Both are refreshed by the scheduler.
	NormalMs        int64 `json:"normal_ms,omitempty" bson:"normal_ms,omitempty"`
	AutoSlowAfterMs int64 `json:"auto_slow_after_ms,omitempty" bson:"auto_slow_after_ms,omitempty"`
	// LearningEndsAt is when the monitor will have LearningPeriod of history.
	// Until then its automatic limit eases down from DefaultSlowAfter.
	LearningEndsAt *time.Time `json:"learning_ends_at,omitempty" bson:"learning_ends_at,omitempty"`
	// LearnedSlowAfterMs is the automatic limit once learning ends, drawn
	// from NormalMs alone.
	LearnedSlowAfterMs int64         `json:"learned_slow_after_ms,omitempty" bson:"learned_slow_after_ms,omitempty"`
	Measures           *Measures     `json:"measures,omitempty" bson:"measures,omitempty"`
	Status             MonitorStatus `json:"status" bson:"status"`
	ResponseTime       int64         `json:"response_time" bson:"response_time"`
	HasSSL             *bool         `json:"has_ssl,omitempty" bson:"has_ssl,omitempty"`
	StatusCode         int           `json:"status_code,omitempty" bson:"status_code,omitempty"`
	LastError          string        `json:"last_error,omitempty" bson:"last_error,omitempty"`
	LastChecked        *time.Time    `json:"last_checked" bson:"last_checked"`
	CreatedAt          time.Time     `json:"created_at" bson:"created_at"`

	// Filled when the monitor is read: status becomes maintenance,
	// and measured_status keeps what the last check found.
	MeasuredStatus  MonitorStatus `json:"measured_status,omitempty" bson:"-"`
	Maintenance     *Maintenance  `json:"maintenance,omitempty" bson:"-"`
	NextMaintenance *Maintenance  `json:"next_maintenance,omitempty" bson:"-"`
}

type CreateMonitorInput struct {
	Name        string         `json:"name"`
	URL         string         `json:"url"`
	Type        MonitorType    `json:"type"`
	Color       string         `json:"color"`
	SlowAfterMs int64          `json:"slow_after_ms"`
	Metric      ResponseMetric `json:"metric"`
}

type ReorderMonitorsInput struct {
	IDs []string `json:"ids"`
}

type UpdateMonitorInput struct {
	Name        *string         `json:"name"`
	URL         *string         `json:"url"`
	Type        *MonitorType    `json:"type"`
	Color       *string         `json:"color"`
	SlowAfterMs *int64          `json:"slow_after_ms"`
	Metric      *ResponseMetric `json:"metric"`
}

// HostedBy is the provider used to tell sites apart, or "" when unknown.
func (m Monitor) HostedBy() string {
	return m.DetectedProvider
}

// DefaultSlowAfter is the response time above which a monitor is degraded,
// unless the monitor sets its own slow_after_ms or has history enough for an
// automatic limit. It is also the highest automatic limit.
const DefaultSlowAfter = 1500 * time.Millisecond

const (
	// NormalWindow is how far back the normal response time of a monitor is
	// read, and MinNormalChecks how many checks it needs before it is used.
	NormalWindow    = 7 * 24 * time.Hour
	MinNormalChecks = 60
	// LearningPeriod is how much history a monitor needs before its automatic
	// limit is used in full.
	LearningPeriod = 3 * 24 * time.Hour
	// A response is slow when it is autoSlowFactor times the normal one and
	// autoSlowExtra above it, so a fast site does not turn degraded on a few
	// milliseconds.
	autoSlowFactor = 3
	autoSlowExtra  = 300 * time.Millisecond
)

// AutoSlowAfter is the slow limit for a monitor whose normal response time
// is normal: autoSlowFactor times it and autoSlowExtra above it, never above
// DefaultSlowAfter.
func AutoSlowAfter(normal time.Duration) time.Duration {
	limit := max(autoSlowFactor*normal, normal+autoSlowExtra)
	return min(limit, DefaultSlowAfter)
}

// LearningSlowAfter is the automatic limit while a monitor is learning: it
// starts at DefaultSlowAfter and eases down to AutoSlowAfter as history
// covers LearningPeriod, so a few hours of checks do not set a tight limit.
func LearningSlowAfter(normal, history time.Duration) time.Duration {
	limit := AutoSlowAfter(normal)
	if history >= LearningPeriod {
		return limit
	}
	progress := max(0, float64(history)/float64(LearningPeriod))
	return limit + time.Duration(float64(DefaultSlowAfter-limit)*(1-progress))
}

func (m Monitor) ResponseMetric() ResponseMetric {
	if m.Metric == "" {
		return MetricServer
	}
	return m.Metric
}

func (m Monitor) SlowAfter() time.Duration {
	if m.SlowAfterMs > 0 {
		return time.Duration(m.SlowAfterMs) * time.Millisecond
	}
	if m.AutoSlowAfterMs > 0 {
		return time.Duration(m.AutoSlowAfterMs) * time.Millisecond
	}
	return DefaultSlowAfter
}
