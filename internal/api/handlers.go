package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/server"

	"github.com/sagan/qdgo/internal/auth"
	"github.com/sagan/qdgo/internal/cloudcookie"
	"github.com/sagan/qdgo/internal/mcpserver"
	"github.com/sagan/qdgo/internal/notify"
	"github.com/sagan/qdgo/internal/qdimport"
	"github.com/sagan/qdgo/internal/runner"
	"github.com/sagan/qdgo/internal/scheduler"
	"github.com/sagan/qdgo/internal/store"
)

type Server struct {
	store     *store.Store
	auth      *auth.Manager
	runner    *runner.Runner
	scheduler *scheduler.Scheduler
	notifier  *notify.TelegramNotifier
	mcpHTTP   http.Handler
	spaFS     fs.FS
	version   string
}

func NewServer(
	st *store.Store,
	authMgr *auth.Manager,
	r *runner.Runner,
	sched *scheduler.Scheduler,
	notifier *notify.TelegramNotifier,
	spaFS fs.FS,
	version string,
) *Server {
	mcpSrv := mcpserver.NewMCPServer(mcpserver.Dependencies{
		Store:     st,
		Runner:    r,
		Scheduler: sched,
		Notifier:  notifier,
		Version:   version,
	})
	mcpHandler := server.NewStreamableHTTPServer(mcpSrv, server.WithStateLess(true))

	return &Server{
		store:     st,
		auth:      authMgr,
		runner:    r,
		scheduler: sched,
		notifier:  notifier,
		mcpHTTP:   mcpHandler,
		spaFS:     spaFS,
		version:   version,
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public endpoints
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)

	// Protected API endpoints
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/v1/tls-profiles", s.handleListTLSProfiles)

	apiMux.HandleFunc("GET /api/v1/profiles", s.handleListProfiles)
	apiMux.HandleFunc("POST /api/v1/profiles", s.handleCreateProfile)
	apiMux.HandleFunc("PUT /api/v1/profiles/{id}", s.handleUpdateProfile)
	apiMux.HandleFunc("DELETE /api/v1/profiles/{id}", s.handleDeleteProfile)
	apiMux.HandleFunc("POST /api/v1/profiles/{id}/test-proxy", s.handleTestProfileProxy)

	apiMux.HandleFunc("GET /api/v1/cookies", s.handleListCookieSources)
	apiMux.HandleFunc("POST /api/v1/cookies", s.handleCreateCookieSource)
	apiMux.HandleFunc("PUT /api/v1/cookies/{id}", s.handleUpdateCookieSource)
	apiMux.HandleFunc("DELETE /api/v1/cookies/{id}", s.handleDeleteCookieSource)
	apiMux.HandleFunc("POST /api/v1/cookies/{id}/test", s.handleTestCookieSource)
	apiMux.HandleFunc("GET /api/v1/cookies/{id}/entries", s.handleListCookieStoreEntries)
	apiMux.HandleFunc("POST /api/v1/cookies/{id}/entries", s.handleUpsertCookieStoreEntry)
	apiMux.HandleFunc("PUT /api/v1/cookies/{id}/entries/{entryId}", s.handleUpdateCookieStoreEntry)
	apiMux.HandleFunc("DELETE /api/v1/cookies/{id}/entries/{entryId}", s.handleDeleteCookieStoreEntry)
	apiMux.HandleFunc("DELETE /api/v1/cookies/{id}/domains", s.handleDeleteCookieStoreDomain)
	apiMux.HandleFunc("POST /api/v1/cookies/{id}/import", s.handleImportCookieStoreHeader)

	apiMux.HandleFunc("GET /api/v1/envs", s.handleListEnvs)
	apiMux.HandleFunc("POST /api/v1/envs", s.handleCreateEnv)
	apiMux.HandleFunc("PUT /api/v1/envs/{id}", s.handleUpdateEnv)
	apiMux.HandleFunc("DELETE /api/v1/envs/{id}", s.handleDeleteEnv)

	apiMux.HandleFunc("GET /api/v1/assertions", s.handleListAssertions)
	apiMux.HandleFunc("POST /api/v1/assertions", s.handleCreateAssertion)
	apiMux.HandleFunc("PUT /api/v1/assertions/{id}", s.handleUpdateAssertion)
	apiMux.HandleFunc("DELETE /api/v1/assertions/{id}", s.handleDeleteAssertion)

	apiMux.HandleFunc("GET /api/v1/templates", s.handleListTemplates)
	apiMux.HandleFunc("POST /api/v1/templates", s.handleCreateTemplate)
	apiMux.HandleFunc("PUT /api/v1/templates/{id}", s.handleUpdateTemplate)
	apiMux.HandleFunc("DELETE /api/v1/templates/{id}", s.handleDeleteTemplate)
	apiMux.HandleFunc("POST /api/v1/templates/import-qd", s.handleImportQDTemplate)
	apiMux.HandleFunc("GET /api/v1/templates/qd-repo", s.handleListQDRepo)

	apiMux.HandleFunc("GET /api/v1/tasks", s.handleListTasks)
	apiMux.HandleFunc("POST /api/v1/tasks", s.handleCreateTask)
	apiMux.HandleFunc("PUT /api/v1/tasks/{id}", s.handleUpdateTask)
	apiMux.HandleFunc("DELETE /api/v1/tasks/{id}", s.handleDeleteTask)
	apiMux.HandleFunc("GET /api/v1/tasks/{id}/cached-cookie", s.handleGetTaskCachedCookie)
	apiMux.HandleFunc("DELETE /api/v1/tasks/{id}/cached-cookie", s.handleClearTaskCachedCookie)
	apiMux.HandleFunc("POST /api/v1/tasks/{id}/run", s.handleRunTask)
	apiMux.HandleFunc("POST /api/v1/tasks/run-batch", s.handleRunTasksBatch)
	apiMux.HandleFunc("GET /api/v1/tasks/run-batch", s.handleBatchRunStatus)
	apiMux.HandleFunc("POST /api/v1/tasks/batch", s.handleBatchTasks)

	apiMux.HandleFunc("GET /api/v1/saved-filters", s.handleListSavedFilters)
	apiMux.HandleFunc("POST /api/v1/saved-filters", s.handleCreateSavedFilter)
	apiMux.HandleFunc("DELETE /api/v1/saved-filters/{id}", s.handleDeleteSavedFilter)

	apiMux.HandleFunc("GET /api/v1/logs", s.handleListLogs)
	apiMux.HandleFunc("DELETE /api/v1/logs", s.handleClearLogs)
	apiMux.HandleFunc("GET /api/v1/logs/{id}", s.handleGetLog)
	apiMux.HandleFunc("GET /api/v1/logs/{id}/screenshot", s.handleGetLogScreenshot)

	apiMux.HandleFunc("GET /api/v1/settings", s.handleGetSettings)
	apiMux.HandleFunc("PUT /api/v1/settings", s.handleSaveSettings)
	apiMux.HandleFunc("PUT /api/v1/settings/auth", s.handleUpdateAuthSettings)
	apiMux.HandleFunc("POST /api/v1/settings/test-telegram", s.handleTestTelegram)
	apiMux.HandleFunc("POST /api/v1/settings/browser/test", s.handleTestBrowserCDP)
	apiMux.HandleFunc("GET /api/v1/settings/bun/detect", s.handleDetectBun)
	apiMux.HandleFunc("POST /api/v1/settings/bun/download", s.handleDownloadBun)
	apiMux.HandleFunc("POST /api/v1/settings/ai/models", s.handleListAIModels)
	apiMux.HandleFunc("POST /api/v1/settings/ai/test", s.handleTestAIModel)

	mux.Handle("/api/v1/", s.requireAdminAuth(apiMux))

	// MCP Streamable HTTP endpoint (protected by separate MCP Bearer token)
	mux.Handle("/mcp", s.requireMCPAuth(s.mcpHTTP))

	// Embedded SPA fallback
	if s.spaFS != nil {
		fileServer := http.FileServer(http.FS(s.spaFS))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeError(w, http.StatusNotFound, "not found")
				return
			}
			cleanPath := strings.TrimPrefix(r.URL.Path, "/")
			if cleanPath == "" {
				cleanPath = "index.html"
			}
			if _, err := fs.Stat(s.spaFS, cleanPath); err == nil {
				fileServer.ServeHTTP(w, r)
				return
			}
			// SPA history fallback -> index.html
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			fileServer.ServeHTTP(w, r2)
		})
	}

	return withCORS(mux)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"version": s.version,
		"time":    time.Now().UTC(),
	})
}

