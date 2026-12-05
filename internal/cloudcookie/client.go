package cloudcookie

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const maxBinaryMetaLen = 1024 * 1024 // 1 MiB safety cap for binary frame metadata JSON

type Config struct {
	ServerURL   string
	E2EKey      string
	DefaultSlot uint32
	CacheTTL    time.Duration
	HTTPClient  *http.Client
}

type SlotSummary struct {
	Slot        uint32       `json:"slot"`
	Name        string       `json:"name"`
	CreatedAt   int64        `json:"created_at,omitempty"`
	UpdatedAt   int64        `json:"updated_at,omitempty"`
	Version     uint64       `json:"version,omitempty"`
	SizeBytes   uint64       `json:"size_bytes,omitempty"`
	CookieCount *int         `json:"cookie_count,omitempty"`
	DomainCount *int         `json:"domain_count,omitempty"`
	Meta        *BrowserMeta `json:"meta,omitempty"`
}

type cachedMeta struct {
	payload   *Slot0Payload
	version   uint64
	fetchedAt time.Time
}

type cachedSlotData struct {
	payload   *SlotDataPayload
	version   uint64
	fetchedAt time.Time
}

type cachedListSlots struct {
	slots     []SlotSummary
	fetchedAt time.Time
}

type Client struct {
	serverURL   string
	keys        Keys
	defaultSlot uint32
	cacheTTL    time.Duration
	httpClient  *http.Client
	clockOffset atomic.Int64

	mu        sync.RWMutex
	metaCache *cachedMeta
	listCache *cachedListSlots
	slotCache map[uint32]cachedSlotData
}

func NewClient(cfg Config) (*Client, error) {
	serverURL := strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/")
	if serverURL == "" {
		return nil, errors.New("server_url is required")
	}
	if !strings.HasPrefix(serverURL, "http://") && !strings.HasPrefix(serverURL, "https://") {
		return nil, fmt.Errorf("server_url must start with http:// or https://, got %q", serverURL)
	}

	rootKey, err := ParseRootKey(cfg.E2EKey)
	if err != nil {
		return nil, err
	}
	keys, err := DeriveKeys(rootKey)
	if err != nil {
		return nil, err
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}

	cacheTTL := cfg.CacheTTL
	if cacheTTL < 0 {
		cacheTTL = 0
	}

	return &Client{
		serverURL:   serverURL,
		keys:        keys,
		defaultSlot: cfg.DefaultSlot,
		cacheTTL:    cacheTTL,
		httpClient:  httpClient,
		slotCache:   make(map[uint32]cachedSlotData),
	}, nil
}

func (c *Client) ClientID() string {
	return c.keys.ClientID
}

func (c *Client) doSync(ctx context.Context, action string, slot *uint32, ifNoneMatchVersion *uint64) (*SyncResponse, error) {
	resp, err := c.doSyncOnce(ctx, action, slot, ifNoneMatchVersion)
	if err != nil {
		var srvErr *ServerError
		if errors.As(err, &srvErr) && srvErr.Code == "timestamp_expired" && srvErr.ServerTime != nil {
			offset := *srvErr.ServerTime - time.Now().Unix()
			c.clockOffset.Store(offset)
			return c.doSyncOnce(ctx, action, slot, ifNoneMatchVersion)
		}
		return nil, err
	}
	return resp, nil
}

