package services

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
)

const (
	checkTimeout       = 10 * time.Second
	maxBodyDrainBytes  = 64 << 10
	checkerUserAgent   = "TrackerBit/0.1"
	maxRedirectsFollow = 10
)

type CheckResult struct {
	// Slow is set when the only problem of the check is its response time.
	Slow           bool
	Status         models.MonitorStatus
	MeasuredStatus models.MonitorStatus
	ResponseTime   int64
	StatusCode     int
	HasSSL         *bool
	ContentType    string
	Error          string
	Timings        *models.CheckTimings
	Measures       *models.Measures
	Retried        bool
	FinalURL       string
	// Provider is where the answer came from, when the checks can tell.
	Provider string
	// DNSProvider answers the DNS of the monitor's domain.
	DNSProvider  string
	CheckedAt    time.Time
	hostNotFound bool
	// certInvalid is set when the site only answered once the certificate
	// was no longer verified: it is up, but browsers refuse it.
	certInvalid bool
	// localFailure is set when the check failed for lack of a resource of the
	// server itself (file descriptors, buffers), which says nothing about the site.
	localFailure bool
}

type Checker struct {
	client *http.Client
	// insecure skips certificate verification. It is used only after a
	// certificate error, to tell a site that is up with a bad certificate from
	// one that does not answer at all.
	insecure *http.Client
	resolver *net.Resolver
	names    *reverseNames
	dns      *nameServers
}

func NewChecker() *Checker {
	return &Checker{
		client:   newHTTPClient(false),
		insecure: newHTTPClient(true),
		resolver: net.DefaultResolver,
		names:    &reverseNames{resolver: net.DefaultResolver},
		dns:      &nameServers{resolver: net.DefaultResolver},
	}
}

func newHTTPClient(skipVerify bool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	if skipVerify {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &http.Client{
		Timeout:   checkTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirectsFollow {
				return fmt.Errorf("mais de %d redirecionamentos", maxRedirectsFollow)
			}
			return nil
		},
	}
}

func (c *Checker) Check(ctx context.Context, monitor models.Monitor) CheckResult {
	result := c.checkType(ctx, monitor)
	result.DNSProvider = c.dns.provider(ctx, monitorHost(monitor))
	return result
}

func (c *Checker) checkType(ctx context.Context, monitor models.Monitor) CheckResult {
	switch monitor.Type {
	case models.MonitorTypeDNS:
		return c.checkDNS(ctx, monitor.URL)
	case models.MonitorTypePing:
		return c.checkPing(ctx, monitor.URL, monitor.SlowAfter())
	case models.MonitorTypePort:
		return c.checkPort(ctx, monitor.URL, monitor.SlowAfter())
	}
	return c.checkHTTP(ctx, monitor.URL, monitor.SlowAfter(), monitor.ResponseMetric())
}

func (c *Checker) DetectScheme(ctx context.Context, monitor models.Monitor) (string, CheckResult) {
	secureURL := "https://" + monitor.URL
	secure := c.checkHTTP(ctx, secureURL, monitor.SlowAfter(), monitor.ResponseMetric())
	if (secure.responded() && !secure.certInvalid) || secure.hostNotFound {
		return secureURL, secure
	}

	// A bad certificate on https still lets a site serve plain http, which
	// then is the address that works in a browser.
	plainURL := "http://" + monitor.URL
	plain := c.checkHTTP(ctx, plainURL, monitor.SlowAfter(), monitor.ResponseMetric())
	if plain.responded() && !plain.certInvalid {
		return plainURL, plain
	}
	if !secure.responded() && plain.responded() {
		return plainURL, plain
	}
	return secureURL, secure
}

// measured is the status the check found, also in a maintenance window.
func (r CheckResult) measured() models.MonitorStatus {
	if r.Status == models.MonitorStatusMaintenance {
		return r.MeasuredStatus
	}
	return r.Status
}

func (r CheckResult) responded() bool {
	return r.StatusCode != 0
}

