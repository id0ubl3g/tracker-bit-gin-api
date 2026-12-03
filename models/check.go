package models

import "time"

type Check struct {
	ID        string        `json:"id" bson:"_id"`
	MonitorID string        `json:"monitor_id" bson:"monitor_id"`
	Status    MonitorStatus `json:"status" bson:"status"`
	// MeasuredStatus is what a check in a maintenance window found; its
	// status is maintenance.
	MeasuredStatus MonitorStatus `json:"measured_status,omitempty" bson:"measured_status,omitempty"`
	ResponseTime   int64         `json:"response_time" bson:"response_time"`
	StatusCode     int           `json:"status_code,omitempty" bson:"status_code,omitempty"`
	Error          string        `json:"error,omitempty" bson:"error,omitempty"`
	Timings        *CheckTimings `json:"timings,omitempty" bson:"timings,omitempty"`
	Measures       *Measures     `json:"measures,omitempty" bson:"measures,omitempty"`
	Retried        bool          `json:"retried,omitempty" bson:"retried,omitempty"`
	CheckedAt      time.Time     `json:"checked_at" bson:"checked_at"`
}

// CheckTimings splits the response time of an http or api check, in
// milliseconds, summed over the redirects: dns is the lookup, connect the TCP
// connection, tls the handshake and server the wait from the request sent to
// the first byte of the response.
type CheckTimings struct {
	DNS     int64 `json:"dns" bson:"dns"`
	Connect int64 `json:"connect" bson:"connect"`
	TLS     int64 `json:"tls" bson:"tls"`
	Server  int64 `json:"server" bson:"server"`
}

type CheckRange string

const (
	CheckRange1h     CheckRange = "1h"
	CheckRange6h     CheckRange = "6h"
	CheckRange24h    CheckRange = "24h"
	CheckRange7d     CheckRange = "7d"
	CheckRange30d    CheckRange = "30d"
	CheckRange2m     CheckRange = "2m"
	CheckRange3m     CheckRange = "3m"
	CheckRange4m     CheckRange = "4m"
	CheckRange5m     CheckRange = "5m"
	CheckRange6m     CheckRange = "6m"
	CheckRangeCustom CheckRange = "custom"
)

const MaxCustomRange = 31 * 24 * time.Hour

const CheckRetention = 180 * 24 * time.Hour

var checkRangeDurations = map[CheckRange]time.Duration{
	CheckRange1h:  time.Hour,
	CheckRange6h:  6 * time.Hour,
	CheckRange24h: 24 * time.Hour,
	CheckRange7d:  7 * 24 * time.Hour,
	CheckRange30d: 30 * 24 * time.Hour,
	CheckRange2m:  60 * 24 * time.Hour,
	CheckRange3m:  90 * 24 * time.Hour,
	CheckRange4m:  120 * 24 * time.Hour,
	CheckRange5m:  150 * 24 * time.Hour,
	CheckRange6m:  CheckRetention,
}

func (r CheckRange) Duration() (time.Duration, bool) {
	d, ok := checkRangeDurations[r]
	return d, ok
}

type CheckHistory struct {
	Range     CheckRange `json:"range"`
	From      time.Time  `json:"from"`
	To        time.Time  `json:"to"`
	Truncated bool       `json:"truncated"`
	Checks    []Check    `json:"checks"`
	// Pauses are the periods TrackerBit itself could not check.
	Pauses []Pause `json:"pauses"`
}
