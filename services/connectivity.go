package services

import (
	"context"
	"errors"
	"net"
	"time"
)

const connectivityTimeout = 5 * time.Second

var ErrNoConnectivity = errors.New("sem conectividade com a internet")

// ConnectivityProbe tells whether the checker itself can reach the internet, so a
// network or DNS outage on the server is not recorded as an outage of every monitor.
type ConnectivityProbe struct {
	hosts    []string
	resolver *net.Resolver
	dialer   *net.Dialer
}

func NewConnectivityProbe(hosts []string) *ConnectivityProbe {
	return &ConnectivityProbe{
		hosts:    hosts,
		resolver: net.DefaultResolver,
		dialer:   &net.Dialer{},
	}
}

func (p *ConnectivityProbe) Enabled() bool {
	return p != nil && len(p.hosts) > 0
}

// Measure tells whether the server reaches the internet and how fast: it
// resolves every reference host and times a TCP connection to port 443, and
// returns the fastest connection, which is the best the local network can do
// at that moment. It fails only when no reference host can be reached.
func (p *ConnectivityProbe) Measure(ctx context.Context) (time.Duration, error) {
	if !p.Enabled() {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(ctx, connectivityTimeout)
	defer cancel()

	type outcome struct {
		latency time.Duration
		err     error
	}
	results := make(chan outcome, len(p.hosts))
	for _, host := range p.hosts {
		go func(host string) {
			latency, err := p.reach(ctx, host)
			results <- outcome{latency, err}
		}(host)
	}
	best := time.Duration(-1)
	for range p.hosts {
		r := <-results
		if r.err == nil && (best < 0 || r.latency < best) {
			best = r.latency
		}
	}
	if best < 0 {
		return 0, ErrNoConnectivity
	}
	return best, nil
}

func (p *ConnectivityProbe) reach(ctx context.Context, host string) (time.Duration, error) {
	addrs, err := p.resolver.LookupHost(ctx, host)
	if err != nil {
		return 0, err
	}
	if len(addrs) == 0 {
		return 0, ErrNoConnectivity
	}
	start := time.Now()
	conn, err := p.dialer.DialContext(ctx, "tcp", net.JoinHostPort(addrs[0], "443"))
	if err != nil {
		return 0, err
	}
	latency := time.Since(start)
	return latency, conn.Close()
}
