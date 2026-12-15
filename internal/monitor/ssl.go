package monitor

import (
	"context"
	"crypto/tls"
	"net"
	"net/url"
	"sort"
	"strings"
	"time"

	"shiphub/internal/config"
)

type SSLStatus struct {
	Host      string `json:"host"`
	Source    string `json:"source"` // public_url | provider:<id>
	Status    string `json:"status"` // ok | warning | critical | expired | error
	Issuer    string `json:"issuer,omitempty"`
	NotAfter  string `json:"not_after,omitempty"`
	DaysLeft  int    `json:"days_left"`
	Error     string `json:"error,omitempty"`
	CheckedAt string `json:"checked_at"`
}

func CollectHTTPSHosts(publicURL string, cfg *config.Config) []struct{ Host, Source string } {
	seen := map[string]bool{}
	var targets []struct{ Host, Source string }
	add := func(rawURL, source string) {
		u, err := url.Parse(strings.TrimSpace(rawURL))
		if err != nil || u.Scheme != "https" || u.Hostname() == "" {
			return
		}
		hostPort := u.Host
		if u.Port() == "" {
			hostPort = net.JoinHostPort(u.Hostname(), "443")
		}
		key := strings.ToLower(hostPort)
		if seen[key] {
			return
		}
		seen[key] = true
		targets = append(targets, struct{ Host, Source string }{Host: hostPort, Source: source})
	}
	add(publicURL, "public_url")
	if cfg != nil {
		ids := make([]string, 0, len(cfg.StorageProviders))
		for id := range cfg.StorageProviders {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			p := cfg.StorageProviders[id]
			if p.Enabled && p.Domain != "" {
				add(p.Domain, "provider:"+id)
			}
		}
	}
	return targets
}

func CheckSSLCert(ctx context.Context, hostPort, source string) SSLStatus {
	now := time.Now().UTC()
	out := SSLStatus{
		Host:      strings.TrimSuffix(hostPort, ":443"),
		Source:    source,
		Status:    "error",
		CheckedAt: now.Format(time.RFC3339),
	}
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil {
		host = hostPort
		hostPort = net.JoinHostPort(hostPort, "443")
	}
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 5 * time.Second},
		Config:    &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12},
	}
	conn, err := dialer.DialContext(ctx, "tcp", hostPort)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	defer conn.Close()
	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		out.Error = "unexpected non-TLS connection"
		return out
	}
	certs := tlsConn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		out.Error = "no peer certificate presented"
		return out
	}
	leaf := certs[0]
	days := int(time.Until(leaf.NotAfter).Hours() / 24)
	out.Issuer = leaf.Issuer.CommonName
	if out.Issuer == "" && len(leaf.Issuer.Organization) > 0 {
		out.Issuer = leaf.Issuer.Organization[0]
	}
	out.NotAfter = leaf.NotAfter.UTC().Format(time.RFC3339)
	out.DaysLeft = days
	switch {
	case time.Now().After(leaf.NotAfter):
		out.Status = "expired"
	case days <= 7:
		out.Status = "critical"
	case days <= 14:
		out.Status = "warning"
	default:
		out.Status = "ok"
	}
	return out
}