func (c *Client) doSyncOnce(ctx context.Context, action string, slot *uint32, ifNoneMatchVersion *uint64) (*SyncResponse, error) {
	nonce, err := GenerateNonce()
	if err != nil {
		return nil, err
	}
	ts := time.Now().Unix() + c.clockOffset.Load()

	slotOrAll := "-"
	if slot != nil {
		slotOrAll = strconv.FormatUint(uint64(*slot), 10)
	}
	sig := SignRequest(c.keys.PrivateKey, action, c.keys.ClientID, slotOrAll, "-", ts, nonce, emptySHA256Hex)

	reqBody := SyncRequest{
		Action:             action,
		ClientID:           c.keys.ClientID,
		Slot:               slot,
		IfNoneMatchVersion: ifNoneMatchVersion,
		Timestamp:          ts,
		Nonce:              nonce,
		Signature:          sig,
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.serverURL+"/", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", BinaryContentType+", application/json;q=0.9")

	httpResp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("http post %s/: %w", c.serverURL, err)
	}
	defer httpResp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(httpResp.Body, 32*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	var syncResp SyncResponse
	if isBinarySyncResponse(httpResp.Header.Get("Content-Type")) {
		syncResp, err = parseBinarySyncResponse(respBytes)
		if err != nil {
			return nil, fmt.Errorf("invalid binary response (status %d): %w", httpResp.StatusCode, err)
		}
	} else {
		if err := json.Unmarshal(respBytes, &syncResp); err != nil {
			return nil, fmt.Errorf("invalid json response (status %d): %w", httpResp.StatusCode, err)
		}
	}

	if httpResp.StatusCode != http.StatusOK || !syncResp.OK {
		return nil, &ServerError{
			StatusCode: httpResp.StatusCode,
			Code:       syncResp.Error,
			Message:    syncResp.Message,
			ServerTime: syncResp.ServerTime,
		}
	}

	if syncResp.ClientID != c.keys.ClientID {
		return nil, fmt.Errorf("response client_id mismatch")
	}
	if syncResp.Action != action {
		return nil, fmt.Errorf("response action mismatch")
	}
	if slot != nil && (syncResp.Slot == nil || *syncResp.Slot != *slot) {
		return nil, fmt.Errorf("response slot mismatch")
	}

	return &syncResp, nil
}

func isBinarySyncResponse(contentType string) bool {
	if strings.TrimSpace(contentType) == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, BinaryContentType)
}

func parseBinarySyncResponse(respBytes []byte) (SyncResponse, error) {
	var syncResp SyncResponse
	if len(respBytes) < 8 {
		return syncResp, errors.New("binary frame shorter than 8-byte header")
	}
	if string(respBytes[:4]) != BinaryFrameMagic {
		return syncResp, fmt.Errorf("unexpected binary frame magic %q", string(respBytes[:4]))
	}
	metaLen := binary.BigEndian.Uint32(respBytes[4:8])
	if metaLen > maxBinaryMetaLen {
		return syncResp, fmt.Errorf("binary frame meta_len %d exceeds limit %d", metaLen, maxBinaryMetaLen)
	}
	totalHeader := 8 + int(metaLen)
	if totalHeader > len(respBytes) {
		return syncResp, fmt.Errorf("binary frame meta_len %d exceeds body length %d", metaLen, len(respBytes))
	}
	if err := json.Unmarshal(respBytes[8:totalHeader], &syncResp); err != nil {
		return syncResp, fmt.Errorf("unmarshal binary frame meta: %w", err)
	}
	if syncResp.Encrypted != "" {
		return syncResp, errors.New("binary frame meta must not contain encrypted field")
	}
	encryptedRaw := respBytes[totalHeader:]
	if len(encryptedRaw) < minEncryptedLen {
		return syncResp, errors.New("binary frame encrypted payload shorter than nonce + tag")
	}
	syncResp.EncryptedRaw = encryptedRaw
	return syncResp, nil
}

func decryptSyncPayload(encKey [32]byte, clientID string, slot uint32, resp *SyncResponse) ([]byte, error) {
	if len(resp.EncryptedRaw) > 0 {
		return DecryptSlotRaw(encKey, clientID, slot, resp.Version, resp.EncryptedRaw)
	}
	return DecryptSlot(encKey, clientID, slot, resp.Version, resp.Encrypted)
}

func (c *Client) ListServerSlots(ctx context.Context) ([]ListSlotEntry, error) {
	resp, err := c.doSync(ctx, "list", nil, nil)
	if err != nil {
		return nil, err
	}
	return resp.Slots, nil
}

