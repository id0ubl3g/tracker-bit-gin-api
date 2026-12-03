package services

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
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
	// A slow check turns the monitor degraded only when at least confirmSlow
	// of its last slowWindow checks were slow: a lone peak stays on the
	// charts without opening an instability.
	confirmSlow = 3
	slowWindow  = 5
	// normalsRefresh is how often the automatic slow limits are recomputed.
	normalsRefresh = time.Hour
	minBaseline    = 5
	// A check is abnormally slow at slowRatio times its normal and at least
	// slowExtraMs above it. The floor is low because it only counts when
	// several sites are slow together: a site that answers in 25 ms and
	// suddenly takes 120 ms, at the same time as others, is the server.
	slowRatio   = 2.0
	slowExtraMs = 40
	// A round is suspect when at least suspectShare of the monitors, and at
	// least minSuspectMonitors, are abnormally slow at the same time, hosted
	// by at least minSuspectProviders different providers: the common cause
	// is the server, not the sites. Slowness at a single provider is the
	// provider's and is recorded. Failures are not counted: when the server
	// reaches the reference hosts, many sites down at once is a real outage
	// (a shared provider, for example) and is recorded.
	suspectShare        = 0.6
	minSuspectMonitors  = 3
	minSuspectProviders = 2
	// A round is also suspect when the server takes controlRatio times its
	// normal, and controlExtraMs more, to reach the reference hosts.
	controlRatio   = 3.0
	controlExtraMs = 150
	// The times of suspect rounds are learned as the new normal only after
	// the rounds stay suspect for adaptAfter: a passing slowness of the
	// server (a backup, a big download) does not become the normal of the
	// sites, and a lasting change (the server moved) still does.
	adaptAfter = 30 * time.Minute
)

type Scheduler struct {
	monitors     *MonitorService
	checker      *Checker
	checks       *CheckService
	connectivity *ConnectivityProbe
	interval     time.Duration

	mu        sync.Mutex
	baselines map[string][]int64
	// slowRuns keeps, per monitor, whether each of its last checks was slow.
	slowRuns map[string][]bool
	// normalsAt is when the normal response times were last refreshed.
	normalsAt time.Time
	control   []int64
	// suspectSince is when the rounds started to be suspect, zero when the
	// last round was trusted.
	suspectSince time.Time
}

func NewScheduler(monitors *MonitorService, checker *Checker, checks *CheckService, connectivity *ConnectivityProbe, interval time.Duration) *Scheduler {
	if interval < MinCheckInterval {
		interval = MinCheckInterval
	}
	return &Scheduler{monitors: monitors, checker: checker, checks: checks, connectivity: connectivity, interval: interval, baselines: map[string][]int64{}, slowRuns: map[string][]bool{}}
}

func (s *Scheduler) Run(ctx context.Context) {
	log.Printf("verificação periódica ativa a cada %s", s.interval)
	s.recordAbsence(ctx)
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
	// endErr is the server's connectivity at the end of the round, measured
	// only when a check failed without an answer.
	endErr error
}

func (s *Scheduler) runRound(ctx context.Context) {
	started := time.Now()
	defer s.beat(ctx)
	s.refreshNormals(ctx, started)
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
		if reason == "" {
			s.trusted()
			s.learn(r)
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
		if s.lastingSuspicion(started) {
			s.learn(r)
		}
		var kept []roundResult
		for _, rr := range r.results {
			if rr.result.StatusCode >= 400 || rr.result.Status == models.MonitorStatusMaintenance {
				kept = append(kept, rr)
			}
		}
		log.Printf("verificação periódica: rodada descartada (%s), %d de %d resultados mantidos (erros HTTP)", reason, len(kept), len(r.results))
		s.save(ctx, kept)
		s.recordDiscard(ctx, started, reason)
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
	// The control ran at the start of the round: a network lost during the
	// round would turn every later check into an outage of its site.
	if needsEndProbe(results) {
		_, r.endErr = s.connectivity.Measure(ctx)
	}
	return r
}

// needsEndProbe tells whether a check of the round failed without an answer,
// the only failure the server's own network can cause.
func needsEndProbe(results []roundResult) bool {
	for _, rr := range results {
		if rr.result.Status == models.MonitorStatusOffline && !rr.result.responded() {
			return true
		}
	}
	return false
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
		// The last checks, judged by the current limit, so a slowness that
		// started before a restart is still confirmed after it.
		limit := m.SlowAfter().Milliseconds()
		runs := []bool{}
		for _, t := range times[max(0, len(times)-(slowWindow-1)):] {
			runs = append(runs, t > limit)
		}
		s.slowRuns[m.ID] = runs
	}
}

