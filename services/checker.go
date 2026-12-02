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
	"os"
	"syscall"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
)

const (
	checkTimeout       = 10 * time.Second
	slowResponseLimit  = 3 * time.Second
	maxBodyDrainBytes  = 64 << 10
	checkerUserAgent   = "TrackerBit/0.1"
	maxRedirectsFollow = 10
)

type CheckResult struct {
	Status       models.MonitorStatus
	ResponseTime int64
	StatusCode   int
	HasSSL       *bool
	ContentType  string
	Error        string
	CheckedAt    time.Time
	hostNotFound bool
}

type Checker struct {
	client   *http.Client
	resolver *net.Resolver
}

func NewChecker() *Checker {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	return &Checker{
		client: &http.Client{
			Timeout:   checkTimeout,
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirectsFollow {
					return fmt.Errorf("mais de %d redirecionamentos", maxRedirectsFollow)
				}
				return nil
			},
		},
		resolver: net.DefaultResolver,
	}
}

func (c *Checker) Check(ctx context.Context, monitor models.Monitor) CheckResult {
	if monitor.Type == models.MonitorTypeDNS {
		return c.checkDNS(ctx, monitor.URL)
	}
	return c.checkHTTP(ctx, monitor.URL)
}

func (c *Checker) DetectScheme(ctx context.Context, address string) (string, CheckResult) {
	secureURL := "https://" + address
	secure := c.checkHTTP(ctx, secureURL)
	if secure.responded() || secure.hostNotFound {
		return secureURL, secure
	}

	plainURL := "http://" + address
	plain := c.checkHTTP(ctx, plainURL)
	if plain.responded() {
		return plainURL, plain
	}
	return secureURL, secure
}

func (r CheckResult) responded() bool {
	return r.StatusCode != 0
}

func (c *Checker) checkHTTP(ctx context.Context, url string) CheckResult {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return offline(0, "URL inválida")
	}
	req.Header.Set("User-Agent", checkerUserAgent)

	start := time.Now()
	resp, err := c.client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		result := offline(elapsed, describeError(err))
		result.hostNotFound = isHostNotFound(err)
		return result
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyDrainBytes))

	result := CheckResult{
		Status:       models.MonitorStatusOnline,
		ResponseTime: elapsed.Milliseconds(),
		StatusCode:   resp.StatusCode,
		HasSSL:       boolPtr(resp.Request.URL.Scheme == "https"),
		ContentType:  resp.Header.Get("Content-Type"),
		CheckedAt:    time.Now().UTC().Truncate(time.Millisecond),
	}
	switch {
	case resp.StatusCode >= 400:
		result.Status = models.MonitorStatusOffline
		result.Error = fmt.Sprintf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	case elapsed > slowResponseLimit:
		result.Status = models.MonitorStatusDegraded
		result.Error = fmt.Sprintf("Resposta lenta (acima de %s)", slowResponseLimit)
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