func (s *Server) requireAdminAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.auth.VerifyRequest(r) {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireMCPAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.auth.VerifyMCPRequest(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "unauthorized mcp token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	adminCfg, mcpCfg := s.auth.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":    s.auth.VerifyRequest(r),
		"admin_configured": adminCfg,
		"mcp_configured":   mcpCfg,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !s.auth.VerifyAdminToken(strings.TrimSpace(body.Token)) {
		writeError(w, http.StatusUnauthorized, "invalid admin token")
		return
	}
	s.auth.IssueSessionCookie(w, r)
	adminCfg, mcpCfg := s.auth.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":    true,
		"admin_configured": adminCfg,
		"mcp_configured":   mcpCfg,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleUpdateAuthSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CurrentAdminToken  string `json:"current_admin_token"`
		AdminToken         string `json:"admin_token"`
		GenerateAdminToken bool   `json:"generate_admin_token"`
		MCPToken           string `json:"mcp_token"`
		GenerateMCPToken   bool   `json:"generate_mcp_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !s.auth.VerifyAdminToken(strings.TrimSpace(body.CurrentAdminToken)) {
		writeError(w, http.StatusUnauthorized, "invalid current admin token")
		return
	}
	resp := map[string]any{"ok": true}
	if body.GenerateAdminToken {
		tok, err := auth.GenerateRandomToken(24)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := s.auth.SetAdminToken(tok); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.auth.IssueSessionCookie(w, r)
		resp["generated_admin_token"] = tok
	} else if strings.TrimSpace(body.AdminToken) != "" {
		if err := s.auth.SetAdminToken(body.AdminToken); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.auth.IssueSessionCookie(w, r)
	}
	if body.GenerateMCPToken {
		tok, err := auth.GenerateRandomToken(24)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := s.auth.SetMCPToken(tok); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		resp["generated_mcp_token"] = tok
	} else if strings.TrimSpace(body.MCPToken) != "" {
		if err := s.auth.SetMCPToken(body.MCPToken); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	adminCfg, mcpCfg := s.auth.Status()
	resp["admin_configured"] = adminCfg
	resp["mcp_configured"] = mcpCfg
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListTLSProfiles(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, runner.AvailableTLSProfiles())
}

// --- Profiles ---

func (s *Server) handleListProfiles(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListProfiles()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []store.Profile{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateProfile(w http.ResponseWriter, r *http.Request) {
	var p store.Profile
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if err := s.store.CreateProfile(&p); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var p store.Profile
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	p.ID = id
	if err := s.store.UpdateProfile(&p); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "profile not found")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "conflict: profile has been modified by another client, please reload and try again")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.DeleteProfile(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "profile not found")
			return
		}
		if errors.Is(err, store.ErrProfileInUse) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.scheduler != nil {
		_ = s.scheduler.Reload()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleTestProfileProxy(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	p, err := s.store.GetProfile(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if strings.TrimSpace(p.ProxyURL) == "" {
		writeError(w, http.StatusBadRequest, "profile has no proxy configured")
		return
	}
	var body struct {
		TargetURL string `json:"target_url"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	res, err := runner.TestProxy(r.Context(), p.ProxyURL, p.TLSProfile, body.TargetURL)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// --- Cookies ---

func populateCookieSourceClientID(cs *store.CookieSource) {
	if cs == nil || cs.Type != "cloudcookie" || strings.TrimSpace(cs.E2EKey) == "" {
		return
	}
	if clientID, err := cloudcookie.DeriveClientID(cs.E2EKey); err == nil {
		cs.ClientID = clientID
	}
}

func (s *Server) handleListCookieSources(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListCookieSources()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []store.CookieSource{}
	}
	for i := range items {
		populateCookieSourceClientID(&items[i])
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateCookieSource(w http.ResponseWriter, r *http.Request) {
	var cs store.CookieSource
	if err := json.NewDecoder(r.Body).Decode(&cs); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if err := s.store.CreateCookieSource(&cs); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	populateCookieSourceClientID(&cs)
	writeJSON(w, http.StatusCreated, cs)
}

func (s *Server) handleUpdateCookieSource(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var cs store.CookieSource
	if err := json.NewDecoder(r.Body).Decode(&cs); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	cs.ID = id
	if err := s.store.UpdateCookieSource(&cs); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cookie source not found")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "conflict: cookie source has been modified by another client, please reload and try again")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	populateCookieSourceClientID(&cs)
	writeJSON(w, http.StatusOK, cs)
}

func (s *Server) handleDeleteCookieSource(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.DeleteCookieSource(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cookie source not found")
			return
		}
		if errors.Is(err, store.ErrCookieSourceInUse) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleTestCookieSource(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cs, err := s.store.GetCookieSource(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cookie source not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if cs.Type != "cloudcookie" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":   true,
			"type": cs.Type,
		})
		return
	}
	var defaultSlot uint32
	if cs.Slot > 0 {
		defaultSlot = uint32(cs.Slot)
	}
	cc, err := cloudcookie.NewClient(cloudcookie.Config{
		ServerURL:   cs.ServerURL,
		E2EKey:      cs.E2EKey,
		DefaultSlot: defaultSlot,
		CacheTTL:    0,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	slots, err := cc.ListSlots(r.Context(), true)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"client_id": cc.ClientID(),
		"slots":     slots,
	})
}

func (s *Server) handleListCookieStoreEntries(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	entries, err := s.store.ListCookieStoreEntries(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if entries == nil {
		entries = []store.CookieStoreEntry{}
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) handleUpsertCookieStoreEntry(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var e store.CookieStoreEntry
	if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	e.CookieSourceID = id
	e.Domain = normalizeTargetDomain(e.Domain)
	if err := s.store.UpsertCookieStoreEntry(&e); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, e)
}

func (s *Server) handleUpdateCookieStoreEntry(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	entryID, err := parseID(r.PathValue("entryId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var e store.CookieStoreEntry
	if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	e.ID = entryID
	e.CookieSourceID = id
	e.Domain = normalizeTargetDomain(e.Domain)
	if err := s.store.UpsertCookieStoreEntry(&e); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cookie entry not found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) handleDeleteCookieStoreEntry(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	entryID, err := parseID(r.PathValue("entryId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.DeleteCookieStoreEntry(id, entryID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cookie entry not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleDeleteCookieStoreDomain(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	domain := strings.TrimSpace(r.URL.Query().Get("domain"))
	if domain == "" {
		writeError(w, http.StatusBadRequest, "domain query parameter is required")
		return
	}
	deleted, err := s.store.DeleteCookieStoreEntriesByDomain(id, domain)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
}

type jsonImportCookie struct {
	Domain         string   `json:"domain"`
	Name           string   `json:"name"`
	Value          string   `json:"value"`
	Path           string   `json:"path"`
	Secure         bool     `json:"secure"`
	HTTPOnly       bool     `json:"httpOnly"`
	HostOnly       *bool    `json:"hostOnly"`
	Session        *bool    `json:"session"`
	ExpirationDate *float64 `json:"expirationDate"`
	Expires        *float64 `json:"expires"`
}

func isNetscapeCookieFormat(raw string) bool {
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "# netscape http cookie file") ||
			strings.HasPrefix(trimmed, "#HttpOnly_") {
			return true
		}
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Count(line, "\t") >= 5 {
			return true
		}
	}
	return false
}

func (s *Server) handleImportCookieStoreHeader(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Target       string `json:"target"`        // URL or domain (required for header, optional fallback for json/netscape)
		Content      string `json:"content"`       // Raw pasted cookies (JSON / Netscape / Cookie Header)
		CookieHeader string `json:"cookie_header"` // Backward-compatible alias
		Path         string `json:"path"`
		Secure       bool   `json:"secure"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}

	raw := strings.TrimSpace(body.Content)
	if raw == "" {
		raw = strings.TrimSpace(body.CookieHeader)
	}
	if raw == "" {
		writeError(w, http.StatusBadRequest, "cookie content is required")
		return
	}

	targetDomain, derivedPath, isHTTPS := parseCookieTarget(body.Target)
	var entries []store.CookieStoreEntry
	var format string

	switch {
	case strings.HasPrefix(raw, "[") || strings.HasPrefix(raw, "{"):
		format = "json"
		var items []jsonImportCookie
		if strings.HasPrefix(raw, "[") {
			if err := json.Unmarshal([]byte(raw), &items); err != nil {
				writeError(w, http.StatusBadRequest, "invalid JSON cookie array: "+err.Error())
				return
			}
		} else {
			var wrapper struct {
				Cookies []jsonImportCookie `json:"cookies"`
			}
			if err := json.Unmarshal([]byte(raw), &wrapper); err != nil || len(wrapper.Cookies) == 0 {
				var single jsonImportCookie
				if err2 := json.Unmarshal([]byte(raw), &single); err2 != nil || single.Name == "" {
					writeError(w, http.StatusBadRequest, "invalid JSON cookie format")
					return
				}
				items = []jsonImportCookie{single}
			} else {
				items = wrapper.Cookies
			}
		}
		for _, item := range items {
			name := strings.TrimSpace(item.Name)
			if name == "" {
				continue
			}
			dom := normalizeTargetDomain(item.Domain)
			if dom == "" {
				dom = targetDomain
			}
			if dom == "" {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("cookie %q is missing domain", name))
				return
			}
			p := strings.TrimSpace(item.Path)
			if p == "" {
				p = "/"
			}
			hostOnly := !strings.HasPrefix(dom, ".")
			if item.HostOnly != nil {
				hostOnly = *item.HostOnly
			}
			var expiresAt int64
			if item.Session == nil || !*item.Session {
				if item.ExpirationDate != nil && *item.ExpirationDate > 0 {
					expiresAt = int64(*item.ExpirationDate)
				} else if item.Expires != nil && *item.Expires > 0 {
					expiresAt = int64(*item.Expires)
				}
			}
			entries = append(entries, store.CookieStoreEntry{
				CookieSourceID: id,
				Domain:         dom,
				Path:           p,
				Name:           name,
				Value:          item.Value,
				Secure:         item.Secure,
				HTTPOnly:       item.HTTPOnly,
				HostOnly:       hostOnly,
				ExpiresAt:      expiresAt,
			})
		}

	case isNetscapeCookieFormat(raw):
		format = "netscape"
		for _, line := range strings.Split(raw, "\n") {
			line = strings.TrimRight(line, "\r\n")
			if strings.TrimSpace(line) == "" {
				continue
			}
			httpOnly := false
			if strings.HasPrefix(line, "#HttpOnly_") {
				httpOnly = true
				line = strings.TrimPrefix(line, "#HttpOnly_")
			} else if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			parts := strings.SplitN(line, "\t", 7)
			if len(parts) < 6 {
				continue
			}
			dom := strings.TrimSpace(strings.ToLower(parts[0]))
			if dom == "" {
				dom = targetDomain
			}
			if dom == "" {
				continue
			}
			includeSubdomains := strings.EqualFold(strings.TrimSpace(parts[1]), "TRUE")
			p := strings.TrimSpace(parts[2])
			if p == "" {
				p = "/"
			}
			secure := strings.EqualFold(strings.TrimSpace(parts[3]), "TRUE")
			var expiresAt int64
			if expFloat, err := strconv.ParseFloat(strings.TrimSpace(parts[4]), 64); err == nil && expFloat > 0 {
				expiresAt = int64(expFloat)
			}
			name := strings.TrimSpace(parts[5])
			if name == "" {
				continue
			}
			val := ""
			if len(parts) >= 7 {
				val = parts[6]
			}
			entries = append(entries, store.CookieStoreEntry{
				CookieSourceID: id,
				Domain:         dom,
				Path:           p,
				Name:           name,
				Value:          val,
				Secure:         secure,
				HTTPOnly:       httpOnly,
				HostOnly:       !includeSubdomains,
				ExpiresAt:      expiresAt,
			})
		}

	default:
		format = "header"
		if targetDomain == "" {
			writeError(w, http.StatusBadRequest, "target domain or url is required for Cookie Header format")
			return
		}
		p := strings.TrimSpace(body.Path)
		if p == "" {
			p = derivedPath
		}
		secure := body.Secure || isHTTPS
		headerStr := raw
		if len(headerStr) >= 7 && strings.EqualFold(headerStr[:7], "cookie:") {
			headerStr = strings.TrimSpace(headerStr[7:])
		}
		headerStr = strings.ReplaceAll(headerStr, "\r\n", ";")
		headerStr = strings.ReplaceAll(headerStr, "\n", ";")
		for _, part := range strings.Split(headerStr, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			eq := strings.IndexByte(part, '=')
			if eq <= 0 {
				continue
			}
			name := strings.TrimSpace(part[:eq])
			val := strings.TrimSpace(part[eq+1:])
			if name == "" {
				continue
			}
			entries = append(entries, store.CookieStoreEntry{
				CookieSourceID: id,
				Domain:         targetDomain,
				Path:           p,
				Name:           name,
				Value:          val,
				Secure:         secure,
			})
		}
	}

	if len(entries) == 0 {
		writeError(w, http.StatusBadRequest, "no valid cookies found in input")
		return
	}

	domainSet := make(map[string]struct{})
	for i := range entries {
		if err := s.store.UpsertCookieStoreEntry(&entries[i]); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		domainSet[entries[i].Domain] = struct{}{}
	}
	domains := make([]string, 0, len(domainSet))
	for d := range domainSet {
		domains = append(domains, d)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"imported": len(entries),
		"format":   format,
		"domains":  domains,
	})
}

func normalizeTargetDomain(raw string) string {
	d, _, _ := parseCookieTarget(raw)
	if d != "" {
		return d
	}
	return strings.TrimSpace(strings.ToLower(raw))
}

func parseCookieTarget(raw string) (domain string, path string, isHTTPS bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "/", false
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			p := u.EscapedPath()
			if p == "" {
				p = "/"
			}
			return strings.ToLower(u.Hostname()), p, strings.EqualFold(u.Scheme, "https")
		}
	}
	return strings.ToLower(s), "/", false
}

// --- Envs ---

func (s *Server) handleListEnvs(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListEnvs()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []store.Env{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateEnv(w http.ResponseWriter, r *http.Request) {
	var e store.Env
	if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if err := s.store.CreateEnv(&e); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, e)
}

func (s *Server) handleUpdateEnv(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var e store.Env
	if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	e.ID = id
	if err := s.store.UpdateEnv(&e); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "env not found")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "conflict: env has been modified by another client, please reload and try again")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) handleDeleteEnv(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.DeleteEnv(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "env not found")
			return
		}
		if errors.Is(err, store.ErrEnvInUse) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// --- Assertions ---

func (s *Server) handleListAssertions(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListAssertions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []store.Assertion{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateAssertion(w http.ResponseWriter, r *http.Request) {
	var a store.Assertion
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if err := s.store.CreateAssertion(&a); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

func (s *Server) handleUpdateAssertion(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var a store.Assertion
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	a.ID = id
	if err := s.store.UpdateAssertion(&a); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "assertion not found")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "conflict: assertion has been modified by another client, please reload and try again")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) handleDeleteAssertion(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.DeleteAssertion(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "assertion not found")
			return
		}
		if errors.Is(err, store.ErrAssertionInUse) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// --- Templates ---

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListTemplates()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []store.Template{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateTemplate(w http.ResponseWriter, r *http.Request) {
	var tpl store.Template
	if err := json.NewDecoder(r.Body).Decode(&tpl); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if err := s.store.CreateTemplate(&tpl); err != nil {
		if errors.Is(err, store.ErrDuplicateName) {
			if existing, lookupErr := s.store.GetTemplateByName(tpl.Name); lookupErr == nil {
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":       fmt.Sprintf("template %q already exists", existing.Name),
					"code":        "duplicate_name",
					"existing_id": existing.ID,
					"existing":    existing,
				})
				return
			}
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, tpl)
}

func (s *Server) handleUpdateTemplate(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var tpl store.Template
	if err := json.NewDecoder(r.Body).Decode(&tpl); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	tpl.ID = id
	if err := s.store.UpdateTemplate(&tpl); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "template not found")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "conflict: template has been modified by another client, please reload and try again")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, tpl)
}

func (s *Server) handleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.DeleteTemplate(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "template not found")
			return
		}
		if errors.Is(err, store.ErrTemplateInUse) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

type importQDRequest struct {
	SourceType string `json:"source_type"` // "content" | "url" | "repo_item"
	Content    string `json:"content"`
	URL        string `json:"url"`
	RepoURL    string `json:"repo_url"`
	ItemKey    string `json:"item_key"`
	Name       string `json:"name"`
	Author     string `json:"author"`
	Comments   string `json:"comments"`
	CommentURL string `json:"commenturl"`
}

func (s *Server) handleImportQDTemplate(w http.ResponseWriter, r *http.Request) {
	var req importQDRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}

	opts := qdimport.ConvertOptions{
		Name:       strings.TrimSpace(req.Name),
		Author:     strings.TrimSpace(req.Author),
		Comments:   strings.TrimSpace(req.Comments),
		URL:        strings.TrimSpace(req.URL),
		CommentURL: strings.TrimSpace(req.CommentURL),
	}

	var rawBytes []byte
	sourceType := strings.ToLower(strings.TrimSpace(req.SourceType))
	if sourceType == "" {
		if strings.TrimSpace(req.Content) != "" {
			sourceType = "content"
		} else if strings.TrimSpace(req.URL) != "" {
			sourceType = "url"
		}
	}

	switch sourceType {
	case "repo_item":
		if strings.TrimSpace(req.ItemKey) == "" {
			writeError(w, http.StatusBadRequest, "item_key is required for repo_item import")
			return
		}
		repoURL := strings.TrimSpace(req.RepoURL)
		if repoURL == "" {
			repoURL = qdimport.DefaultRepoURL
		}
		hist, rawBase, err := qdimport.FetchRepoHistory(r.Context(), repoURL)
		if err != nil {
			writeError(w, http.StatusBadGateway, "failed to fetch repository: "+err.Error())
			return
		}
		item, ok := hist.Har[req.ItemKey]
		if !ok {
			writeError(w, http.StatusNotFound, "template not found in repository: "+req.ItemKey)
			return
		}
		if opts.Name == "" {
			if item.Name != "" {
				opts.Name = item.Name
			} else {
				opts.Name = req.ItemKey
			}
		}
		if opts.Author == "" {
			opts.Author = item.Author
		}
		if opts.Comments == "" {
			opts.Comments = item.Comments
		}
		if opts.URL == "" {
			opts.URL = item.URL
		}
		if opts.CommentURL == "" {
			opts.CommentURL = item.CommentURL
		}

		if strings.TrimSpace(item.Content) != "" {
			rawBytes = []byte(item.Content)
		} else {
			targetURL := strings.TrimSpace(item.URL)
			if targetURL == "" && item.Filename != "" && rawBase != "" {
				targetURL = rawBase + url.PathEscape(item.Filename)
			}
			if targetURL == "" {
				writeError(w, http.StatusBadRequest, "repository item has neither content nor downloadable URL")
				return
			}
			fetched, _, err := qdimport.FetchHARFromURL(r.Context(), targetURL)
			if err != nil {
				writeError(w, http.StatusBadGateway, "failed to fetch HAR from repository: "+err.Error())
				return
			}
			rawBytes = fetched
		}

	case "url":
		fetched, resolvedURL, err := qdimport.FetchHARFromURL(r.Context(), req.URL)
		if err != nil {
			writeError(w, http.StatusBadGateway, "failed to fetch HAR from URL: "+err.Error())
			return
		}
		rawBytes = fetched
		opts.URL = resolvedURL
		if opts.Name == "" {
			opts.Name = deriveNameFromURL(resolvedURL)
		}

	case "content":
		rawBytes = []byte(req.Content)

	default:
		writeError(w, http.StatusBadRequest, "unsupported source_type: "+req.SourceType)
		return
	}

	entries, err := qdimport.ParseHAR(rawBytes)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := qdimport.ConvertHAR(entries, opts)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleListQDRepo(w http.ResponseWriter, r *http.Request) {
	repoURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if repoURL == "" {
		repoURL = qdimport.DefaultRepoURL
	}
	hist, rawBase, err := qdimport.FetchRepoHistory(r.Context(), repoURL)
	if err != nil {
		writeError(w, http.StatusBadGateway, "failed to fetch repository: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":  hist.Version,
		"repo_url": repoURL,
		"raw_base": rawBase,
		"items":    qdimport.SummarizeRepoHistory(hist),
	})
}

func deriveNameFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	p := strings.TrimRight(u.Path, "/")
	if idx := strings.LastIndex(p, "/"); idx >= 0 {
		p = p[idx+1:]
	}
	if unesc, err := url.PathUnescape(p); err == nil {
		p = unesc
	}
	p = strings.TrimSuffix(p, ".har")
	p = strings.TrimSuffix(p, ".json")
	return strings.TrimSpace(p)
}

// --- Tasks ---

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListTasks()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []store.Task{}
	}
	if s.scheduler != nil {
		nextTimes := s.scheduler.NextRunTimes()
		for i := range items {
			if next, ok := nextTimes[items[i].ID]; ok {
				t := next
				items[i].NextRunAt = &t
			}
		}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var t store.Task
	// Default FollowRedirects, Enabled, CacheCookie, and MaxRetries (-1 = unlimited until next cron)
	t.FollowRedirects = true
	t.Enabled = true
	t.CacheCookie = true
	t.MaxRetries = -1
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if err := s.store.CreateTask(&t); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.scheduler != nil {
		_ = s.scheduler.Reload()
	}
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	existing, err := s.store.GetTask(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	existing.UpdatedAt = time.Time{}
	if err := json.NewDecoder(r.Body).Decode(&existing); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	existing.ID = id
	if err := s.store.UpdateTask(&existing); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "conflict: task has been modified by another client, please reload and try again")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.scheduler != nil {
		_ = s.scheduler.Reload()
	}
	if !existing.Enabled {
		s.cancelTaskRuns(id)
	}
	writeJSON(w, http.StatusOK, existing)
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	files, _ := s.store.ListTaskLogScreenshots(id)
	if err := s.store.DeleteTask(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.runner.DeleteScreenshots(files)
	if s.scheduler != nil {
		_ = s.scheduler.Reload()
	}
	s.cancelTaskRuns(id)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) cancelTaskRuns(taskIDs ...int64) {
	for _, id := range taskIDs {
		if s.scheduler != nil {
			s.scheduler.CancelTask(id)
		}
		if s.runner != nil {
			s.runner.CancelTask(id)
		}
	}
}

func (s *Server) handleGetTaskCachedCookie(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	task, err := s.store.GetTask(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	csID, cookiesJSON, stale, err := s.store.GetTaskCookieCache(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var payload any
	if cookiesJSON != "" {
		if err := json.Unmarshal([]byte(cookiesJSON), &payload); err != nil {
			payload = nil
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task_id":                 task.ID,
		"task_name":               task.Name,
		"cache_cookie":            task.CacheCookie,
		"has_cached_cookie":       cookiesJSON != "",
		"cached_cookie_source_id": csID,
		"stale":                   stale,
		"payload":                 payload,
		"raw_json":                cookiesJSON,
	})
}

func (s *Server) handleClearTaskCachedCookie(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.store.GetTask(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.store.ClearTaskCookieCache(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cleared": true})
}

func (s *Server) handleRunTask(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	debugParam := strings.TrimSpace(r.URL.Query().Get("debug"))
	debug := debugParam == "true" || debugParam == "1"
	logEntry, err := s.runner.RunTaskWithConfig(r.Context(), id, "manual", runner.RunOptions{
		Debug:       debug,
		BypassQueue: true,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, logEntry)
}

func (s *Server) handleRunTasksBatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TaskIDs []int64 `json:"task_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if len(req.TaskIDs) == 0 {
		writeError(w, http.StatusBadRequest, "task_ids must not be empty")
		return
	}
	queued, status := s.runner.EnqueueBatch(req.TaskIDs, false)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"queued":  queued,
		"pending": status.Pending,
		"running": status.Running,
	})
}

func (s *Server) handleBatchRunStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.runner.QueueStatus())
}