// assess returns why a round cannot be trusted, or "" when it can.
func (s *Scheduler) assess(r round) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if r.controlErr != nil {
		return r.controlErr.Error()
	}
	if r.endErr != nil {
		return r.endErr.Error() + " ao fim da rodada"
	}
	for _, rr := range r.results {
		if rr.result.localFailure {
			return "falha de recursos no servidor: " + rr.result.Error
		}
	}
	if s.connectivity.Enabled() && len(s.control) >= minBaseline {
		normal := median(s.control)
		if float64(r.controlMs) >= float64(normal)*controlRatio && r.controlMs-normal >= controlExtraMs {
			return fmt.Sprintf("rede do servidor lenta: %d ms até os hosts de referência, o normal é %d ms", r.controlMs, normal)
		}
	}

	eligible, affected := 0, 0
	providers := map[string]bool{}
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
			// A monitor of unknown provider counts as a provider of its own.
			provider := rr.monitor.HostedBy()
			if provider == "" {
				provider = "monitor:" + rr.monitor.ID
			}
			providers[strings.ToLower(provider)] = true
		}
	}
	if eligible >= minSuspectMonitors && affected >= minSuspectMonitors && float64(affected) >= float64(eligible)*suspectShare && len(providers) >= minSuspectProviders {
		return fmt.Sprintf("%d de %d monitores lentos ao mesmo tempo, em %d provedores", affected, eligible, len(providers))
	}
	return ""
}

// trusted records that the last round could be trusted.
func (s *Scheduler) trusted() {
	s.mu.Lock()
	s.suspectSince = time.Time{}
	s.mu.Unlock()
}

// lastingSuspicion tells whether the rounds have been suspect for adaptAfter,
// counting from the first suspect round.
func (s *Scheduler) lastingSuspicion(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.suspectSince.IsZero() {
		s.suspectSince = now
	}
	return now.Sub(s.suspectSince) >= adaptAfter
}

// learn updates what is normal for the server and for each monitor. Trusted
// rounds always teach it; a discarded round only once the suspicion has
// lasted adaptAfter, so a lasting change becomes the new normal instead of
// every round being discarded, and a passing one does not.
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
		rr.result = s.confirmSlow(rr.monitor, rr.result)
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

// recordAbsence records, when the checks start, the time TrackerBit was not
// running since its last round.
func (s *Scheduler) recordAbsence(ctx context.Context) {
	saveCtx, cancel := context.WithTimeout(ctx, schedulerSaveTimeout)
	defer cancel()
	last, err := s.checks.pauses.LastRound(saveCtx)
	if err == nil {
		err = s.checks.pauses.Resumed(saveCtx, last, time.Now(), s.interval)
	}
	if err != nil {
		log.Printf("verificação periódica: registrar o tempo parado: %v", err)
	}
}

// recordDiscard marks the time of a discarded round as a pause of the server
// network, so the dashboard shows it instead of an unexplained gap.
func (s *Scheduler) recordDiscard(ctx context.Context, at time.Time, reason string) {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), schedulerSaveTimeout)
	defer cancel()
	if err := s.checks.pauses.Discarded(saveCtx, at, s.interval, reason); err != nil {
		log.Printf("verificação periódica: %v", err)
	}
}

func (s *Scheduler) beat(ctx context.Context) {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), schedulerSaveTimeout)
	defer cancel()
	if err := s.checks.pauses.Beat(saveCtx, time.Now()); err != nil {
		log.Printf("verificação periódica: %v", err)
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

// refreshNormals updates the automatic slow limits once an hour, before the
// round, so the checks of the round already use them.
func (s *Scheduler) refreshNormals(ctx context.Context, now time.Time) {
	if !s.normalsAt.IsZero() && now.Sub(s.normalsAt) < normalsRefresh {
		return
	}
	refreshCtx, cancel := context.WithTimeout(ctx, schedulerListTimeout)
	defer cancel()
	if err := s.monitors.RefreshNormals(refreshCtx, now); err != nil {
		log.Printf("verificação periódica: tempo normal dos monitores: %v", err)
		return
	}
	s.normalsAt = now
}

// confirmSlow keeps a slow check degraded only when the slowness repeats:
// confirmSlow of the last slowWindow checks. A lone slow check is saved as
// online, and its response time still shows as a peak on the charts.
func (s *Scheduler) confirmSlow(monitor models.Monitor, result CheckResult) CheckResult {
	s.mu.Lock()
	runs := append(s.slowRuns[monitor.ID], result.Slow)
	if len(runs) > slowWindow {
		runs = runs[len(runs)-slowWindow:]
	}
	s.slowRuns[monitor.ID] = runs
	s.mu.Unlock()
	if !result.Slow {
		return result
	}
	slow := 0
	for _, r := range runs {
		if r {
			slow++
		}
	}
	if slow < confirmSlow {
		result.Status = models.MonitorStatusOnline
		result.Error = ""
	}
	return result
}
