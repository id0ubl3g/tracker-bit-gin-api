package models

import "time"

// Maintenance is a window in which the checks of its monitors keep running but
// count for nothing: no incident, no instability, no effect on the uptime or on
// the normal response time. EndsAt nil means it lasts until it is ended.
type Maintenance struct {
	ID         string     `json:"id" bson:"_id"`
	MonitorIDs []string   `json:"monitor_ids" bson:"monitor_ids"`
	Reason     string     `json:"reason,omitempty" bson:"reason,omitempty"`
	StartsAt   time.Time  `json:"starts_at" bson:"starts_at"`
	EndsAt     *time.Time `json:"ends_at" bson:"ends_at"`
	EndedEarly bool       `json:"ended_early,omitempty" bson:"ended_early,omitempty"`
	CreatedAt  time.Time  `json:"created_at" bson:"created_at"`
	State      string     `json:"state" bson:"-"`
}

const (
	MaintenanceScheduled = "scheduled"
	MaintenanceActive    = "active"
	MaintenanceFinished  = "finished"
)

// MaxMaintenanceAhead is how far ahead a window can start, and
// MaxMaintenanceLength how long a window with an end can last.
const (
	MaxMaintenanceAhead  = 90 * 24 * time.Hour
	MaxMaintenanceLength = 7 * 24 * time.Hour
)

func (m Maintenance) StateAt(t time.Time) string {
	switch {
	case t.Before(m.StartsAt):
		return MaintenanceScheduled
	case m.EndsAt == nil || t.Before(*m.EndsAt):
		return MaintenanceActive
	default:
		return MaintenanceFinished
	}
}

type CreateMaintenanceInput struct {
	MonitorIDs      []string   `json:"monitor_ids"`
	Reason          string     `json:"reason"`
	StartsAt        *time.Time `json:"starts_at"`
	EndsAt          *time.Time `json:"ends_at"`
	DurationMinutes int        `json:"duration_minutes"`
}

type MaintenanceList struct {
	Maintenances []Maintenance `json:"maintenances"`
}
