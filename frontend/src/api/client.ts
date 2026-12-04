export interface TLSProfileInfo {
  id: string;
  label: string;
  chrome_major: string;
  default_ua: string;
}

export interface Profile {
  id: number;
  name: string;
  description: string;
  tls_profile: string;
  user_agent: string;
  accept_language: string;
  cookie_source_id: number | null;
  env_id: number | null;
  proxy_url: string;
  custom_headers: Record<string, string>;
  task_count?: number;
  created_at: string;
  updated_at: string;
}

export interface CookieSource {
  id: number;
  name: string;
  description: string;
  type: "cloudcookie" | "cookie_store";
  server_url: string;
  e2e_key: string;
  client_id?: string;
  slot: number;
  profile_count?: number;
  created_at: string;
  updated_at: string;
}

export interface CookieStoreEntry {
  id: number;
  cookie_source_id: number;
  domain: string;
  path: string;
  name: string;
  value: string;
  secure: boolean;
  http_only: boolean;
  host_only: boolean;
  expires_at: number;
  created_at: string;
  updated_at: string;
}

export interface CloudCookieSlotSummary {
  slot: number;
  name: string;
  created_at?: number;
  updated_at?: number;
  version?: number;
  size_bytes?: number;
}

export interface Env {
  id: number;
  name: string;
  description: string;
  vars: Record<string, string>;
  profile_count?: number;
  created_at: string;
  updated_at: string;
}

export interface Assertion {
  id: number;
  name: string;
  description: string;
  status_codes: string;
  body_regex: string;
  body_not_regex: string;
  header_regex: string;
  task_count?: number;
  created_at: string;
  updated_at: string;
}

export interface Template {
  id: number;
  name: string;
  type: string;
  script: string;
  note: string;
  full_runtime: boolean;
  task_count?: number;
  created_at: string;
  updated_at: string;
}

export interface QDImportResult {
  name: string;
  type: string;
  script: string;
  note: string;
  variables: string[];
  broken: boolean;
  unsupported_apis: string[];
}

export interface QDRepoItem {
  key: string;
  name: string;
  author: string;
  url: string;
  comments: string;
  filename: string;
  has_content: boolean;
  date: string;
  version: string;
  commenturl: string;
}

export interface QDRepoResponse {
  version: string;
  repo_url: string;
  raw_base: string;
  items: QDRepoItem[];
}

export interface Task {
  id: number;
  name: string;
  note: string;
  tags: string[];
  task_type: string;
  template_id: number | null;
  profile_id: number;
  assertion_id: number | null;
  url: string;
  method: string;
  headers: Record<string, string>;
  body: string;
  script: string;
  env: string;
  cron_expr: string;
  timeout_seconds: number;
  follow_redirects: boolean;
  max_retries: number;
  success_status_codes: string;
  success_keyword: string;
  failure_keyword: string;
  notify_policy: "inherit" | "always" | "on_failure" | "never";
  enabled: boolean;
  debug_mode: boolean;
  cache_cookie: boolean;
  has_cached_cookie?: boolean;
  cached_cookie_stale?: boolean;
  real_browser: boolean;
  full_runtime: boolean;
  last_run_at: string | null;
  last_success_at: string | null;
  next_run_at?: string | null;
  last_status: string;
  last_http_status: number;
  last_message: string;
  created_at: string;
  updated_at: string;
}

export interface TaskLog {
  id: number;
  task_id: number;
  task_name: string;
  profile_name: string;
  status: "success" | "failed";
  http_status: number;
  duration_ms: number;
  cookies_used: number;
  message: string;
  response_snippet: string;
  debug_log?: string;
  has_debug_log?: boolean;
  has_screenshot?: boolean;
  triggered_by: string;
  created_at: string;
}

export interface TaskCachedCookie {
  task_id: number;
  task_name: string;
  cache_cookie: boolean;
  has_cached_cookie: boolean;
  cached_cookie_source_id: number;
  stale: boolean;
  payload: {
    cookies?: Record<string, Array<{
      name: string;
      value: string;
      domain: string;
      path: string;
      secure?: boolean;
      httpOnly?: boolean;
      sameSite?: string | null;
      hostOnly?: boolean;
      session?: boolean;
      expirationDate?: number;
      storeId?: string | null;
    }>>;
    [key: string]: unknown;
  } | null;
  raw_json: string;
}

