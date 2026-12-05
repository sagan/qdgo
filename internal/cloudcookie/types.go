package cloudcookie

const (
	BinaryContentType = "application/vnd.cloudcookie.v1+bin"
	BinaryFrameMagic  = "CC01"
)

type SyncRequest struct {
	Action             string  `json:"action"`
	ClientID           string  `json:"client_id"`
	Slot               *uint32 `json:"slot,omitempty"`
	ExpectedVersion    *uint64 `json:"expected_version,omitempty"`
	IfNoneMatchVersion *uint64 `json:"if_none_match_version,omitempty"`
	Timestamp          int64   `json:"timestamp"`
	Nonce              string  `json:"nonce"`
	Encrypted          string  `json:"encrypted,omitempty"`
	Signature          string  `json:"signature"`
}

type ListSlotEntry struct {
	Slot      uint32 `json:"slot"`
	Version   uint64 `json:"version"`
	UpdatedAt string `json:"updated_at"`
	SizeBytes uint64 `json:"size_bytes"`
}

type SyncResponse struct {
	OK             bool            `json:"ok"`
	Action         string          `json:"action,omitempty"`
	ClientID       string          `json:"client_id,omitempty"`
	Slot           *uint32         `json:"slot,omitempty"`
	Encrypted      string          `json:"encrypted,omitempty"`
	EncryptedRaw   []byte          `json:"-"`
	NotModified    bool            `json:"not_modified,omitempty"`
	UpdatedAt      string          `json:"updated_at,omitempty"`
	Version        uint64          `json:"version,omitempty"`
	Slots          []ListSlotEntry `json:"slots,omitempty"`
	Error          string          `json:"error,omitempty"`
	Message        string          `json:"message,omitempty"`
	ServerTime     *int64          `json:"server_time,omitempty"`
	CurrentVersion *uint64         `json:"current_version,omitempty"`
}

type SlotMetaEntry struct {
	Slot      uint32 `json:"slot"`
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
	Deleted   bool   `json:"deleted,omitempty"`
}

type Slot0Payload struct {
	SchemaVersion       int                      `json:"schema_version"`
	UpdatedAt           int64                    `json:"updated_at"`
	BookmarksSlot       *uint32                  `json:"bookmarks_slot,omitempty"`
	LocalStorageDomains []string                 `json:"local_storage_domains,omitempty"`
	Slots               map[string]SlotMetaEntry `json:"slots"`
}

type SerializedCookie struct {
	Name           string   `json:"name"`
	Value          string   `json:"value"`
	Domain         string   `json:"domain"`
	Path           string   `json:"path"`
	Secure         bool     `json:"secure"`
	HTTPOnly       bool     `json:"httpOnly"`
	SameSite       string   `json:"sameSite,omitempty"`
	ExpirationDate *float64 `json:"expirationDate,omitempty"`
	HostOnly       bool     `json:"hostOnly"`
	Session        bool     `json:"session"`
}

type UserAgentBrand struct {
	Brand   string `json:"brand"`
	Version string `json:"version"`
}

type UserAgentDataMeta struct {
	Brands          []UserAgentBrand `json:"brands,omitempty"`
	Mobile          *bool            `json:"mobile,omitempty"`
	Platform        string           `json:"platform,omitempty"`
	PlatformVersion string           `json:"platform_version,omitempty"`
	Architecture    string           `json:"architecture,omitempty"`
	Bitness         string           `json:"bitness,omitempty"`
	FullVersionList []UserAgentBrand `json:"full_version_list,omitempty"`
}

type BrowserMeta struct {
	UserAgent        string             `json:"user_agent,omitempty"`
	UserAgentData    *UserAgentDataMeta `json:"user_agent_data,omitempty"`
	Platform         string             `json:"platform,omitempty"`
	Language         string             `json:"language,omitempty"`
	Languages        []string           `json:"languages,omitempty"`
	Timezone         string             `json:"timezone,omitempty"`
	ExtensionVersion string             `json:"extension_version,omitempty"`
}

type LocalStorageEntry struct {
	UpdatedAt int64             `json:"updated_at"`
	Data      map[string]string `json:"data"`
}

type SlotDataPayload struct {
	SchemaVersion int                           `json:"schema_version"`
	Slot          uint32                        `json:"slot"`
	InstanceName  string                        `json:"instance_name"`
	UpdatedAt     int64                         `json:"updated_at"`
	CookieCount   int                           `json:"cookie_count"`
	DomainCount   int                           `json:"domain_count"`
	Meta          *BrowserMeta                  `json:"meta,omitempty"`
	Cookies       map[string][]SerializedCookie `json:"cookies"`
	LocalStorage  map[string]LocalStorageEntry  `json:"local_storage,omitempty"`
}

type ServerError struct {
	StatusCode int
	Code       string
	Message    string
	ServerTime *int64
}

func (e *ServerError) Error() string {
	if e.Message != "" {
		return e.Code + ": " + e.Message
	}
	if e.Code != "" {
		return e.Code
	}
	return "cloudcookie server error"
}
