package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// CookieImportResult summarizes a bulk cookie import into a built-in Cookie Store.
type CookieImportResult struct {
	Imported int      `json:"imported"`
	Format   string   `json:"format"`
	Domains  []string `json:"domains"`
}

type jsonImportCookie struct {
	Domain         string   `json:"domain"`
	Name           string   `json:"name"`
	Value          string   `json:"value"`
	Path           string   `json:"path"`
	Secure         bool     `json:"secure"`
	HTTPOnly       bool     `json:"httpOnly"`
	HostOnly       *bool    `json:"hostOnly"`
	Session        *bool    `json:"session"`
	ExpirationDate *float64 `json:"expirationDate"`
	Expires        *float64 `json:"expires"`
}

func isNetscapeCookieFormat(raw string) bool {
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "# netscape http cookie file") ||
			strings.HasPrefix(trimmed, "#HttpOnly_") {
			return true
		}
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Count(line, "\t") >= 5 {
			return true
		}
	}
	return false
}

// NormalizeTargetDomain normalizes a URL or domain string to a lowercase hostname.
func NormalizeTargetDomain(raw string) string {
	d, _, _ := ParseCookieTarget(raw)
	if d != "" {
		return d
	}
	return strings.TrimSpace(strings.ToLower(raw))
}

// ParseCookieTarget extracts domain, path, and HTTPS flag from a URL or domain string.
func ParseCookieTarget(raw string) (domain string, path string, isHTTPS bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "/", false
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			p := u.EscapedPath()
			if p == "" {
				p = "/"
			}
			return strings.ToLower(u.Hostname()), p, strings.EqualFold(u.Scheme, "https")
		}
	}
	return strings.ToLower(s), "/", false
}