func (c *Checker) checkHTTP(ctx context.Context, url string, slowAfter time.Duration, metric models.ResponseMetric) CheckResult {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return offline(0, "URL inválida")
	}
	req.Header.Set("User-Agent", checkerUserAgent)
	phases := &phaseTimer{}
	req = req.WithContext(httptrace.WithClientTrace(ctx, phases.trace()))

	start := time.Now()
	resp, err := c.client.Do(req)
	elapsed := time.Since(start)
	certReason := ""
	if err != nil && isCertificateError(err) {
		// Ask again without verifying the certificate: if the site answers,
		// it is up and only its certificate is wrong.
		certReason = describeError(err)
		phases = &phaseTimer{}
		req = req.WithContext(httptrace.WithClientTrace(ctx, phases.trace()))
		start = time.Now()
		resp, err = c.insecure.Do(req)
		elapsed = time.Since(start)
		if err != nil {
			err = fmt.Errorf("%s: %w", certReason, err)
		}
	}
	if err != nil {
		reason := describeError(err)
		if certReason != "" {
			reason = certReason
		}
		result := offline(elapsed, reason)
		result.hostNotFound = isHostNotFound(err)
		result.localFailure = isLocalFailure(err)
		result.Timings = phases.result()
		return result
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyDrainBytes))

	measures := phases.measures(elapsed)
	result := CheckResult{
		Status:       models.MonitorStatusOnline,
		ResponseTime: measures.Pick(metric),
		StatusCode:   resp.StatusCode,
		HasSSL:       boolPtr(resp.Request.URL.Scheme == "https" && certReason == ""),
		ContentType:  resp.Header.Get("Content-Type"),
		Timings:      phases.result(),
		Measures:     measures,
		CheckedAt:    time.Now().UTC().Truncate(time.Millisecond),
	}
	result.Provider = providerFromHeaders(resp.Header)
	if result.Provider == "" {
		result.Provider = c.names.provider(ctx, hostIP(phases.remoteAddr()))
	}
	if final := resp.Request.URL.String(); final != url {
		result.FinalURL = final
	}
	// A bad certificate alone keeps the site online: has_ssl false marks it,
	// and the page shows it next to the address.
	result.certInvalid = certReason != ""
	switch {
	case resp.StatusCode >= 400:
		result.Status = models.MonitorStatusOffline
		result.Error = fmt.Sprintf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	case time.Duration(result.ResponseTime)*time.Millisecond > slowAfter:
		result.Status = models.MonitorStatusDegraded
		result.Error = fmt.Sprintf("Resposta lenta (acima de %d ms)", slowAfter.Milliseconds())
		result.Slow = true
	}
	return result
}

func (c *Checker) checkDNS(ctx context.Context, host string) CheckResult {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	start := time.Now()
	addrs, err := c.resolver.LookupHost(ctx, host)
	elapsed := time.Since(start)
	if err != nil {
		return offline(elapsed, describeError(err))
	}
	if len(addrs) == 0 {
		return offline(elapsed, "O domínio não possui endereços")
	}
	return CheckResult{
		Status:       models.MonitorStatusOnline,
		ResponseTime: elapsed.Milliseconds(),
		CheckedAt:    time.Now().UTC().Truncate(time.Millisecond),
	}
}

// phaseTimer adds up how long each phase of a request took, over every
// redirect. Dials can run in parallel (IPv4 and IPv6), so it is locked.
type phaseTimer struct {
	mu                        sync.Mutex
	dns, connect, tls, server time.Duration
	lastConnect, lastServer   time.Duration
	dnsStart, tlsStart, wrote time.Time
	connectStarts             map[string]time.Time
	remote                    string
}

// remoteAddr is the address of the server that answered the last hop.
func (p *phaseTimer) remoteAddr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.remote
}

