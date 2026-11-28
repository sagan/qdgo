package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sagan/qdgo/internal/store"
)

func TestAuthEphemeralPersistentAndStatelessCookie(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	mgr, initRes, err := NewManager(st)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if initRes.EphemeralAdminToken == "" {
		t.Fatalf("expected ephemeral admin token on initial empty db, got %+v", initRes)
	}
	if !mgr.VerifyAdminToken(initRes.EphemeralAdminToken) {
		t.Fatal("ephemeral admin token should verify")
	}
	if mgr.VerifyMCPToken(initRes.EphemeralAdminToken) || mgr.VerifyMCPToken("") {
		t.Fatal("MCP token must not verify before being explicitly configured")
	}
	if _, mcpCfg := mgr.Status(); mcpCfg {
		t.Fatal("expected mcpConfigured=false initially")
	}
	if err := mgr.SetMCPToken("mcp-secret-token-123"); err != nil {
		t.Fatalf("SetMCPToken: %v", err)
	}
	if !mgr.VerifyMCPToken("mcp-secret-token-123") {
		t.Fatal("configured MCP token should verify")
	}

	// Issue permanent stateless cookie
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	mgr.IssueSessionCookie(rec, req)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != SessionCookieName || cookies[0].MaxAge <= 0 {
		t.Fatalf("unexpected session cookie: %+v", cookies)
	}

	authedReq := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", nil)
	authedReq.AddCookie(cookies[0])
	if !mgr.VerifyRequest(authedReq) {
		t.Fatal("expected stateless session cookie to verify")
	}

	// Set persistent admin token -> should invalidate old cookie
	if err := mgr.SetAdminToken("my-permanent-secret-token"); err != nil {
		t.Fatalf("SetAdminToken: %v", err)
	}
	if mgr.VerifyRequest(authedReq) {
		t.Fatal("old cookie should be invalidated after admin token change")
	}

	// Reload manager from same SQLite -> should use stored hash (not ephemeral)
	mgr2, initRes2, err := NewManager(st)
	if err != nil {
		t.Fatal(err)
	}
	if initRes2.EphemeralAdminToken != "" {
		t.Fatal("expected no ephemeral admin token after persistent token is saved")
	}
	if !mgr2.VerifyAdminToken("my-permanent-secret-token") {
		t.Fatal("persisted admin token should verify after reload")
	}
}
