package cloudcookie

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func gzipCompressForTest(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestDecryptSlotGzipCompressed(t *testing.T) {
	rootKey, err := ParseRootKey("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	if err != nil {
		t.Fatalf("ParseRootKey: %v", err)
	}
	keys, err := DeriveKeys(rootKey)
	if err != nil {
		t.Fatalf("DeriveKeys: %v", err)
	}

	wantJSON := `{"cookies":{"example.com":[{"name":"session","value":"` + strings.Repeat("abc123", 100) + `"}]}}`
	compressed := gzipCompressForTest(t, []byte(wantJSON))

	// Base64 JSON mode
	encB64, err := EncryptSlot(keys.EncKey, keys.ClientID, 1, 3, compressed)
	if err != nil {
		t.Fatalf("EncryptSlot: %v", err)
	}
	got, err := DecryptSlot(keys.EncKey, keys.ClientID, 1, 3, encB64)
	if err != nil {
		t.Fatalf("DecryptSlot gzip failed: %v", err)
	}
	if string(got) != wantJSON {
		t.Fatalf("decompressed mismatch: got %q, want %q", string(got), wantJSON)
	}

	// Raw binary mode
	encRaw, err := EncryptSlotRaw(keys.EncKey, keys.ClientID, 2, 5, compressed)
	if err != nil {
		t.Fatalf("EncryptSlotRaw: %v", err)
	}
	gotRaw, err := DecryptSlotRaw(keys.EncKey, keys.ClientID, 2, 5, encRaw)
	if err != nil {
		t.Fatalf("DecryptSlotRaw gzip failed: %v", err)
	}
	if string(gotRaw) != wantJSON {
		t.Fatalf("decompressed raw mismatch: got %q, want %q", string(gotRaw), wantJSON)
	}

	// Uncompressed backwards compatibility
	uncompressedEnc, err := EncryptSlot(keys.EncKey, keys.ClientID, 1, 4, []byte(wantJSON))
	if err != nil {
		t.Fatalf("EncryptSlot uncompressed: %v", err)
	}
	gotPlain, err := DecryptSlot(keys.EncKey, keys.ClientID, 1, 4, uncompressedEnc)
	if err != nil {
		t.Fatalf("DecryptSlot uncompressed failed: %v", err)
	}
	if string(gotPlain) != wantJSON {
		t.Fatalf("uncompressed mismatch: got %q, want %q", string(gotPlain), wantJSON)
	}
}

func TestDecompressIfNeededEnforcesLimitAndRejectsCorruptGzip(t *testing.T) {
	raw := []byte(`{"data":"` + strings.Repeat("x", 2048) + `"}`)
	compressed := gzipCompressForTest(t, raw)

	if _, err := decompressIfNeeded(compressed, 512); err == nil {
		t.Fatalf("expected error when decompressed payload exceeds limit")
	}

	got, err := decompressIfNeeded(compressed, 4096)
	if err != nil {
		t.Fatalf("decompressIfNeeded within limit failed: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("round-trip mismatch")
	}

	// Corrupted gzip stream starting with gzip magic header
	if _, err := decompressIfNeeded([]byte{0x1f, 0x8b, 0x08, 0x00, 0x01, 0x02}, 4096); err == nil {
		t.Fatalf("expected error for corrupted gzip stream")
	}
}

func TestClientReadsGzipCompressedSlots(t *testing.T) {
	e2eKey := strings.Repeat("cd", 32)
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
		UpdatedAt:     1795692095000,
		Slots: map[string]SlotMetaEntry{
			"1": {Slot: 1, Name: strings.Repeat("Chrome-", 80), Type: "cookies", CreatedAt: 1000, UpdatedAt: 2000},
		},
	}
	slot1Data := SlotDataPayload{
		SchemaVersion: 1,
		Slot:          1,
		InstanceName:  "Chrome",
		UpdatedAt:     1795692095000,
		CookieCount:   1,
		DomainCount:   1,
		Cookies: map[string][]SerializedCookie{
			"example.com": {
				{
					Name:   "sid",
					Value:  strings.Repeat("v", 600),
					Domain: ".example.com",
					Path:   "/",
				},
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req SyncRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Action != "get" || req.Slot == nil {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}

		slot := *req.Slot
		if slot == 0 {
			plain, _ := json.Marshal(slot0Meta)
			gzPlain := gzipCompressForTest(t, plain)
			enc, err := EncryptSlot(keys.EncKey, keys.ClientID, 0, 1, gzPlain)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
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

		plain, _ := json.Marshal(slot1Data)
		gzPlain := gzipCompressForTest(t, plain)
		rawEnc, err := EncryptSlotRaw(keys.EncKey, keys.ClientID, 1, 2, gzPlain)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		metaBytes, _ := json.Marshal(SyncResponse{
			OK:       true,
			Action:   "get",
			ClientID: keys.ClientID,
			Slot:     &slot,
			Version:  2,
		})
		var frame bytes.Buffer
		frame.WriteString(BinaryFrameMagic)
		_ = binary.Write(&frame, binary.BigEndian, uint32(len(metaBytes)))
		frame.Write(metaBytes)
		frame.Write(rawEnc)
		w.Header().Set("Content-Type", BinaryContentType)
		_, _ = w.Write(frame.Bytes())
	}))
	defer srv.Close()

	client, err := NewClient(Config{
		ServerURL: srv.URL,
		E2EKey:    e2eKey,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	meta, err := client.GetMeta(context.Background(), true)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if meta.Slots["1"].Name != slot0Meta.Slots["1"].Name {
		t.Fatalf("slot 0 name mismatch")
	}

	data, ver, err := client.GetSlotData(context.Background(), 1, true)
	if err != nil {
		t.Fatalf("GetSlotData: %v", err)
	}
	if ver != 2 {
		t.Fatalf("GetSlotData version = %d, want 2", ver)
	}
	if gotVal := data.Cookies["example.com"][0].Value; gotVal != slot1Data.Cookies["example.com"][0].Value {
		t.Fatalf("cookie value mismatch: got len %d, want len %d", len(gotVal), len(slot1Data.Cookies["example.com"][0].Value))
	}
}