func (p *phaseTimer) trace() *httptrace.ClientTrace {
	lock := func(f func()) { p.mu.Lock(); f(); p.mu.Unlock() }
	return &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) { lock(func() { p.dnsStart = time.Now() }) },
		DNSDone: func(httptrace.DNSDoneInfo) {
			lock(func() {
				if !p.dnsStart.IsZero() {
					p.dns += time.Since(p.dnsStart)
				}
			})
		},
		ConnectStart: func(network, addr string) {
			lock(func() {
				if p.connectStarts == nil {
					p.connectStarts = map[string]time.Time{}
				}
				p.connectStarts[network+addr] = time.Now()
			})
		},
		ConnectDone: func(network, addr string, err error) {
			lock(func() {
				if start, ok := p.connectStarts[network+addr]; ok && err == nil {
					p.lastConnect = time.Since(start)
					p.connect += p.lastConnect
				}
			})
		},
		GotConn: func(info httptrace.GotConnInfo) {
			lock(func() {
				if info.Conn != nil {
					p.remote = info.Conn.RemoteAddr().String()
				}
			})
		},
		TLSHandshakeStart: func() { lock(func() { p.tlsStart = time.Now() }) },
		TLSHandshakeDone: func(tls.ConnectionState, error) {
			lock(func() {
				if !p.tlsStart.IsZero() {
					p.tls += time.Since(p.tlsStart)
				}
			})
		},
		WroteRequest: func(httptrace.WroteRequestInfo) { lock(func() { p.wrote = time.Now() }) },
		GotFirstResponseByte: func() {
			lock(func() {
				if !p.wrote.IsZero() {
					p.lastServer = time.Since(p.wrote)
					p.server += p.lastServer
				}
			})
		},
	}
}

// measures takes the server and latency of the last hop, the page itself, and
// the whole request with its redirects as the first visit.
func (p *phaseTimer) measures(elapsed time.Duration) *models.Measures {
	p.mu.Lock()
	defer p.mu.Unlock()
	return &models.Measures{
		Server:     p.lastServer.Milliseconds(),
		FirstVisit: elapsed.Milliseconds(),
		Latency:    p.lastConnect.Milliseconds(),
	}
}

func (p *phaseTimer) result() *models.CheckTimings {
	p.mu.Lock()
	defer p.mu.Unlock()
	return &models.CheckTimings{
		DNS:     p.dns.Milliseconds(),
		Connect: p.connect.Milliseconds(),
		TLS:     p.tls.Milliseconds(),
		Server:  p.server.Milliseconds(),
	}
}

func offline(elapsed time.Duration, reason string) CheckResult {
	return CheckResult{
		Status:       models.MonitorStatusOffline,
		ResponseTime: elapsed.Milliseconds(),
		Error:        reason,
		CheckedAt:    time.Now().UTC().Truncate(time.Millisecond),
	}
}

func boolPtr(value bool) *bool {
	return &value
}

func isHostNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// isLocalFailure tells a failure of the server's own resources, whatever the
// target. Errors that depend on the target, such as an IPv6-only site on a
// server without IPv6, are not local: they would discard every round.
func isLocalFailure(err error) bool {
	return errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) || errors.Is(err, syscall.ENOBUFS)
}

// isCertificateError tells a failure of the certificate check, after which the
// server did answer the TLS handshake.
func isCertificateError(err error) bool {
	var certErr *tls.CertificateVerificationError
	var unknownAuthority x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var invalidCert x509.CertificateInvalidError
	return errors.As(err, &certErr) || errors.As(err, &unknownAuthority) ||
		errors.As(err, &hostnameErr) || errors.As(err, &invalidCert)
}

func describeError(err error) string {
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var unknownAuthority x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var invalidCert x509.CertificateInvalidError

	switch {
	case errors.As(err, &dnsErr) && dnsErr.IsNotFound:
		return "Domínio não encontrado"
	case errors.As(err, &dnsErr) && dnsErr.IsTimeout:
		return "Tempo limite na consulta DNS"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return fmt.Sprintf("Tempo limite excedido (%s)", checkTimeout)
	case errors.As(err, &hostnameErr):
		return "Certificado TLS não corresponde ao domínio"
	case errors.As(err, &invalidCert):
		return "Certificado TLS expirado ou inválido"
	case errors.As(err, &unknownAuthority), errors.As(err, &certErr):
		return "Certificado TLS não confiável"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "Conexão recusada"
	case errors.Is(err, syscall.ECONNRESET):
		return "Conexão encerrada pelo servidor"
	case isLocalFailure(err):
		return "Falha de recursos no servidor do TrackerBit"
	case errors.As(err, &dnsErr):
		return "Falha na consulta DNS"
	default:
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return fmt.Sprintf("Tempo limite excedido (%s)", checkTimeout)
		}
		return "Falha na conexão"
	}
}
