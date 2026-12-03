package models

import "time"

// PauseReason says why TrackerBit stopped checking for a while. A pause is
// never the sites' fault: it opens no incident and does not count in the
// uptime, and the dashboard shows it so a gap is not read as a fall.
type PauseReason string

const (
	// PauseNetwork: the server lost its own connection, or answered so
	// slowly that the round said more about it than about the sites, so the
	// round was discarded.
	PauseNetwork PauseReason = "network"
	// PauseStopped: TrackerBit was not running.
	PauseStopped PauseReason = "stopped"
)

type Pause struct {
	ID       string      `json:"id" bson:"_id"`
	Reason   PauseReason `json:"reason" bson:"reason"`
	Detail   string      `json:"detail,omitempty" bson:"detail,omitempty"`
	StartsAt time.Time   `json:"starts_at" bson:"starts_at"`
	EndsAt   time.Time   `json:"ends_at" bson:"ends_at"`
	// Rounds is how many rounds were discarded in a network pause.
	Rounds int `json:"rounds,omitempty" bson:"rounds,omitempty"`
}
