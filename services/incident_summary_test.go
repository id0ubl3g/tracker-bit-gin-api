package services

import (
	"testing"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
)

func TestSummarize(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	now := to
	at := func(h float64) time.Time { return from.Add(time.Duration(h * float64(time.Hour))) }
	ptr := func(t time.Time) *time.Time { return &t }

	incidents := []models.Incident{
		// Outages: one open, one resolved in the period, one resolved before it.
		{Status: models.MonitorStatusOffline, StartedAt: at(23)},
		{Status: models.MonitorStatusOffline, StartedAt: at(1), EndedAt: ptr(at(2))},
		{Status: models.MonitorStatusOffline, StartedAt: at(-3), EndedAt: ptr(at(-2))},
		// A 30 minute instability that ended: an alert, no longer active.
		{Status: models.MonitorStatusDegraded, StartedAt: at(10), EndedAt: ptr(at(10.5))},
		// Started before the period: counts only its time inside it, not as an alert.
		{Status: models.MonitorStatusDegraded, StartedAt: at(-1), EndedAt: ptr(at(1))},
		// Open and stabilizing: active, counted until it started to recover.
		{Status: models.MonitorStatusDegraded, StartedAt: at(20), RecoveringSince: ptr(at(22))},
		// Open: active, counted until now.
		{Status: models.MonitorStatusDegraded, StartedAt: at(23.5)},
	}

	got := summarize(incidents, from, to, now)

	if got.Outages != (models.OutageSummary{Open: 1, Resolved: 1}) {
		t.Fatalf("outages %+v", got.Outages)
	}
	want := models.InstabilitySummary{
		Active:      2,
		Stabilizing: 1,
		Alerts:      3,
		UnstableMs:  (30*time.Minute + time.Hour + 2*time.Hour + 30*time.Minute).Milliseconds(),
	}
	if got.Instability != want {
		t.Fatalf("instability %+v, want %+v", got.Instability, want)
	}
}

func TestSummarizeClipsToThePeriod(t *testing.T) {
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	// Still open long after a past period: only the hour of the period counts.
	open := models.Incident{Status: models.MonitorStatusDegraded, StartedAt: from.Add(-time.Hour)}
	got := summarize([]models.Incident{open}, from, to, to.Add(48*time.Hour))
	if got.Instability.UnstableMs != time.Hour.Milliseconds() {
		t.Fatalf("unstable %d ms, want one hour", got.Instability.UnstableMs)
	}
}
