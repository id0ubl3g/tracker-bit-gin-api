package services

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
)

const reverseLookupTimeout = 2 * time.Second

// headerSigns tell the provider that answered from the response headers. The
// first one found wins, so a CDN in front of a site is named, not its origin:
// a visitor reaches the CDN, and its slowness is the CDN's.
var headerSigns = []struct {
	provider string
	match    func(h http.Header) bool
}{
	{"Hostinger", func(h http.Header) bool {
		return strings.EqualFold(h.Get("Platform"), "hostinger") || strings.EqualFold(h.Get("Server"), "hcdn") || h.Get("X-Hcdn-Request-Id") != ""
	}},
	{"Cloudflare", func(h http.Header) bool {
		return h.Get("Cf-Ray") != "" || strings.EqualFold(h.Get("Server"), "cloudflare")
	}},
	{"Vercel", func(h http.Header) bool {
		return h.Get("X-Vercel-Id") != "" || strings.EqualFold(h.Get("Server"), "Vercel")
	}},
	{"Netlify", func(h http.Header) bool {
		return h.Get("X-Nf-Request-Id") != "" || strings.EqualFold(h.Get("Server"), "Netlify")
	}},
	{"GitHub Pages", func(h http.Header) bool { return h.Get("X-Github-Request-Id") != "" }},
	{"Fly.io", func(h http.Header) bool { return h.Get("Fly-Request-Id") != "" }},
	{"Render", func(h http.Header) bool { return h.Get("X-Render-Origin-Server") != "" || h.Get("Rndr-Id") != "" }},
	{"Railway", func(h http.Header) bool { return h.Get("X-Railway-Edge") != "" || h.Get("X-Railway-Request-Id") != "" }},
	{"AWS", func(h http.Header) bool {
		return h.Get("X-Amz-Cf-Id") != "" || strings.EqualFold(h.Get("Server"), "AmazonS3") || h.Get("X-Amzn-Requestid") != "" || h.Get("X-Amz-Request-Id") != ""
	}},
	{"Google Cloud", func(h http.Header) bool {
		server := strings.ToLower(h.Get("Server"))
		return h.Get("X-Goog-Generation") != "" || h.Get("X-Cloud-Trace-Context") != "" ||
			server == "google frontend" || server == "uploadserver" || strings.Contains(strings.ToLower(h.Get("Via")), "google")
	}},
	{"Microsoft Azure", func(h http.Header) bool { return h.Get("X-Azure-Ref") != "" || h.Get("X-Ms-Request-Id") != "" }},
	{"Fastly", func(h http.Header) bool {
		return h.Get("X-Fastly-Request-Id") != "" || strings.Contains(h.Get("X-Served-By"), "cache-")
	}},
	{"Akamai", func(h http.Header) bool {
		return strings.EqualFold(h.Get("Server"), "AkamaiGHost") || h.Get("X-Akamai-Transformed") != ""
	}},
}

// hostSigns tell the provider from the reverse DNS name of the server.
var hostSigns = []struct {
	provider string
	suffixes []string
}{
	{"Google Cloud", []string{".googleusercontent.com", ".1e100.net"}},
	{"AWS", []string{".amazonaws.com", ".cloudfront.net"}},
	{"Microsoft Azure", []string{".cloudapp.net", ".cloudapp.azure.com"}},
	{"Hostinger", []string{".hstgr.cloud", ".hstgr.io", ".hostinger.com", ".hostinger.io"}},
	{"DigitalOcean", []string{".digitalocean.com"}},
	{"Linode", []string{".linodeusercontent.com", ".linode.com"}},
	{"Vultr", []string{".vultrusercontent.com", ".vultr.com"}},
	{"Hetzner", []string{".your-server.de", ".hetzner.com", ".hetzner.cloud"}},
	{"OVHcloud", []string{".ovh.net", ".ovh.ca", ".ovh.us"}},
	{"Contabo", []string{".contaboserver.net"}},
	{"HostGator", []string{".hostgator.com", ".hostgator.com.br", ".websitewelcome.com"}},
	{"Locaweb", []string{".locaweb.com.br"}},
	{"KingHost", []string{".kinghost.net"}},
}

// providerFromHeaders names the provider from the response headers, or "".
func providerFromHeaders(h http.Header) string {
	for _, sign := range headerSigns {
		if sign.match(h) {
			return sign.provider
		}
	}
	return ""
}

// providerFromHost names the provider from a reverse DNS name, or "".
func providerFromHost(name string) string {
	name = "." + strings.ToLower(strings.TrimSuffix(name, "."))
	for _, sign := range hostSigns {
		for _, suffix := range sign.suffixes {
			if strings.HasSuffix(name, suffix) {
				return sign.provider
			}
		}
	}
	return ""
}

// reverseNames caches the provider found for each IP by reverse DNS, so it is
// looked up once and not on every check.
type reverseNames struct {
	resolver *net.Resolver
	mu       sync.Mutex
	byIP     map[string]string
}

