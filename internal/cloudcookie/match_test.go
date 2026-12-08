package cloudcookie

import (
	"testing"
	"time"
)

func floatPtr(v float64) *float64 { return &v }

func TestScoreSlotCookiesForURL(t *testing.T) {
	now := float64(time.Now().Unix())
	targetURL := "https://app.example.com/api/checkin"

	t.Run("non-CDN persistent beats non-CDN session and CDN-only and no-match", func(t *testing.T) {
		slotPersistent := &SlotDataPayload{
			Slot:      1,
			UpdatedAt: 100,
			Cookies: map[string][]SerializedCookie{
				"example.com": {
					{Name: "sid", Value: "p1", Domain: ".example.com", Path: "/", ExpirationDate: floatPtr(now + 3600)},
				},
			},
		}
		slotSession := &SlotDataPayload{
			Slot:      2,
			UpdatedAt: 500,
			Cookies: map[string][]SerializedCookie{
				"example.com": {
					{Name: "sid", Value: "s2", Domain: ".example.com", Path: "/", Session: true},
				},
			},
		}
		slotCDNOnly := &SlotDataPayload{
			Slot:      3,
			UpdatedAt: 900,
			Cookies: map[string][]SerializedCookie{
				"example.com": {
					{Name: "cf_clearance", Value: "cf3", Domain: ".example.com", Path: "/", ExpirationDate: floatPtr(now + 86400)},
				},
			},
		}
		slotNoMatch := &SlotDataPayload{
			Slot:      4,
			UpdatedAt: 1000,
			Cookies: map[string][]SerializedCookie{
				"other.org": {
					{Name: "sid", Value: "o4", Domain: "other.org", Path: "/", ExpirationDate: floatPtr(now + 99999)},
				},
			},
		}

		s1 := ScoreSlotCookiesForURL(slotPersistent, targetURL, 100)
		s2 := ScoreSlotCookiesForURL(slotSession, targetURL, 500)
		s3 := ScoreSlotCookiesForURL(slotCDNOnly, targetURL, 900)
		s4 := ScoreSlotCookiesForURL(slotNoMatch, targetURL, 1000)

		if !s1.BetterThan(s2) || !s2.BetterThan(s3) || !s3.BetterThan(s4) {
			t.Fatalf("unexpected score ordering: s1=%+v s2=%+v s3=%+v s4=%+v", s1, s2, s3, s4)
		}
	})

	t.Run("CDN cookie with larger expiration does not outrank non-CDN cookie", func(t *testing.T) {
		slotWithLongCF := &SlotDataPayload{
			Slot:      1,
			UpdatedAt: 200,
			Cookies: map[string][]SerializedCookie{
				"example.com": {
					{Name: "cf_clearance", Value: "cf", Domain: ".example.com", Path: "/", ExpirationDate: floatPtr(now + 100000)},
					{Name: "auth", Value: "a1", Domain: ".example.com", Path: "/", ExpirationDate: floatPtr(now + 1000)},
				},
			},
		}
		slotWithNewerAuth := &SlotDataPayload{
			Slot:      2,
			UpdatedAt: 200,
			Cookies: map[string][]SerializedCookie{
				"example.com": {
					{Name: "cf_clearance", Value: "cf", Domain: ".example.com", Path: "/", ExpirationDate: floatPtr(now + 500)},
					{Name: "auth", Value: "a2", Domain: ".example.com", Path: "/", ExpirationDate: floatPtr(now + 5000)},
				},
			},
		}

		s1 := ScoreSlotCookiesForURL(slotWithLongCF, targetURL, 200)
		s2 := ScoreSlotCookiesForURL(slotWithNewerAuth, targetURL, 200)
		if !s2.BetterThan(s1) {
			t.Fatalf("expected slot 2 (newer auth) to beat slot 1 (longer cf_clearance): s1=%+v s2=%+v", s1, s2)
		}
	})

	t.Run("expired cookies are ignored", func(t *testing.T) {
		slotExpired := &SlotDataPayload{
			Slot:      1,
			UpdatedAt: 900,
			Cookies: map[string][]SerializedCookie{
				"example.com": {
					{Name: "auth", Value: "old", Domain: ".example.com", Path: "/", ExpirationDate: floatPtr(now - 60)},
				},
			},
		}
		s := ScoreSlotCookiesForURL(slotExpired, targetURL, 900)
		if s.Tier != 0 {
			t.Fatalf("expected tier 0 for expired cookies, got %+v", s)
		}
	})

	t.Run("localStorage outranks CDN-only cookies and ranks below non-CDN cookies", func(t *testing.T) {
		slotNonCDNSession := &SlotDataPayload{
			Slot:      1,
			UpdatedAt: 100,
			Cookies: map[string][]SerializedCookie{
				"example.com": {
					{Name: "sid", Value: "s1", Domain: ".example.com", Path: "/", Session: true},
				},
			},
		}
		slotLSNewer := &SlotDataPayload{
			Slot:      2,
			UpdatedAt: 200,
			LocalStorage: map[string]LocalStorageEntry{
				"app.example.com": {
					UpdatedAt: 8000,
					Data:      map[string]string{"token": "abc"},
				},
			},
		}
		slotLSOlderWithCDN := &SlotDataPayload{
			Slot:      3,
			UpdatedAt: 500,
			Cookies: map[string][]SerializedCookie{
				"example.com": {
					{Name: "cf_clearance", Value: "cf", Domain: ".example.com", Path: "/", ExpirationDate: floatPtr(now + 86400)},
				},
			},
			LocalStorage: map[string]LocalStorageEntry{
				"app.example.com": {
					UpdatedAt: 5000,
					Data:      map[string]string{"token": "old"},
				},
			},
		}
		slotCDNOnly := &SlotDataPayload{
			Slot:      4,
			UpdatedAt: 900,
			Cookies: map[string][]SerializedCookie{
				"example.com": {
					{Name: "cf_clearance", Value: "cf", Domain: ".example.com", Path: "/", ExpirationDate: floatPtr(now + 86400)},
				},
			},
		}
		slotEmptyLS := &SlotDataPayload{
			Slot:      5,
			UpdatedAt: 1000,
			LocalStorage: map[string]LocalStorageEntry{
				"app.example.com": {
					UpdatedAt: 9999,
					Data:      map[string]string{},
				},
			},
		}

		sSession := ScoreSlotCookiesForURL(slotNonCDNSession, targetURL, 100)
		sLSNewer := ScoreSlotCookiesForURL(slotLSNewer, targetURL, 200)
		sLSOlder := ScoreSlotCookiesForURL(slotLSOlderWithCDN, targetURL, 500)
		sCDN := ScoreSlotCookiesForURL(slotCDNOnly, targetURL, 900)
		sEmptyLS := ScoreSlotCookiesForURL(slotEmptyLS, targetURL, 1000)

		if !sSession.BetterThan(sLSNewer) {
			t.Fatalf("expected non-CDN session (%+v) to beat localStorage (%+v)", sSession, sLSNewer)
		}
		if !sLSNewer.BetterThan(sLSOlder) {
			t.Fatalf("expected newer localStorage (%+v) to beat older localStorage (%+v)", sLSNewer, sLSOlder)
		}
		if !sLSOlder.BetterThan(sCDN) {
			t.Fatalf("expected localStorage+CDN (%+v) to beat CDN-only (%+v)", sLSOlder, sCDN)
		}
		if !sCDN.BetterThan(sEmptyLS) || sEmptyLS.Tier != 0 {
			t.Fatalf("expected CDN-only (%+v) to beat empty localStorage (%+v, tier should be 0)", sCDN, sEmptyLS)
		}
	})
}

