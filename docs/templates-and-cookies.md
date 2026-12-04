# Templates, Cookies, Profiles & Assertions

`qdgo` separates **identity** (Profiles, Cookie Sources), **configuration** (Envs), **validation** (Assertions), and **reusable logic** (Templates) from individual Tasks.

---

## 1. Profiles

Every task references a **Profile**, which defines the client identity and defaults:
- **TLS Profile**: Built-in Chrome TLS/HTTP2 fingerprint presets (`latest`, `chrome_158`, etc.).
- **Headers**: `User-Agent`, `Accept-Language`, and arbitrary `custom_headers`.
- **Proxy URL**: Optional HTTP/HTTPS/SOCKS5 proxy (testable in the UI and via MCP `test_profile_proxy`).
- **Default Cookie Source**: Optional Cookie Source linked to the profile.
- **Env**: Optional reusable Environment variable set.

---

## 2. Cookie Sources & Per-Task Cookie Caching

`qdgo` supports two types of Cookie Sources:

1. **Built-in Cookie Store (`cookie_store`)**
   - Domain-scoped cookie jar stored in SQLite.
   - Manage individual entries in the UI or import raw `Cookie:` headers / Netscape / JSON cookies directly.
2. **CloudCookie (`cloudcookie`)**
   - Connects to a [CookieCloud](https://github.com/easychen/CookieCloud) server with E2E encryption (`server_url`, `e2e_key`, `client_id`).
   - Supports **multi-slot** selection (`slot`):
     - `0`: Auto-select the slot with the newest matching cookies for the task URL on every run.
     - `>= 1`: Pin to a specific slot.
     - `-1`: Use all slots—picks the slot with the newest matching cookies on first run, remembers it on success, and automatically rotates to the next slot on failure.

### Per-Task Cookie Caching (`cache_cookie`)

- When `cache_cookie` is enabled on a task, `qdgo` caches cookies updated during execution (e.g. `Set-Cookie` responses or `update_cookies: true` from JS tasks) in the task record.
- Subsequent runs seed their per-run `CookieJar` from the cached cookies first; if the Cookie Source changes or `clear_cookies: true` is returned, the cache is invalidated and reloaded fresh.
- You can inspect or clear a task's cached cookies from the Web UI or via MCP (`get_task_cached_cookie` / `clear_task_cached_cookie`).

---

## 3. Environment Variables (`Env` & Task `.env`)

- **Reusable Envs**: Named key-value maps linked to a Profile.
- **Task-level `.env`**: Each task has an optional `.env` field (`KEY=VALUE` lines) that merges with and overrides the Profile's `Env`.
- **Automatic `URL` Variable**: If a task has `url` set, it is expanded once via `envsubst` and exposed as `URL` (`process.env.URL` in JS tasks).
- **Dynamic Updates**: JS tasks can return `{ update_env: { KEY: "value" } }` to persist updated values (such as refreshed tokens) back into the task's `.env`.

---

## 4. Assertions

Reusable response validators for `url` tasks:
- `status_codes`: Allowed HTTP status codes or ranges (e.g. `200-299` or `200,302`).
- `body_regex`: Regular expression that must match the response body.
- `body_not_regex`: Regular expression that must **not** match the response body.
- `header_regex`: Regular expression matched against formatted response headers.

---

## 5. JS Templates & QD HAR Importer

### JS Templates

- Reusable `js` task logic (`script`, `note`, and `full_runtime` flag).
- Declare task parameters using JSDoc `@param` annotations in the script header; the Web UI automatically generates form fields for those parameters in the task's `.env`:
  ```js
  /**
   * Example Check-in Template
   *
   * @param {string} username - Account username
   * @param {string} password - Account password
   */
  ```

### QD HAR Importer

Import templates from [qd-today/qd](https://github.com/qd-today/qd) HAR / HAR 1.2 files:
- Import from **file upload**, **pasted JSON**, **URL**, or browse `qd-today/templates` GitHub repositories directly in the UI (**Templates → Import QD**).
- Automatically converts HAR request sequences and Jinja variables into runnable `qdgo` JS templates with `@param` JSDoc headers.