export interface TaskLogPage {
  items: TaskLog[];
  total: number;
  page: number;
  limit: number;
}

export interface Settings {
  telegram_bot_token: string;
  telegram_chat_id: string;
  telegram_notify_mode: "on_failure" | "always" | "never";
  browser_cdp_url: string;
  bun_path: string;
  detected_bun_path?: string;
  log_retention_days: number;
  max_concurrent_tasks: number;
  scheduler_timezone?: string;
  ai_base_url: string;
  ai_api_token: string;
  ai_model_id: string;
}

export interface BunRuntimeInfo {
  path: string;
  version: string;
}

export interface DatabaseStats {
  db_path: string;
  journal_mode: string;
  page_size: number;
  page_count: number;
  freelist_count: number;
  db_size_bytes: number;
  wal_size_bytes: number;
  shm_size_bytes: number;
  total_size_bytes: number;
  reclaimable_bytes: number;
}

export interface AuthStatus {
  authenticated: boolean;
  admin_configured: boolean;
  mcp_configured: boolean;
}

export interface SavedFilter {
  id: number;
  name: string;
  query_string: string;
  created_at: string;
}

export interface BatchRunStatus {
  pending: number;
  running: number;
}

export class ApiError extends Error {
  status: number;
  code?: string;
  data?: Record<string, unknown>;
  constructor(message: string, status: number, data?: Record<string, unknown>) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = typeof data?.code === "string" ? data.code : undefined;
    this.data = data;
  }
}

export function formatSaveError(err: unknown): string {
  if (err instanceof ApiError && err.status === 409 && !err.code) {
    return "Save rejected: this item has been modified by another client. Please close, refresh, and try again.";
  }
  return err instanceof Error ? err.message : String(err);
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: "include",
    ...init,
    headers: {
      "Content-Type": "application/json",
      ...(init?.headers || {}),
    },
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new ApiError(data.error || `Request failed (${res.status})`, res.status, data);
  }
  return data as T;
}

