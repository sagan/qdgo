package store

import (
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sagan/qdgo/internal/cronx"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var (
	ErrNotFound          = errors.New("record not found")
	ErrConflict          = errors.New("record was modified by another client")
	ErrDuplicateName     = errors.New("template name already exists")
	ErrProfileInUse      = errors.New("profile is in use by tasks")
	ErrCookieSourceInUse = errors.New("cookie source is in use by profiles")
	ErrEnvInUse          = errors.New("env is in use by profiles")
	ErrAssertionInUse    = errors.New("assertion is in use by tasks")
	ErrTemplateInUse     = errors.New("template is in use by tasks")
)

type Store struct {
	db *sql.DB
}

type Profile struct {
	ID                    int64             `json:"id"`
	Name                  string            `json:"name"`
	Description           string            `json:"description"`
	TLSProfile            string            `json:"tls_profile"`
	UserAgent             string            `json:"user_agent"`
	AcceptLanguage        string            `json:"accept_language"`
	DefaultCookieSourceID *int64            `json:"cookie_source_id"`
	EnvID                 *int64            `json:"env_id"`
	ProxyURL              string            `json:"proxy_url"`
	CustomHeaders         map[string]string `json:"custom_headers"`
	TaskCount             int               `json:"task_count"`
	CreatedAt             time.Time         `json:"created_at"`
	UpdatedAt             time.Time         `json:"updated_at"`
}

type CookieSource struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	Type         string    `json:"type"` // "cloudcookie" | "cookie_store"
	ServerURL    string    `json:"server_url"`
	E2EKey       string    `json:"e2e_key"`
	ClientID     string    `json:"client_id,omitempty"`
	Slot         int32     `json:"slot"` // -1 = all slots (rotate on failure), 0 = newest cookies for URL each run
	ProfileCount int       `json:"profile_count"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type CookieStoreEntry struct {
	ID             int64     `json:"id"`
	CookieSourceID int64     `json:"cookie_source_id"`
	Domain         string    `json:"domain"`
	Path           string    `json:"path"`
	Name           string    `json:"name"`
	Value          string    `json:"value"`
	Secure         bool      `json:"secure"`
	HTTPOnly       bool      `json:"http_only"`
	HostOnly       bool      `json:"host_only"`
	ExpiresAt      int64     `json:"expires_at"` // 0 = session / never expires
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type Env struct {
	ID           int64             `json:"id"`
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	Vars         map[string]string `json:"vars"`
	ProfileCount int               `json:"profile_count"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
}

type Assertion struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	StatusCodes  string    `json:"status_codes"`
	BodyRegex    string    `json:"body_regex"`
	BodyNotRegex string    `json:"body_not_regex"`
	HeaderRegex  string    `json:"header_regex"`
	TaskCount    int       `json:"task_count"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Template struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Type        string    `json:"type"` // "js" | "url"
	Script      string    `json:"script"`
	Note        string    `json:"note"`
	FullRuntime bool      `json:"full_runtime"`
	TaskCount   int       `json:"task_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Task struct {
	ID                 int64             `json:"id"`
	Name               string            `json:"name"`
	Note               string            `json:"note"`
	Tags               []string          `json:"tags"`
	TaskType           string            `json:"task_type"` // "url" | "js"
	TemplateID         *int64            `json:"template_id"`
	ProfileID          int64             `json:"profile_id"`
	AssertionID        *int64            `json:"assertion_id"`
	URL                string            `json:"url"`
	Method             string            `json:"method"`
	Headers            map[string]string `json:"headers"`
	Body               string            `json:"body"`
	Script             string            `json:"script"`
	Env                string            `json:"env"`
	CronExpr           string            `json:"cron_expr"`
	TimeoutSeconds     int               `json:"timeout_seconds"`
	FollowRedirects    bool              `json:"follow_redirects"`
	MaxRetries         int               `json:"max_retries"` // -1 = unlimited until next cron, 0 = disabled
	SuccessStatusCodes string            `json:"success_status_codes"`
	SuccessKeyword     string            `json:"success_keyword"`
	FailureKeyword     string            `json:"failure_keyword"`
	NotifyPolicy       string            `json:"notify_policy"` // "inherit" | "always" | "on_failure" | "never"
	Enabled            bool              `json:"enabled"`
	DebugMode          bool              `json:"debug_mode"`
	CacheCookie        bool              `json:"cache_cookie"`
	HasCachedCookie    bool              `json:"has_cached_cookie"`
	CachedCookieStale  bool              `json:"cached_cookie_stale"`
	RealBrowser        bool              `json:"real_browser"`
	FullRuntime        bool              `json:"full_runtime"`
	LastRunAt          *time.Time        `json:"last_run_at"`
	LastSuccessAt      *time.Time        `json:"last_success_at"`
	NextRunAt          *time.Time        `json:"next_run_at,omitempty"`
	LastStatus         string            `json:"last_status"`
	LastHTTPStatus     int               `json:"last_http_status"`
	LastMessage        string            `json:"last_message"`
	CreatedAt          time.Time         `json:"created_at"`
	UpdatedAt          time.Time         `json:"updated_at"`
}

type TaskLog struct {
	ID              int64     `json:"id"`
	TaskID          int64     `json:"task_id"`
	TaskName        string    `json:"task_name"`
	ProfileName     string    `json:"profile_name"`
	Status          string    `json:"status"` // "success" | "failed"
	HTTPStatus      int       `json:"http_status"`
	DurationMs      int64     `json:"duration_ms"`
	CookiesUsed     int       `json:"cookies_used"`
	Message         string    `json:"message"`
	ResponseSnippet string    `json:"response_snippet"`
	DebugLog        string    `json:"debug_log,omitempty"`
	HasDebugLog     bool      `json:"has_debug_log"`
	Screenshot      string    `json:"screenshot,omitempty"`
	HasScreenshot   bool      `json:"has_screenshot"`
	TriggeredBy     string    `json:"triggered_by"` // "cron" | "manual" | "mcp"
	CreatedAt       time.Time `json:"created_at"`
}

const (
	DefaultLogRetentionDays          = 31
	DefaultMaxConcurrentTasks        = 20
	DefaultMaxConcurrentBrowserTasks = 2
	DefaultMaxConcurrentBunTasks     = 3
)

type Settings struct {
	TelegramBotToken          string `json:"telegram_bot_token"`
	TelegramChatID            string `json:"telegram_chat_id"`
	TelegramNotifyMode        string `json:"telegram_notify_mode"` // "on_failure" | "always" | "never"
	BrowserCDPURL             string `json:"browser_cdp_url"`
	BunPath                   string `json:"bun_path"`
	DetectedBunPath           string `json:"detected_bun_path"`
	LogRetentionDays          int    `json:"log_retention_days"`           // >0: days to keep; 0 or -1: keep permanently
	MaxConcurrentTasks        int    `json:"max_concurrent_tasks"`         // >=1: max concurrent tasks in global queue
	MaxConcurrentBrowserTasks int    `json:"max_concurrent_browser_tasks"` // >=1: max concurrent real_browser tasks
	MaxConcurrentBunTasks     int    `json:"max_concurrent_bun_tasks"`     // >=1: max concurrent full_runtime bun tasks
	SchedulerTimezone         string `json:"scheduler_timezone,omitempty"`
	AIBaseURL                 string `json:"ai_base_url"`
	AIAPIToken                string `json:"ai_api_token"`
	AIModelID                 string `json:"ai_model_id"`
}

type SettingsPatch struct {
	TelegramBotToken          *string `json:"telegram_bot_token"`
	TelegramChatID            *string `json:"telegram_chat_id"`
	TelegramNotifyMode        *string `json:"telegram_notify_mode"`
	BrowserCDPURL             *string `json:"browser_cdp_url"`
	BunPath                   *string `json:"bun_path"`
	LogRetentionDays          *int    `json:"log_retention_days"`
	MaxConcurrentTasks        *int    `json:"max_concurrent_tasks"`
	MaxConcurrentBrowserTasks *int    `json:"max_concurrent_browser_tasks"`
	MaxConcurrentBunTasks     *int    `json:"max_concurrent_bun_tasks"`
	AIBaseURL                 *string `json:"ai_base_url"`
	AIAPIToken                *string `json:"ai_api_token"`
	AIModelID                 *string `json:"ai_model_id"`
}

type SavedFilter struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	QueryString string    `json:"query_string"`
	CreatedAt   time.Time `json:"created_at"`
}

