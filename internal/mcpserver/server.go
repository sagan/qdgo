package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/sagan/qdgo/internal/cloudcookie"
	"github.com/sagan/qdgo/internal/notify"
	"github.com/sagan/qdgo/internal/runner"
	"github.com/sagan/qdgo/internal/scheduler"
	"github.com/sagan/qdgo/internal/store"
)

type Dependencies struct {
	Store     *store.Store
	Runner    *runner.Runner
	Scheduler *scheduler.Scheduler
	Notifier  *notify.TelegramNotifier
	Version   string
}

const mcpInstructions = `qdgo is a self-hosted scheduled HTTP automation and check-in runner.

## Core Data Model & Setup Order
1. **Cookie Sources** (optional):
   - "cloudcookie": connects to a CloudCookie server (use inspect_cloudcookie_slots to verify active slots). Supports slot: 0 = auto-select the slot with the newest matching cookies for the task URL on every run (no slot memory/rotation), >= 1 = specific slot, -1 = use all cookie slots (picks the slot with the newest matching cookies on first run, remembers it on success, and automatically rotates to the next slot on failure).
   - "cookie_store": built-in domain-scoped cookie jar (manage entries with add_cookie_store_entry / list_cookie_store_entries / delete_cookie_store_entry).
2. **Envs** (optional): Key-value variable stores (create_env / update_env / list_envs).
   - Tasks also support a task-scope env field in .env format (KEY=VALUE lines), which is merged with and overrides the Profile's Env.
   - If a task has url set, it is expanded once via envsubst and automatically written into the effective URL env variable.
   - In "url" tasks, variables are substituted in URL, body, and headers using $VAR or ${VAR} (envsubst) syntax.
   - In "js" tasks, variables are exposed via the "process.env" object.
3. **Profiles** (required for tasks): Define the HTTP client identity—TLS/HTTP2 fingerprint (see list_tls_profiles), User-Agent, Accept-Language, optional proxy_url, cookie_source_id, and env_id.
4. **Assertions** (optional, reusable): Validate HTTP responses via status_codes (e.g. "200-299" or "200,302"), body_regex, body_not_regex, and header_regex.
5. **Templates** (optional, reusable): Reusable task property units (list_templates / create_template / update_template / delete_template). Currently supports "js" templates (script, note, full_runtime). Declare required variables in script header JSDoc block "@param" directives. Use "process.env" to access variables at runtime. The current task resolved "url" (if defined) is available at "process.env.URL". To provide better compatibility across runtimes, it's recommended to add a minimal "process.env" polyfill in the script.

Sample js template script:
>>>
/**
 * Sample Site Checkin Task
 *
 * @param {string} pass - The password
 * @param {string} user - The username
 */

(async () => {
  globalThis.process = globalThis.process || {};
  process.env = process.env || {};

  const pass = process.env.pass ?? "";
  const user = process.env.user ?? "";
  const res = await fetch(process.env.URL, { method: "POST", body: JSON.stringify({ user, pass }) });
  console.log("status:", res.status);
  return res.ok ? 0 : 1;
})();
<<<

Sample js template script in full_runtime mode:
>>>
import puppeteer from "puppeteer-core";

export default async function () {
  const browser = await puppeteer.connect({
    browserURL: process.env.CDP_URL,
  });

  const [page] = await browser.pages();
  await page.goto(process.env.URL);

  const html = await page.content();
  console.log(html);

  await browser.disconnect();
  return 0;
}
<<<

6. **Tasks**:
   - "url" tasks: execute a single HTTP request (url, method, body) and validate with an optional assertion_id.
   - "js" tasks: execute a JavaScript workflow (script, or template_id to reuse a JS template) with fetch() (using the profile's TLS/HTTP2 fingerprint, default request headers, proxy, and cookies), URL, URLSearchParams, Headers, crypto (Web Crypto API: getRandomValues, randomUUID, subtle), TextEncoder/TextDecoder, console, setTimeout/clearTimeout, btoa/atob, env, profile, and task globals; return 0 (or resolve) for success, non-zero (or reject/throw) for failure, or return an object { exit_status?: number, update_env?: Record<string, string>, update_cookies?: boolean, clear_cookies?: boolean } (exit_status defaults to 0; update_env merges key/value pairs into the task's env; update_cookies: true persists cookies from fetch()-visited URLs in the CookieJar into the task's cached cookies for subsequent runs even without CloudCookie; clear_cookies: true clears cached cookies and cached_cookie_source_id so the next run reloads fresh cookies from the Cookie Source). Top-level await and return work via an automatic async IIFE wrapper workaround, though writing an explicit async IIFE ((async () => { ... })()) is still recommended for portability. Each JS task run uses an isolated per-execution in-memory CookieJar seeded from the task's self-cached cookies (if present) or the profile's Cookie Source; Set-Cookie headers from fetch() responses automatically update this CookieJar for subsequent fetch() calls in the same run (unless a fetch() explicitly sets a Cookie header), and are persisted when update_cookies: true is returned.
   - "js" tasks with full_runtime: true (can be set on the Task or inherited from its Template): executes in a full Bun JavaScript runtime environment instead of the built-in lightweight engine. You can import or require any npm package in the script (e.g. "import puppeteer from 'puppeteer-core';"), and qdgo will automatically detect and install dependencies at runtime before bundling and executing the script. The configured real browser CDP endpoint is exposed via "process.env.CDP_URL", allowing scripts to control a real browser (e.g. "puppeteer.connect({ browserURL: process.env.CDP_URL, defaultViewport: null })") to open pages, click buttons, and perform interactive check-ins. In full_runtime mode, fetch() is polyfilled to route through qdgo's backend TLS/proxy/cookie engine. The CDP_URL is also proxified to inject the proxy & cookies. The same top-level return / { exit_status, update_env, update_cookies, clear_cookies } conventions still works, but it's recommended to write ES Module and export default function and return result in function instead.
   - Built-in OCR endpoint ("process.env.OCR_URL"): available in both standard and full_runtime "js" tasks. It points to a per-run local HTTP service (with dynamic auth token) backed by the multimodal LLM configured in AI Settings. Send a POST or PUT request via fetch(process.env.OCR_URL, { method: "POST", body: ... }) with an image URL, a data URL (data:[<media-type>][;base64],<data>), raw binary image bytes (e.g. Uint8Array/ArrayBuffer), or base64-encoded image string in the request body; the response body is the recognized text (text/plain).
   - cron_expr: 5-field cron supporting OpenBSD (~, A~B) and Jenkins (H, H(A-B)) randomized tokens (default "~ 8 * * *" = random minute at 08:xx).
   - Creating, updating, or deleting a task automatically reloads the scheduler.

## Recommended Workflow
- Inspect existing resources first (list_profiles, list_cookie_sources, list_envs, list_assertions, list_templates, list_tasks) before creating duplicates.
- After creating or modifying a task, run it immediately with run_task to verify behavior, and check list_task_logs for execution history.
- Use get_settings / update_settings / test_telegram for global Telegram notifications, and per-task notify_policy ("inherit" | "always" | "on_failure" | "never") to override.`