func (s *Server) handleBatchTasks(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TaskIDs []int64 `json:"task_ids"`
		Action  string  `json:"action"`
		Tag     string  `json:"tag"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if len(req.TaskIDs) == 0 {
		writeError(w, http.StatusBadRequest, "task_ids must not be empty")
		return
	}

	var updated int64
	var err error
	switch req.Action {
	case "enable":
		updated, err = s.store.BatchSetTasksEnabled(req.TaskIDs, true)
		if err == nil && s.scheduler != nil {
			_ = s.scheduler.Reload()
		}
	case "disable":
		updated, err = s.store.BatchSetTasksEnabled(req.TaskIDs, false)
		if err == nil {
			if s.scheduler != nil {
				_ = s.scheduler.Reload()
			}
			s.cancelTaskRuns(req.TaskIDs...)
		}
	case "add_tag":
		updated, err = s.store.BatchUpdateTaskTag(req.TaskIDs, req.Tag, true)
	case "remove_tag":
		updated, err = s.store.BatchUpdateTaskTag(req.TaskIDs, req.Tag, false)
	default:
		writeError(w, http.StatusBadRequest, "invalid action: must be enable, disable, add_tag, or remove_tag")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"updated": updated})
}

// --- Saved Filters ---

func (s *Server) handleListSavedFilters(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListSavedFilters()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []store.SavedFilter{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateSavedFilter(w http.ResponseWriter, r *http.Request) {
	var f store.SavedFilter
	if err := json.NewDecoder(r.Body).Decode(&f); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if err := s.store.CreateSavedFilter(&f); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, f)
}

func (s *Server) handleDeleteSavedFilter(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.DeleteSavedFilter(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "saved filter not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// --- Logs ---

func (s *Server) handleListLogs(w http.ResponseWriter, r *http.Request) {
	var taskID int64
	if raw := r.URL.Query().Get("task_id"); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
			taskID = v
		}
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			limit = v
		}
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	if rawPage := r.URL.Query().Get("page"); rawPage != "" {
		page := 1
		if v, err := strconv.Atoi(rawPage); err == nil && v > 0 {
			page = v
		}
		offset := (page - 1) * limit
		items, total, err := s.store.ListTaskLogsPage(taskID, limit, offset)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if items == nil {
			items = []store.TaskLog{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items": items,
			"total": total,
			"page":  page,
			"limit": limit,
		})
		return
	}

	offset := 0
	if rawOffset := r.URL.Query().Get("offset"); rawOffset != "" {
		if v, err := strconv.Atoi(rawOffset); err == nil && v > 0 {
			offset = v
		}
	}
	items, _, err := s.store.ListTaskLogsPage(taskID, limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []store.TaskLog{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleGetLog(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := s.store.GetTaskLog(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "log not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleGetLogScreenshot(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := s.store.GetTaskLog(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "log not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if strings.TrimSpace(item.Screenshot) == "" {
		writeError(w, http.StatusNotFound, "screenshot not found")
		return
	}
	filePath := s.runner.ScreenshotFilePath(item.Screenshot)
	if filePath == "" {
		writeError(w, http.StatusNotFound, "screenshot not found")
		return
	}
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
		writeError(w, http.StatusNotFound, "screenshot not found")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeFile(w, r, filePath)
}

func (s *Server) handleClearLogs(w http.ResponseWriter, r *http.Request) {
	var taskID int64
	if raw := r.URL.Query().Get("task_id"); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
			taskID = v
		}
	}
	files, _ := s.store.ListTaskLogScreenshots(taskID)
	if err := s.store.ClearTaskLogs(taskID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.runner.DeleteScreenshots(files)
	writeJSON(w, http.StatusOK, map[string]bool{"cleared": true})
}

// --- Settings ---

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.GetSettings()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.runner != nil {
		cfg.DetectedBunPath = s.runner.DetectedBunPath()
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var cfg store.Settings
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if err := s.store.SaveSettings(cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	saved, err := s.store.GetSettings()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if saved.LogRetentionDays > 0 {
		_, _ = s.store.PruneTaskLogs(saved.LogRetentionDays)
	}
	if s.runner != nil {
		s.runner.SetMaxConcurrency(saved.MaxConcurrentTasks)
		saved.DetectedBunPath = s.runner.DetectedBunPath()
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleTestTelegram(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.GetSettings()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	msg := fmt.Sprintf("🔔 qdgo test notification at %s", time.Now().Format(time.RFC3339))
	if err := s.notifier.Send(r.Context(), cfg, msg); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"sent": true})
}

func (s *Server) handleTestBrowserCDP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BrowserCDPURL string `json:"browser_cdp_url"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	cdpURL := strings.TrimSpace(body.BrowserCDPURL)
	if cdpURL == "" {
		cfg, _ := s.store.GetSettings()
		cdpURL = strings.TrimSpace(cfg.BrowserCDPURL)
	}
	info, err := runner.TestBrowserCDP(r.Context(), cdpURL)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"product":          info.Product,
		"protocol_version": info.ProtocolVersion,
		"user_agent":       info.UserAgent,
	})
}

