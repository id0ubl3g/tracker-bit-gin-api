package services

import (
	"context"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
)

const (
	MinCheckInterval     = 10 * time.Second
	maxConcurrentChecks  = 10
	schedulerListTimeout = 10 * time.Second
	schedulerSaveTimeout = 5 * time.Second

	// Every slow or failed check is checked again after confirmDelay, and only
	// the second result is kept, so a lost packet or a single blip is not
	// recorded as the site being slow or down.
	confirmDelay = 2 * time.Second
	// Checks start startSpacing apart, so they do not fight over CPU and
	// network at the same instant.
	startSpacing = 200 * time.Millisecond
	// A suspect round is run again once after roundRetryDelay, and discarded
	// when it is still suspect.
	roundRetryDelay = 5 * time.Second

	// Normal response times are the median of the last baselineSize results,
	// used only after minBaseline of them.
	baselineSize = 30
	minBaseline  = 5
	// A check is abnormally slow at slowRatio times its normal and at least
	// slowExtraMs above it.
	slowRatio   = 2.0
	slowExtraMs = 100
	// A round is suspect when at least suspectShare of the monitors, and at
	// least minSuspectMonitors, are abnormally slow at the same time: the
	// common cause is the server, not the sites. Failures are not counted:
	// when the server reaches the reference hosts, many sites down at once is
	// a real outage (a shared provider, for example) and is recorded.
	suspectShare       = 0.6
	minSuspectMonitors = 3
	// A round is also suspect when the server takes controlRatio times its
	// normal, and controlExtraMs more, to reach the reference hosts.
	controlRatio   = 3.0
	controlExtraMs = 150
)

type Scheduler struct {
	monitors     *MonitorService
	checker      *Checker
	checks       *CheckService
	connectivity *ConnectivityProbe
	interval     time.Duration

	mu        sync.Mutex
	baselines map[string][]int64
	control   []int64
}

func NewScheduler(monitors *MonitorService, checker *Checker, checks *CheckService, connectivity *ConnectivityProbe, interval time.Duration) *Scheduler {
	if interval < MinCheckInterval {
		interval = MinCheckInterval
	}
	return &Scheduler{monitors: monitors, checker: checker, checks: checks, connectivity: connectivity, interval: interval, baselines: map[string][]int64{}}
}

func (s *Scheduler) Run(ctx context.Context) {
	log.Printf("verificação periódica ativa a cada %s", s.interval)
	s.loadBaselines(ctx)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	for {
		s.runRound(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type roundResult struct {
	monitor models.Monitor
	result  CheckResult
}

type round struct {
	results    []roundResult
	controlMs  int64
	controlErr error
}

func (s *Scheduler) runRound(ctx context.Context) {
	listCtx, cancel := context.WithTimeout(ctx, schedulerListTimeout)
	monitors, err := s.monitors.List(listCtx)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("verificação periódica: %v", err)
		}
		return
	}

	// Monitors in a maintenance window are not checked at all.
	var inMaintenance []models.Monitor
	monitors = slices.DeleteFunc(monitors, func(m models.Monitor) bool {
		if m.Maintenance != nil {
			inMaintenance = append(inMaintenance, m)
			return true
		}
		return false
	})
	s.pauseForMaintenance(ctx, inMaintenance)
	if len(monitors) == 0 {
		return
	}

	for attempt := 1; ; attempt++ {
		r := s.collect(ctx, monitors)
		if ctx.Err() != nil {
			return
		}
		reason := s.assess(r)
		s.learn(r)
		if reason == "" {
			s.save(ctx, r.results)
			return
		}
		if attempt == 1 {
			log.Printf("verificação periódica: rodada suspeita (%s), repetindo em %s", reason, roundRetryDelay)
			select {
			case <-ctx.Done():
				return
			case <-time.After(roundRetryDelay):
			}
			continue
		}
		// The times of this round say more about the server than about the
		// sites. Only an HTTP error is kept, since the site itself answered it.
		var kept []roundResult
		for _, rr := range r.results {
			if rr.result.StatusCode >= 400 || rr.result.Status == models.MonitorStatusMaintenance {
				kept = append(kept, rr)
			}
		}
		log.Printf("verificação periódica: rodada descartada (%s), %d de %d resultados mantidos (erros HTTP)", reason, len(kept), len(r.results))
		s.save(ctx, kept)
		return
	}
}

// collect measures the server's own connection and checks every monitor,
// confirming each slow or failed check before keeping it.
func (s *Scheduler) collect(ctx context.Context, monitors []models.Monitor) round {
	var r round
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		latency, err := s.connectivity.Measure(ctx)
		r.controlMs, r.controlErr = latency.Milliseconds(), err
	}()

	results := make([]roundResult, len(monitors))
	slots := make(chan struct{}, maxConcurrentChecks)
	for i, monitor := range monitors {
		if i > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(startSpacing):
			}
		}
		select {
		case <-ctx.Done():
			wg.Wait()
			return r
		case slots <- struct{}{}:
		}
		wg.Add(1)
		go func(i int, monitor models.Monitor) {
			defer wg.Done()
			defer func() { <-slots }()
			results[i] = roundResult{monitor, s.confirmedCheck(ctx, monitor)}
		}(i, monitor)
	}
	wg.Wait()
	r.results = results
	return r
}

