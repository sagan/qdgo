package cloudcookie

import (
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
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

// ExtractBaseDomain returns the registrable base domain (eTLD+1) for hostOrDomain
// using the built-in Public Suffix List, falling back to the normalized hostname
// for IP addresses, single-label hosts (e.g. localhost), or domains without an eTLD+1 match.
func ExtractBaseDomain(hostOrDomain string) string {
	trimmed := strings.Trim(strings.TrimSpace(strings.ToLower(hostOrDomain)), "[]")
	if net.ParseIP(trimmed) != nil {
		return trimmed
	}
	host := NormalizeDomain(hostOrDomain)
	if host == "" {
		return ""
	}
	if net.ParseIP(host) != nil {
		return host
	}
	if etldPlusOne, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil && etldPlusOne != "" {
		return etldPlusOne
	}
	return host
}

// ExtractBaseDomainFromURL parses rawURL and returns its registrable base domain.
func ExtractBaseDomainFromURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	return ExtractBaseDomain(parsed.Hostname())
}

// MatchCookiesForURL filters non-expired cookies matching the URL per RFC 6265.
func MatchCookiesForURL(payload *SlotDataPayload, rawURL string) ([]SerializedCookie, error) {
	return matchCookiesForURL(payload, rawURL, false, false)
}

// MatchCookiesForURLIgnoreExpiration filters cookies matching the URL per RFC 6265
// without rejecting cookies whose ExpirationDate is in the past (e.g. cached cookies).
func MatchCookiesForURLIgnoreExpiration(payload *SlotDataPayload, rawURL string) ([]SerializedCookie, error) {
	return matchCookiesForURL(payload, rawURL, true, false)
}

// MatchCookiesForBaseDomain filters non-expired cookies belonging to the same registrable
// base domain (eTLD+1) as rawURL, ignoring path, secure, and hostOnly attributes.
func MatchCookiesForBaseDomain(payload *SlotDataPayload, rawURL string) ([]SerializedCookie, error) {
	return matchCookiesForURL(payload, rawURL, false, true)
}

// MatchCookiesForBaseDomainIgnoreExpiration filters cookies belonging to the same registrable
// base domain (eTLD+1) as rawURL without rejecting expired cookies or checking path/secure/hostOnly.
func MatchCookiesForBaseDomainIgnoreExpiration(payload *SlotDataPayload, rawURL string) ([]SerializedCookie, error) {
	return matchCookiesForURL(payload, rawURL, true, true)
}