func (r *reverseNames) provider(ctx context.Context, ip string) string {
	if ip == "" {
		return ""
	}
	r.mu.Lock()
	found, ok := r.byIP[ip]
	r.mu.Unlock()
	if ok {
		return found
	}
	ctx, cancel := context.WithTimeout(ctx, reverseLookupTimeout)
	defer cancel()
	names, err := r.resolver.LookupAddr(ctx, ip)
	if err != nil && ctx.Err() != nil {
		// A timeout says nothing about the IP: try again on the next check.
		return ""
	}
	for _, name := range names {
		if found = providerFromHost(name); found != "" {
			break
		}
	}
	r.mu.Lock()
	if r.byIP == nil {
		r.byIP = map[string]string{}
	}
	r.byIP[ip] = found
	r.mu.Unlock()
	return found
}

// hostIP is the IP part of a host:port address.
func hostIP(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	return host
}

const (
	nameServerTTL     = 6 * time.Hour
	nameServerTimeout = 2 * time.Second
)

// nameServerSigns tell who answers the DNS of a domain from its name
// servers. Unknown ones are shown by the name servers' own domain.
var nameServerSigns = []struct {
	provider string
	suffixes []string
}{
	{"Hostinger", []string{".dns-parking.com", ".hostinger.com", ".hostinger.com.br"}},
	{"Cloudflare", []string{".ns.cloudflare.com"}},
	{"Google Cloud", []string{".googledomains.com"}},
	{"AWS", []string{".awsdns-"}},
	{"Microsoft Azure", []string{".azure-dns.com", ".azure-dns.net", ".azure-dns.org", ".azure-dns.info"}},
	{"Registro.br", []string{".dns.br"}},
	{"GoDaddy", []string{".domaincontrol.com"}},
	{"Vercel", []string{".vercel-dns.com"}},
	{"Netlify", []string{".nsone.net"}},
	{"DigitalOcean", []string{".digitalocean.com"}},
	{"HostGator", []string{".hostgator.com", ".hostgator.com.br", ".websitewelcome.com"}},
	{"Locaweb", []string{".locaweb.com.br"}},
	{"KingHost", []string{".kinghost.net"}},
	{"Wix", []string{".wixdns.net"}},
	{"Squarespace", []string{".squarespacedns.com"}},
}

// providerFromNameServers names who answers the DNS of a domain, or "".
func providerFromNameServers(hosts []string) string {
	for _, sign := range nameServerSigns {
		for _, host := range hosts {
			name := "." + strings.ToLower(strings.TrimSuffix(host, "."))
			for _, suffix := range sign.suffixes {
				if strings.Contains(name, suffix) {
					return sign.provider
				}
			}
		}
	}
	if len(hosts) == 0 {
		return ""
	}
	// The domain of the first name server, as in dns-parking.com.
	labels := strings.Split(strings.ToLower(strings.TrimSuffix(hosts[0], ".")), ".")
	if len(labels) < 2 {
		return ""
	}
	return strings.Join(labels[len(labels)-2:], ".")
}

// nameServers finds and caches who answers the DNS of each host: the name
// servers of the host itself or of the closest domain above it that has
// them, as app.movtec.com.br uses those of movtec.com.br.
type nameServers struct {
	resolver *net.Resolver
	mu       sync.Mutex
	byHost   map[string]nameServerEntry
}

type nameServerEntry struct {
	provider string
	at       time.Time
}

func (n *nameServers) provider(ctx context.Context, host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return ""
	}
	n.mu.Lock()
	entry, ok := n.byHost[host]
	n.mu.Unlock()
	if ok && time.Since(entry.at) < nameServerTTL {
		return entry.provider
	}

	ctx, cancel := context.WithTimeout(ctx, nameServerTimeout)
	defer cancel()
	labels := strings.Split(host, ".")
	found := ""
	// Never down to the bare suffix (com.br, com): stop at two labels.
	for i := 0; len(labels)-i >= 2 && found == ""; i++ {
		records, err := n.resolver.LookupNS(ctx, strings.Join(labels[i:], "."))
		if ctx.Err() != nil {
			return entry.provider
		}
		if err != nil || len(records) == 0 {
			continue
		}
		hosts := make([]string, 0, len(records))
		for _, r := range records {
			hosts = append(hosts, r.Host)
		}
		found = providerFromNameServers(hosts)
	}
	if found == "" {
		// Keep what was known: a failed lookup says nothing new.
		return entry.provider
	}
	n.mu.Lock()
	if n.byHost == nil {
		n.byHost = map[string]nameServerEntry{}
	}
	n.byHost[host] = nameServerEntry{provider: found, at: time.Now()}
	n.mu.Unlock()
	return found
}

// monitorHost is the host name a monitor depends on, without scheme, path or
// port.
func monitorHost(monitor models.Monitor) string {
	address := strings.TrimSpace(monitor.URL)
	switch monitor.Type {
	case models.MonitorTypeDNS, models.MonitorTypePing:
		return address
	case models.MonitorTypePort:
		if host, _, err := net.SplitHostPort(address); err == nil {
			return host
		}
		return address
	}
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	parsed, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}
