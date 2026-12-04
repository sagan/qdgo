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