func (c *Client) GetMeta(ctx context.Context, refresh bool) (*Slot0Payload, error) {
	var (
		haveCached    bool
		cachedVer     uint64
		cachedPayload *Slot0Payload
	)
	c.mu.RLock()
	if c.metaCache != nil {
		if !refresh && c.cacheTTL > 0 && time.Since(c.metaCache.fetchedAt) < c.cacheTTL {
			p := c.metaCache.payload
			c.mu.RUnlock()
			return p, nil
		}
		haveCached = true
		cachedVer = c.metaCache.version
		cachedPayload = c.metaCache.payload
	}
	c.mu.RUnlock()

	var ifNoneMatch *uint64
	if haveCached {
		ifNoneMatch = &cachedVer
	}

	slot0 := uint32(0)
	resp, err := c.doSync(ctx, "get", &slot0, ifNoneMatch)
	if err != nil {
		var srvErr *ServerError
		if errors.As(err, &srvErr) && srvErr.Code == "no_data" {
			c.mu.Lock()
			c.metaCache = nil
			c.mu.Unlock()
			return nil, nil
		}
		return nil, err
	}

	if resp.NotModified {
		if !haveCached {
			return nil, errors.New("server returned not_modified without cached slot 0 metadata")
		}
		c.mu.Lock()
		if c.metaCache != nil && c.metaCache.version == cachedVer {
			c.metaCache.fetchedAt = time.Now()
		}
		c.mu.Unlock()
		return cachedPayload, nil
	}

	plain, err := decryptSyncPayload(c.keys.EncKey, c.keys.ClientID, 0, resp)
	if err != nil {
		return nil, fmt.Errorf("decrypt slot 0: %w", err)
	}

	var meta Slot0Payload
	if err := json.Unmarshal(plain, &meta); err != nil {
		return nil, fmt.Errorf("parse slot 0 json: %w", err)
	}

	c.mu.Lock()
	c.metaCache = &cachedMeta{payload: &meta, version: resp.Version, fetchedAt: time.Now()}
	c.mu.Unlock()
	return &meta, nil
}

func (c *Client) GetSlotData(ctx context.Context, slot uint32, refresh bool) (*SlotDataPayload, uint64, error) {
	if slot == 0 {
		return nil, 0, errors.New("slot 0 is metadata, not cookie data; specify slot >= 1")
	}

	c.mu.RLock()
	cached, haveCached := c.slotCache[slot]
	if !refresh && c.cacheTTL > 0 && haveCached && time.Since(cached.fetchedAt) < c.cacheTTL {
		c.mu.RUnlock()
		return cached.payload, cached.version, nil
	}
	c.mu.RUnlock()

	var ifNoneMatch *uint64
	if haveCached {
		v := cached.version
		ifNoneMatch = &v
	}

	resp, err := c.doSync(ctx, "get", &slot, ifNoneMatch)
	if err != nil {
		var srvErr *ServerError
		if errors.As(err, &srvErr) && srvErr.Code == "no_data" {
			c.mu.Lock()
			delete(c.slotCache, slot)
			c.mu.Unlock()
		}
		return nil, 0, err
	}

	if resp.NotModified {
		if !haveCached {
			return nil, 0, fmt.Errorf("server returned not_modified without cached slot %d data", slot)
		}
		c.mu.Lock()
		if cur, ok := c.slotCache[slot]; ok && cur.version == cached.version {
			cur.fetchedAt = time.Now()
			c.slotCache[slot] = cur
		}
		c.mu.Unlock()
		return cached.payload, cached.version, nil
	}

	plain, err := decryptSyncPayload(c.keys.EncKey, c.keys.ClientID, slot, resp)
	if err != nil {
		return nil, 0, fmt.Errorf("decrypt slot %d: %w", slot, err)
	}

	var data SlotDataPayload
	if err := json.Unmarshal(plain, &data); err != nil {
		return nil, 0, fmt.Errorf("parse slot %d json: %w", slot, err)
	}

	c.mu.Lock()
	c.slotCache[slot] = cachedSlotData{
		payload:   &data,
		version:   resp.Version,
		fetchedAt: time.Now(),
	}
	c.mu.Unlock()
	return &data, resp.Version, nil
}

