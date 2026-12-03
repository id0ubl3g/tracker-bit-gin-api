package services

import (
	"testing"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
)

func TestConfirmSlow(t *testing.T) {
	s := &Scheduler{slowRuns: map[string][]bool{}}
	monitor := models.Monitor{ID: "m"}
	slow := CheckResult{Status: models.MonitorStatusDegraded, Error: "Resposta lenta", Slow: true}
	fast := CheckResult{Status: models.MonitorStatusOnline}

	// A lone peak, and a second one among normal checks, stay online.
	steps := []struct {
		result CheckResult
		want   models.MonitorStatus
	}{
		{slow, models.MonitorStatusOnline},
		{fast, models.MonitorStatusOnline},
		{slow, models.MonitorStatusOnline},
		{fast, models.MonitorStatusOnline},
		// The third slow check of the last five confirms the slowness.
		{slow, models.MonitorStatusDegraded},
		{slow, models.MonitorStatusDegraded},
		// The first slow one left the window: still 3 of 5.
		{fast, models.MonitorStatusOnline},
		{fast, models.MonitorStatusOnline},
		{fast, models.MonitorStatusOnline},
		// Only one slow left among the last five.
		{slow, models.MonitorStatusOnline},
	}
	for i, step := range steps {
		got := s.confirmSlow(monitor, step.result)
		if got.Status != step.want {
			t.Fatalf("step %d: status %s, want %s", i, got.Status, step.want)
		}
		if got.Status == models.MonitorStatusOnline && got.Error != "" {
			t.Fatalf("step %d: online check kept error %q", i, got.Error)
		}
	}
}

func TestConfirmSlowKeepsOtherProblems(t *testing.T) {
	s := &Scheduler{slowRuns: map[string][]bool{}}
	loss := CheckResult{Status: models.MonitorStatusDegraded, Error: "Perda de pacotes"}
	if got := s.confirmSlow(models.Monitor{ID: "m"}, loss); got.Status != models.MonitorStatusDegraded {
		t.Fatalf("packet loss turned %s", got.Status)
	}
}