func (s *Server) handleDetectBun(w http.ResponseWriter, r *http.Request) {
	dataDir := ""
	if s.runner != nil {
		dataDir = s.runner.DataDir()
	}
	runtimes := runner.DetectBunRuntimes(dataDir)
	if runtimes == nil {
		runtimes = []runner.BunRuntimeInfo{}
	}
	detectedPath := ""
	if len(runtimes) > 0 {
		detectedPath = runtimes[0].Path
	}
	if s.runner != nil {
		s.runner.SetDetectedBunPath(detectedPath)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"runtimes":          runtimes,
		"detected_bun_path": detectedPath,
	})
}

func (s *Server) handleDownloadBun(w http.ResponseWriter, r *http.Request) {
	dataDir := ""
	if s.runner != nil {
		dataDir = s.runner.DataDir()
	}
	info, err := runner.DownloadBun(r.Context(), dataDir, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if s.runner != nil {
		s.runner.SetDetectedBunPath(info.Path)
	}
	if cfg, err := s.store.GetSettings(); err == nil {
		cfg.BunPath = info.Path
		_ = s.store.SaveSettings(cfg)
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleListAIModels(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AIBaseURL  string `json:"ai_base_url"`
		AIAPIToken string `json:"ai_api_token"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	cfg, _ := s.store.GetSettings()
	baseURL := strings.TrimSpace(body.AIBaseURL)
	if baseURL == "" {
		baseURL = cfg.AIBaseURL
	}
	apiToken := strings.TrimSpace(body.AIAPIToken)
	if apiToken == "" && strings.TrimSpace(body.AIBaseURL) == "" {
		apiToken = cfg.AIAPIToken
	}

	models, err := runner.ListAIModels(r.Context(), baseURL, apiToken)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"models": models,
	})
}

func (s *Server) handleTestAIModel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AIBaseURL  string `json:"ai_base_url"`
		AIAPIToken string `json:"ai_api_token"`
		AIModelID  string `json:"ai_model_id"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	cfg, _ := s.store.GetSettings()
	baseURL := strings.TrimSpace(body.AIBaseURL)
	if baseURL == "" {
		baseURL = cfg.AIBaseURL
	}
	apiToken := strings.TrimSpace(body.AIAPIToken)
	if apiToken == "" && strings.TrimSpace(body.AIBaseURL) == "" {
		apiToken = cfg.AIAPIToken
	}
	modelID := strings.TrimSpace(body.AIModelID)
	if modelID == "" {
		modelID = cfg.AIModelID
	}

	reply, err := runner.TestAIModel(r.Context(), baseURL, apiToken, modelID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"reply": reply,
	})
}

// --- Helpers ---

func parseID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("invalid id")
	}
	return id, nil
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Mcp-Session-Id")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