func (c *Client) ListSlots(ctx context.Context, refresh bool) ([]SlotSummary, error) {
	if !refresh && c.cacheTTL > 0 {
		c.mu.RLock()
		if c.listCache != nil && time.Since(c.listCache.fetchedAt) < c.cacheTTL {
			slots := append([]SlotSummary(nil), c.listCache.slots...)
			c.mu.RUnlock()
			return slots, nil
		}
		c.mu.RUnlock()
	}

	meta, err := c.GetMeta(ctx, refresh)
	if err != nil {
		return nil, err
	}

	serverSlots, listErr := c.ListServerSlots(ctx)
	serverMap := make(map[uint32]ListSlotEntry, len(serverSlots))
	if listErr == nil {
		for _, s := range serverSlots {
			serverMap[s.Slot] = s
		}
	}

	var result []SlotSummary
	if meta != nil {
		for _, entry := range meta.Slots {
			if entry.Deleted || entry.Slot == 0 {
				continue
			}
			if entry.Type == "bookmarks" || (meta.BookmarksSlot != nil && entry.Slot == *meta.BookmarksSlot) {
				continue
			}
			summary := SlotSummary{
				Slot:      entry.Slot,
				Name:      entry.Name,
				CreatedAt: entry.CreatedAt,
			}
			if srv, ok := serverMap[entry.Slot]; ok {
				summary.Version = srv.Version
				summary.SizeBytes = srv.SizeBytes
				summary.UpdatedAt = parseServerUpdatedAt(srv.UpdatedAt)
			}
			result = append(result, summary)
		}
	} else if listErr == nil {
		for _, srv := range serverSlots {
			if srv.Slot == 0 {
				continue
			}
			result = append(result, SlotSummary{
				Slot:      srv.Slot,
				Name:      fmt.Sprintf("Slot %d", srv.Slot),
				UpdatedAt: parseServerUpdatedAt(srv.UpdatedAt),
				Version:   srv.Version,
				SizeBytes: srv.SizeBytes,
			})
		}
	} else {
		return nil, listErr
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Slot < result[j].Slot
	})
	if c.cacheTTL > 0 {
		c.mu.Lock()
		c.listCache = &cachedListSlots{
			slots:     append([]SlotSummary(nil), result...),
			fetchedAt: time.Now(),
		}
		c.mu.Unlock()
	}
	return result, nil
}

func (c *Client) ResolveSlot(ctx context.Context, requestedSlot *uint32, refresh bool) (uint32, error) {
	if requestedSlot != nil && *requestedSlot > 0 {
		return *requestedSlot, nil
	}
	if requestedSlot != nil && *requestedSlot == 0 {
		return 0, errors.New("slot must be >= 1")
	}
	if c.defaultSlot > 0 {
		return c.defaultSlot, nil
	}

	slots, err := c.ListSlots(ctx, refresh)
	if err != nil {
		return 0, fmt.Errorf("auto-discover slot: %w", err)
	}
	if len(slots) == 0 {
		return 0, errors.New("no active cookie slots found in CloudCookie")
	}

	best := slots[0]
	for _, s := range slots[1:] {
		if s.UpdatedAt > best.UpdatedAt || (s.UpdatedAt == best.UpdatedAt && s.Slot > best.Slot) {
			best = s
		}
	}
	return best.Slot, nil
}

func parseServerUpdatedAt(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		if ms := t.UnixMilli(); ms > 0 {
			return ms
		}
		return 0
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05.999999999"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			if ms := t.UnixMilli(); ms > 0 {
				return ms
			}
			return 0
		}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		if n < 1e11 {
			return n * 1000
		}
		return n
	}
	return 0
}
