package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sagan/qdgo/internal/store"
)

const (
	SessionCookieName = "qdgo_session"
	keyAdminTokenHash = "admin_token_hash"
	keyMCPTokenHash   = "mcp_token_hash"
)

type Manager struct {
	store *store.Store

	mu             sync.RWMutex
	adminHash      string
	adminEphemeral bool
	mcpHash        string
}

type InitResult struct {
	EphemeralAdminToken string
}

func NewManager(st *store.Store) (*Manager, InitResult, error) {
	m := &Manager{store: st}
	var res InitResult

	adminHash, err := st.GetSetting(keyAdminTokenHash)
	if err != nil {
		return nil, res, err
	}
	if adminHash == "" {
		tok, err := GenerateRandomToken(24)
		if err != nil {
			return nil, res, err
		}
		adminHash = HashToken(tok)
		m.adminEphemeral = true
		res.EphemeralAdminToken = tok
	}
	m.adminHash = adminHash

	mcpHash, err := st.GetSetting(keyMCPTokenHash)
	if err != nil {
		return nil, res, err
	}
	m.mcpHash = mcpHash

	return m, res, nil
}

func GenerateRandomToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (m *Manager) Status() (adminConfigured bool, mcpConfigured bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return !m.adminEphemeral, m.mcpHash != ""
}

func (m *Manager) VerifyAdminToken(token string) bool {
	if token == "" {
		return false
	}
	m.mu.RLock()
	expected := m.adminHash
	m.mu.RUnlock()
	actual := HashToken(token)
	return subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) == 1
}

func (m *Manager) VerifyMCPToken(token string) bool {
	if token == "" {
		return false
	}
	m.mu.RLock()
	expected := m.mcpHash
	m.mu.RUnlock()
	if expected == "" {
		return false
	}
	actual := HashToken(token)
	return subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) == 1
}

func (m *Manager) SetAdminToken(newToken string) error {
	trimmed := strings.TrimSpace(newToken)
	if len(trimmed) < 6 {
		return errors.New("admin token must be at least 6 characters")
	}
	h := HashToken(trimmed)
	if err := m.store.SetSetting(keyAdminTokenHash, h); err != nil {
		return err
	}
	m.mu.Lock()
	m.adminHash = h
	m.adminEphemeral = false
	m.mu.Unlock()
	return nil
}

func (m *Manager) SetMCPToken(newToken string) error {
	trimmed := strings.TrimSpace(newToken)
	if len(trimmed) < 6 {
		return errors.New("mcp token must be at least 6 characters")
	}
	h := HashToken(trimmed)
	if err := m.store.SetSetting(keyMCPTokenHash, h); err != nil {
		return err
	}
	m.mu.Lock()
	m.mcpHash = h
	m.mu.Unlock()
	return nil
}

// IssueSessionCookie sets a permanent stateless HMAC-signed cookie derived from the admin token hash.
func (m *Manager) IssueSessionCookie(w http.ResponseWriter, r *http.Request) {
	m.mu.RLock()
	key := m.adminHash
	m.mu.RUnlock()

	issued := strconv.FormatInt(time.Now().Unix(), 10)
	sig := signSession(key, issued)
	val := fmt.Sprintf("v1.%s.%s", issued, sig)

	isSecure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    val,
		Path:     "/",
		Expires:  time.Now().AddDate(100, 0, 0),
		MaxAge:   3153600000,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecure,
	})
}

func (m *Manager) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (m *Manager) VerifyRequest(r *http.Request) bool {
	if authz := r.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
		tok := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		if m.VerifyAdminToken(tok) {
			return true
		}
	}
	c, err := r.Cookie(SessionCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return false
	}
	issued := parts[1]
	sig := parts[2]
	if _, err := strconv.ParseInt(issued, 10, 64); err != nil {
		return false
	}

	m.mu.RLock()
	key := m.adminHash
	m.mu.RUnlock()

	expected := signSession(key, issued)
	return subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) == 1
}

func (m *Manager) VerifyMCPRequest(r *http.Request) bool {
	authz := r.Header.Get("Authorization")
	if !strings.HasPrefix(authz, "Bearer ") {
		return false
	}
	tok := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	return m.VerifyMCPToken(tok)
}

func signSession(adminHash string, issued string) string {
	mac := hmac.New(sha256.New, []byte(adminHash))
	mac.Write([]byte("qdgo-session:" + issued))
	return hex.EncodeToString(mac.Sum(nil))
}