func Open(dbPath string) (*Store, error) {
	dsn := dbPath
	if !strings.Contains(dsn, "?") && dsn != ":memory:" {
		dsn += "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"
	} else if dsn == ":memory:" {
		dsn = "file::memory:?cache=shared&_pragma=foreign_keys(ON)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	var currentVersion int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&currentVersion); err != nil {
		return fmt.Errorf("read pragma user_version: %w", err)
	}

	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}

	type migration struct {
		version int
		name    string
	}
	var list []migration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		prefix, _, ok := strings.Cut(e.Name(), "_")
		if !ok {
			continue
		}
		ver, err := strconv.Atoi(prefix)
		if err != nil || ver <= 0 {
			continue
		}
		list = append(list, migration{version: ver, name: e.Name()})
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].version < list[j].version
	})

	for _, m := range list {
		if m.version <= currentVersion {
			continue
		}
		sqlBytes, err := fs.ReadFile(migrationsFS, "migrations/"+m.name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", m.name, err)
		}

		tx, err := s.db.Begin()
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", m.name, err)
		}
		if _, err := tx.Exec(string(sqlBytes)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("exec migration %s: %w", m.name, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, m.version)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("set user_version %d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %s: %w", m.name, err)
		}
		currentVersion = m.version
	}

	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM profiles`).Scan(&count); err != nil {
		return fmt.Errorf("count profiles: %w", err)
	}
	if count == 0 {
		_, err := s.db.Exec(`
			INSERT INTO profiles (name, description, tls_profile, accept_language)
			VALUES ('Default', 'Default Windows 11 x86_64 en-US Chrome fingerprint', 'latest', 'en-US,en;q=0.9')
		`)
		if err != nil {
			return fmt.Errorf("seed default profile: %w", err)
		}
	}
	return nil
}

// --- Profiles ---

func (s *Store) ListProfiles() ([]Profile, error) {
	rows, err := s.db.Query(`
		SELECT id, name, description, tls_profile, user_agent, accept_language,
		       cookie_source_id, env_id, proxy_url, custom_headers_json,
		       (SELECT COUNT(*) FROM tasks WHERE tasks.profile_id = profiles.id) AS task_count,
		       created_at, updated_at
		FROM profiles ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Profile
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetProfile(id int64) (Profile, error) {
	row := s.db.QueryRow(`
		SELECT id, name, description, tls_profile, user_agent, accept_language,
		       cookie_source_id, env_id, proxy_url, custom_headers_json,
		       (SELECT COUNT(*) FROM tasks WHERE tasks.profile_id = profiles.id) AS task_count,
		       created_at, updated_at
		FROM profiles WHERE id = ?
	`, id)
	p, err := scanProfile(row)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

func (s *Store) CreateProfile(p *Profile) error {
	if strings.TrimSpace(p.Name) == "" {
		return errors.New("profile name is required")
	}
	if p.TLSProfile == "" {
		p.TLSProfile = "latest"
	}
	if p.AcceptLanguage == "" {
		p.AcceptLanguage = "en-US,en;q=0.9"
	}
	headersJSON := marshalHeaders(p.CustomHeaders)
	now := time.Now().UTC()
	res, err := s.db.Exec(`
		INSERT INTO profiles (name, description, tls_profile, user_agent, accept_language, cookie_source_id, env_id, proxy_url, custom_headers_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, strings.TrimSpace(p.Name), p.Description, p.TLSProfile, p.UserAgent, p.AcceptLanguage, p.DefaultCookieSourceID, p.EnvID, p.ProxyURL, headersJSON, now, now)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	*p, err = s.GetProfile(id)
	return err
}

func (s *Store) UpdateProfile(p *Profile) error {
	if strings.TrimSpace(p.Name) == "" {
		return errors.New("profile name is required")
	}
	if p.TLSProfile == "" {
		p.TLSProfile = "latest"
	}
	if p.AcceptLanguage == "" {
		p.AcceptLanguage = "en-US,en;q=0.9"
	}
	headersJSON := marshalHeaders(p.CustomHeaders)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkCAS(tx, "profiles", p.ID, p.UpdatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE profiles
		SET name = ?, description = ?, tls_profile = ?, user_agent = ?, accept_language = ?,
		    cookie_source_id = ?, env_id = ?, proxy_url = ?, custom_headers_json = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(p.Name), p.Description, p.TLSProfile, p.UserAgent, p.AcceptLanguage, p.DefaultCookieSourceID, p.EnvID, p.ProxyURL, headersJSON, time.Now().UTC(), p.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	*p, err = s.GetProfile(p.ID)
	return err
}

func (s *Store) DeleteProfile(id int64) error {
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM profiles`).Scan(&total); err != nil {
		return err
	}
	if total <= 1 {
		return errors.New("cannot delete the last remaining profile")
	}
	var taskCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE profile_id = ?`, id).Scan(&taskCount); err != nil {
		return err
	}
	if taskCount > 0 {
		return fmt.Errorf("%w (%d task(s))", ErrProfileInUse, taskCount)
	}
	res, err := s.db.Exec(`DELETE FROM profiles WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Cookies ---

func (s *Store) ListCookieSources() ([]CookieSource, error) {
	rows, err := s.db.Query(`
		SELECT id, name, description, type, server_url, e2e_key, slot,
		       (SELECT COUNT(*) FROM profiles WHERE profiles.cookie_source_id = cookie_sources.id) AS profile_count,
		       created_at, updated_at
		FROM cookie_sources ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []CookieSource
	for rows.Next() {
		var cs CookieSource
		if err := rows.Scan(&cs.ID, &cs.Name, &cs.Description, &cs.Type, &cs.ServerURL, &cs.E2EKey, &cs.Slot, &cs.ProfileCount, &cs.CreatedAt, &cs.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, cs)
	}
	return out, rows.Err()
}

func (s *Store) GetCookieSource(id int64) (CookieSource, error) {
	var cs CookieSource
	err := s.db.QueryRow(`
		SELECT id, name, description, type, server_url, e2e_key, slot,
		       (SELECT COUNT(*) FROM profiles WHERE profiles.cookie_source_id = cookie_sources.id) AS profile_count,
		       created_at, updated_at
		FROM cookie_sources WHERE id = ?
	`, id).Scan(&cs.ID, &cs.Name, &cs.Description, &cs.Type, &cs.ServerURL, &cs.E2EKey, &cs.Slot, &cs.ProfileCount, &cs.CreatedAt, &cs.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return cs, ErrNotFound
	}
	return cs, err
}

func (s *Store) CreateCookieSource(cs *CookieSource) error {
	if strings.TrimSpace(cs.Name) == "" {
		return errors.New("cookie source name is required")
	}
	if cs.Type == "" {
		cs.Type = "cloudcookie"
	}
	if cs.Slot < -1 {
		return errors.New("slot must be -1, 0, or >= 1")
	}
	now := time.Now().UTC()
	res, err := s.db.Exec(`
		INSERT INTO cookie_sources (name, description, type, server_url, e2e_key, slot, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, strings.TrimSpace(cs.Name), cs.Description, cs.Type, strings.TrimRight(strings.TrimSpace(cs.ServerURL), "/"), strings.TrimSpace(cs.E2EKey), cs.Slot, now, now)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	*cs, err = s.GetCookieSource(id)
	return err
}

func (s *Store) UpdateCookieSource(cs *CookieSource) error {
	if strings.TrimSpace(cs.Name) == "" {
		return errors.New("cookie source name is required")
	}
	if cs.Type == "" {
		cs.Type = "cloudcookie"
	}
	if cs.Slot < -1 {
		return errors.New("slot must be -1, 0, or >= 1")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkCAS(tx, "cookie_sources", cs.ID, cs.UpdatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE cookie_sources
		SET name = ?, description = ?, type = ?, server_url = ?, e2e_key = ?, slot = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(cs.Name), cs.Description, cs.Type, strings.TrimRight(strings.TrimSpace(cs.ServerURL), "/"), strings.TrimSpace(cs.E2EKey), cs.Slot, time.Now().UTC(), cs.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	*cs, err = s.GetCookieSource(cs.ID)
	return err
}

func (s *Store) DeleteCookieSource(id int64) error {
	var profileCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM profiles WHERE cookie_source_id = ?`, id).Scan(&profileCount); err != nil {
		return err
	}
	if profileCount > 0 {
		return fmt.Errorf("%w (%d profile(s))", ErrCookieSourceInUse, profileCount)
	}
	res, err := s.db.Exec(`DELETE FROM cookie_sources WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Cookie Store Entries ---

func (s *Store) ListCookieStoreEntries(cookieSourceID int64) ([]CookieStoreEntry, error) {
	rows, err := s.db.Query(`
		SELECT id, cookie_source_id, domain, path, name, value, secure, http_only, host_only, expires_at, created_at, updated_at
		FROM cookie_store_entries
		WHERE cookie_source_id = ?
		ORDER BY domain ASC, path ASC, name ASC
	`, cookieSourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []CookieStoreEntry
	for rows.Next() {
		var e CookieStoreEntry
		var sec, httpOnly, hostOnly int
		if err := rows.Scan(&e.ID, &e.CookieSourceID, &e.Domain, &e.Path, &e.Name, &e.Value, &sec, &httpOnly, &hostOnly, &e.ExpiresAt, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		e.Secure = sec != 0
		e.HTTPOnly = httpOnly != 0
		e.HostOnly = hostOnly != 0
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) UpsertCookieStoreEntry(e *CookieStoreEntry) error {
	e.Domain = strings.TrimSpace(strings.ToLower(e.Domain))
	e.Name = strings.TrimSpace(e.Name)
	e.Path = strings.TrimSpace(e.Path)
	if e.Path == "" {
		e.Path = "/"
	}
	if e.Domain == "" {
		return errors.New("cookie domain is required")
	}
	if e.Name == "" {
		return errors.New("cookie name is required")
	}
	if _, err := s.GetCookieSource(e.CookieSourceID); err != nil {
		return err
	}
	now := time.Now().UTC()
	if e.ID > 0 {
		res, err := s.db.Exec(`
			UPDATE cookie_store_entries
			SET domain = ?, path = ?, name = ?, value = ?, secure = ?, http_only = ?, host_only = ?, expires_at = ?, updated_at = ?
			WHERE id = ? AND cookie_source_id = ?
		`, e.Domain, e.Path, e.Name, e.Value, boolToInt(e.Secure), boolToInt(e.HTTPOnly), boolToInt(e.HostOnly), e.ExpiresAt, now, e.ID, e.CookieSourceID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	}
	_, err := s.db.Exec(`
		INSERT INTO cookie_store_entries (cookie_source_id, domain, path, name, value, secure, http_only, host_only, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(cookie_source_id, domain, path, name) DO UPDATE SET
			value = excluded.value,
			secure = excluded.secure,
			http_only = excluded.http_only,
			host_only = excluded.host_only,
			expires_at = excluded.expires_at,
			updated_at = excluded.updated_at
	`, e.CookieSourceID, e.Domain, e.Path, e.Name, e.Value, boolToInt(e.Secure), boolToInt(e.HTTPOnly), boolToInt(e.HostOnly), e.ExpiresAt, now, now)
	if err != nil {
		return err
	}
	return s.db.QueryRow(`
		SELECT id, created_at, updated_at FROM cookie_store_entries
		WHERE cookie_source_id = ? AND domain = ? AND path = ? AND name = ?
	`, e.CookieSourceID, e.Domain, e.Path, e.Name).Scan(&e.ID, &e.CreatedAt, &e.UpdatedAt)
}

func (s *Store) DeleteCookieStoreEntry(cookieSourceID, entryID int64) error {
	res, err := s.db.Exec(`DELETE FROM cookie_store_entries WHERE id = ? AND cookie_source_id = ?`, entryID, cookieSourceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteCookieStoreEntriesByDomain(cookieSourceID int64, domain string) (int64, error) {
	norm := strings.TrimLeft(strings.TrimSpace(strings.ToLower(domain)), ".")
	if norm == "" {
		return 0, errors.New("domain is required")
	}
	res, err := s.db.Exec(`DELETE FROM cookie_store_entries WHERE cookie_source_id = ? AND LTRIM(domain, '.') = ?`, cookieSourceID, norm)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// --- Envs ---

func (s *Store) ListEnvs() ([]Env, error) {
	rows, err := s.db.Query(`
		SELECT id, name, description, vars_json,
		       (SELECT COUNT(*) FROM profiles WHERE profiles.env_id = envs.id) AS profile_count,
		       created_at, updated_at
		FROM envs ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Env
	for rows.Next() {
		e, err := scanEnv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) GetEnv(id int64) (Env, error) {
	row := s.db.QueryRow(`
		SELECT id, name, description, vars_json,
		       (SELECT COUNT(*) FROM profiles WHERE profiles.env_id = envs.id) AS profile_count,
		       created_at, updated_at
		FROM envs WHERE id = ?
	`, id)
	e, err := scanEnv(row)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
}

func (s *Store) CreateEnv(e *Env) error {
	e.Name = strings.TrimSpace(e.Name)
	if e.Name == "" {
		return errors.New("env name is required")
	}
	e.Vars = normalizeVars(e.Vars)
	varsJSON := marshalHeaders(e.Vars)
	now := time.Now().UTC()
	res, err := s.db.Exec(`
		INSERT INTO envs (name, description, vars_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
	`, e.Name, e.Description, varsJSON, now, now)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	*e, err = s.GetEnv(id)
	return err
}

func (s *Store) UpdateEnv(e *Env) error {
	e.Name = strings.TrimSpace(e.Name)
	if e.Name == "" {
		return errors.New("env name is required")
	}
	e.Vars = normalizeVars(e.Vars)
	varsJSON := marshalHeaders(e.Vars)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkCAS(tx, "envs", e.ID, e.UpdatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE envs
		SET name = ?, description = ?, vars_json = ?, updated_at = ?
		WHERE id = ?
	`, e.Name, e.Description, varsJSON, time.Now().UTC(), e.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	*e, err = s.GetEnv(e.ID)
	return err
}

func (s *Store) DeleteEnv(id int64) error {
	var profileCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM profiles WHERE env_id = ?`, id).Scan(&profileCount); err != nil {
		return err
	}
	if profileCount > 0 {
		return fmt.Errorf("%w (%d profile(s))", ErrEnvInUse, profileCount)
	}
	res, err := s.db.Exec(`DELETE FROM envs WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Assertions ---

func (s *Store) ListAssertions() ([]Assertion, error) {
	rows, err := s.db.Query(`
		SELECT id, name, description, status_codes, body_regex, body_not_regex, header_regex,
		       (SELECT COUNT(*) FROM tasks WHERE tasks.assertion_id = assertions.id) AS task_count,
		       created_at, updated_at
		FROM assertions ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Assertion
	for rows.Next() {
		var a Assertion
		if err := rows.Scan(&a.ID, &a.Name, &a.Description, &a.StatusCodes, &a.BodyRegex, &a.BodyNotRegex, &a.HeaderRegex, &a.TaskCount, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) GetAssertion(id int64) (Assertion, error) {
	var a Assertion
	err := s.db.QueryRow(`
		SELECT id, name, description, status_codes, body_regex, body_not_regex, header_regex,
		       (SELECT COUNT(*) FROM tasks WHERE tasks.assertion_id = assertions.id) AS task_count,
		       created_at, updated_at
		FROM assertions WHERE id = ?
	`, id).Scan(&a.ID, &a.Name, &a.Description, &a.StatusCodes, &a.BodyRegex, &a.BodyNotRegex, &a.HeaderRegex, &a.TaskCount, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

func validateAssertion(a *Assertion) error {
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" {
		return errors.New("assertion name is required")
	}
	a.StatusCodes = strings.TrimSpace(a.StatusCodes)
	for _, pair := range []struct {
		label string
		expr  string
	}{
		{"body_regex", a.BodyRegex},
		{"body_not_regex", a.BodyNotRegex},
		{"header_regex", a.HeaderRegex},
	} {
		if strings.TrimSpace(pair.expr) != "" {
			if _, err := regexp.Compile(pair.expr); err != nil {
				return fmt.Errorf("invalid %s: %w", pair.label, err)
			}
		}
	}
	return nil
}

func (s *Store) CreateAssertion(a *Assertion) error {
	if err := validateAssertion(a); err != nil {
		return err
	}
	now := time.Now().UTC()
	res, err := s.db.Exec(`
		INSERT INTO assertions (name, description, status_codes, body_regex, body_not_regex, header_regex, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, a.Name, a.Description, a.StatusCodes, a.BodyRegex, a.BodyNotRegex, a.HeaderRegex, now, now)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	*a, err = s.GetAssertion(id)
	return err
}

func (s *Store) UpdateAssertion(a *Assertion) error {
	if err := validateAssertion(a); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkCAS(tx, "assertions", a.ID, a.UpdatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE assertions
		SET name = ?, description = ?, status_codes = ?, body_regex = ?, body_not_regex = ?, header_regex = ?, updated_at = ?
		WHERE id = ?
	`, a.Name, a.Description, a.StatusCodes, a.BodyRegex, a.BodyNotRegex, a.HeaderRegex, time.Now().UTC(), a.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	*a, err = s.GetAssertion(a.ID)
	return err
}

func (s *Store) DeleteAssertion(id int64) error {
	var taskCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE assertion_id = ?`, id).Scan(&taskCount); err != nil {
		return err
	}
	if taskCount > 0 {
		return fmt.Errorf("%w (%d task(s))", ErrAssertionInUse, taskCount)
	}
	res, err := s.db.Exec(`DELETE FROM assertions WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Templates ---

func (s *Store) ListTemplates() ([]Template, error) {
	rows, err := s.db.Query(`
		SELECT tpl.id, tpl.name, tpl.type, tpl.script, tpl.note, tpl.full_runtime,
		       (SELECT COUNT(*) FROM tasks t WHERE t.template_id = tpl.id) AS task_count,
		       tpl.created_at, tpl.updated_at
		FROM templates tpl
		ORDER BY tpl.id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Template
	for rows.Next() {
		tpl, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, tpl)
	}
	return out, rows.Err()
}

func (s *Store) getTemplateWhere(where string, arg any) (Template, error) {
	row := s.db.QueryRow(`
		SELECT tpl.id, tpl.name, tpl.type, tpl.script, tpl.note, tpl.full_runtime,
		       (SELECT COUNT(*) FROM tasks t WHERE t.template_id = tpl.id) AS task_count,
		       tpl.created_at, tpl.updated_at
		FROM templates tpl
		WHERE `+where, arg)
	tpl, err := scanTemplate(row)
	if errors.Is(err, sql.ErrNoRows) {
		return tpl, ErrNotFound
	}
	return tpl, err
}

func (s *Store) GetTemplate(id int64) (Template, error) {
	return s.getTemplateWhere("tpl.id = ?", id)
}

func (s *Store) GetTemplateByName(name string) (Template, error) {
	return s.getTemplateWhere("tpl.name = ?", strings.TrimSpace(name))
}

func validateTemplate(tpl *Template) error {
	tpl.Name = strings.TrimSpace(tpl.Name)
	if tpl.Name == "" {
		return errors.New("name is required")
	}
	tpl.Type = strings.ToLower(strings.TrimSpace(tpl.Type))
	if tpl.Type == "" {
		tpl.Type = "js"
	}
	if tpl.Type != "js" && tpl.Type != "url" {
		return fmt.Errorf("unsupported template type %q (only \"js\" and \"url\" are supported)", tpl.Type)
	}
	if tpl.FullRuntime && tpl.Type != "js" {
		return errors.New("full_runtime is only supported for js templates")
	}
	if strings.TrimSpace(tpl.Script) == "" {
		return errors.New("script is required")
	}
	return nil
}

func (s *Store) CreateTemplate(tpl *Template) error {
	if err := validateTemplate(tpl); err != nil {
		return err
	}
	now := time.Now().UTC()
	res, err := s.db.Exec(`
		INSERT INTO templates (name, type, script, note, full_runtime, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, tpl.Name, tpl.Type, tpl.Script, tpl.Note, boolToInt(tpl.FullRuntime), now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: templates.name") {
			return fmt.Errorf("%w: %s", ErrDuplicateName, tpl.Name)
		}
		return err
	}
	id, _ := res.LastInsertId()
	*tpl, err = s.GetTemplate(id)
	return err
}

func (s *Store) UpdateTemplate(tpl *Template) error {
	if err := validateTemplate(tpl); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkCAS(tx, "templates", tpl.ID, tpl.UpdatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE templates
		SET name = ?, type = ?, script = ?, note = ?, full_runtime = ?, updated_at = ?
		WHERE id = ?
	`, tpl.Name, tpl.Type, tpl.Script, tpl.Note, boolToInt(tpl.FullRuntime), time.Now().UTC(), tpl.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	*tpl, err = s.GetTemplate(tpl.ID)
	return err
}

func (s *Store) DeleteTemplate(id int64) error {
	var taskCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE template_id = ?`, id).Scan(&taskCount); err != nil {
		return err
	}
	if taskCount > 0 {
		return fmt.Errorf("%w (%d task(s))", ErrTemplateInUse, taskCount)
	}
	res, err := s.db.Exec(`DELETE FROM templates WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanTemplate(row scanner) (Template, error) {
	var tpl Template
	var fullRuntime int
	err := row.Scan(
		&tpl.ID, &tpl.Name, &tpl.Type, &tpl.Script, &tpl.Note, &fullRuntime, &tpl.TaskCount, &tpl.CreatedAt, &tpl.UpdatedAt,
	)
	tpl.FullRuntime = fullRuntime != 0
	return tpl, err
}

// --- Tasks ---

func (s *Store) ListTasks() ([]Task, error) {
	rows, err := s.db.Query(`
		SELECT id, name, note, tags_json, task_type, template_id, profile_id, assertion_id, url, method, headers_json, body, script, env,
		       cron_expr, timeout_seconds, follow_redirects, max_retries, success_status_codes, success_keyword,
		       failure_keyword, notify_policy, enabled, debug_mode, cache_cookie, cached_cookies_json != '' AS has_cached_cookie, cached_cookie_stale, real_browser, full_runtime, last_run_at, last_success_at, last_status, last_http_status,
		       last_message, created_at, updated_at
		FROM tasks ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetTask(id int64) (Task, error) {
	row := s.db.QueryRow(`
		SELECT id, name, note, tags_json, task_type, template_id, profile_id, assertion_id, url, method, headers_json, body, script, env,
		       cron_expr, timeout_seconds, follow_redirects, max_retries, success_status_codes, success_keyword,
		       failure_keyword, notify_policy, enabled, debug_mode, cache_cookie, cached_cookies_json != '' AS has_cached_cookie, cached_cookie_stale, real_browser, full_runtime, last_run_at, last_success_at, last_status, last_http_status,
		       last_message, created_at, updated_at
		FROM tasks WHERE id = ?
	`, id)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func validateTask(t *Task) error {
	if t.TaskType != "url" && t.TaskType != "js" {
		return fmt.Errorf("unsupported task_type %q", t.TaskType)
	}
	if t.TaskType == "url" && t.URL == "" {
		return errors.New("url is required")
	}
	hasTemplate := t.TemplateID != nil && *t.TemplateID > 0
	if t.TaskType == "js" && !hasTemplate && strings.TrimSpace(t.Script) == "" {
		return errors.New("script is required")
	}
	if t.RealBrowser && t.TaskType != "url" {
		return errors.New("real_browser is only supported for url tasks")
	}
	if t.FullRuntime && t.TaskType != "js" {
		return errors.New("full_runtime is only supported for js tasks")
	}
	if _, err := ParseDotEnv(t.Env); err != nil {
		return fmt.Errorf("invalid env: %w", err)
	}
	return nil
}

func (s *Store) CreateTask(t *Task) error {
	nameEmpty := strings.TrimSpace(t.Name) == ""
	applyTaskDefaults(t)
	if t.ProfileID <= 0 {
		return errors.New("profile_id is required")
	}
	if _, err := s.GetProfile(t.ProfileID); err != nil {
		return fmt.Errorf("invalid profile_id: %w", err)
	}
	if t.TemplateID != nil && *t.TemplateID > 0 {
		tpl, err := s.GetTemplate(*t.TemplateID)
		if err != nil {
			return fmt.Errorf("invalid template_id: %w", err)
		}
		if tpl.Type != t.TaskType {
			return fmt.Errorf("template %q type %q does not match task_type %q", tpl.Name, tpl.Type, t.TaskType)
		}
		if tpl.Type == "url" {
			t.RealBrowser = true
		}
		if t.TaskType == "js" && t.URL == "" {
			if u := extractFirstURL(tpl.Script); u != "" {
				t.URL = u
				if nameEmpty {
					t.Name = deriveTaskName(t.URL)
				}
			}
		}
	}
	if err := validateTask(t); err != nil {
		return err
	}
	if _, err := cronx.ResolveCronExpr(t.CronExpr, t.Name, nil); err != nil {
		return err
	}
	now := time.Now().UTC()
	res, err := s.db.Exec(`
		INSERT INTO tasks (name, note, tags_json, task_type, template_id, profile_id, assertion_id, url, method, headers_json, body, script, env,
		                   cron_expr, timeout_seconds, follow_redirects, max_retries, success_status_codes, success_keyword,
		                   failure_keyword, notify_policy, enabled, debug_mode, cache_cookie, real_browser, full_runtime, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, t.Name, t.Note, marshalTags(t.Tags), t.TaskType, t.TemplateID, t.ProfileID, t.AssertionID, t.URL, t.Method, marshalHeaders(t.Headers), t.Body, t.Script, t.Env,
		t.CronExpr, t.TimeoutSeconds, boolToInt(t.FollowRedirects), t.MaxRetries, t.SuccessStatusCodes, t.SuccessKeyword,
		t.FailureKeyword, t.NotifyPolicy, boolToInt(t.Enabled), boolToInt(t.DebugMode), boolToInt(t.CacheCookie), boolToInt(t.RealBrowser), boolToInt(t.FullRuntime), now, now)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	*t, err = s.GetTask(id)
	return err
}

func (s *Store) UpdateTask(t *Task) error {
	applyTaskDefaults(t)
	if t.ProfileID <= 0 {
		return errors.New("profile_id is required")
	}
	if _, err := s.GetProfile(t.ProfileID); err != nil {
		return fmt.Errorf("invalid profile_id: %w", err)
	}
	if t.TemplateID != nil && *t.TemplateID > 0 {
		tpl, err := s.GetTemplate(*t.TemplateID)
		if err != nil {
			return fmt.Errorf("invalid template_id: %w", err)
		}
		if tpl.Type != t.TaskType {
			return fmt.Errorf("template %q type %q does not match task_type %q", tpl.Name, tpl.Type, t.TaskType)
		}
		if tpl.Type == "url" {
			t.RealBrowser = true
		}
	}
	if err := validateTask(t); err != nil {
		return err
	}
	if _, err := cronx.ResolveCronExpr(t.CronExpr, fmt.Sprintf("%d:%s", t.ID, t.Name), nil); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkCAS(tx, "tasks", t.ID, t.UpdatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE tasks
		SET name = ?, note = ?, tags_json = ?, task_type = ?, template_id = ?, profile_id = ?, assertion_id = ?, url = ?, method = ?,
		    headers_json = ?, body = ?, script = ?, env = ?, cron_expr = ?, timeout_seconds = ?, follow_redirects = ?,
		    max_retries = ?, success_status_codes = ?, success_keyword = ?, failure_keyword = ?, notify_policy = ?,
		    enabled = ?, debug_mode = ?, cache_cookie = ?, real_browser = ?, full_runtime = ?,
		    cached_cookie_source_id = CASE WHEN ? = 0 THEN 0 ELSE cached_cookie_source_id END,
		    cached_cookies_json = CASE WHEN ? = 0 THEN '' ELSE cached_cookies_json END,
		    cached_cookie_stale = CASE WHEN ? = 0 THEN 0 ELSE cached_cookie_stale END,
		    updated_at = ?
		WHERE id = ?
	`, t.Name, t.Note, marshalTags(t.Tags), t.TaskType, t.TemplateID, t.ProfileID, t.AssertionID, t.URL, t.Method,
		marshalHeaders(t.Headers), t.Body, t.Script, t.Env, t.CronExpr, t.TimeoutSeconds, boolToInt(t.FollowRedirects),
		t.MaxRetries, t.SuccessStatusCodes, t.SuccessKeyword, t.FailureKeyword, t.NotifyPolicy,
		boolToInt(t.Enabled), boolToInt(t.DebugMode), boolToInt(t.CacheCookie), boolToInt(t.RealBrowser), boolToInt(t.FullRuntime),
		boolToInt(t.CacheCookie), boolToInt(t.CacheCookie), boolToInt(t.CacheCookie), time.Now().UTC(), t.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	*t, err = s.GetTask(t.ID)
	return err
}

func (s *Store) BatchSetTasksEnabled(ids []int64, enabled bool) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`UPDATE tasks SET enabled = ?, updated_at = ? WHERE id = ?`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	now := time.Now().UTC()
	val := boolToInt(enabled)
	var updated int64
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		res, err := stmt.Exec(val, now, id)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		updated += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return updated, nil
}

func (s *Store) BatchUpdateTaskTag(ids []int64, tag string, add bool) (int64, error) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return 0, errors.New("tag is required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	selectStmt, err := tx.Prepare(`SELECT tags_json FROM tasks WHERE id = ?`)
	if err != nil {
		return 0, err
	}
	defer selectStmt.Close()

	updateStmt, err := tx.Prepare(`UPDATE tasks SET tags_json = ?, updated_at = ? WHERE id = ?`)
	if err != nil {
		return 0, err
	}
	defer updateStmt.Close()

	now := time.Now().UTC()
	var updated int64
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}

		var tagsJSON string
		if err := selectStmt.QueryRow(id).Scan(&tagsJSON); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return 0, err
		}
		tags := unmarshalTags(tagsJSON)
		changed := false
		if add {
			exists := false
			for _, existing := range tags {
				if existing == tag {
					exists = true
					break
				}
			}
			if !exists {
				tags = append(tags, tag)
				changed = true
			}
		} else {
			filtered := make([]string, 0, len(tags))
			for _, existing := range tags {
				if existing == tag {
					changed = true
					continue
				}
				filtered = append(filtered, existing)
			}
			tags = filtered
		}
		if !changed {
			continue
		}
		if _, err := updateStmt.Exec(marshalTags(tags), now, id); err != nil {
			return 0, err
		}
		updated++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return updated, nil
}

// BatchSetTasksProfile updates profile_id for the given task IDs after verifying the target profile exists.
func (s *Store) BatchSetTasksProfile(ids []int64, profileID int64) (int64, error) {
	if profileID <= 0 {
		return 0, errors.New("profile_id is required")
	}
	if _, err := s.GetProfile(profileID); err != nil {
		return 0, fmt.Errorf("invalid profile_id: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`UPDATE tasks SET profile_id = ?, updated_at = ? WHERE id = ?`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	now := time.Now().UTC()
	var updated int64
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		res, err := stmt.Exec(profileID, now, id)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		updated += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return updated, nil
}

// BatchSetTasksCron updates cron_expr for the given task IDs after validating the expression.
func (s *Store) BatchSetTasksCron(ids []int64, cronExpr string) (int64, error) {
	cronExpr = strings.TrimSpace(cronExpr)
	if cronExpr == "" {
		return 0, errors.New("cron_expr is required")
	}
	if _, err := cronx.ResolveCronExpr(cronExpr, "batch-validate", nil); err != nil {
		return 0, fmt.Errorf("invalid cron_expr: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`UPDATE tasks SET cron_expr = ?, updated_at = ? WHERE id = ?`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	now := time.Now().UTC()
	var updated int64
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		res, err := stmt.Exec(cronExpr, now, id)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		updated += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return updated, nil
}

func (s *Store) DeleteTask(id int64) error {
	res, err := s.db.Exec(`DELETE FROM tasks WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpdateTaskRunResult(taskID int64, status string, httpStatus int, message string, runAt time.Time) error {
	if status == "success" {
		_, err := s.db.Exec(`
			UPDATE tasks
			SET last_run_at = ?, last_success_at = ?, last_status = ?, last_http_status = ?, last_message = ?
			WHERE id = ?
		`, runAt.UTC(), runAt.UTC(), status, httpStatus, message, taskID)
		return err
	}
	_, err := s.db.Exec(`
		UPDATE tasks
		SET last_run_at = ?, last_status = ?, last_http_status = ?, last_message = ?
		WHERE id = ?
	`, runAt.UTC(), status, httpStatus, message, taskID)
	return err
}

func (s *Store) GetTaskCookieCache(taskID int64) (int64, string, bool, error) {
	var csID int64
	var cookiesJSON string
	var stale int
	err := s.db.QueryRow(`SELECT cached_cookie_source_id, cached_cookies_json, cached_cookie_stale FROM tasks WHERE id = ?`, taskID).Scan(&csID, &cookiesJSON, &stale)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, ErrNotFound
	}
	return csID, cookiesJSON, stale != 0, err
}

func (s *Store) SetTaskCookieCache(taskID int64, cookieSourceID int64, cookiesJSON string) error {
	if cookieSourceID < 0 {
		_, err := s.db.Exec(`
			UPDATE tasks
			SET cached_cookie_source_id = ?, cached_cookies_json = ?, cached_cookie_stale = 0, updated_at = ?
			WHERE id = ?
		`, cookieSourceID, cookiesJSON, time.Now().UTC(), taskID)
		return err
	}
	_, err := s.db.Exec(`
		UPDATE tasks
		SET cached_cookie_source_id = ?, cached_cookies_json = ?, cached_cookie_stale = 0
		WHERE id = ?
	`, cookieSourceID, cookiesJSON, taskID)
	return err
}

func (s *Store) MarkTaskCookieCacheStale(taskID int64) error {
	_, err := s.db.Exec(`
		UPDATE tasks
		SET cached_cookie_stale = 1
		WHERE id = ? AND cached_cookies_json != '' AND cached_cookie_source_id >= 0
	`, taskID)
	return err
}

// MergeTaskEnv merges updates into a task's env field and updates updated_at.
func (s *Store) MergeTaskEnv(taskID int64, updates map[string]string) error {
	if taskID <= 0 || len(updates) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var currentEnv string
	err = tx.QueryRow(`SELECT env FROM tasks WHERE id = ?`, taskID).Scan(&currentEnv)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	merged, err := ParseDotEnv(currentEnv)
	if err != nil {
		return err
	}
	for k, v := range updates {
		key := strings.TrimSpace(k)
		if key == "" || strings.ContainsAny(key, "=\r\n") {
			continue
		}
		merged[key] = v
	}

	if _, err := tx.Exec(`UPDATE tasks SET env = ?, updated_at = ? WHERE id = ?`, FormatDotEnv(merged), time.Now().UTC(), taskID); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteTaskEnvKeys removes the specified keys from a task's env field and updates updated_at.
func (s *Store) DeleteTaskEnvKeys(taskID int64, keys []string) error {
	if taskID <= 0 || len(keys) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var currentEnv string
	err = tx.QueryRow(`SELECT env FROM tasks WHERE id = ?`, taskID).Scan(&currentEnv)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	merged, err := ParseDotEnv(currentEnv)
	if err != nil {
		return err
	}
	changed := false
	for _, k := range keys {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		if _, exists := merged[key]; exists {
			delete(merged, key)
			changed = true
		}
	}
	if !changed {
		return nil
	}

	if _, err := tx.Exec(`UPDATE tasks SET env = ?, updated_at = ? WHERE id = ?`, FormatDotEnv(merged), time.Now().UTC(), taskID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ClearTaskCookieCache(taskID int64) error {
	_, err := s.db.Exec(`
		UPDATE tasks
		SET cached_cookie_source_id = 0, cached_cookies_json = '', cached_cookie_stale = 0, updated_at = ?
		WHERE id = ?
	`, time.Now().UTC(), taskID)
	return err
}

func (s *Store) GetTaskCloudCookieSlotState(taskID int64) (int64, uint32, bool, error) {
	var csID int64
	var slot int64
	var rotate int
	err := s.db.QueryRow(`SELECT cloudcookie_slot_cs_id, cloudcookie_slot, cloudcookie_slot_rotate FROM tasks WHERE id = ?`, taskID).Scan(&csID, &slot, &rotate)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, ErrNotFound
	}
	if slot < 0 {
		slot = 0
	}
	return csID, uint32(slot), rotate != 0, err
}

func (s *Store) SetTaskCloudCookieSlotState(taskID int64, cookieSourceID int64, slot uint32, rotate bool) error {
	rotateInt := 0
	if rotate {
		rotateInt = 1
	}
	_, err := s.db.Exec(`
		UPDATE tasks
		SET cloudcookie_slot_cs_id = ?, cloudcookie_slot = ?, cloudcookie_slot_rotate = ?
		WHERE id = ?
	`, cookieSourceID, int64(slot), rotateInt, taskID)
	return err
}

// --- Task Logs ---

func (s *Store) InsertTaskLog(l *TaskLog) error {
	now := time.Now().UTC()
	l.HasDebugLog = l.DebugLog != ""
	l.HasScreenshot = l.Screenshot != ""
	res, err := s.db.Exec(`
		INSERT INTO task_logs (task_id, task_name, profile_name, status, http_status, duration_ms, cookies_used, message, response_snippet, debug_log, screenshot, triggered_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, l.TaskID, l.TaskName, l.ProfileName, l.Status, l.HTTPStatus, l.DurationMs, l.CookiesUsed, l.Message, l.ResponseSnippet, l.DebugLog, l.Screenshot, l.TriggeredBy, now)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	l.ID = id
	l.CreatedAt = now
	return nil
}

func (s *Store) ListTaskLogs(taskID int64, limit int) ([]TaskLog, error) {
	items, _, err := s.ListTaskLogsPage(taskID, limit, 0)
	return items, err
}

func (s *Store) ListTaskLogsPage(taskID int64, limit, offset int) ([]TaskLog, int, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}

	var total int
	var countErr error
	if taskID > 0 {
		countErr = s.db.QueryRow(`SELECT COUNT(*) FROM task_logs WHERE task_id = ?`, taskID).Scan(&total)
	} else {
		countErr = s.db.QueryRow(`SELECT COUNT(*) FROM task_logs`).Scan(&total)
	}
	if countErr != nil {
		return nil, 0, countErr
	}

	var (
		rows *sql.Rows
		err  error
	)
	if taskID > 0 {
		rows, err = s.db.Query(`
			SELECT id, task_id, task_name, profile_name, status, http_status, duration_ms, cookies_used, message, response_snippet, (debug_log != '') AS has_debug_log, (screenshot != '') AS has_screenshot, triggered_by, created_at
			FROM task_logs WHERE task_id = ? ORDER BY id DESC LIMIT ? OFFSET ?
		`, taskID, limit, offset)
	} else {
		rows, err = s.db.Query(`
			SELECT id, task_id, task_name, profile_name, status, http_status, duration_ms, cookies_used, message, response_snippet, (debug_log != '') AS has_debug_log, (screenshot != '') AS has_screenshot, triggered_by, created_at
			FROM task_logs ORDER BY id DESC LIMIT ? OFFSET ?
		`, limit, offset)
	}
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []TaskLog
	for rows.Next() {
		var l TaskLog
		var hasDebug int
		var hasScreenshot int
		if err := rows.Scan(&l.ID, &l.TaskID, &l.TaskName, &l.ProfileName, &l.Status, &l.HTTPStatus, &l.DurationMs, &l.CookiesUsed, &l.Message, &l.ResponseSnippet, &hasDebug, &hasScreenshot, &l.TriggeredBy, &l.CreatedAt); err != nil {
			return nil, 0, err
		}
		l.HasDebugLog = hasDebug != 0
		l.HasScreenshot = hasScreenshot != 0
		out = append(out, l)
	}
	return out, total, rows.Err()
}

func (s *Store) GetTaskLog(id int64) (TaskLog, error) {
	var l TaskLog
	err := s.db.QueryRow(`
		SELECT id, task_id, task_name, profile_name, status, http_status, duration_ms, cookies_used, message, response_snippet, debug_log, screenshot, triggered_by, created_at
		FROM task_logs WHERE id = ?
	`, id).Scan(&l.ID, &l.TaskID, &l.TaskName, &l.ProfileName, &l.Status, &l.HTTPStatus, &l.DurationMs, &l.CookiesUsed, &l.Message, &l.ResponseSnippet, &l.DebugLog, &l.Screenshot, &l.TriggeredBy, &l.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, err
	}
	l.HasDebugLog = l.DebugLog != ""
	l.HasScreenshot = l.Screenshot != ""
	return l, nil
}

// ListTaskLogScreenshots returns non-empty screenshot filenames for taskID (or all tasks if taskID <= 0).
func (s *Store) ListTaskLogScreenshots(taskID int64) ([]string, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if taskID > 0 {
		rows, err = s.db.Query(`SELECT screenshot FROM task_logs WHERE task_id = ? AND screenshot != ''`, taskID)
	} else {
		rows, err = s.db.Query(`SELECT screenshot FROM task_logs WHERE screenshot != ''`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var files []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		if f != "" {
			files = append(files, f)
		}
	}
	return files, rows.Err()
}

// ClearTaskLogScreenshots clears screenshot references for taskID and returns the previously referenced filenames.
func (s *Store) ClearTaskLogScreenshots(taskID int64) ([]string, error) {
	files, err := s.ListTaskLogScreenshots(taskID)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil
	}
	if _, err := s.db.Exec(`UPDATE task_logs SET screenshot = '' WHERE task_id = ? AND screenshot != ''`, taskID); err != nil {
		return nil, err
	}
	return files, nil
}

func (s *Store) ClearTaskLogs(taskID int64) error {
	if taskID > 0 {
		_, err := s.db.Exec(`DELETE FROM task_logs WHERE task_id = ?`, taskID)
		return err
	}
	_, err := s.db.Exec(`DELETE FROM task_logs`)
	return err
}

// PruneTaskLogsWithScreenshots deletes execution logs older than retentionDays
// and returns the number of deleted rows along with any screenshot filenames they referenced.
// A retentionDays value <= 0 (e.g., 0 or -1) retains logs permanently.
func (s *Store) PruneTaskLogsWithScreenshots(retentionDays int) (int64, []string, error) {
	if retentionDays <= 0 {
		return 0, nil, nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, nil, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	rows, err := tx.Query(`SELECT screenshot FROM task_logs WHERE created_at < ? AND screenshot != ''`, cutoff)
	if err != nil {
		return 0, nil, err
	}
	var files []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			rows.Close()
			return 0, nil, err
		}
		if f != "" {
			files = append(files, f)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, nil, err
	}
	rows.Close()

	res, err := tx.Exec(`DELETE FROM task_logs WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, nil, err
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	return deleted, files, nil
}

// PruneTaskLogs deletes execution logs older than retentionDays.
// A retentionDays value <= 0 (e.g., 0 or -1) retains logs permanently.
func (s *Store) PruneTaskLogs(retentionDays int) (int64, error) {
	deleted, _, err := s.PruneTaskLogsWithScreenshots(retentionDays)
	return deleted, err
}

func (s *Store) GetSetting(key string) (string, error) {
	var val string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return val, err
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(
		`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value,
	)
	return err
}

// --- Settings ---

func (s *Store) GetSettings() (Settings, error) {
	cfg := Settings{
		TelegramNotifyMode:        "on_failure",
		LogRetentionDays:          DefaultLogRetentionDays,
		MaxConcurrentTasks:        DefaultMaxConcurrentTasks,
		MaxConcurrentBrowserTasks: DefaultMaxConcurrentBrowserTasks,
		MaxConcurrentBunTasks:     DefaultMaxConcurrentBunTasks,
	}
	rows, err := s.db.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return cfg, err
	}
	defer rows.Close()

	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return cfg, err
		}
		switch k {
		case "telegram_bot_token":
			cfg.TelegramBotToken = v
		case "telegram_chat_id":
			cfg.TelegramChatID = v
		case "telegram_notify_mode":
			if v != "" {
				cfg.TelegramNotifyMode = v
			}
		case "browser_cdp_url":
			cfg.BrowserCDPURL = v
		case "bun_path":
			cfg.BunPath = v
		case "ai_base_url":
			cfg.AIBaseURL = v
		case "ai_api_token":
			cfg.AIAPIToken = v
		case "ai_model_id":
			cfg.AIModelID = v
		case "log_retention_days":
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				if n < -1 {
					n = -1
				}
				cfg.LogRetentionDays = n
			}
		case "max_concurrent_tasks":
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 1 {
				cfg.MaxConcurrentTasks = n
			}
		case "max_concurrent_browser_tasks":
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 1 {
				cfg.MaxConcurrentBrowserTasks = n
			}
		case "max_concurrent_bun_tasks":
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 1 {
				cfg.MaxConcurrentBunTasks = n
			}
		}
	}
	return cfg, rows.Err()
}

func (s *Store) SaveSettings(cfg Settings) error {
	if cfg.TelegramNotifyMode == "" {
		cfg.TelegramNotifyMode = "on_failure"
	}
	if cfg.LogRetentionDays < -1 {
		cfg.LogRetentionDays = -1
	}
	if cfg.MaxConcurrentTasks <= 0 {
		cfg.MaxConcurrentTasks = DefaultMaxConcurrentTasks
	}
	if cfg.MaxConcurrentBrowserTasks <= 0 {
		cfg.MaxConcurrentBrowserTasks = DefaultMaxConcurrentBrowserTasks
	}
	if cfg.MaxConcurrentBunTasks <= 0 {
		cfg.MaxConcurrentBunTasks = DefaultMaxConcurrentBunTasks
	}
	pairs := map[string]string{
		"telegram_bot_token":           strings.TrimSpace(cfg.TelegramBotToken),
		"telegram_chat_id":             strings.TrimSpace(cfg.TelegramChatID),
		"telegram_notify_mode":         cfg.TelegramNotifyMode,
		"browser_cdp_url":              strings.TrimSpace(cfg.BrowserCDPURL),
		"bun_path":                     strings.TrimSpace(cfg.BunPath),
		"ai_base_url":                  strings.TrimSpace(cfg.AIBaseURL),
		"ai_api_token":                 strings.TrimSpace(cfg.AIAPIToken),
		"ai_model_id":                  strings.TrimSpace(cfg.AIModelID),
		"log_retention_days":           strconv.Itoa(cfg.LogRetentionDays),
		"max_concurrent_tasks":         strconv.Itoa(cfg.MaxConcurrentTasks),
		"max_concurrent_browser_tasks": strconv.Itoa(cfg.MaxConcurrentBrowserTasks),
		"max_concurrent_bun_tasks":     strconv.Itoa(cfg.MaxConcurrentBunTasks),
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for k, v := range pairs {
		if _, err := tx.Exec(`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) PatchSettings(patch SettingsPatch) error {
	pairs := make(map[string]string)
	if patch.TelegramBotToken != nil {
		pairs["telegram_bot_token"] = strings.TrimSpace(*patch.TelegramBotToken)
	}
	if patch.TelegramChatID != nil {
		pairs["telegram_chat_id"] = strings.TrimSpace(*patch.TelegramChatID)
	}
	if patch.TelegramNotifyMode != nil {
		mode := strings.TrimSpace(*patch.TelegramNotifyMode)
		if mode == "" {
			mode = "on_failure"
		}
		pairs["telegram_notify_mode"] = mode
	}
	if patch.BrowserCDPURL != nil {
		pairs["browser_cdp_url"] = strings.TrimSpace(*patch.BrowserCDPURL)
	}
	if patch.BunPath != nil {
		pairs["bun_path"] = strings.TrimSpace(*patch.BunPath)
	}
	if patch.AIBaseURL != nil {
		pairs["ai_base_url"] = strings.TrimSpace(*patch.AIBaseURL)
	}
	if patch.AIAPIToken != nil {
		pairs["ai_api_token"] = strings.TrimSpace(*patch.AIAPIToken)
	}
	if patch.AIModelID != nil {
		pairs["ai_model_id"] = strings.TrimSpace(*patch.AIModelID)
	}
	if patch.LogRetentionDays != nil {
		days := *patch.LogRetentionDays
		if days < -1 {
			days = -1
		}
		pairs["log_retention_days"] = strconv.Itoa(days)
	}
	if patch.MaxConcurrentTasks != nil {
		n := *patch.MaxConcurrentTasks
		if n <= 0 {
			n = DefaultMaxConcurrentTasks
		}
		pairs["max_concurrent_tasks"] = strconv.Itoa(n)
	}
	if patch.MaxConcurrentBrowserTasks != nil {
		n := *patch.MaxConcurrentBrowserTasks
		if n <= 0 {
			n = DefaultMaxConcurrentBrowserTasks
		}
		pairs["max_concurrent_browser_tasks"] = strconv.Itoa(n)
	}
	if patch.MaxConcurrentBunTasks != nil {
		n := *patch.MaxConcurrentBunTasks
		if n <= 0 {
			n = DefaultMaxConcurrentBunTasks
		}
		pairs["max_concurrent_bun_tasks"] = strconv.Itoa(n)
	}
	if len(pairs) == 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for k, v := range pairs {
		if _, err := tx.Exec(`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// --- Helpers ---

func checkCAS(tx *sql.Tx, table string, id int64, expectedUpdatedAt time.Time) error {
	var currentUpdatedAt time.Time
	query := fmt.Sprintf(`SELECT updated_at FROM %s WHERE id = ?`, table)
	if err := tx.QueryRow(query, id).Scan(&currentUpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if expectedUpdatedAt.IsZero() || !currentUpdatedAt.Equal(expectedUpdatedAt) {
		return ErrConflict
	}
	return nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanProfile(row scanner) (Profile, error) {
	var p Profile
	var defaultCS sql.NullInt64
	var envID sql.NullInt64
	var headersJSON string
	err := row.Scan(
		&p.ID, &p.Name, &p.Description, &p.TLSProfile, &p.UserAgent, &p.AcceptLanguage,
		&defaultCS, &envID, &p.ProxyURL, &headersJSON, &p.TaskCount, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return p, err
	}
	if defaultCS.Valid {
		v := defaultCS.Int64
		p.DefaultCookieSourceID = &v
	}
	if envID.Valid {
		v := envID.Int64
		p.EnvID = &v
	}
	p.CustomHeaders = unmarshalHeaders(headersJSON)
	return p, nil
}

func scanEnv(row scanner) (Env, error) {
	var e Env
	var varsJSON string
	err := row.Scan(&e.ID, &e.Name, &e.Description, &varsJSON, &e.ProfileCount, &e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		return e, err
	}
	e.Vars = unmarshalHeaders(varsJSON)
	return e, nil
}

func normalizeVars(vars map[string]string) map[string]string {
	out := make(map[string]string, len(vars))
	for k, v := range vars {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		out[k] = v
	}
	return out
}

func scanTask(row scanner) (Task, error) {
	var t Task
	var templateID sql.NullInt64
	var assertionID sql.NullInt64
	var tagsJSON string
	var headersJSON string
	var followRedirects int
	var enabled int
	var debugMode int
	var cacheCookie int
	var hasCachedCookie int
	var cachedCookieStale int
	var realBrowser int
	var fullRuntime int
	var lastRunAt sql.NullTime
	var lastSuccessAt sql.NullTime
	err := row.Scan(
		&t.ID, &t.Name, &t.Note, &tagsJSON, &t.TaskType, &templateID, &t.ProfileID, &assertionID, &t.URL, &t.Method, &headersJSON, &t.Body, &t.Script, &t.Env,
		&t.CronExpr, &t.TimeoutSeconds, &followRedirects, &t.MaxRetries, &t.SuccessStatusCodes, &t.SuccessKeyword,
		&t.FailureKeyword, &t.NotifyPolicy, &enabled, &debugMode, &cacheCookie, &hasCachedCookie, &cachedCookieStale, &realBrowser, &fullRuntime, &lastRunAt, &lastSuccessAt, &t.LastStatus, &t.LastHTTPStatus,
		&t.LastMessage, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return t, err
	}
	if templateID.Valid {
		v := templateID.Int64
		t.TemplateID = &v
	}
	if assertionID.Valid {
		v := assertionID.Int64
		t.AssertionID = &v
	}
	if t.TaskType == "js" && t.URL == "" {
		t.URL = extractFirstURL(t.Script)
	}
	t.Tags = unmarshalTags(tagsJSON)
	t.Headers = unmarshalHeaders(headersJSON)
	t.FollowRedirects = followRedirects != 0
	t.Enabled = enabled != 0
	t.DebugMode = debugMode != 0
	t.CacheCookie = cacheCookie != 0
	t.HasCachedCookie = hasCachedCookie != 0
	t.CachedCookieStale = cachedCookieStale != 0
	t.RealBrowser = realBrowser != 0
	t.FullRuntime = fullRuntime != 0
	if lastRunAt.Valid {
		v := lastRunAt.Time
		t.LastRunAt = &v
	}
	if lastSuccessAt.Valid {
		v := lastSuccessAt.Time
		t.LastSuccessAt = &v
	}
	return t, nil
}

func applyTaskDefaults(t *Task) {
	t.URL = strings.TrimSpace(t.URL)
	t.Name = strings.TrimSpace(t.Name)
	t.TaskType = strings.ToLower(strings.TrimSpace(t.TaskType))
	if t.TaskType == "" {
		t.TaskType = "url"
	}
	if t.TemplateID != nil && *t.TemplateID <= 0 {
		t.TemplateID = nil
	}
	if t.TaskType == "js" && t.URL == "" {
		t.URL = extractFirstURL(t.Script)
	}
	if t.Name == "" {
		if t.URL != "" {
			t.Name = deriveTaskName(t.URL)
		} else if t.TaskType == "js" {
			t.Name = "JS Task"
		}
	}
	t.Tags = normalizeTags(t.Tags)
	if t.Method == "" {
		t.Method = "GET"
	} else {
		t.Method = strings.ToUpper(strings.TrimSpace(t.Method))
	}
	if t.CronExpr == "" {
		t.CronExpr = "~ 8 * * *"
	}
	if t.TimeoutSeconds <= 0 {
		t.TimeoutSeconds = 30
	}
	if t.MaxRetries < -1 {
		t.MaxRetries = -1
	}
	if t.SuccessStatusCodes == "" {
		t.SuccessStatusCodes = "200-299"
	}
	if t.NotifyPolicy == "" {
		t.NotifyPolicy = "inherit"
	}
}

func deriveTaskName(rawURL string) string {
	s := strings.TrimPrefix(rawURL, "https://")
	s = strings.TrimPrefix(s, "http://")
	if idx := strings.IndexByte(s, '/'); idx > 0 {
		s = s[:idx]
	}
	if s == "" {
		return "Check-in Task"
	}
	return s
}

func marshalTags(tags []string) string {
	norm := normalizeTags(tags)
	b, err := json.Marshal(norm)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalTags(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return []string{}
	}
	return normalizeTags(out)
}

func normalizeTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	return out
}

func marshalHeaders(h map[string]string) string {
	if len(h) == 0 {
		return "{}"
	}
	b, err := json.Marshal(h)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func unmarshalHeaders(s string) map[string]string {
	out := make(map[string]string)
	if strings.TrimSpace(s) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(s), &out)
	return out
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) ListSavedFilters() ([]SavedFilter, error) {
	rows, err := s.db.Query(`SELECT id, name, query_string, created_at FROM saved_filters ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SavedFilter
	for rows.Next() {
		var f SavedFilter
		if err := rows.Scan(&f.ID, &f.Name, &f.QueryString, &f.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) CreateSavedFilter(f *SavedFilter) error {
	f.Name = strings.TrimSpace(f.Name)
	if f.Name == "" {
		return errors.New("filter name is required")
	}
	f.QueryString = strings.TrimPrefix(strings.TrimSpace(f.QueryString), "?")
	now := time.Now().UTC()
	res, err := s.db.Exec(
		`INSERT INTO saved_filters (name, query_string, created_at) VALUES (?, ?, ?)`,
		f.Name, f.QueryString, now,
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	f.ID = id
	f.CreatedAt = now
	return nil
}

func (s *Store) DeleteSavedFilter(id int64) error {
	res, err := s.db.Exec(`DELETE FROM saved_filters WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

var scriptURLRe = regexp.MustCompile(`https?://[^\s"'` + "`" + `<>\\)\]{}]+`)

func extractFirstURL(script string) string {
	for _, raw := range scriptURLRe.FindAllString(script, -1) {
		// Cut off JS template interpolation like "${...}"
		if idx := strings.Index(raw, "${"); idx != -1 {
			raw = raw[:idx]
		}
		// Also strip a lone trailing "$" if the regex stopped at "{"
		cleaned := strings.TrimRight(raw, ".,;:!?$")

		u, err := url.ParseRequestURI(cleaned)
		if err != nil {
			continue
		}
		if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			continue
		}
		return cleaned
	}
	return ""
}

// ParseDotEnv parses .env formatted text (KEY=VALUE lines, # comments, optional export prefix, single/double quotes).
func ParseDotEnv(raw string) (map[string]string, error) {
	out := make(map[string]string)
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "export ") || strings.HasPrefix(trimmed, "export\t") {
			trimmed = strings.TrimSpace(trimmed[len("export"):])
		}
		eq := strings.IndexByte(trimmed, '=')
		if eq < 0 {
			return nil, fmt.Errorf("line %d: expected KEY=VALUE", idx+1)
		}
		key := strings.TrimSpace(trimmed[:eq])
		if key == "" {
			return nil, fmt.Errorf("line %d: empty variable name", idx+1)
		}
		valPart := strings.TrimSpace(trimmed[eq+1:])
		var val string
		if len(valPart) >= 2 && valPart[0] == '\'' && valPart[len(valPart)-1] == '\'' {
			val = valPart[1 : len(valPart)-1]
		} else if len(valPart) >= 2 && valPart[0] == '"' && valPart[len(valPart)-1] == '"' {
			inner := valPart[1 : len(valPart)-1]
			replacer := strings.NewReplacer(
				`\n`, "\n",
				`\r`, "\r",
				`\t`, "\t",
				`\"`, `"`,
				`\\`, `\`,
			)
			val = replacer.Replace(inner)
		} else {
			if hashIdx := strings.Index(valPart, " #"); hashIdx >= 0 {
				valPart = valPart[:hashIdx]
			} else if hashIdx := strings.Index(valPart, "\t#"); hashIdx >= 0 {
				valPart = valPart[:hashIdx]
			}
			val = strings.TrimSpace(valPart)
		}
		out[key] = val
	}
	return out, nil
}

// FormatDotEnv serializes a key-value map into .env format deterministically.
func FormatDotEnv(vars map[string]string) string {
	if len(vars) == 0 {
		return ""
	}
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(formatDotEnvValue(vars[k]))
	}
	return b.String()
}

func formatDotEnvValue(val string) string {
	if val == "" {
		return ""
	}
	needsQuote := strings.TrimSpace(val) != val ||
		strings.ContainsAny(val, " \t\r\n\"'\\#")
	if !needsQuote {
		return val
	}
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		"\n", `\n`,
		"\r", `\r`,
		"\t", `\t`,
	)
	return `"` + replacer.Replace(val) + `"`
}

type DatabaseStats struct {
	DBPath           string `json:"db_path"`
	JournalMode      string `json:"journal_mode"`
	PageSize         int64  `json:"page_size"`
	PageCount        int64  `json:"page_count"`
	FreelistCount    int64  `json:"freelist_count"`
	DBSizeBytes      int64  `json:"db_size_bytes"`
	WALSizeBytes     int64  `json:"wal_size_bytes"`
	SHMSizeBytes     int64  `json:"shm_size_bytes"`
	TotalSizeBytes   int64  `json:"total_size_bytes"`
	ReclaimableBytes int64  `json:"reclaimable_bytes"`
}

func (s *Store) GetDatabaseStats() (DatabaseStats, error) {
	var stats DatabaseStats

	rows, err := s.db.Query(`PRAGMA database_list`)
	if err != nil {
		return stats, fmt.Errorf("query pragma database_list: %w", err)
	}
	for rows.Next() {
		var seq int
		var name, file string
		if err := rows.Scan(&seq, &name, &file); err != nil {
			_ = rows.Close()
			return stats, fmt.Errorf("scan pragma database_list: %w", err)
		}
		if name == "main" {
			stats.DBPath = file
			break
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return stats, fmt.Errorf("iterate pragma database_list: %w", err)
	}
	_ = rows.Close()

	if err := s.db.QueryRow(`PRAGMA page_size`).Scan(&stats.PageSize); err != nil {
		return stats, fmt.Errorf("query pragma page_size: %w", err)
	}
	if err := s.db.QueryRow(`PRAGMA page_count`).Scan(&stats.PageCount); err != nil {
		return stats, fmt.Errorf("query pragma page_count: %w", err)
	}
	if err := s.db.QueryRow(`PRAGMA freelist_count`).Scan(&stats.FreelistCount); err != nil {
		return stats, fmt.Errorf("query pragma freelist_count: %w", err)
	}
	if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&stats.JournalMode); err != nil {
		return stats, fmt.Errorf("query pragma journal_mode: %w", err)
	}

	stats.ReclaimableBytes = stats.FreelistCount * stats.PageSize
	if stats.DBPath != "" {
		if info, err := os.Stat(stats.DBPath); err == nil {
			stats.DBSizeBytes = info.Size()
		} else {
			stats.DBSizeBytes = stats.PageSize * stats.PageCount
		}
		if info, err := os.Stat(stats.DBPath + "-wal"); err == nil {
			stats.WALSizeBytes = info.Size()
		}
		if info, err := os.Stat(stats.DBPath + "-shm"); err == nil {
			stats.SHMSizeBytes = info.Size()
		}
	} else {
		stats.DBPath = ":memory:"
		stats.DBSizeBytes = stats.PageSize * stats.PageCount
	}
	stats.TotalSizeBytes = stats.DBSizeBytes + stats.WALSizeBytes + stats.SHMSizeBytes
	return stats, nil
}

func (s *Store) VacuumDatabase() (DatabaseStats, int64, error) {
	before, err := s.GetDatabaseStats()
	if err != nil {
		return DatabaseStats{}, 0, err
	}
	if _, err := s.db.Exec(`VACUUM`); err != nil {
		return DatabaseStats{}, 0, fmt.Errorf("vacuum database: %w", err)
	}
	if strings.EqualFold(before.JournalMode, "wal") {
		_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	after, err := s.GetDatabaseStats()
	if err != nil {
		return DatabaseStats{}, 0, err
	}
	reclaimed := before.TotalSizeBytes - after.TotalSizeBytes
	if reclaimed < 0 {
		reclaimed = 0
	}
	return after, reclaimed, nil
}