export const api = {
  health: () => request<{ ok: boolean; version: string; time: string }>("/api/v1/health"),
  authStatus: () => request<AuthStatus>("/api/v1/auth/status"),
  login: (token: string) =>
    request<AuthStatus>("/api/v1/auth/login", { method: "POST", body: JSON.stringify({ token }) }),
  logout: () => request<{ ok: boolean }>("/api/v1/auth/logout", { method: "POST" }),
  updateAuthSettings: (payload: {
    current_admin_token?: string;
    admin_token?: string;
    generate_admin_token?: boolean;
    mcp_token?: string;
    generate_mcp_token?: boolean;
  }) =>
    request<{
      ok: boolean;
      generated_admin_token?: string;
      generated_mcp_token?: string;
      admin_configured: boolean;
      mcp_configured: boolean;
    }>("/api/v1/settings/auth", { method: "PUT", body: JSON.stringify(payload) }),
  listTLSProfiles: () => request<TLSProfileInfo[]>("/api/v1/tls-profiles"),

  listProfiles: () => request<Profile[]>("/api/v1/profiles"),
  createProfile: (p: Partial<Profile>) =>
    request<Profile>("/api/v1/profiles", { method: "POST", body: JSON.stringify(p) }),
  updateProfile: (id: number, p: Partial<Profile>) =>
    request<Profile>(`/api/v1/profiles/${id}`, { method: "PUT", body: JSON.stringify(p) }),
  deleteProfile: (id: number) => request<{ deleted: boolean }>(`/api/v1/profiles/${id}`, { method: "DELETE" }),
  testProfileProxy: (id: number) =>
    request<{ ok: boolean; ip?: string; location?: string; latency_ms: number; status_code: number; target_url: string }>(
      `/api/v1/profiles/${id}/test-proxy`,
      { method: "POST" },
    ),

  listCookieSources: () => request<CookieSource[]>("/api/v1/cookies"),
  createCookieSource: (cs: Partial<CookieSource>) =>
    request<CookieSource>("/api/v1/cookies", { method: "POST", body: JSON.stringify(cs) }),
  updateCookieSource: (id: number, cs: Partial<CookieSource>) =>
    request<CookieSource>(`/api/v1/cookies/${id}`, { method: "PUT", body: JSON.stringify(cs) }),
  deleteCookieSource: (id: number) => request<{ deleted: boolean }>(`/api/v1/cookies/${id}`, { method: "DELETE" }),
  testCookieSource: (id: number) =>
    request<{ ok: boolean; client_id?: string; slots?: CloudCookieSlotSummary[] }>(`/api/v1/cookies/${id}/test`, {
      method: "POST",
    }),
  listCookieStoreEntries: (sourceId: number) => request<CookieStoreEntry[]>(`/api/v1/cookies/${sourceId}/entries`),
  upsertCookieStoreEntry: (sourceId: number, entry: Partial<CookieStoreEntry>) =>
    request<CookieStoreEntry>(`/api/v1/cookies/${sourceId}/entries`, {
      method: "POST",
      body: JSON.stringify(entry),
    }),
  deleteCookieStoreEntry: (sourceId: number, entryId: number) =>
    request<{ deleted: boolean }>(`/api/v1/cookies/${sourceId}/entries/${entryId}`, {
      method: "DELETE",
    }),
  deleteCookieStoreDomain: (sourceId: number, domain: string) =>
    request<{ deleted: number }>(`/api/v1/cookies/${sourceId}/domains?domain=${encodeURIComponent(domain)}`, {
      method: "DELETE",
    }),
  importCookieStore: (
    sourceId: number,
    payload: { target?: string; content: string; path?: string; secure?: boolean },
  ) =>
    request<{ imported: number; format: string; domains: string[] }>(`/api/v1/cookies/${sourceId}/import`, {
      method: "POST",
      body: JSON.stringify(payload),
    }),

  listTasks: () => request<Task[]>("/api/v1/tasks"),
  createTask: (t: Partial<Task>) => request<Task>("/api/v1/tasks", { method: "POST", body: JSON.stringify(t) }),
  updateTask: (id: number, t: Partial<Task>) =>
    request<Task>(`/api/v1/tasks/${id}`, { method: "PUT", body: JSON.stringify(t) }),
  deleteTask: (id: number) => request<{ deleted: boolean }>(`/api/v1/tasks/${id}`, { method: "DELETE" }),
  getTaskCachedCookie: (id: number) => request<TaskCachedCookie>(`/api/v1/tasks/${id}/cached-cookie`),
  clearTaskCachedCookie: (id: number) =>
    request<{ cleared: boolean }>(`/api/v1/tasks/${id}/cached-cookie`, { method: "DELETE" }),
  runTask: (id: number, debug = false) =>
    request<TaskLog>(`/api/v1/tasks/${id}/run${debug ? "?debug=true" : ""}`, { method: "POST" }),
  runTasksBatch: (taskIds: number[]) =>
    request<{ queued: number; pending: number; running: number }>("/api/v1/tasks/run-batch", {
      method: "POST",
      body: JSON.stringify({ task_ids: taskIds }),
    }),
  getBatchRunStatus: () => request<BatchRunStatus>("/api/v1/tasks/run-batch"),
  batchUpdateTasks: (payload: {
    task_ids: number[];
    action: "enable" | "disable" | "add_tag" | "remove_tag" | "set_profile";
    tag?: string;
    profile_id?: number;
  }) =>
    request<{ updated: number }>("/api/v1/tasks/batch", {
      method: "POST",
      body: JSON.stringify(payload),
    }),

  listSavedFilters: () => request<SavedFilter[]>("/api/v1/saved-filters"),
  createSavedFilter: (f: { name: string; query_string: string }) =>
    request<SavedFilter>("/api/v1/saved-filters", { method: "POST", body: JSON.stringify(f) }),
  deleteSavedFilter: (id: number) =>
    request<{ deleted: boolean }>(`/api/v1/saved-filters/${id}`, { method: "DELETE" }),

  listEnvs: () => request<Env[]>("/api/v1/envs"),
  createEnv: (e: Partial<Env>) => request<Env>("/api/v1/envs", { method: "POST", body: JSON.stringify(e) }),
  updateEnv: (id: number, e: Partial<Env>) =>
    request<Env>(`/api/v1/envs/${id}`, { method: "PUT", body: JSON.stringify(e) }),
  deleteEnv: (id: number) => request<{ deleted: boolean }>(`/api/v1/envs/${id}`, { method: "DELETE" }),

  listAssertions: () => request<Assertion[]>("/api/v1/assertions"),
  createAssertion: (a: Partial<Assertion>) =>
    request<Assertion>("/api/v1/assertions", { method: "POST", body: JSON.stringify(a) }),
  updateAssertion: (id: number, a: Partial<Assertion>) =>
    request<Assertion>(`/api/v1/assertions/${id}`, { method: "PUT", body: JSON.stringify(a) }),
  deleteAssertion: (id: number) => request<{ deleted: boolean }>(`/api/v1/assertions/${id}`, { method: "DELETE" }),

  listTemplates: () => request<Template[]>("/api/v1/templates"),
  createTemplate: (tpl: Partial<Template>) =>
    request<Template>("/api/v1/templates", { method: "POST", body: JSON.stringify(tpl) }),
  updateTemplate: (id: number, tpl: Partial<Template>) =>
    request<Template>(`/api/v1/templates/${id}`, { method: "PUT", body: JSON.stringify(tpl) }),
  deleteTemplate: (id: number) => request<{ deleted: boolean }>(`/api/v1/templates/${id}`, { method: "DELETE" }),
  importQDTemplate: (payload: {
    source_type: "content" | "url" | "repo_item";
    content?: string;
    url?: string;
    repo_url?: string;
    item_key?: string;
    name?: string;
  }) =>
    request<QDImportResult>("/api/v1/templates/import-qd", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  listQDRepo: (repoUrl?: string) => {
    const qs = repoUrl ? `?url=${encodeURIComponent(repoUrl)}` : "";
    return request<QDRepoResponse>(`/api/v1/templates/qd-repo${qs}`);
  },

  listLogs: (taskId?: number, limit = 100) => {
    const params = new URLSearchParams({ limit: String(limit) });
    if (taskId && taskId > 0) params.set("task_id", String(taskId));
    return request<TaskLog[]>(`/api/v1/logs?${params.toString()}`);
  },
  listLogsPage: (taskId?: number, page = 1, limit = 100) => {
    const params = new URLSearchParams({ page: String(page), limit: String(limit) });
    if (taskId && taskId > 0) params.set("task_id", String(taskId));
    return request<TaskLogPage>(`/api/v1/logs?${params.toString()}`);
  },
  getLog: (id: number) => request<TaskLog>(`/api/v1/logs/${id}`),
  getLogScreenshotUrl: (id: number) => `/api/v1/logs/${id}/screenshot`,
  clearLogs: (taskId?: number) => {
    const params = new URLSearchParams();
    if (taskId && taskId > 0) params.set("task_id", String(taskId));
    const qs = params.toString();
    return request<{ cleared: boolean }>(`/api/v1/logs${qs ? `?${qs}` : ""}`, { method: "DELETE" });
  },

  getSettings: () => request<Settings>("/api/v1/settings"),
  saveSettings: (s: Partial<Settings>) => request<Settings>("/api/v1/settings", { method: "PUT", body: JSON.stringify(s) }),
  testTelegram: () => request<{ sent: boolean }>("/api/v1/settings/test-telegram", { method: "POST" }),
  testBrowserCDP: (payload: { browser_cdp_url: string }) =>
    request<{ ok: boolean; product?: string; protocol_version?: string; user_agent?: string }>(
      "/api/v1/settings/browser/test",
      {
        method: "POST",
        body: JSON.stringify(payload),
      },
    ),
  detectBun: () => request<{ runtimes: BunRuntimeInfo[]; detected_bun_path: string }>("/api/v1/settings/bun/detect"),
  downloadBun: () => request<BunRuntimeInfo>("/api/v1/settings/bun/download", { method: "POST" }),
  listAIModels: (payload: { ai_base_url: string; ai_api_token: string }) =>
    request<{ models: string[] }>("/api/v1/settings/ai/models", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  testAIModel: (payload: { ai_base_url: string; ai_api_token: string; ai_model_id: string }) =>
    request<{ ok: boolean; reply: string }>("/api/v1/settings/ai/test", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  getDatabaseStats: () => request<DatabaseStats>("/api/v1/settings/database"),
  vacuumDatabase: () =>
    request<{ stats: DatabaseStats; reclaimed_bytes: number }>("/api/v1/settings/database/vacuum", {
      method: "POST",
    }),
};