func matchCookiesForURL(payload *SlotDataPayload, rawURL string, ignoreExpiration, baseDomainOnly bool) ([]SerializedCookie, error) {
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
	targetBase := ExtractBaseDomain(host)
	isIP := net.ParseIP(strings.Trim(strings.TrimSpace(parsed.Hostname()), "[]")) != nil

	nowUnix := float64(time.Now().Unix())
	var matched []SerializedCookie
	for _, list := range payload.Cookies {
		for _, c := range list {
			if baseDomainOnly {
				if !domainMatchesBaseDomain(c, host, targetBase, isIP) {
					continue
				}
			} else {
				if !domainMatchesURL(c, host) {
					continue
				}
				if !pathMatches(c.Path, reqPath) {
					continue
				}
				if c.Secure && scheme != "https" {
					continue
				}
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

func domainMatchesBaseDomain(c SerializedCookie, host, targetBase string, isIP bool) bool {
	cDomain := NormalizeDomain(c.Domain)
	if cDomain == "" {
		return false
	}
	if isIP {
		return cDomain == host
	}
	if targetBase == "" {
		return false
	}
	return cDomain == targetBase || strings.HasSuffix(cDomain, "."+targetBase)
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

// IsCDNCookieName reports whether a cookie name belongs to common CDN / bot-mitigation
// cookies (such as Cloudflare cf_clearance or Akamai bm_sz) that should not outrank
// primary application/session cookies when comparing slot freshness.
func IsCDNCookieName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	switch n {
	case "cf_clearance", "__cf_bm", "_cfuvid", "ak_bmsc", "bm_sz", "_abck", "bm_sv", "bm_mi":
		return true
	}
	return strings.HasPrefix(n, "cf_chl_") || strings.HasPrefix(n, "__cf_")
}

// MatchLocalStorageForURL returns the localStorage entry matching rawURL's exact
// normalized hostname, if present and non-empty.
func MatchLocalStorageForURL(payload *SlotDataPayload, rawURL string) (LocalStorageEntry, bool) {
	if payload == nil || len(payload.LocalStorage) == 0 || strings.TrimSpace(rawURL) == "" {
		return LocalStorageEntry{}, false
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return LocalStorageEntry{}, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return LocalStorageEntry{}, false
	}
	host := NormalizeDomain(parsed.Hostname())
	if host == "" {
		return LocalStorageEntry{}, false
	}
	if entry, ok := payload.LocalStorage[host]; ok && len(entry.Data) > 0 {
		return entry, true
	}
	for k, entry := range payload.LocalStorage {
		if NormalizeDomain(k) == host && len(entry.Data) > 0 {
			return entry, true
		}
	}
	return LocalStorageEntry{}, false
}

// SlotCookieScore ranks how suitable a CloudCookie slot is for a target URL.
// Higher Tier is always preferred:
//
//	4: has non-CDN persistent cookie(s) matching URL (ranked by max ExpirationDate, then LocalStorageUpdatedAt, then UpdatedAt)
//	3: has non-CDN session cookie(s) matching URL (ranked by LocalStorageUpdatedAt, then UpdatedAt)
//	2: has localStorage data matching URL's hostname (ranked by LocalStorageUpdatedAt, then UpdatedAt)
//	1: has only CDN cookie(s) matching URL (ranked by max ExpirationDate, then UpdatedAt)
//	0: no matching cookies or localStorage (or empty URL; ranked by UpdatedAt)
type SlotCookieScore struct {
	Tier                  int
	MaxExpirationDate     float64
	LocalStorageUpdatedAt int64
	UpdatedAt             int64
	Slot                  uint32
}

// BetterThan reports whether s is strictly preferred over other.
func (s SlotCookieScore) BetterThan(other SlotCookieScore) bool {
	if s.Tier != other.Tier {
		return s.Tier > other.Tier
	}
	if s.MaxExpirationDate != other.MaxExpirationDate {
		return s.MaxExpirationDate > other.MaxExpirationDate
	}
	if s.LocalStorageUpdatedAt != other.LocalStorageUpdatedAt {
		return s.LocalStorageUpdatedAt > other.LocalStorageUpdatedAt
	}
	if s.UpdatedAt != other.UpdatedAt {
		return s.UpdatedAt > other.UpdatedAt
	}
	return s.Slot < other.Slot
}

// ScoreSlotCookiesForURL scores a slot payload for the given rawURL using non-expired
// RFC 6265 cookie matching and localStorage presence/freshness while deprioritizing
// CDN/anti-bot cookies.
func ScoreSlotCookiesForURL(payload *SlotDataPayload, rawURL string, summaryUpdatedAt int64) SlotCookieScore {
	return scoreSlotCookies(payload, rawURL, summaryUpdatedAt, false)
}

// ScoreSlotCookiesForBaseDomain scores a slot payload for the given rawURL using non-expired
// base-domain cookie matching (ignoring path/secure/hostOnly) and localStorage presence/freshness.
func ScoreSlotCookiesForBaseDomain(payload *SlotDataPayload, rawURL string, summaryUpdatedAt int64) SlotCookieScore {
	return scoreSlotCookies(payload, rawURL, summaryUpdatedAt, true)
}

func scoreSlotCookies(payload *SlotDataPayload, rawURL string, summaryUpdatedAt int64, baseDomainOnly bool) SlotCookieScore {
	score := SlotCookieScore{
		UpdatedAt: summaryUpdatedAt,
	}
	if payload != nil {
		score.Slot = payload.Slot
		if payload.UpdatedAt > 0 {
			score.UpdatedAt = payload.UpdatedAt
		}
	}
	if payload == nil || strings.TrimSpace(rawURL) == "" {
		return score
	}
	lsEntry, hasLocalStorage := MatchLocalStorageForURL(payload, rawURL)
	if hasLocalStorage {
		score.LocalStorageUpdatedAt = lsEntry.UpdatedAt
	}
	var (
		matched []SerializedCookie
		err     error
	)
	if baseDomainOnly {
		matched, err = MatchCookiesForBaseDomain(payload, rawURL)
	} else {
		matched, err = MatchCookiesForURL(payload, rawURL)
	}
	if err != nil {
		return score
	}

	var (
		hasNonCDN           bool
		hasNonCDNPersistent bool
		maxNonCDNExp        float64
		maxCDNExp           float64
	)
	for _, c := range matched {
		isPersistent := !c.Session && c.ExpirationDate != nil && *c.ExpirationDate > 0
		if IsCDNCookieName(c.Name) {
			if isPersistent && *c.ExpirationDate > maxCDNExp {
				maxCDNExp = *c.ExpirationDate
			}
			continue
		}
		hasNonCDN = true
		if isPersistent {
			hasNonCDNPersistent = true
			if *c.ExpirationDate > maxNonCDNExp {
				maxNonCDNExp = *c.ExpirationDate
			}
		}
	}

	switch {
	case hasNonCDNPersistent:
		score.Tier = 4
		score.MaxExpirationDate = maxNonCDNExp
	case hasNonCDN:
		score.Tier = 3
	case hasLocalStorage:
		score.Tier = 2
	case len(matched) > 0:
		score.Tier = 1
		score.MaxExpirationDate = maxCDNExp
	default:
		score.Tier = 0
	}
	return score
}