func (s *Scheduler) confirmedCheck(ctx context.Context, monitor models.Monitor) CheckResult {
	result := s.checker.Check(ctx, monitor)
	if result.Status == models.MonitorStatusOnline {
		return result
	}
	select {
	case <-ctx.Done():
		return result
	case <-time.After(confirmDelay):
	}
	confirmed := s.checker.Check(ctx, monitor)
	confirmed.Retried = true
	return confirmed
}

// loadBaselines starts each monitor's normal response time from its stored
// checks, so a round right after a restart can already be judged.
func (s *Scheduler) loadBaselines(ctx context.Context) {
	listCtx, cancel := context.WithTimeout(ctx, schedulerListTimeout)
	defer cancel()
	monitors, err := s.monitors.List(listCtx)
	if err != nil {
		log.Printf("verificação periódica: carregar tempos normais: %v", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range monitors {
		times, err := s.checks.RecentResponseTimes(listCtx, m.ID, baselineSize)
		if err != nil {
			log.Printf("verificação periódica: carregar tempos normais de %s: %v", m.ID, err)
			return
		}
		s.baselines[m.ID] = times
	}
}

// assess returns why a round cannot be trusted, or "" when it can.
func (s *Scheduler) assess(r round) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if r.controlErr != nil {
		return r.controlErr.Error()
	}
	if s.connectivity.Enabled() && len(s.control) >= minBaseline {
		normal := median(s.control)
		if float64(r.controlMs) >= float64(normal)*controlRatio && r.controlMs-normal >= controlExtraMs {
			return fmt.Sprintf("rede do servidor lenta: %d ms até os hosts de referência, o normal é %d ms", r.controlMs, normal)
		}
	}

	eligible, affected := 0, 0
	for _, rr := range r.results {
		history := s.baselines[rr.monitor.ID]
		if len(history) < minBaseline {
			continue
		}
		if rr.result.Status == models.MonitorStatusOffline || rr.result.Status == models.MonitorStatusMaintenance {
			continue
		}
		eligible++
		normal := median(history)
		if float64(rr.result.ResponseTime) >= float64(normal)*slowRatio && rr.result.ResponseTime-normal >= slowExtraMs {
			affected++
		}
	}
	if eligible >= minSuspectMonitors && affected >= minSuspectMonitors && float64(affected) >= float64(eligible)*suspectShare {
		return fmt.Sprintf("%d de %d monitores lentos ao mesmo tempo", affected, eligible)
	}
	return ""
}

// learn updates what is normal for the server and for each monitor. It also
// learns from discarded rounds, so a lasting change becomes the new normal
// in a few rounds instead of every round being discarded.
func (s *Scheduler) learn(r round) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.controlErr == nil && s.connectivity.Enabled() {
		s.control = appendCapped(s.control, r.controlMs)
	}
	for _, rr := range r.results {
		if rr.result.Status != models.MonitorStatusOffline && rr.result.Status != models.MonitorStatusMaintenance {
			s.baselines[rr.monitor.ID] = appendCapped(s.baselines[rr.monitor.ID], rr.result.ResponseTime)
		}
	}
}

func (s *Scheduler) save(ctx context.Context, results []roundResult) {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), schedulerSaveTimeout)
	defer cancel()
	for _, rr := range results {
		found, err := s.monitors.ApplyResult(saveCtx, rr.monitor.ID, rr.result)
		if err != nil {
			log.Printf("verificação periódica de %s: %v", rr.monitor.ID, err)
			continue
		}
		if !found {
			continue
		}
		if err := s.checks.Record(saveCtx, rr.monitor.ID, rr.result); err != nil {
			log.Printf("verificação periódica de %s: %v", rr.monitor.ID, err)
		}
	}
}

// pauseForMaintenance closes what the monitors in maintenance had open, from
// the start of their window.
func (s *Scheduler) pauseForMaintenance(ctx context.Context, monitors []models.Monitor) {
	if len(monitors) == 0 {
		return
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), schedulerSaveTimeout)
	defer cancel()
	for _, m := range monitors {
		if err := s.checks.incidents.CloseForMaintenance(saveCtx, m.ID, m.Maintenance.StartsAt); err != nil {
			log.Printf("verificação periódica de %s: %v", m.ID, err)
		}
	}
}

func appendCapped(values []int64, value int64) []int64 {
	values = append(values, value)
	if len(values) > baselineSize {
		values = values[len(values)-baselineSize:]
	}
	return values
}

func median(values []int64) int64 {
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	return sorted[len(sorted)/2]
}
