package cloudcookie

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

func NormalizeDomain(domain string) string {
	d := strings.TrimSpace(strings.ToLower(domain))
	d = strings.TrimLeft(d, ".")
	if idx := strings.IndexByte(d, ':'); idx > 0 {
		if !strings.HasPrefix(d, "[") {
			d = d[:idx]
		}
	}
	return d
}

// MatchCookiesForURL filters non-expired cookies matching the URL per RFC 6265.
func MatchCookiesForURL(payload *SlotDataPayload, rawURL string) ([]SerializedCookie, error) {
	return matchCookiesForURL(payload, rawURL, false)
}

// MatchCookiesForURLIgnoreExpiration filters cookies matching the URL per RFC 6265
// without rejecting cookies whose ExpirationDate is in the past (e.g. cached cookies).
func MatchCookiesForURLIgnoreExpiration(payload *SlotDataPayload, rawURL string) ([]SerializedCookie, error) {
	return matchCookiesForURL(payload, rawURL, true)
}

func matchCookiesForURL(payload *SlotDataPayload, rawURL string, ignoreExpiration bool) ([]SerializedCookie, error) {
	if payload == nil {
		return nil, fmt.Errorf("slot payload is nil")
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid url %q: %w", rawURL, err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("url scheme must be http or https, got %q", parsed.Scheme)
	}
	host := NormalizeDomain(parsed.Hostname())
	if host == "" {
		return nil, fmt.Errorf("url %q has no hostname", rawURL)
	}
	reqPath := parsed.EscapedPath()
	if reqPath == "" {
		reqPath = "/"
	}

	nowUnix := float64(time.Now().Unix())
	var matched []SerializedCookie
	for _, list := range payload.Cookies {
		for _, c := range list {
			if !domainMatchesURL(c, host) {
				continue
			}
			if !pathMatches(c.Path, reqPath) {
				continue
			}
			if c.Secure && scheme != "https" {
				continue
			}
			if !ignoreExpiration && isExpired(c, nowUnix) {
				continue
			}
			matched = append(matched, c)
		}
	}

	// RFC 6265: longer paths first, then lexicographically by name
	sort.Slice(matched, func(i, j int) bool {
		if len(matched[i].Path) != len(matched[j].Path) {
			return len(matched[i].Path) > len(matched[j].Path)
		}
		return matched[i].Name < matched[j].Name
	})
	return matched, nil
}

func FormatCookieHeader(cookies []SerializedCookie) string {
	if len(cookies) == 0 {
		return ""
	}
	parts := make([]string, 0, len(cookies))
	for _, c := range cookies {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

func domainMatchesURL(c SerializedCookie, host string) bool {
	cDomain := NormalizeDomain(c.Domain)
	if cDomain == "" {
		return false
	}
	if c.HostOnly {
		return host == cDomain
	}
	return host == cDomain || strings.HasSuffix(host, "."+cDomain)
}

func pathMatches(cookiePath, reqPath string) bool {
	if cookiePath == "" || cookiePath == "/" {
		return true
	}
	if reqPath == cookiePath {
		return true
	}
	if strings.HasPrefix(reqPath, cookiePath) {
		return strings.HasSuffix(cookiePath, "/") || reqPath[len(cookiePath)] == '/'
	}
	return false
}

func isExpired(c SerializedCookie, nowUnix float64) bool {
	if c.Session || c.ExpirationDate == nil {
		return false
	}
	return *c.ExpirationDate > 0 && *c.ExpirationDate <= nowUnix
}