func TestExtractBaseDomainAndMatchCookiesForBaseDomain(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"www.example.com", "example.com"},
		{".example.com", "example.com"},
		{"sub.api.example.co.uk", "example.co.uk"},
		{"localhost", "localhost"},
		{"127.0.0.1", "127.0.0.1"},
		{"[::1]", "::1"},
	}
	for _, tc := range cases {
		if got := ExtractBaseDomain(tc.input); got != tc.want {
			t.Fatalf("ExtractBaseDomain(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}

	if got := ExtractBaseDomainFromURL("https://www.example.com:8443/home"); got != "example.com" {
		t.Fatalf("ExtractBaseDomainFromURL = %q, want example.com", got)
	}
	if got := ExtractBaseDomainFromURL("about:blank"); got != "" {
		t.Fatalf("ExtractBaseDomainFromURL(about:blank) = %q, want empty", got)
	}

	futureExp := float64(time.Now().Add(24 * time.Hour).Unix())
	pastExp := float64(time.Now().Add(-24 * time.Hour).Unix())
	payload := &SlotDataPayload{
		Cookies: map[string][]SerializedCookie{
			"example.com": {
				{Name: "api_sid", Value: "v1", Domain: ".example.com", Path: "/api/v1", ExpirationDate: &futureExp},
				{Name: "root_sid", Value: "v2", Domain: "example.com", Path: "/", Session: true},
				{Name: "expired_sid", Value: "old", Domain: ".example.com", Path: "/api/v1", ExpirationDate: &pastExp},
			},
			"api.example.com": {
				{Name: "sub_host_only", Value: "v3", Domain: "api.example.com", Path: "/api/v1", HostOnly: true, Secure: true, Session: true},
			},
			"other.com": {
				{Name: "other_sid", Value: "v4", Domain: ".other.com", Path: "/", Session: true},
			},
			"co.uk": {
				{Name: "psl_sid", Value: "v5", Domain: ".co.uk", Path: "/", Session: true},
			},
		},
	}

	// RFC 6265 URL matching at "/" should not include "/api/v1" or api.example.com cookies.
	urlMatched, err := MatchCookiesForURL(payload, "https://www.example.com/")
	if err != nil {
		t.Fatal(err)
	}
	if len(urlMatched) != 1 || urlMatched[0].Name != "root_sid" {
		t.Fatalf("expected only root_sid for strict URL match, got %+v", urlMatched)
	}

	// Base domain matching at "http://www.example.com/" should include all non-expired example.com cookies
	// regardless of path, hostOnly, or secure attributes.
	baseMatched, err := MatchCookiesForBaseDomain(payload, "http://www.example.com/")
	if err != nil {
		t.Fatal(err)
	}
	gotNames := map[string]bool{}
	for _, c := range baseMatched {
		gotNames[c.Name] = true
	}
	for _, want := range []string{"api_sid", "root_sid", "sub_host_only"} {
		if !gotNames[want] {
			t.Fatalf("expected %q in base-domain matched cookies, got %+v", want, baseMatched)
		}
	}
	if gotNames["expired_sid"] || gotNames["other_sid"] || gotNames["psl_sid"] {
		t.Fatalf("unexpected cookie in base-domain matched cookies: %+v", baseMatched)
	}

	// IgnoreExpiration should also include expired_sid.
	baseMatchedIgnoreExp, err := MatchCookiesForBaseDomainIgnoreExpiration(payload, "https://www.example.com/")
	if err != nil {
		t.Fatal(err)
	}
	hasExpired := false
	for _, c := range baseMatchedIgnoreExp {
		if c.Name == "expired_sid" {
			hasExpired = true
		}
	}
	if !hasExpired {
		t.Fatalf("expected expired_sid when ignoreExpiration=true")
	}

	// ScoreSlotCookiesForBaseDomain should score subpath cookies on "/" as Tier 4.
	subpathOnlySlot := &SlotDataPayload{
		Slot: 9,
		Cookies: map[string][]SerializedCookie{
			"example.com": {
				{Name: "api_sid", Value: "v1", Domain: ".example.com", Path: "/api/v1", ExpirationDate: &futureExp},
			},
		},
	}
	if s := ScoreSlotCookiesForURL(subpathOnlySlot, "https://www.example.com/", 100); s.Tier != 0 {
		t.Fatalf("expected Tier 0 for strict URL score on /, got %d", s.Tier)
	}
	if s := ScoreSlotCookiesForBaseDomain(subpathOnlySlot, "https://www.example.com/", 100); s.Tier != 4 {
		t.Fatalf("expected Tier 4 for base-domain score on /, got %d", s.Tier)
	}
}
