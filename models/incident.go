package models

import "time"

type Incident struct {
	ID                string        `json:"id" bson:"_id"`
	MonitorID         string        `json:"monitor_id" bson:"monitor_id"`
	Status            MonitorStatus `json:"status" bson:"status"`
	StartedAt         time.Time     `json:"started_at" bson:"started_at"`
	EndedAt           *time.Time    `json:"ended_at" bson:"ended_at,omitempty"`
	LastCheckedAt     time.Time     `json:"last_checked_at" bson:"last_checked_at"`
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
	Range     CheckRange `json:"range"`
	From      time.Time  `json:"from"`
	To        time.Time  `json:"to"`
	Truncated bool       `json:"truncated"`
	Incidents []Incident `json:"incidents"`
}

func IsIncidentStatus(status MonitorStatus) bool {
	return status == MonitorStatusOffline || status == MonitorStatusDegraded
}
