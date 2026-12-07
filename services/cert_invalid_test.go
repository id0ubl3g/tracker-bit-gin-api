package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
)

// A site that answers with a certificate the checker does not trust is up:
// the check reports it online, without SSL, not offline.
func TestCheckHTTPInvalidCertificateIsOnline(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	result := NewChecker().checkHTTP(context.Background(), server.URL, time.Minute, models.ResponseMetric(""))
	if result.Status != models.MonitorStatusOnline || result.Error != "" {
		t.Fatalf("status = %q, error = %q, want online without error", result.Status, result.Error)
	}
	if result.StatusCode != http.StatusOK || !result.certInvalid || result.Slow {
		t.Errorf("status code %d, certInvalid %v, slow %v", result.StatusCode, result.certInvalid, result.Slow)
	}
	if result.HasSSL == nil || *result.HasSSL {
		t.Errorf("has_ssl = %v, want false", result.HasSSL)
	}
}

// An error page behind a bad certificate is still offline, for the HTTP error.
func TestCheckHTTPInvalidCertificateWithErrorStatusIsOffline(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	result := NewChecker().checkHTTP(context.Background(), server.URL, time.Minute, models.ResponseMetric(""))
	if result.Status != models.MonitorStatusOffline || result.Error != "HTTP 502 Bad Gateway" {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
}

// A valid certificate keeps the site online with SSL.
func TestCheckHTTPTrustedCertificateIsOnline(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	checker := NewChecker()
	checker.client = server.Client()
	result := checker.checkHTTP(context.Background(), server.URL, time.Minute, models.ResponseMetric(""))
	if result.Status != models.MonitorStatusOnline || result.certInvalid {
		t.Fatalf("status = %q, certInvalid %v, error %q", result.Status, result.certInvalid, result.Error)
	}
	if result.HasSSL == nil || !*result.HasSSL {
		t.Errorf("has_ssl = %v, want true", result.HasSSL)
	}
}