// ImportCookieStoreCookies parses cookies in JSON, Netscape, or Cookie Header format
// and upserts them into the specified Cookie Store.
func (s *Store) ImportCookieStoreCookies(cookieSourceID int64, target, content, path string, secure bool) (*CookieImportResult, error) {
	raw := strings.TrimSpace(content)
	if raw == "" {
		return nil, errors.New("cookie content is required")
	}

	targetDomain, derivedPath, isHTTPS := ParseCookieTarget(target)
	var entries []CookieStoreEntry
	var format string

	switch {
	case strings.HasPrefix(raw, "[") || strings.HasPrefix(raw, "{"):
		format = "json"
		var items []jsonImportCookie
		if strings.HasPrefix(raw, "[") {
			if err := json.Unmarshal([]byte(raw), &items); err != nil {
				return nil, fmt.Errorf("invalid JSON cookie array: %w", err)
			}
		} else {
			var wrapper struct {
				Cookies []jsonImportCookie `json:"cookies"`
			}
			if err := json.Unmarshal([]byte(raw), &wrapper); err != nil || len(wrapper.Cookies) == 0 {
				var single jsonImportCookie
				if err2 := json.Unmarshal([]byte(raw), &single); err2 != nil || single.Name == "" {
					return nil, errors.New("invalid JSON cookie format")
				}
				items = []jsonImportCookie{single}
			} else {
				items = wrapper.Cookies
			}
		}
		for _, item := range items {
			name := strings.TrimSpace(item.Name)
			if name == "" {
				continue
			}
			dom := NormalizeTargetDomain(item.Domain)
			if dom == "" {
				dom = targetDomain
			}
			if dom == "" {
				return nil, fmt.Errorf("cookie %q is missing domain", name)
			}
			p := strings.TrimSpace(item.Path)
			if p == "" {
				p = "/"
			}
			hostOnly := !strings.HasPrefix(dom, ".")
			if item.HostOnly != nil {
				hostOnly = *item.HostOnly
			}
			var expiresAt int64
			if item.Session == nil || !*item.Session {
				if item.ExpirationDate != nil && *item.ExpirationDate > 0 {
					expiresAt = int64(*item.ExpirationDate)
				} else if item.Expires != nil && *item.Expires > 0 {
					expiresAt = int64(*item.Expires)
				}
			}
			entries = append(entries, CookieStoreEntry{
				CookieSourceID: cookieSourceID,
				Domain:         dom,
				Path:           p,
				Name:           name,
				Value:          item.Value,
				Secure:         item.Secure,
				HTTPOnly:       item.HTTPOnly,
				HostOnly:       hostOnly,
				ExpiresAt:      expiresAt,
			})
		}

	case isNetscapeCookieFormat(raw):
		format = "netscape"
		for _, line := range strings.Split(raw, "\n") {
			line = strings.TrimRight(line, "\r\n")
			if strings.TrimSpace(line) == "" {
				continue
			}
			httpOnly := false
			if strings.HasPrefix(line, "#HttpOnly_") {
				httpOnly = true
				line = strings.TrimPrefix(line, "#HttpOnly_")
			} else if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			parts := strings.SplitN(line, "\t", 7)
			if len(parts) < 6 {
				continue
			}
			dom := strings.TrimSpace(strings.ToLower(parts[0]))
			if dom == "" {
				dom = targetDomain
			}
			if dom == "" {
				continue
			}
			includeSubdomains := strings.EqualFold(strings.TrimSpace(parts[1]), "TRUE")
			p := strings.TrimSpace(parts[2])
			if p == "" {
				p = "/"
			}
			sec := strings.EqualFold(strings.TrimSpace(parts[3]), "TRUE")
			var expiresAt int64
			if expFloat, err := strconv.ParseFloat(strings.TrimSpace(parts[4]), 64); err == nil && expFloat > 0 {
				expiresAt = int64(expFloat)
			}
			name := strings.TrimSpace(parts[5])
			if name == "" {
				continue
			}
			val := ""
			if len(parts) >= 7 {
				val = parts[6]
			}
			entries = append(entries, CookieStoreEntry{
				CookieSourceID: cookieSourceID,
				Domain:         dom,
				Path:           p,
				Name:           name,
				Value:          val,
				Secure:         sec,
				HTTPOnly:       httpOnly,
				HostOnly:       !includeSubdomains,
				ExpiresAt:      expiresAt,
			})
		}

	default:
		format = "header"
		if targetDomain == "" {
			return nil, errors.New("target domain or url is required for Cookie Header format")
		}
		p := strings.TrimSpace(path)
		if p == "" {
			p = derivedPath
		}
		sec := secure || isHTTPS
		headerStr := raw
		if len(headerStr) >= 7 && strings.EqualFold(headerStr[:7], "cookie:") {
			headerStr = strings.TrimSpace(headerStr[7:])
		}
		headerStr = strings.ReplaceAll(headerStr, "\r\n", ";")
		headerStr = strings.ReplaceAll(headerStr, "\n", ";")
		for _, part := range strings.Split(headerStr, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			eq := strings.IndexByte(part, '=')
			if eq <= 0 {
				continue
			}
			name := strings.TrimSpace(part[:eq])
			val := strings.TrimSpace(part[eq+1:])
			if name == "" {
				continue
			}
			entries = append(entries, CookieStoreEntry{
				CookieSourceID: cookieSourceID,
				Domain:         targetDomain,
				Path:           p,
				Name:           name,
				Value:          val,
				Secure:         sec,
			})
		}
	}

	if len(entries) == 0 {
		return nil, errors.New("no valid cookies found in input")
	}

	domainSet := make(map[string]struct{})
	for i := range entries {
		if err := s.UpsertCookieStoreEntry(&entries[i]); err != nil {
			return nil, err
		}
		domainSet[entries[i].Domain] = struct{}{}
	}
	domains := make([]string, 0, len(domainSet))
	for d := range domainSet {
		domains = append(domains, d)
	}
	return &CookieImportResult{
		Imported: len(entries),
		Format:   format,
		Domains:  domains,
	}, nil
}
