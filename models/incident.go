package models

import "time"

type Incident struct {
	ID                string        `json:"id" bson:"_id"`
	MonitorID         string        `json:"monitor_id" bson:"monitor_id"`
	Status            MonitorStatus `json:"status" bson:"status"`
	StartedAt         time.Time     `json:"started_at" bson:"started_at"`
	EndedAt           *time.Time    `json:"ended_at" bson:"ended_at,omitempty"`
	LastCheckedAt     time.Time     `json:"last_checked_at" bson:"last_checked_at"`
	RecoveringSince   *time.Time    `json:"recovering_since" bson:"recovering_since,omitempty"`
	Checks            int           `json:"checks" bson:"checks"`
	Error             string        `json:"error,omitempty" bson:"error,omitempty"`
	LastError         string        `json:"last_error,omitempty" bson:"last_error,omitempty"`
	MinResponseTime   int64         `json:"min_response_time" bson:"min_response_time"`
	MaxResponseTime   int64         `json:"max_response_time" bson:"max_response_time"`
	TotalResponseTime int64         `json:"total_response_time" bson:"total_response_time"`
}

type IncidentStateFilter string

const (
	IncidentStateAll      IncidentStateFilter = ""
	IncidentStateOpen     IncidentStateFilter = "open"
	IncidentStateResolved IncidentStateFilter = "resolved"
)

type IncidentList struct {
	Range     CheckRange      `json:"range"`
	From      time.Time       `json:"from"`
	To        time.Time       `json:"to"`
	Truncated bool            `json:"truncated"`
	Summary   IncidentSummary `json:"summary"`
	Incidents []Incident      `json:"incidents"`
}

// IncidentSummary counts every incident of the period, whatever the state
// filter and the page limit.
type IncidentSummary struct {
	Outages     OutageSummary      `json:"outages"`
	Instability InstabilitySummary `json:"instability"`
}

// OutageSummary: an outage ends when the site answers again, so it is open or
// resolved.
type OutageSummary struct {
	// Open is the outages still going on.
	Open int `json:"open"`
	// Resolved is the outages that ended in the period.
	Resolved int `json:"resolved"`
}

// InstabilitySummary: an instability is an alert, not something resolved, so
// it is told by whether it is going on, how often it started and how long it
// lasted.
type InstabilitySummary struct {
	// Active is the monitors unstable now, stabilizing ones included.
	Active int `json:"active"`
	// Stabilizing is the active ones in their recovery window.
	Stabilizing int `json:"stabilizing"`
	// Alerts is how many instabilities started in the period.
	Alerts int `json:"alerts"`
	// UnstableMs is the time of instability inside the period, summed over
	// the monitors, without the recovery windows.
	UnstableMs int64 `json:"unstable_ms"`
}

// InstabilityRecoveryWindow is how long a degraded incident must stay without
// slow checks before it is resolved. It ends at the first normal check, so the
// window does not count as instability. Offline incidents resolve on the first
// online check.
const InstabilityRecoveryWindow = time.Hour

func IsIncidentStatus(status MonitorStatus) bool {
	return status == MonitorStatusOffline || status == MonitorStatusDegraded
}