func NewMCPServer(deps Dependencies) *server.MCPServer {
	s := server.NewMCPServer("qdgo", deps.Version,
		server.WithToolCapabilities(false),
		server.WithInstructions(mcpInstructions),
	)

	// --- TLS Profiles ---
	s.AddTool(mcp.NewTool("list_tls_profiles",
		mcp.WithDescription("List available browser TLS/HTTP2 fingerprint profiles"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return jsonResult(runner.AvailableTLSProfiles())
	})

	// --- Profiles ---
	s.AddTool(mcp.NewTool("list_profiles",
		mcp.WithDescription("List all Profiles"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		items, err := deps.Store.ListProfiles()
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(items)
	})

	s.AddTool(mcp.NewTool("create_profile",
		mcp.WithDescription("Create a new Profile"),
		mcp.WithString("name", mcp.Required(), mcp.Description("Unique profile name")),
		mcp.WithString("description", mcp.Description("Optional description")),
		mcp.WithString("tls_profile", mcp.Description("TLS profile ID, default latest")),
		mcp.WithString("user_agent", mcp.Description("Custom User-Agent (empty = auto-match Windows 11 Chrome)")),
		mcp.WithString("accept_language", mcp.Description("Accept-Language header, default en-US,en;q=0.9")),
		mcp.WithNumber("cookie_source_id", mcp.Description("Optional Cookie Source ID")),
		mcp.WithNumber("env_id", mcp.Description("Optional Env ID")),
		mcp.WithString("proxy_url", mcp.Description("Optional HTTP/SOCKS5 proxy URL")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		p := store.Profile{
			Name:           req.GetString("name", ""),
			Description:    req.GetString("description", ""),
			TLSProfile:     req.GetString("tls_profile", "latest"),
			UserAgent:      req.GetString("user_agent", ""),
			AcceptLanguage: req.GetString("accept_language", "en-US,en;q=0.9"),
			ProxyURL:       req.GetString("proxy_url", ""),
		}
		if csID := req.GetInt("cookie_source_id", 0); csID > 0 {
			v := int64(csID)
			p.DefaultCookieSourceID = &v
		}
		if envID := req.GetInt("env_id", 0); envID > 0 {
			v := int64(envID)
			p.EnvID = &v
		}
		if err := deps.Store.CreateProfile(&p); err != nil {
			return errResult(err), nil
		}
		return jsonResult(p)
	})

	s.AddTool(mcp.NewTool("update_profile",
		mcp.WithDescription("Update an existing Profile"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Profile ID")),
		mcp.WithString("name", mcp.Description("Profile name")),
		mcp.WithString("description", mcp.Description("Description")),
		mcp.WithString("tls_profile", mcp.Description("TLS profile ID")),
		mcp.WithString("user_agent", mcp.Description("Custom User-Agent")),
		mcp.WithString("accept_language", mcp.Description("Accept-Language")),
		mcp.WithNumber("cookie_source_id", mcp.Description("Cookie Source ID (0 to clear)")),
		mcp.WithNumber("env_id", mcp.Description("Env ID (0 to clear)")),
		mcp.WithString("proxy_url", mcp.Description("Proxy URL")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := int64(req.GetInt("id", 0))
		p, err := deps.Store.GetProfile(id)
		if err != nil {
			return errResult(err), nil
		}
		args := req.GetArguments()
		if _, ok := args["name"]; ok {
			p.Name = req.GetString("name", p.Name)
		}
		if _, ok := args["description"]; ok {
			p.Description = req.GetString("description", p.Description)
		}
		if _, ok := args["tls_profile"]; ok {
			p.TLSProfile = req.GetString("tls_profile", p.TLSProfile)
		}
		if _, ok := args["user_agent"]; ok {
			p.UserAgent = req.GetString("user_agent", p.UserAgent)
		}
		if _, ok := args["accept_language"]; ok {
			p.AcceptLanguage = req.GetString("accept_language", p.AcceptLanguage)
		}
		if _, ok := args["cookie_source_id"]; ok {
			csID := req.GetInt("cookie_source_id", 0)
			if csID <= 0 {
				p.DefaultCookieSourceID = nil
			} else {
				v := int64(csID)
				p.DefaultCookieSourceID = &v
			}
		}
		if _, ok := args["env_id"]; ok {
			envID := req.GetInt("env_id", 0)
			if envID <= 0 {
				p.EnvID = nil
			} else {
				v := int64(envID)
				p.EnvID = &v
			}
		}
		if _, ok := args["proxy_url"]; ok {
			p.ProxyURL = req.GetString("proxy_url", p.ProxyURL)
		}
		if err := deps.Store.UpdateProfile(&p); err != nil {
			return errResult(err), nil
		}
		return jsonResult(p)
	})

	s.AddTool(mcp.NewTool("delete_profile",
		mcp.WithDescription("Delete a profile (fails if any tasks are using it or it is the last remaining profile)"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Profile ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := int64(req.GetInt("id", 0))
		if err := deps.Store.DeleteProfile(id); err != nil {
			return errResult(err), nil
		}
		if deps.Scheduler != nil {
			_ = deps.Scheduler.Reload()
		}
		return jsonResult(map[string]any{"deleted": true, "id": id})
	})

	// --- Cookies ---
	s.AddTool(mcp.NewTool("list_cookie_sources",
		mcp.WithDescription("List all configured cookie sources (CloudCookie or static)"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		items, err := deps.Store.ListCookieSources()
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(items)
	})

	s.AddTool(mcp.NewTool("create_cookie_source",
		mcp.WithDescription("Create a new cookie source (cloudcookie or cookie_store)"),
		mcp.WithString("name", mcp.Required(), mcp.Description("Unique cookie source name")),
		mcp.WithString("description", mcp.Description("Optional description")),
		mcp.WithString("type", mcp.Description("cloudcookie (default) or cookie_store")),
		mcp.WithString("server_url", mcp.Description("CloudCookie server URL")),
		mcp.WithString("e2e_key", mcp.Description("CloudCookie 64-char hex root key")),
		mcp.WithNumber("slot", mcp.Description("CloudCookie slot (-1 = all slots rotating on failure, 0 = auto-select newest cookies for URL each run, >= 1 = specific slot)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cs := store.CookieSource{
			Name:        req.GetString("name", ""),
			Description: req.GetString("description", ""),
			Type:        req.GetString("type", "cloudcookie"),
			ServerURL:   req.GetString("server_url", ""),
			E2EKey:      req.GetString("e2e_key", ""),
			Slot:        int32(req.GetInt("slot", 0)),
		}
		if err := deps.Store.CreateCookieSource(&cs); err != nil {
			return errResult(err), nil
		}
		return jsonResult(cs)
	})

	s.AddTool(mcp.NewTool("list_cookie_store_entries",
		mcp.WithDescription("List domain-scoped cookies stored in a built-in Cookie Store"),
		mcp.WithNumber("cookie_source_id", mcp.Required(), mcp.Description("Cookie source ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		entries, err := deps.Store.ListCookieStoreEntries(int64(req.GetInt("cookie_source_id", 0)))
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(entries)
	})

	s.AddTool(mcp.NewTool("add_cookie_store_entry",
		mcp.WithDescription("Add or update a domain-scoped cookie in a built-in Cookie Store"),
		mcp.WithNumber("cookie_source_id", mcp.Required(), mcp.Description("Cookie source ID")),
		mcp.WithString("domain", mcp.Required(), mcp.Description("Cookie domain (e.g. example.com or .example.com)")),
		mcp.WithString("name", mcp.Required(), mcp.Description("Cookie name")),
		mcp.WithString("value", mcp.Required(), mcp.Description("Cookie value")),
		mcp.WithString("path", mcp.Description("Cookie path, default /")),
		mcp.WithBoolean("secure", mcp.Description("Require HTTPS")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		e := store.CookieStoreEntry{
			CookieSourceID: int64(req.GetInt("cookie_source_id", 0)),
			Domain:         req.GetString("domain", ""),
			Path:           req.GetString("path", "/"),
			Name:           req.GetString("name", ""),
			Value:          req.GetString("value", ""),
			Secure:         req.GetBool("secure", false),
		}
		if err := deps.Store.UpsertCookieStoreEntry(&e); err != nil {
			return errResult(err), nil
		}
		return jsonResult(e)
	})

	s.AddTool(mcp.NewTool("delete_cookie_store_entry",
		mcp.WithDescription("Delete a cookie entry from a built-in Cookie Store"),
		mcp.WithNumber("cookie_source_id", mcp.Required(), mcp.Description("Cookie source ID")),
		mcp.WithNumber("entry_id", mcp.Required(), mcp.Description("Cookie entry ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		csID := int64(req.GetInt("cookie_source_id", 0))
		entryID := int64(req.GetInt("entry_id", 0))
		if err := deps.Store.DeleteCookieStoreEntry(csID, entryID); err != nil {
			return errResult(err), nil
		}
		return jsonResult(map[string]any{"deleted": true})
	})

	s.AddTool(mcp.NewTool("delete_cookie_source",
		mcp.WithDescription("Delete a cookie source"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Cookie source ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := int64(req.GetInt("id", 0))
		if err := deps.Store.DeleteCookieSource(id); err != nil {
			return errResult(err), nil
		}
		return jsonResult(map[string]any{"deleted": true, "id": id})
	})

	s.AddTool(mcp.NewTool("inspect_cloudcookie_slots",
		mcp.WithDescription("Connect to a CloudCookie source and list its active browser slots"),
		mcp.WithNumber("cookie_source_id", mcp.Required(), mcp.Description("Cookie source ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cs, err := deps.Store.GetCookieSource(int64(req.GetInt("cookie_source_id", 0)))
		if err != nil {
			return errResult(err), nil
		}
		if cs.Type != "cloudcookie" {
			return errResult(fmt.Errorf("cookie source %d is type %q, not cloudcookie", cs.ID, cs.Type)), nil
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
			return errResult(err), nil
		}
		slots, err := cc.ListSlots(ctx, true)
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(map[string]any{
			"client_id": cc.ClientID(),
			"slots":     slots,
		})
	})

	// --- Envs ---
	s.AddTool(mcp.NewTool("list_envs",
		mcp.WithDescription("List all Envs (key-value variable stores)"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		items, err := deps.Store.ListEnvs()
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(items)
	})

	s.AddTool(mcp.NewTool("create_env",
		mcp.WithDescription("Create a new Env key-value variable store"),
		mcp.WithString("name", mcp.Required(), mcp.Description("Unique env name")),
		mcp.WithString("description", mcp.Description("Optional description")),
		mcp.WithObject("vars", mcp.Description("Key-value map of variables (map[string]string)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		e := store.Env{
			Name:        req.GetString("name", ""),
			Description: req.GetString("description", ""),
			Vars:        parseStringMapArg(req.GetArguments()["vars"]),
		}
		if err := deps.Store.CreateEnv(&e); err != nil {
			return errResult(err), nil
		}
		return jsonResult(e)
	})

	s.AddTool(mcp.NewTool("update_env",
		mcp.WithDescription("Update an existing Env"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Env ID")),
		mcp.WithString("name", mcp.Description("Env name")),
		mcp.WithString("description", mcp.Description("Description")),
		mcp.WithObject("vars", mcp.Description("Key-value map of variables (replaces existing vars if provided)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := int64(req.GetInt("id", 0))
		e, err := deps.Store.GetEnv(id)
		if err != nil {
			return errResult(err), nil
		}
		args := req.GetArguments()
		if _, ok := args["name"]; ok {
			e.Name = req.GetString("name", e.Name)
		}
		if _, ok := args["description"]; ok {
			e.Description = req.GetString("description", e.Description)
		}
		if rawVars, ok := args["vars"]; ok {
			e.Vars = parseStringMapArg(rawVars)
		}
		if err := deps.Store.UpdateEnv(&e); err != nil {
			return errResult(err), nil
		}
		return jsonResult(e)
	})

	s.AddTool(mcp.NewTool("delete_env",
		mcp.WithDescription("Delete an Env"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Env ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := int64(req.GetInt("id", 0))
		if err := deps.Store.DeleteEnv(id); err != nil {
			return errResult(err), nil
		}
		return jsonResult(map[string]any{"deleted": true, "id": id})
	})

	// --- Assertions---
	s.AddTool(mcp.NewTool("list_assertions",
		mcp.WithDescription("List all reusable assertion rules (Assertions)"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		items, err := deps.Store.ListAssertions()
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(items)
	})

	s.AddTool(mcp.NewTool("create_assertion",
		mcp.WithDescription("Create a reusable assertion rule"),
		mcp.WithString("name", mcp.Required(), mcp.Description("Unique assertion name")),
		mcp.WithString("description", mcp.Description("Optional description")),
		mcp.WithString("status_codes", mcp.Description("Expected HTTP status codes, e.g. '200-299' or '200,302'")),
		mcp.WithString("body_regex", mcp.Description("Optional regex that response body must match")),
		mcp.WithString("body_not_regex", mcp.Description("Optional regex that response body must NOT match")),
		mcp.WithString("header_regex", mcp.Description("Optional regex matched against response headers")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a := store.Assertion{
			Name:         req.GetString("name", ""),
			Description:  req.GetString("description", ""),
			StatusCodes:  req.GetString("status_codes", "200-299"),
			BodyRegex:    req.GetString("body_regex", ""),
			BodyNotRegex: req.GetString("body_not_regex", ""),
			HeaderRegex:  req.GetString("header_regex", ""),
		}
		if err := deps.Store.CreateAssertion(&a); err != nil {
			return errResult(err), nil
		}
		return jsonResult(a)
	})

	s.AddTool(mcp.NewTool("delete_assertion",
		mcp.WithDescription("Delete an assertion rule"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Assertion ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := int64(req.GetInt("id", 0))
		if err := deps.Store.DeleteAssertion(id); err != nil {
			return errResult(err), nil
		}
		return jsonResult(map[string]any{"deleted": true, "id": id})
	})

	// --- Tasks ---
	s.AddTool(mcp.NewTool("list_templates",
		mcp.WithDescription("List all reusable task Templates"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		items, err := deps.Store.ListTemplates()
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(items)
	})

	s.AddTool(mcp.NewTool("create_template",
		mcp.WithDescription("Create a reusable task Template (currently only type 'js' is supported)"),
		mcp.WithString("name", mcp.Required(), mcp.Description("Unique template name")),
		mcp.WithString("type", mcp.Description("Template type, currently fixed to 'js'")),
		mcp.WithString("script", mcp.Required(), mcp.Description("Reusable JavaScript code")),
		mcp.WithString("note", mcp.Description("Optional note")),
		mcp.WithBoolean("full_runtime", mcp.Description("Run using full Bun JavaScript runtime (supports npm imports and CDP_URL), default false")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		tpl := store.Template{
			Name:        req.GetString("name", ""),
			Type:        req.GetString("type", "js"),
			Script:      req.GetString("script", ""),
			Note:        req.GetString("note", ""),
			FullRuntime: req.GetBool("full_runtime", false),
		}
		if err := deps.Store.CreateTemplate(&tpl); err != nil {
			return errResult(err), nil
		}
		return jsonResult(tpl)
	})

	s.AddTool(mcp.NewTool("update_template",
		mcp.WithDescription("Update an existing Template"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Template ID")),
		mcp.WithString("name", mcp.Description("Template name")),
		mcp.WithString("type", mcp.Description("Template type (currently 'js')")),
		mcp.WithString("script", mcp.Description("Reusable JavaScript code")),
		mcp.WithString("note", mcp.Description("Optional note")),
		mcp.WithBoolean("full_runtime", mcp.Description("Run using full Bun JavaScript runtime (supports npm imports and CDP_URL)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := int64(req.GetInt("id", 0))
		tpl, err := deps.Store.GetTemplate(id)
		if err != nil {
			return errResult(err), nil
		}
		args := req.GetArguments()
		if _, ok := args["name"]; ok {
			tpl.Name = req.GetString("name", tpl.Name)
		}
		if _, ok := args["type"]; ok {
			tpl.Type = req.GetString("type", tpl.Type)
		}
		if _, ok := args["script"]; ok {
			tpl.Script = req.GetString("script", tpl.Script)
		}
		if _, ok := args["note"]; ok {
			tpl.Note = req.GetString("note", tpl.Note)
		}
		if _, ok := args["full_runtime"]; ok {
			tpl.FullRuntime = req.GetBool("full_runtime", tpl.FullRuntime)
		}
		if err := deps.Store.UpdateTemplate(&tpl); err != nil {
			return errResult(err), nil
		}
		return jsonResult(tpl)
	})

	s.AddTool(mcp.NewTool("delete_template",
		mcp.WithDescription("Delete a Template (fails if any tasks are using it)"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Template ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := deps.Store.DeleteTemplate(int64(req.GetInt("id", 0))); err != nil {
			return errResult(err), nil
		}
		return jsonResult(map[string]bool{"deleted": true})
	})

	s.AddTool(mcp.NewTool("list_tasks",
		mcp.WithDescription("List all check-in tasks"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		items, err := deps.Store.ListTasks()
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(items)
	})

	s.AddTool(mcp.NewTool("get_task",
		mcp.WithDescription("Get details of a single check-in task"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Task ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		t, err := deps.Store.GetTask(int64(req.GetInt("id", 0)))
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(t)
	})

	s.AddTool(mcp.NewTool("create_task",
		mcp.WithDescription("Create a url or js check-in task"),
		mcp.WithString("task_type", mcp.Description("Task type: 'url' (default) or 'js'")),
		mcp.WithNumber("template_id", mcp.Description("Optional Template ID (for 'js' tasks; reuses template script)")),
		mcp.WithString("url", mcp.Description("Check-in URL (required for 'url' task; optional for 'js' task, exposed as env.URL)")),
		mcp.WithString("script", mcp.Description("JavaScript code (required for 'js' task unless template_id is set)")),
		mcp.WithString("env", mcp.Description("Optional task-scope .env variables (KEY=VALUE lines), merged over Profile Env")),
		mcp.WithNumber("profile_id", mcp.Required(), mcp.Description("Profile ID")),
		mcp.WithString("name", mcp.Description("Task name (auto-derived from URL if omitted)")),
		mcp.WithString("note", mcp.Description("Optional custom note")),
		mcp.WithArray("tags", mcp.WithStringItems(), mcp.Description("Optional task tags")),
		mcp.WithNumber("assertion_id", mcp.Description("Optional reusable Assertion ID")),
		mcp.WithString("method", mcp.Description("HTTP method, default GET")),
		mcp.WithString("body", mcp.Description("Optional request body")),
		mcp.WithString("cron_expr", mcp.Description("Cron schedule, default '~ 8 * * *' (daily 08:00)")),
		mcp.WithNumber("max_retries", mcp.Description("Max retries on cron failure (-1 = unlimited until next cron, 0 = disabled)")),
		mcp.WithString("notify_policy", mcp.Description("inherit | always | on_failure | never")),
		mcp.WithBoolean("enabled", mcp.Description("Whether task is enabled, default true")),
		mcp.WithBoolean("cache_cookie", mcp.Description("Cache CloudCookie cookies per task on success, default true")),
		mcp.WithBoolean("real_browser", mcp.Description("Execute url task via configured headless browser CDP, default false")),
		mcp.WithBoolean("full_runtime", mcp.Description("Execute js task using full Bun JavaScript runtime (supports npm imports and CDP_URL), default false")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		t := store.Task{
			TaskType:        req.GetString("task_type", "url"),
			URL:             req.GetString("url", ""),
			Script:          req.GetString("script", ""),
			Env:             req.GetString("env", ""),
			Name:            req.GetString("name", ""),
			Note:            req.GetString("note", ""),
			Tags:            req.GetStringSlice("tags", nil),
			ProfileID:       int64(req.GetInt("profile_id", 0)),
			Method:          req.GetString("method", "GET"),
			Body:            req.GetString("body", ""),
			CronExpr:        req.GetString("cron_expr", "~ 8 * * *"),
			TimeoutSeconds:  30,
			FollowRedirects: true,
			MaxRetries:      req.GetInt("max_retries", -1),
			NotifyPolicy:    req.GetString("notify_policy", "inherit"),
			Enabled:         req.GetBool("enabled", true),
			CacheCookie:     req.GetBool("cache_cookie", true),
			RealBrowser:     req.GetBool("real_browser", false),
			FullRuntime:     req.GetBool("full_runtime", false),
		}
		if tplID := req.GetInt("template_id", 0); tplID > 0 {
			v := int64(tplID)
			t.TemplateID = &v
		}
		if aID := req.GetInt("assertion_id", 0); aID > 0 {
			v := int64(aID)
			t.AssertionID = &v
		}
		if err := deps.Store.CreateTask(&t); err != nil {
			return errResult(err), nil
		}
		if deps.Scheduler != nil {
			_ = deps.Scheduler.Reload()
		}
		return jsonResult(t)
	})

	s.AddTool(mcp.NewTool("update_task",
		mcp.WithDescription("Update an existing check-in task"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Task ID")),
		mcp.WithString("task_type", mcp.Description("Task type: 'url' or 'js'")),
		mcp.WithNumber("template_id", mcp.Description("Template ID for 'js' task (0 to clear)")),
		mcp.WithString("name", mcp.Description("Task name")),
		mcp.WithString("note", mcp.Description("Custom note")),
		mcp.WithArray("tags", mcp.WithStringItems(), mcp.Description("Task tags")),
		mcp.WithString("url", mcp.Description("Check-in URL (also exposed as env.URL)")),
		mcp.WithString("script", mcp.Description("JavaScript code (for 'js' task without template)")),
		mcp.WithString("env", mcp.Description("Task-scope .env variables (KEY=VALUE lines)")),
		mcp.WithNumber("profile_id", mcp.Description("Profile ID")),
		mcp.WithNumber("assertion_id", mcp.Description("Reusable Assertion ID (0 to clear)")),
		mcp.WithString("method", mcp.Description("HTTP method")),
		mcp.WithString("body", mcp.Description("Request body")),
		mcp.WithString("cron_expr", mcp.Description("Cron expression")),
		mcp.WithString("notify_policy", mcp.Description("Notify policy")),
		mcp.WithBoolean("enabled", mcp.Description("Enabled")),
		mcp.WithBoolean("real_browser", mcp.Description("Execute url task via configured headless browser CDP")),
		mcp.WithBoolean("full_runtime", mcp.Description("Execute js task using full Bun JavaScript runtime (supports npm imports and CDP_URL)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := int64(req.GetInt("id", 0))
		t, err := deps.Store.GetTask(id)
		if err != nil {
			return errResult(err), nil
		}
		args := req.GetArguments()
		if _, ok := args["task_type"]; ok {
			t.TaskType = req.GetString("task_type", t.TaskType)
		}
		if _, ok := args["template_id"]; ok {
			tplID := req.GetInt("template_id", 0)
			if tplID <= 0 {
				t.TemplateID = nil
			} else {
				v := int64(tplID)
				t.TemplateID = &v
			}
		}
		if _, ok := args["name"]; ok {
			t.Name = req.GetString("name", t.Name)
		}
		if _, ok := args["note"]; ok {
			t.Note = req.GetString("note", t.Note)
		}
		if _, ok := args["tags"]; ok {
			t.Tags = req.GetStringSlice("tags", nil)
		}
		if _, ok := args["url"]; ok {
			t.URL = req.GetString("url", t.URL)
		}
		if _, ok := args["script"]; ok {
			t.Script = req.GetString("script", t.Script)
		}
		if _, ok := args["env"]; ok {
			t.Env = req.GetString("env", t.Env)
		}
		if _, ok := args["profile_id"]; ok {
			t.ProfileID = int64(req.GetInt("profile_id", 0))
		}
		if _, ok := args["assertion_id"]; ok {
			aID := req.GetInt("assertion_id", 0)
			if aID <= 0 {
				t.AssertionID = nil
			} else {
				v := int64(aID)
				t.AssertionID = &v
			}
		}
		if _, ok := args["method"]; ok {
			t.Method = req.GetString("method", t.Method)
		}
		if _, ok := args["body"]; ok {
			t.Body = req.GetString("body", t.Body)
		}
		if _, ok := args["cron_expr"]; ok {
			t.CronExpr = req.GetString("cron_expr", t.CronExpr)
		}
		if _, ok := args["notify_policy"]; ok {
			t.NotifyPolicy = req.GetString("notify_policy", t.NotifyPolicy)
		}
		if _, ok := args["enabled"]; ok {
			t.Enabled = req.GetBool("enabled", t.Enabled)
		}
		if _, ok := args["real_browser"]; ok {
			t.RealBrowser = req.GetBool("real_browser", t.RealBrowser)
		}
		if _, ok := args["full_runtime"]; ok {
			t.FullRuntime = req.GetBool("full_runtime", t.FullRuntime)
		}
		if err := deps.Store.UpdateTask(&t); err != nil {
			return errResult(err), nil
		}
		if deps.Scheduler != nil {
			_ = deps.Scheduler.Reload()
		}
		if !t.Enabled {
			if deps.Scheduler != nil {
				deps.Scheduler.CancelTask(id)
			}
			if deps.Runner != nil {
				deps.Runner.CancelTask(id)
			}
		}
		return jsonResult(t)
	})

	s.AddTool(mcp.NewTool("delete_task",
		mcp.WithDescription("Delete a check-in task"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Task ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := int64(req.GetInt("id", 0))
		if err := deps.Store.DeleteTask(id); err != nil {
			return errResult(err), nil
		}
		if deps.Scheduler != nil {
			_ = deps.Scheduler.Reload()
			deps.Scheduler.CancelTask(id)
		}
		if deps.Runner != nil {
			deps.Runner.CancelTask(id)
		}
		return jsonResult(map[string]any{"deleted": true, "id": id})
	})

	s.AddTool(mcp.NewTool("run_task",
		mcp.WithDescription("Execute a check-in task immediately and return the execution log"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Task ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := int64(req.GetInt("id", 0))
		logEntry, err := deps.Runner.RunTaskWithConfig(ctx, id, "mcp", runner.RunOptions{BypassQueue: true})
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(logEntry)
	})

	// --- Logs ---
	s.AddTool(mcp.NewTool("list_task_logs",
		mcp.WithDescription("List recent check-in execution logs"),
		mcp.WithNumber("task_id", mcp.Description("Optional task ID filter (0 = all)")),
		mcp.WithNumber("limit", mcp.Description("Max rows to return, default 50")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		taskID := int64(req.GetInt("task_id", 0))
		limit := req.GetInt("limit", 50)
		logs, err := deps.Store.ListTaskLogs(taskID, limit)
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(logs)
	})

	s.AddTool(mcp.NewTool("get_task_log_screenshot",
		mcp.WithDescription("Get the saved PNG screenshot for a task execution log (available for real_browser URL tasks run in debug mode; only the latest run of a task keeps its screenshot)"),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("Task log ID")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := int64(req.GetInt("id", 0))
		if id <= 0 {
			return errResult(errors.New("id must be positive")), nil
		}
		logEntry, err := deps.Store.GetTaskLog(id)
		if err != nil {
			return errResult(err), nil
		}
		if strings.TrimSpace(logEntry.Screenshot) == "" {
			return errResult(errors.New("screenshot not found for this log")), nil
		}
		filePath := deps.Runner.ScreenshotFilePath(logEntry.Screenshot)
		if filePath == "" {
			return errResult(errors.New("screenshot not found")), nil
		}
		data, err := os.ReadFile(filePath)
		if err != nil {
			return errResult(fmt.Errorf("read screenshot: %w", err)), nil
		}
		summary := fmt.Sprintf("Screenshot for log #%d (task #%d %s, status: %s)", logEntry.ID, logEntry.TaskID, logEntry.TaskName, logEntry.Status)
		return mcp.NewToolResultImage(summary, base64.StdEncoding.EncodeToString(data), "image/png"), nil
	})

	// --- Settings & Telegram ---
	s.AddTool(mcp.NewTool("get_settings",
		mcp.WithDescription("Get global settings including Telegram bot configuration"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cfg, err := deps.Store.GetSettings()
		if err != nil {
			return errResult(err), nil
		}
		return jsonResult(cfg)
	})

	s.AddTool(mcp.NewTool("update_settings",
		mcp.WithDescription("Update global settings (Telegram notifications, Real Browser CDP URL, AI Settings for OCR, and log retention)"),
		mcp.WithString("telegram_bot_token", mcp.Description("Telegram Bot Token")),
		mcp.WithString("telegram_chat_id", mcp.Description("Telegram Chat ID")),
		mcp.WithString("telegram_notify_mode", mcp.Description("on_failure | always | never")),
		mcp.WithString("browser_cdp_url", mcp.Description("Chrome DevTools Protocol (CDP) URL for Real Browser mode, e.g. http://127.0.0.1:9222")),
		mcp.WithString("ai_base_url", mcp.Description("OpenAI-compatible API base URL for multimodal OCR, e.g. https://ai.example.com/v1")),
		mcp.WithString("ai_api_token", mcp.Description("Optional API token for the OpenAI-compatible AI endpoint")),
		mcp.WithString("ai_model_id", mcp.Description("Multimodal model ID used for OCR")),
		mcp.WithNumber("log_retention_days", mcp.Description("Task execution log retention days (default 31; 0 or -1 to retain permanently)")),
		mcp.WithNumber("max_concurrent_tasks", mcp.Description("Maximum number of tasks executing concurrently in the global queue (default 20, minimum 1)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cfg, err := deps.Store.GetSettings()
		if err != nil {
			return errResult(err), nil
		}
		args := req.GetArguments()
		if _, ok := args["telegram_bot_token"]; ok {
			cfg.TelegramBotToken = req.GetString("telegram_bot_token", cfg.TelegramBotToken)
		}
		if _, ok := args["telegram_chat_id"]; ok {
			cfg.TelegramChatID = req.GetString("telegram_chat_id", cfg.TelegramChatID)
		}
		if _, ok := args["telegram_notify_mode"]; ok {
			cfg.TelegramNotifyMode = req.GetString("telegram_notify_mode", cfg.TelegramNotifyMode)
		}
		if _, ok := args["browser_cdp_url"]; ok {
			cfg.BrowserCDPURL = req.GetString("browser_cdp_url", cfg.BrowserCDPURL)
		}
		if _, ok := args["ai_base_url"]; ok {
			cfg.AIBaseURL = req.GetString("ai_base_url", cfg.AIBaseURL)
		}
		if _, ok := args["ai_api_token"]; ok {
			cfg.AIAPIToken = req.GetString("ai_api_token", cfg.AIAPIToken)
		}
		if _, ok := args["ai_model_id"]; ok {
			cfg.AIModelID = req.GetString("ai_model_id", cfg.AIModelID)
		}
		if _, ok := args["log_retention_days"]; ok {
			cfg.LogRetentionDays = req.GetInt("log_retention_days", cfg.LogRetentionDays)
		}
		if _, ok := args["max_concurrent_tasks"]; ok {
			cfg.MaxConcurrentTasks = req.GetInt("max_concurrent_tasks", cfg.MaxConcurrentTasks)
		}
		if err := deps.Store.SaveSettings(cfg); err != nil {
			return errResult(err), nil
		}
		if deps.Runner != nil {
			deps.Runner.SetMaxConcurrency(cfg.MaxConcurrentTasks)
		}
		if cfg.LogRetentionDays > 0 {
			_, _ = deps.Store.PruneTaskLogs(cfg.LogRetentionDays)
		}
		return jsonResult(cfg)
	})

	s.AddTool(mcp.NewTool("test_telegram",
		mcp.WithDescription("Send a test notification to the configured Telegram Bot"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cfg, err := deps.Store.GetSettings()
		if err != nil {
			return errResult(err), nil
		}
		msg := fmt.Sprintf("🔔 qdgo test notification at %s", time.Now().Format(time.RFC3339))
		if err := deps.Notifier.Send(ctx, cfg, msg); err != nil {
			return errResult(err), nil
		}
		return jsonResult(map[string]any{"sent": true})
	})

	return s
}

func jsonResult(v any) (*mcp.CallToolResult, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return errResult(err), nil
	}
	return mcp.NewToolResultText(string(b)), nil
}

func parseStringMapArg(raw any) map[string]string {
	out := make(map[string]string)
	m, ok := raw.(map[string]any)
	if !ok {
		return out
	}
	for k, v := range m {
		if v == nil {
			continue
		}
		out[k] = fmt.Sprint(v)
	}
	return out
}

func errResult(err error) *mcp.CallToolResult {
	return mcp.NewToolResultError(err.Error())
}
