package cloudcookie

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseServerUpdatedAt(t *testing.T) {
	want := time.Date(2026, 12, 5, 1, 2, 3, 456000000, time.UTC).UnixMilli()
	wantSec := time.Date(2026, 12, 5, 1, 2, 3, 0, time.UTC).UnixMilli()

	cases := []struct {
		name string
		in   string
		want int64
	}{
		{name: "empty", in: "", want: 0},
		{name: "whitespace", in: "   ", want: 0},
		{name: "invalid", in: "not-a-timestamp", want: 0},
		{name: "rfc3339nano", in: "2026-12-05T01:02:03.456Z", want: want},
		{name: "rfc3339", in: "2026-12-05T01:02:03Z", want: wantSec},
		{name: "sqlite datetime", in: "2026-12-05 01:02:03", want: wantSec},
		{name: "sqlite datetime fractional", in: "2026-12-05 01:02:03.456", want: want},
		{name: "iso without tz", in: "2026-12-05T01:02:03", want: wantSec},
		{name: "unix seconds string", in: "1733360523", want: 1733360523000},
		{name: "unix millis string", in: "1733360523456", want: 1733360523456},
		{name: "zero", in: "0", want: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseServerUpdatedAt(tc.in); got != tc.want {
				t.Fatalf("parseServerUpdatedAt(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestListSlotsUsesServerListUpdatedAt(t *testing.T) {
	e2eKey := strings.Repeat("ab", 32)
	rootKey, err := ParseRootKey(e2eKey)
	if err != nil {
		t.Fatalf("ParseRootKey: %v", err)
	}
	keys, err := DeriveKeys(rootKey)
	if err != nil {
		t.Fatalf("DeriveKeys: %v", err)
	}

	slot0Meta := Slot0Payload{
		SchemaVersion: 1,
		UpdatedAt:     9999999999999,
		Slots: map[string]SlotMetaEntry{
			// Slot 1 metadata was renamed recently, but its data is older than slot 2.
			"1": {Slot: 1, Name: "Account 1", Type: "cookies", CreatedAt: 1000, UpdatedAt: 9000000000000},
			// Slot 2 metadata was never updated after creation, but its data is newer.
			"2": {Slot: 2, Name: "Account 2", Type: "cookies", CreatedAt: 2000, UpdatedAt: 2000},
			// Slot 3 is only in slot 0 metadata (missing from server list).
			"3": {Slot: 3, Name: "Account 3", Type: "cookies", CreatedAt: 3000, UpdatedAt: 8888888888888},
		},
	}

	slot1Time := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	slot2Time := time.Date(2026, 12, 5, 10, 0, 0, 500000000, time.UTC)

	var noSlot0 bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req SyncRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Action {
		case "list":
			_ = json.NewEncoder(w).Encode(SyncResponse{
				OK:       true,
				Action:   "list",
				ClientID: keys.ClientID,
				Slots: []ListSlotEntry{
					{Slot: 0, Version: 1, UpdatedAt: "2026-12-05T12:00:00Z", SizeBytes: 128},
					{Slot: 1, Version: 3, UpdatedAt: slot1Time.Format(time.RFC3339), SizeBytes: 512},
					{Slot: 2, Version: 7, UpdatedAt: slot2Time.Format(time.RFC3339Nano), SizeBytes: 1024},
				},
			})
		case "get":
			if req.Slot == nil || *req.Slot != 0 {
				http.Error(w, "unexpected slot", http.StatusBadRequest)
				return
			}
			if noSlot0 {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(SyncResponse{
					OK:    false,
					Error: "no_data",
				})
				return
			}
			plain, _ := json.Marshal(slot0Meta)
			enc, err := EncryptSlot(keys.EncKey, keys.ClientID, 0, 1, plain)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			slot0 := uint32(0)
			_ = json.NewEncoder(w).Encode(SyncResponse{
				OK:        true,
				Action:    "get",
				ClientID:  keys.ClientID,
				Slot:      &slot0,
				Version:   1,
				Encrypted: enc,
			})
		}
	}))
	defer srv.Close()

	client, err := NewClient(Config{
		ServerURL: srv.URL,
		E2EKey:    e2eKey,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	t.Run("with slot0 metadata", func(t *testing.T) {
		noSlot0 = false
		slots, err := client.ListSlots(context.Background(), true)
		if err != nil {
			t.Fatalf("ListSlots: %v", err)
		}
		if len(slots) != 3 {
			t.Fatalf("expected 3 slots, got %d", len(slots))
		}
		if slots[0].Slot != 1 || slots[0].UpdatedAt != slot1Time.UnixMilli() || slots[0].Version != 3 || slots[0].SizeBytes != 512 {
			t.Fatalf("unexpected slot 1 summary: %+v", slots[0])
		}
		if slots[1].Slot != 2 || slots[1].UpdatedAt != slot2Time.UnixMilli() || slots[1].Version != 7 || slots[1].SizeBytes != 1024 {
			t.Fatalf("unexpected slot 2 summary: %+v", slots[1])
		}
		if slots[2].Slot != 3 || slots[2].UpdatedAt != 0 {
			t.Fatalf("expected slot 3 UpdatedAt=0 when missing from server list, got %+v", slots[2])
		}

		resolved, err := client.ResolveSlot(context.Background(), nil, true)
		if err != nil {
			t.Fatalf("ResolveSlot: %v", err)
		}
		if resolved != 2 {
			t.Fatalf("ResolveSlot = %d, want 2 (newer server data)", resolved)
		}
	})

	t.Run("without slot0 metadata", func(t *testing.T) {
		noSlot0 = true
		slots, err := client.ListSlots(context.Background(), true)
		if err != nil {
			t.Fatalf("ListSlots: %v", err)
		}
		if len(slots) != 2 {
			t.Fatalf("expected 2 slots, got %d", len(slots))
		}
		if slots[0].Slot != 1 || slots[0].UpdatedAt != slot1Time.UnixMilli() {
			t.Fatalf("unexpected slot 1 summary: %+v", slots[0])
		}
		if slots[1].Slot != 2 || slots[1].UpdatedAt != slot2Time.UnixMilli() {
			t.Fatalf("unexpected slot 2 summary: %+v", slots[1])
		}
	})
}

func buildBinaryFrame(t *testing.T, meta SyncResponse, rawEncrypted []byte) []byte {
	t.Helper()
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("marshal binary meta: %v", err)
	}
	frame := make([]byte, 8+len(metaBytes)+len(rawEncrypted))
	copy(frame[:4], BinaryFrameMagic)
	binary.BigEndian.PutUint32(frame[4:8], uint32(len(metaBytes)))
	copy(frame[8:8+len(metaBytes)], metaBytes)
	copy(frame[8+len(metaBytes):], rawEncrypted)
	return frame
}

func TestClientShortTTLCacheNoNetworkRequests(t *testing.T) {
	e2eKey := strings.Repeat("cd", 32)
	rootKey, err := ParseRootKey(e2eKey)
	if err != nil {
		t.Fatalf("ParseRootKey: %v", err)
	}
	keys, err := DeriveKeys(rootKey)
	if err != nil {
		t.Fatalf("DeriveKeys: %v", err)
	}

	var requestCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		var req SyncRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Action {
		case "list":
			_ = json.NewEncoder(w).Encode(SyncResponse{
				OK:       true,
				Action:   "list",
				ClientID: keys.ClientID,
				Slots: []ListSlotEntry{
					{Slot: 0, Version: 1, UpdatedAt: "2026-12-05T12:00:00Z", SizeBytes: 64},
					{Slot: 1, Version: 2, UpdatedAt: "2026-12-05T12:00:00Z", SizeBytes: 128},
				},
			})
		case "get":
			slot := *req.Slot
			if slot == 0 {
				plain, _ := json.Marshal(Slot0Payload{
					SchemaVersion: 1,
					Slots: map[string]SlotMetaEntry{
						"1": {Slot: 1, Name: "Default", Type: "cookies"},
					},
				})
				enc, _ := EncryptSlot(keys.EncKey, keys.ClientID, 0, 1, plain)
				_ = json.NewEncoder(w).Encode(SyncResponse{
					OK:        true,
					Action:    "get",
					ClientID:  keys.ClientID,
					Slot:      &slot,
					Version:   1,
					Encrypted: enc,
				})
				return
			}
			plain, _ := json.Marshal(SlotDataPayload{
				SchemaVersion: 1,
				Slot:          1,
				Cookies: map[string][]SerializedCookie{
					"example.com": {{Name: "sid", Value: "v1", Domain: "example.com", Path: "/"}},
				},
			})
			enc, _ := EncryptSlot(keys.EncKey, keys.ClientID, 1, 2, plain)
			_ = json.NewEncoder(w).Encode(SyncResponse{
				OK:        true,
				Action:    "get",
				ClientID:  keys.ClientID,
				Slot:      &slot,
				Version:   2,
				Encrypted: enc,
			})
		}
	}))
	defer srv.Close()

	client, err := NewClient(Config{
		ServerURL: srv.URL,
		E2EKey:    e2eKey,
		CacheTTL:  30 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	slots, err := client.ListSlots(context.Background(), false)
	if err != nil || len(slots) != 1 {
		t.Fatalf("first ListSlots failed: slots=%+v err=%v", slots, err)
	}
	data, ver, err := client.GetSlotData(context.Background(), 1, false)
	if err != nil || ver != 2 || data.Cookies["example.com"][0].Value != "v1" {
		t.Fatalf("first GetSlotData failed: data=%+v ver=%d err=%v", data, ver, err)
	}
	if got := requestCount.Load(); got != 3 {
		t.Fatalf("expected 3 initial requests (get slot 0, list, get slot 1), got %d", got)
	}

	// Subsequent calls within TTL must not send any network requests.
	for i := 0; i < 3; i++ {
		slots2, err := client.ListSlots(context.Background(), false)
		if err != nil || len(slots2) != 1 {
			t.Fatalf("cached ListSlots failed: %v", err)
		}
		data2, ver2, err := client.GetSlotData(context.Background(), 1, false)
		if err != nil || ver2 != 2 || data2.Cookies["example.com"][0].Value != "v1" {
			t.Fatalf("cached GetSlotData failed: %v", err)
		}
	}
	if got := requestCount.Load(); got != 3 {
		t.Fatalf("expected 0 additional requests within TTL, got total %d", got)
	}
}

func TestClientIfNoneMatchVersionAndBinaryMode(t *testing.T) {
	e2eKey := strings.Repeat("ef", 32)
	rootKey, err := ParseRootKey(e2eKey)
	if err != nil {
		t.Fatalf("ParseRootKey: %v", err)
	}
	keys, err := DeriveKeys(rootKey)
	if err != nil {
		t.Fatalf("DeriveKeys: %v", err)
	}

	var slot1Version uint64 = 1
	var sawAcceptBinary atomic.Bool
	var lastIfNoneMatch atomic.Int64
	lastIfNoneMatch.Store(-1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Accept"), BinaryContentType) {
			sawAcceptBinary.Store(true)
		}
		var req SyncRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.IfNoneMatchVersion != nil {
			lastIfNoneMatch.Store(int64(*req.IfNoneMatchVersion))
		} else {
			lastIfNoneMatch.Store(-1)
		}
		slot := *req.Slot
		if slot != 1 {
			http.Error(w, "unexpected slot", http.StatusBadRequest)
			return
		}
		if req.IfNoneMatchVersion != nil && *req.IfNoneMatchVersion == slot1Version {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(SyncResponse{
				OK:          true,
				Action:      "get",
				ClientID:    keys.ClientID,
				Slot:        &slot,
				NotModified: true,
				Version:     slot1Version,
			})
			return
		}

		val := "v1"
		if slot1Version == 2 {
			val = "v2"
		}
		plain, _ := json.Marshal(SlotDataPayload{
			SchemaVersion: 1,
			Slot:          1,
			Cookies: map[string][]SerializedCookie{
				"example.com": {{Name: "sid", Value: val, Domain: "example.com", Path: "/"}},
			},
		})
		rawEnc, err := EncryptSlotRaw(keys.EncKey, keys.ClientID, 1, slot1Version, plain)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		frame := buildBinaryFrame(t, SyncResponse{
			OK:       true,
			Action:   "get",
			ClientID: keys.ClientID,
			Slot:     &slot,
			Version:  slot1Version,
		}, rawEnc)
		w.Header().Set("Content-Type", BinaryContentType)
		_, _ = w.Write(frame)
	}))
	defer srv.Close()

	client, err := NewClient(Config{
		ServerURL: srv.URL,
		E2EKey:    e2eKey,
		CacheTTL:  20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	// 1. Initial fetch: no if_none_match_version, server responds in binary mode.
	data, ver, err := client.GetSlotData(context.Background(), 1, false)
	if err != nil {
		t.Fatalf("initial GetSlotData: %v", err)
	}
	if !sawAcceptBinary.Load() {
		t.Fatalf("expected Accept header to include %s", BinaryContentType)
	}
	if lastIfNoneMatch.Load() != -1 {
		t.Fatalf("expected no if_none_match_version on initial fetch, got %d", lastIfNoneMatch.Load())
	}
	if ver != 1 || data.Cookies["example.com"][0].Value != "v1" {
		t.Fatalf("unexpected initial payload: ver=%d data=%+v", ver, data)
	}

	// 2. Refresh (or after TTL expiry): sends if_none_match_version=1, receives not_modified=true.
	time.Sleep(25 * time.Millisecond)
	data2, ver2, err := client.GetSlotData(context.Background(), 1, false)
	if err != nil {
		t.Fatalf("not_modified GetSlotData: %v", err)
	}
	if lastIfNoneMatch.Load() != 1 {
		t.Fatalf("expected if_none_match_version=1, got %d", lastIfNoneMatch.Load())
	}
	if ver2 != 1 || data2.Cookies["example.com"][0].Value != "v1" {
		t.Fatalf("unexpected cached payload after not_modified: ver=%d data=%+v", ver2, data2)
	}

	// 3. Server updates to version 2: sends if_none_match_version=1, receives binary v2.
	slot1Version = 2
	data3, ver3, err := client.GetSlotData(context.Background(), 1, true)
	if err != nil {
		t.Fatalf("updated GetSlotData: %v", err)
	}
	if lastIfNoneMatch.Load() != 1 {
		t.Fatalf("expected if_none_match_version=1 before update, got %d", lastIfNoneMatch.Load())
	}
	if ver3 != 2 || data3.Cookies["example.com"][0].Value != "v2" {
		t.Fatalf("expected version 2 payload 'v2', got ver=%d data=%+v", ver3, data3)
	}
}
