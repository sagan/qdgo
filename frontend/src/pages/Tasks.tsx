import { useEffect, useMemo, useRef, useState } from "react";
import {
  Accordion,
  AccordionDetails,
  AccordionSummary,
  Alert,
  Autocomplete,
  Box,
  Button,
  Card,
  Chip,
  CircularProgress,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  Divider,
  FormControl,
  FormControlLabel,
  IconButton,
  InputAdornment,
  InputLabel,
  ListItemIcon,
  ListItemText,
  Menu,
  MenuItem,
  Select,
  Snackbar,
  Stack,
  Switch,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  TableSortLabel,
  TextField,
  ToggleButton,
  ToggleButtonGroup,
  Tooltip,
  Typography,
} from "@mui/material";
import AddIcon from "@mui/icons-material/Add";
import ClearIcon from "@mui/icons-material/Clear";
import PlayArrowIcon from "@mui/icons-material/PlayArrow";
import BugReportIcon from "@mui/icons-material/BugReport";
import EditIcon from "@mui/icons-material/Edit";
import DeleteIcon from "@mui/icons-material/Delete";
import ExpandMoreIcon from "@mui/icons-material/ExpandMore";
import SearchIcon from "@mui/icons-material/Search";
import HistoryIcon from "@mui/icons-material/History";
import RefreshIcon from "@mui/icons-material/Refresh";
import BookmarkAddIcon from "@mui/icons-material/BookmarkAdd";
import StarIcon from "@mui/icons-material/Star";
import StarBorderIcon from "@mui/icons-material/StarBorder";
import ArrowDropDownIcon from "@mui/icons-material/ArrowDropDown";
import CookieIcon from "@mui/icons-material/Cookie";
import MoreHorizIcon from "@mui/icons-material/MoreHoriz";
import {
  api,
  Assertion,
  BatchRunStatus,
  formatSaveError,
  Profile,
  SavedFilter,
  Task,
  TaskCachedCookie,
  TaskLog,
  Template,
} from "../api/client";
import { makeDirtyDialogProps, useDirtyFormDialog } from "../utils/dirtyDialog";
import { pageCache, useNavigationCache } from "../utils/pageCache";
import TextFieldWithCopy from "../components/TextFieldWithCopy";

function toPlainCookieArray(
  cookiesByDomain: NonNullable<TaskCachedCookie["payload"]>["cookies"] | undefined,
): Array<Record<string, unknown>> {
  const out: Array<Record<string, unknown>> = [];
  for (const list of Object.values(cookiesByDomain || {})) {
    if (!Array.isArray(list)) continue;
    for (const c of list) {
      const item: Record<string, unknown> = {
        domain: c.domain,
      };
      if (!c.session && c.expirationDate != null) {
        item.expirationDate = c.expirationDate;
      }
      item.hostOnly = Boolean(c.hostOnly);
      item.httpOnly = Boolean(c.httpOnly);
      item.name = c.name;
      item.path = c.path || "/";
      item.sameSite = c.sameSite ? c.sameSite : null;
      item.secure = Boolean(c.secure);
      item.session = Boolean(c.session);
      item.storeId = c.storeId ?? null;
      item.value = c.value;
      out.push(item);
    }
  }
  return out;
}

interface TaskForm {
  id?: number;
  task_type: "url" | "js";
  template_id: number | "";
  url: string;
  script: string;
  env: string;
  name: string;
  note: string;
  tags: string[];
  profile_id: number | "";
  assertion_id: number | "";
  method: string;
  headersText: string;
  body: string;
  cron_expr: string;
  timeout_seconds: number;
  follow_redirects: boolean;
  max_retries: number;
  notify_policy: "inherit" | "always" | "on_failure" | "never";
  enabled: boolean;
  debug_mode: boolean;
  cache_cookie: boolean;
  real_browser: boolean;
  updated_at?: string;
}

const emptyForm = (defaultProfileId: number | "" = ""): TaskForm => ({
  task_type: "url",
  template_id: "",
  url: "",
  script: "",
  env: "",
  name: "",
  note: "",
  tags: [],
  profile_id: defaultProfileId,
  assertion_id: "",
  method: "GET",
  headersText: "{}",
  body: "",
  cron_expr: "~ 8 * * *",
  timeout_seconds: 30,
  follow_redirects: true,
  max_retries: -1,
  notify_policy: "inherit",
  enabled: true,
  debug_mode: false,
  cache_cookie: true,
  real_browser: false,
});

type StatusFilter = "all" | "success" | "failed" | "pending";
type EnableFilter = "all" | "enabled" | "disabled";
type SortKey = "id" | "name" | "url" | "note" | "profile" | "assertion" | "cron" | "last_result" | "enabled";
type SortDir = "asc" | "desc";

const VALID_STATUS_FILTERS: StatusFilter[] = ["all", "success", "failed", "pending"];
const VALID_ENABLE_FILTERS: EnableFilter[] = ["all", "enabled", "disabled"];
const VALID_SORT_KEYS: SortKey[] = [
  "id",
  "name",
  "url",
  "note",
  "profile",
  "assertion",
  "cron",
  "last_result",
  "enabled",
];

function parseQueryState(search: string) {
  const normalized = search.startsWith("?") ? search : `?${search}`;
  const params = new URLSearchParams(normalized);
  const q = params.get("q") || "";
  const profile = params.get("profile") || "all";
  const rawStatus = params.get("status") as StatusFilter | null;
  const status: StatusFilter = rawStatus && VALID_STATUS_FILTERS.includes(rawStatus) ? rawStatus : "all";
  const rawEnable = params.get("enable") as EnableFilter | null;
  const enable: EnableFilter = rawEnable && VALID_ENABLE_FILTERS.includes(rawEnable) ? rawEnable : "all";
  const rawTags = params.get("tags") || "";
  const tags = rawTags
    ? Array.from(
        new Set(
          rawTags
            .split(",")
            .map((s) => s.trim())
            .filter(Boolean),
        ),
      )
    : [];
  const rawSort = params.get("sort") as SortKey | null;
  const sortBy: SortKey = rawSort && VALID_SORT_KEYS.includes(rawSort) ? rawSort : "id";
  const rawOrder = params.get("order");
  const sortDir: SortDir = rawOrder === "asc" || rawOrder === "desc" ? rawOrder : sortBy === "id" ? "desc" : "asc";
  return { q, profile, status, enable, tags, sortBy, sortDir };
}

function buildQueryString(state: {
  q: string;
  profile: string;
  status: StatusFilter;
  enable: EnableFilter;
  tags: string[];
  sortBy: SortKey;
  sortDir: SortDir;
}) {
  const params = new URLSearchParams();
  if (state.q) {
    params.set("q", state.q);
  }
  if (state.profile !== "all") {
    params.set("profile", state.profile);
  }
  if (state.status !== "all") {
    params.set("status", state.status);
  }
  if (state.enable !== "all") {
    params.set("enable", state.enable);
  }
  if (state.tags.length > 0) {
    params.set("tags", state.tags.join(","));
  }
  if (state.sortBy !== "id" || state.sortDir !== "desc") {
    params.set("sort", state.sortBy);
    params.set("order", state.sortDir);
  }
  return params.toString();
}

function readInitialQueryState() {
  return parseQueryState(window.location.search);
}

interface TasksCacheData {
  tasks: Task[];
  profiles: Profile[];
  assertions: Assertion[];
  templates: Template[];
  savedFilters: SavedFilter[];
  searchQuery: string;
  profileFilter: string;
  statusFilter: StatusFilter;
  enableFilter: EnableFilter;
  selectedTags: string[];
  sortBy: SortKey;
  sortDir: SortDir;
}

export default function Tasks({ onViewLogs }: { onViewLogs?: (taskId: number) => void }) {
  const { isPopState, navSeq, finishScrollRestore } = useNavigationCache();
  const [initialCached] = useState<TasksCacheData | undefined>(() =>
    isPopState ? pageCache.getData<TasksCacheData>(pageCache.getCurrentUrl()) : undefined,
  );
  const [initialQuery] = useState(readInitialQueryState);
  const [tasks, setTasks] = useState<Task[]>(() => initialCached?.tasks ?? []);
  const [profiles, setProfiles] = useState<Profile[]>(() => initialCached?.profiles ?? []);
  const [assertions, setAssertions] = useState<Assertion[]>(() => initialCached?.assertions ?? []);
  const [templates, setTemplates] = useState<Template[]>(() => initialCached?.templates ?? []);
  const hasLoadedRef = useRef(Boolean(initialCached));
  const {
    open,
    setOpen,
    form,
    setForm,
    openWith,
    close: closeFormDialog,
    isDirty: isFormFieldsDirty,
  } = useDirtyFormDialog<TaskForm>(emptyForm());
  const [tagInput, setTagInput] = useState("");
  const [searchQuery, setSearchQuery] = useState(() => initialCached?.searchQuery ?? initialQuery.q);
  const [profileFilter, setProfileFilter] = useState(() => initialCached?.profileFilter ?? initialQuery.profile);
  const [statusFilter, setStatusFilter] = useState<StatusFilter>(
    () => initialCached?.statusFilter ?? initialQuery.status,
  );
  const [enableFilter, setEnableFilter] = useState<EnableFilter>(
    () => initialCached?.enableFilter ?? initialQuery.enable,
  );
  const [selectedTags, setSelectedTags] = useState<string[]>(() => initialCached?.selectedTags ?? initialQuery.tags);
  const [sortBy, setSortBy] = useState<SortKey>(() => initialCached?.sortBy ?? initialQuery.sortBy);
  const [sortDir, setSortDir] = useState<SortDir>(() => initialCached?.sortDir ?? initialQuery.sortDir);
  const [error, setError] = useState("");
  const [saveError, setSaveError] = useState("");
  const [toast, setToast] = useState<{
    severity: "success" | "error";
    text: string;
    log?: TaskLog;
  } | null>(null);
  const [runningId, setRunningId] = useState<number | null>(null);
  const [togglingId, setTogglingId] = useState<number | null>(null);
  const [favTogglingId, setFavTogglingId] = useState<number | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<Task | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [debugLogDialog, setDebugLogDialog] = useState<TaskLog | null>(null);
  const [cachedCookieDialog, setCachedCookieDialog] = useState<{
    task: Task;
    loading: boolean;
    error: string;
    data: TaskCachedCookie | null;
  } | null>(null);
  const [cachedCookieFormat, setCachedCookieFormat] = useState<"raw" | "plain">("raw");
  const [savedFilters, setSavedFilters] = useState<SavedFilter[]>(() => initialCached?.savedFilters ?? []);
  const [saveFilterOpen, setSaveFilterOpen] = useState(false);
  const [saveFilterName, setSaveFilterName] = useState("");
  const [savingFilter, setSavingFilter] = useState(false);
  const [runAllConfirmOpen, setRunAllConfirmOpen] = useState(false);
  const [runningBatch, setRunningBatch] = useState(false);
  const [batchStatus, setBatchStatus] = useState<BatchRunStatus>({ pending: 0, running: 0 });
  const [moreAnchorEl, setMoreAnchorEl] = useState<HTMLElement | null>(null);
  const [actionMenu, setActionMenu] = useState<{ anchorEl: HTMLElement; task: Task } | null>(null);
  const [batchUpdating, setBatchUpdating] = useState(false);
  const [editTagsOpen, setEditTagsOpen] = useState(false);
  const [editTagsAction, setEditTagsAction] = useState<"add_tag" | "remove_tag">("add_tag");
  const [editTagsValue, setEditTagsValue] = useState("");

  const load = async () => {
    try {
      const [t, p, a, sf, tpl] = await Promise.all([
        api.listTasks(),
        api.listProfiles(),
        api.listAssertions(),
        api.listSavedFilters(),
        api.listTemplates(),
      ]);
      setTasks(t);
      setProfiles(p);
      setAssertions(a);
      setSavedFilters(sf);
      setTemplates(tpl);
      hasLoadedRef.current = true;
      setError("");
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  useEffect(() => {
    const url = pageCache.getCurrentUrl();
    if (isPopState) {
      const cached = pageCache.getData<TasksCacheData>(url);
      if (cached) {
        setTasks(cached.tasks);
        setProfiles(cached.profiles);
        setAssertions(cached.assertions);
        setTemplates(cached.templates);
        setSavedFilters(cached.savedFilters);
        setSearchQuery(cached.searchQuery);
        setProfileFilter(cached.profileFilter);
        setStatusFilter(cached.statusFilter);
        setEnableFilter(cached.enableFilter);
        setSelectedTags(cached.selectedTags);
        setSortBy(cached.sortBy);
        setSortDir(cached.sortDir);
        hasLoadedRef.current = true;
        pageCache.restoreScroll(url, finishScrollRestore);
        return;
      }
    }
    finishScrollRestore();
    load();
  }, [navSeq]);

  const handleRefresh = async () => {
    setRefreshing(true);
    try {
      await load();
    } finally {
      setRefreshing(false);
    }
  };

  const currentQueryString = useMemo(
    () =>
      buildQueryString({
        q: searchQuery,
        profile: profileFilter,
        status: statusFilter,
        enable: enableFilter,
        tags: selectedTags,
        sortBy,
        sortDir,
      }),
    [searchQuery, profileFilter, statusFilter, enableFilter, selectedTags, sortBy, sortDir],
  );

  useEffect(() => {
    const target = currentQueryString ? `${window.location.pathname}?${currentQueryString}` : window.location.pathname;
    if (window.location.pathname + window.location.search !== target) {
      window.history.replaceState({}, "", target);
    }
    if (hasLoadedRef.current) {
      pageCache.setData<TasksCacheData>(pageCache.getCurrentUrl(), {
        tasks,
        profiles,
        assertions,
        templates,
        savedFilters,
        searchQuery,
        profileFilter,
        statusFilter,
        enableFilter,
        selectedTags,
        sortBy,
        sortDir,
      });
    }
  }, [
    currentQueryString,
    tasks,
    profiles,
    assertions,
    templates,
    savedFilters,
    searchQuery,
    profileFilter,
    statusFilter,
    enableFilter,
    selectedTags,
    sortBy,
    sortDir,
  ]);

  useEffect(() => {
    if (batchStatus.pending === 0 && batchStatus.running === 0) {
      return;
    }
    const timer = window.setInterval(async () => {
      try {
        const st = await api.getBatchRunStatus();
        setBatchStatus(st);
        if (st.pending === 0 && st.running === 0) {
          await load();
        }
      } catch {
        // ignore transient polling error
      }
    }, 2000);
    return () => window.clearInterval(timer);
  }, [batchStatus.pending, batchStatus.running]);

  const openCreate = () => {
    setSaveError("");
    setTagInput("");
    openWith(emptyForm(profiles[0]?.id ?? ""));
  };

  const openEdit = (t: Task) => {
    setSaveError("");
    setTagInput("");
    openWith({
      id: t.id,
      task_type: t.task_type === "js" ? "js" : "url",
      template_id: t.template_id ?? "",
      url: t.url,
      script: t.script || "",
      env: t.env || "",
      name: t.name,
      note: t.note || "",
      tags: t.tags || [],
      profile_id: t.profile_id,
      assertion_id: t.assertion_id ?? "",
      method: t.method,
      headersText: JSON.stringify(t.headers || {}, null, 2),
      body: t.body,
      cron_expr: t.cron_expr,
      timeout_seconds: t.timeout_seconds,
      follow_redirects: t.follow_redirects,
      max_retries: t.max_retries ?? -1,
      notify_policy: t.notify_policy,
      enabled: t.enabled,
      debug_mode: Boolean(t.debug_mode),
      cache_cookie: t.cache_cookie ?? true,
      real_browser: Boolean(t.real_browser),
      updated_at: t.updated_at,
    });
  };

  const handleSave = async () => {
    setSaveError("");
    try {
      let headers: Record<string, string> = {};
      if (form.headersText.trim()) {
        headers = JSON.parse(form.headersText);
      }
      const pendingTag = tagInput.trim();
      const tags = pendingTag && !form.tags.includes(pendingTag) ? [...form.tags, pendingTag] : form.tags;
      const payload: Partial<Task> = {
        task_type: form.task_type,
        template_id: form.task_type === "js" && form.template_id !== "" ? Number(form.template_id) : null,
        url: form.url.trim(),
        script: form.task_type === "js" && form.template_id !== "" ? "" : form.script,
        env: form.env,
        name: form.name.trim(),
        note: form.note,
        tags,
        profile_id: Number(form.profile_id),
        assertion_id: form.assertion_id === "" ? null : Number(form.assertion_id),
        method: form.method,
        headers,
        body: form.body,
        cron_expr: form.cron_expr.trim() || "~ 8 * * *",
        timeout_seconds: Number(form.timeout_seconds) || 30,
        follow_redirects: form.follow_redirects,
        max_retries: Number(form.max_retries),
        notify_policy: form.notify_policy,
        enabled: form.enabled,
        debug_mode: form.debug_mode,
        cache_cookie: form.cache_cookie,
        real_browser: form.task_type === "url" ? form.real_browser : false,
        ...(form.id ? { updated_at: form.updated_at } : {}),
      };
      if (form.id) {
        await api.updateTask(form.id, payload);
      } else {
        await api.createTask(payload);
      }
      setOpen(false);
      await load();
      setToast({ severity: "success", text: form.id ? "Task updated." : "Task created." });
    } catch (e: unknown) {
      setSaveError(formatSaveError(e));
    }
  };

  const confirmDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await api.deleteTask(deleteTarget.id);
      const deletedName = deleteTarget.name;
      setDeleteTarget(null);
      await load();
      setToast({ severity: "success", text: `Task "${deletedName}" deleted.` });
    } catch (e: unknown) {
      const msg = e instanceof Error ? e.message : String(e);
      setError(msg);
      setToast({ severity: "error", text: msg });
    } finally {
      setDeleting(false);
    }
  };

  const handleToggleEnabled = async (t: Task, enabled: boolean) => {
    setTogglingId(t.id);
    try {
      await api.updateTask(t.id, { enabled, updated_at: t.updated_at });
      await load();
      setToast({
        severity: "success",
        text: `Task "${t.name}" ${enabled ? "enabled" : "disabled"}.`,
      });
    } catch (e: unknown) {
      setToast({ severity: "error", text: formatSaveError(e) });
    } finally {
      setTogglingId(null);
    }
  };

  const handleRun = async (t: Task, debug = false) => {
    setRunningId(t.id);
    try {
      const log = await api.runTask(t.id, debug);
      setToast({
        severity: log.status === "success" ? "success" : "error",
        text: `[${t.name}] ${log.status.toUpperCase()} — HTTP ${log.http_status} (${log.duration_ms}ms, ${log.cookies_used} cookies): ${log.message}`,
        log,
      });
      if (debug && log.debug_log) {
        setDebugLogDialog(log);
      }
      await load();
    } catch (e: unknown) {
      setToast({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setRunningId(null);
    }
  };

  const executeRunAll = async (taskIds: number[]) => {
    if (taskIds.length === 0) return;
    setRunningBatch(true);
    try {
      const res = await api.runTasksBatch(taskIds);
      setBatchStatus({ pending: res.pending, running: res.running });
      setRunAllConfirmOpen(false);
      setToast({
        severity: "success",
        text: `Queued ${res.queued} task(s) for execution (pending: ${res.pending}, running: ${res.running}).`,
      });
    } catch (e: unknown) {
      setToast({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setRunningBatch(false);
    }
  };

  const handleRunAllClick = () => {
    if (filteredTasks.length === 0) return;
    if (filteredTasks.length > 5) {
      setRunAllConfirmOpen(true);
    } else {
      executeRunAll(filteredTasks.map((t) => t.id));
    }
  };

  const handleBatchEnableDisable = async (enable: boolean) => {
    setMoreAnchorEl(null);
    if (filteredTasks.length === 0) return;
    setBatchUpdating(true);
    try {
      const res = await api.batchUpdateTasks({
        task_ids: filteredTasks.map((t) => t.id),
        action: enable ? "enable" : "disable",
      });
      await load();
      setToast({
        severity: "success",
        text: `${enable ? "Enabled" : "Disabled"} ${res.updated} task(s).`,
      });
    } catch (e: unknown) {
      setToast({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setBatchUpdating(false);
    }
  };

  const handleOpenEditTags = () => {
    setMoreAnchorEl(null);
    setEditTagsAction("add_tag");
    setEditTagsValue("");
    setEditTagsOpen(true);
  };

  const handleConfirmEditTags = async () => {
    const tag = editTagsValue.trim();
    if (!tag || filteredTasks.length === 0) return;
    setBatchUpdating(true);
    try {
      const res = await api.batchUpdateTasks({
        task_ids: filteredTasks.map((t) => t.id),
        action: editTagsAction,
        tag,
      });
      await load();
      setEditTagsOpen(false);
      setEditTagsValue("");
      setToast({
        severity: "success",
        text:
          editTagsAction === "add_tag"
            ? `Added tag "${tag}" to ${res.updated} task(s).`
            : `Removed tag "${tag}" from ${res.updated} task(s).`,
      });
    } catch (e: unknown) {
      setToast({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setBatchUpdating(false);
    }
  };

  const handleConfirmSaveFilter = async () => {
    const name = saveFilterName.trim();
    if (!name) return;
    setSavingFilter(true);
    try {
      await api.createSavedFilter({ name, query_string: currentQueryString });
      const sf = await api.listSavedFilters();
      setSavedFilters(sf);
      setSaveFilterOpen(false);
      setSaveFilterName("");
      setToast({ severity: "success", text: `Filter "${name}" saved.` });
    } catch (e: unknown) {
      setToast({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setSavingFilter(false);
    }
  };

  const applySavedFilter = (sf: SavedFilter) => {
    const parsed = parseQueryState(sf.query_string);
    setSearchQuery(parsed.q);
    setProfileFilter(parsed.profile);
    setStatusFilter(parsed.status);
    setEnableFilter(parsed.enable);
    setSelectedTags(parsed.tags);
    setSortBy(parsed.sortBy);
    setSortDir(parsed.sortDir);
  };

  const handleDeleteSavedFilter = async (sf: SavedFilter) => {
    try {
      await api.deleteSavedFilter(sf.id);
      setSavedFilters((prev) => prev.filter((item) => item.id !== sf.id));
      setToast({ severity: "success", text: `Saved filter "${sf.name}" deleted.` });
    } catch (e: unknown) {
      setToast({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    }
  };

  const isFavTask = (t: Task) => (t.tags || []).includes("fav");

  const handleOpenCachedCookie = async (t: Task) => {
    setCachedCookieDialog({ task: t, loading: true, error: "", data: null });
    try {
      const data = await api.getTaskCachedCookie(t.id);
      setCachedCookieDialog({ task: t, loading: false, error: "", data });
    } catch (err) {
      setCachedCookieDialog({
        task: t,
        loading: false,
        error: err instanceof Error ? err.message : String(err),
        data: null,
      });
    }
  };

  const handleClearCachedCookie = async (taskId: number) => {
    if (!confirm(`Delete cookie cache of task #${taskId}?`)) {
      return;
    }
    try {
      await api.clearTaskCachedCookie(taskId);
      setCachedCookieDialog((prev) =>
        prev && prev.task.id === taskId && prev.data
          ? {
              ...prev,
              data: {
                ...prev.data,
                has_cached_cookie: false,
                cached_cookie_source_id: 0,
                stale: false,
                payload: null,
                raw_json: "",
              },
            }
          : prev,
      );
      await load();
    } catch (err) {
      setCachedCookieDialog((prev) =>
        prev ? { ...prev, error: err instanceof Error ? err.message : String(err) } : prev,
      );
    }
  };

  const handleToggleFav = async (t: Task) => {
    setFavTogglingId(t.id);
    const currentTags = t.tags || [];
    const fav = currentTags.includes("fav");
    const nextTags = fav ? currentTags.filter((tag) => tag !== "fav") : [...currentTags, "fav"];
    try {
      await api.updateTask(t.id, { tags: nextTags, updated_at: t.updated_at });
      await load();
      setToast({
        severity: "success",
        text: fav ? `Removed "${t.name}" from favourites.` : `Added "${t.name}" to favourites.`,
      });
    } catch (e: unknown) {
      setToast({ severity: "error", text: formatSaveError(e) });
    } finally {
      setFavTogglingId(null);
    }
  };

  const profileName = (id: number) => profiles.find((p) => p.id === id)?.name || `#${id}`;

  const assertionName = (id: number | null) => (id ? assertions.find((a) => a.id === id)?.name || `#${id}` : null);

  const allTags = Array.from(new Set(tasks.flatMap((t) => t.tags || []))).sort((a, b) => a.localeCompare(b));

  const toggleTag = (tag: string) => {
    setSelectedTags((prev) => (prev.length === 1 && prev[0] === tag ? [] : [tag]));
  };

  const normalizedQuery = searchQuery.trim().toLowerCase();
  const filteredTasks = tasks.filter((t) => {
    if (normalizedQuery) {
      const nameMatch = (t.name || "").toLowerCase().includes(normalizedQuery);
      const urlMatch = (t.url || "").toLowerCase().includes(normalizedQuery);
      const noteMatch = (t.note || "").toLowerCase().includes(normalizedQuery);
      if (!nameMatch && !urlMatch && !noteMatch) {
        return false;
      }
    }
    if (profileFilter !== "all") {
      if (t.profile_id !== Number(profileFilter)) {
        return false;
      }
    }
    if (statusFilter !== "all") {
      if (statusFilter === "pending") {
        if (t.last_status) {
          return false;
        }
      } else if (t.last_status !== statusFilter) {
        return false;
      }
    }
    if (enableFilter === "enabled" && !t.enabled) {
      return false;
    }
    if (enableFilter === "disabled" && t.enabled) {
      return false;
    }
    if (selectedTags.length > 0) {
      const taskTags = t.tags || [];
      if (!selectedTags.every((tag) => taskTags.includes(tag))) {
        return false;
      }
    }
    return true;
  });
  const hasActiveFilter =
    normalizedQuery !== "" ||
    profileFilter !== "all" ||
    statusFilter !== "all" ||
    enableFilter !== "all" ||
    selectedTags.length > 0;

  const handleSort = (key: SortKey) => {
    if (sortBy === key) {
      setSortDir((prev) => (prev === "asc" ? "desc" : "asc"));
    } else {
      setSortBy(key);
      setSortDir(key === "id" ? "desc" : "asc");
    }
  };

  const sortedTasks = useMemo(() => {
    const dir = sortDir === "asc" ? 1 : -1;
    const items = [...filteredTasks];
    items.sort((a, b) => {
      const aFav = isFavTask(a);
      const bFav = isFavTask(b);
      if (aFav !== bFav) {
        return aFav ? -1 : 1;
      }
      let cmp = 0;
      switch (sortBy) {
        case "id":
          cmp = a.id - b.id;
          break;
        case "name":
          cmp = (a.name || "").localeCompare(b.name || "");
          break;
        case "url": {
          const aVal = a.url || "";
          const bVal = b.url || "";
          cmp = aVal.localeCompare(bVal);
          break;
        }
        case "note":
          cmp = (a.note || "").localeCompare(b.note || "");
          break;
        case "profile":
          cmp = profileName(a.profile_id).localeCompare(profileName(b.profile_id));
          break;
        case "assertion":
          cmp = (assertionName(a.assertion_id) || "HTTP 200-299").localeCompare(
            assertionName(b.assertion_id) || "HTTP 200-299",
          );
          break;
        case "cron":
          cmp = (a.cron_expr || "").localeCompare(b.cron_expr || "");
          break;
        case "last_result": {
          const aStatus = a.last_status || "pending";
          const bStatus = b.last_status || "pending";
          cmp = aStatus.localeCompare(bStatus);
          if (cmp === 0) {
            const aTime = a.last_run_at ? new Date(a.last_run_at).getTime() : 0;
            const bTime = b.last_run_at ? new Date(b.last_run_at).getTime() : 0;
            cmp = aTime - bTime;
          }
          break;
        }
        case "enabled":
          cmp = Number(a.enabled) - Number(b.enabled);
          break;
      }
      if (cmp !== 0) {
        return cmp * dir;
      }
      return (a.id - b.id) * dir;
    });
    return items;
  }, [filteredTasks, sortBy, sortDir, profiles, assertions]);

  return (
    <Stack spacing={2.5}>
      <Box
        sx={{
          display: "flex",
          flexDirection: { xs: "column", sm: "row" },
          justifyContent: "space-between",
          alignItems: { xs: "stretch", sm: "center" },
          gap: 1.5,
        }}
      >
        <Box>
          <Typography variant="h5" sx={{
            fontWeight: 700
          }}>
            Tasks
          </Typography>
          <Typography variant="body2" sx={{
            color: "text.secondary"
          }}>
            Add a new url / js task
          </Typography>
        </Box>
        <Stack
          direction="row"
          spacing={1}
          useFlexGap
          sx={{
            flexWrap: "wrap",
            alignItems: "center"
          }}>
          <Button
            variant="outlined"
            color="secondary"
            startIcon={<PlayArrowIcon />}
            onClick={handleRunAllClick}
            disabled={filteredTasks.length === 0 || runningBatch}
          >
            {batchStatus.pending + batchStatus.running > 0
              ? `Run All (${batchStatus.pending + batchStatus.running} queued)`
              : `Run All (${filteredTasks.length})`}
          </Button>
          <Button
            variant="outlined"
            endIcon={<ArrowDropDownIcon />}
            onClick={(e) => setMoreAnchorEl(e.currentTarget)}
            disabled={filteredTasks.length === 0 || batchUpdating}
          >
            More
          </Button>
          <Menu anchorEl={moreAnchorEl} open={Boolean(moreAnchorEl)} onClose={() => setMoreAnchorEl(null)}>
            <MenuItem onClick={() => handleBatchEnableDisable(true)}>Enable All ({filteredTasks.length})</MenuItem>
            <MenuItem onClick={() => handleBatchEnableDisable(false)}>Disable All ({filteredTasks.length})</MenuItem>
            <MenuItem onClick={handleOpenEditTags}>Edit Tags ({filteredTasks.length})</MenuItem>
          </Menu>
          <Button variant="outlined" startIcon={<RefreshIcon />} onClick={handleRefresh} disabled={refreshing}>
            Refresh
          </Button>
          <Button variant="contained" startIcon={<AddIcon />} onClick={openCreate}>
            Add Task
          </Button>
        </Stack>
      </Box>

      <Card variant="outlined" sx={{ p: 2 }}>
        <Stack spacing={1.5}>
          <Stack direction={{ xs: "column", sm: "row" }} spacing={1.5} sx={{
            alignItems: { sm: "center" }
          }}>
            <TextField
              size="small"
              fullWidth
              placeholder="Filter tasks by name, URL, or note..."
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              slotProps={{
                input: {
                  startAdornment: (
                    <InputAdornment position="start">
                      <SearchIcon fontSize="small" color="action" />
                    </InputAdornment>
                  ),
                  endAdornment: searchQuery ? (
                    <InputAdornment position="end">
                      <IconButton size="small" aria-label="Clear search" onClick={() => setSearchQuery("")}>
                        <ClearIcon fontSize="small" />
                      </IconButton>
                    </InputAdornment>
                  ) : null,
                },
              }}
            />
            <FormControl size="small" sx={{ minWidth: { sm: 220 }, flexShrink: 0 }}>
              <InputLabel>Profile</InputLabel>
              <Select label="Profile" value={profileFilter} onChange={(e) => setProfileFilter(e.target.value)}>
                <MenuItem value="all">All Profiles</MenuItem>
                {profiles.map((p) => (
                  <MenuItem key={p.id} value={String(p.id)}>
                    {p.name}
                  </MenuItem>
                ))}
              </Select>
            </FormControl>
            <Button
              size="small"
              onClick={() => {
                setSearchQuery("");
                setProfileFilter("all");
                setStatusFilter("all");
                setEnableFilter("all");
                setSelectedTags([]);
              }}
              disabled={!hasActiveFilter}
              sx={{ flexShrink: 0 }}
            >
              Clear all ({filteredTasks.length}/{tasks.length})
            </Button>
            <Button
              size="small"
              variant="outlined"
              startIcon={<BookmarkAddIcon />}
              onClick={() => {
                setSaveFilterName("");
                setSaveFilterOpen(true);
              }}
              sx={{ flexShrink: 0 }}
            >
              Save filter
            </Button>
          </Stack>

          <Stack
            direction="row"
            spacing={1}
            useFlexGap
            sx={{
              flexWrap: "wrap",
              alignItems: "center"
            }}>
            <Typography
              variant="caption"
              sx={{
                color: "text.secondary",
                mr: 0.5
              }}>
              Status:
            </Typography>
            {(
              [
                { value: "success", label: "Success", color: "success" },
                { value: "failed", label: "Failed", color: "error" },
                { value: "pending", label: "Pending", color: "default" },
              ] as const
            ).map((opt) => (
              <Chip
                key={opt.value}
                size="small"
                label={opt.label}
                clickable
                color={statusFilter === opt.value ? opt.color : "default"}
                variant={statusFilter === opt.value ? "filled" : "outlined"}
                onClick={() => setStatusFilter((prev) => (prev === opt.value ? "all" : opt.value))}
              />
            ))}
            <Typography
              variant="caption"
              sx={{
                color: "text.secondary",
                ml: 1.5,
                mr: 0.5
              }}>
              Enable:
            </Typography>
            {(
              [
                { value: "enabled", label: "Enabled", color: "success" },
                { value: "disabled", label: "Disabled", color: "default" },
              ] as const
            ).map((opt) => (
              <Chip
                key={opt.value}
                size="small"
                label={opt.label}
                clickable
                color={enableFilter === opt.value ? opt.color : "default"}
                variant={enableFilter === opt.value ? "filled" : "outlined"}
                onClick={() => setEnableFilter((prev) => (prev === opt.value ? "all" : opt.value))}
              />
            ))}
          </Stack>

          {allTags.length > 0 && (
            <Stack
              direction="row"
              spacing={1}
              useFlexGap
              sx={{
                flexWrap: "wrap",
                alignItems: "center"
              }}>
              <Typography
                variant="caption"
                sx={{
                  color: "text.secondary",
                  mr: 0.5
                }}>
                Tags:
              </Typography>
              {allTags.map((tag) => {
                const active = selectedTags.includes(tag);
                return (
                  <Chip
                    key={tag}
                    size="small"
                    label={tag}
                    clickable
                    color={active ? "primary" : "default"}
                    variant={active ? "filled" : "outlined"}
                    onClick={() => toggleTag(tag)}
                  />
                );
              })}
            </Stack>
          )}

          {savedFilters.length > 0 && (
            <Stack
              direction="row"
              spacing={1}
              useFlexGap
              sx={{
                flexWrap: "wrap",
                alignItems: "center"
              }}>
              <Typography
                variant="caption"
                sx={{
                  color: "text.secondary",
                  mr: 0.5
                }}>
                Saved:
              </Typography>
              {savedFilters.map((sf) => {
                const active = sf.query_string === currentQueryString;
                return (
                  <Chip
                    key={sf.id}
                    size="small"
                    label={sf.name}
                    clickable
                    color={active ? "primary" : "default"}
                    variant={active ? "filled" : "outlined"}
                    onClick={() => applySavedFilter(sf)}
                    onDelete={() => handleDeleteSavedFilter(sf)}
                  />
                );
              })}
            </Stack>
          )}
        </Stack>
      </Card>

      {error && <Alert severity="error">{error}</Alert>}

      <Card>
        <TableContainer>
          <Table size="small" sx={{ tableLayout: "fixed", minWidth: 1180 }}>
            <TableHead>
              <TableRow>
                <TableCell sx={{ width: 76 }}>
                  <TableSortLabel
                    active={sortBy === "id"}
                    direction={sortBy === "id" ? sortDir : "asc"}
                    onClick={() => handleSort("id")}
                  >
                    ID
                  </TableSortLabel>
                </TableCell>
                <TableCell sx={{ width: 115 }}>
                  <TableSortLabel
                    active={sortBy === "name"}
                    direction={sortBy === "name" ? sortDir : "asc"}
                    onClick={() => handleSort("name")}
                  >
                    Name
                  </TableSortLabel>
                </TableCell>
                <TableCell sx={{ width: 140 }}>
                  <TableSortLabel
                    active={sortBy === "url"}
                    direction={sortBy === "url" ? sortDir : "asc"}
                    onClick={() => handleSort("url")}
                  >
                    URL
                  </TableSortLabel>
                </TableCell>
                <TableCell sx={{ width: 100 }}>
                  <TableSortLabel
                    active={sortBy === "profile"}
                    direction={sortBy === "profile" ? sortDir : "asc"}
                    onClick={() => handleSort("profile")}
                  >
                    Profile
                  </TableSortLabel>
                </TableCell>
                <TableCell sx={{ width: 100 }}>
                  <TableSortLabel
                    active={sortBy === "assertion"}
                    direction={sortBy === "assertion" ? sortDir : "asc"}
                    onClick={() => handleSort("assertion")}
                  >
                    Assertion
                  </TableSortLabel>
                </TableCell>
                <TableCell sx={{ width: 160 }}>
                  <TableSortLabel
                    active={sortBy === "cron"}
                    direction={sortBy === "cron" ? sortDir : "asc"}
                    onClick={() => handleSort("cron")}
                  >
                    Cron
                  </TableSortLabel>
                </TableCell>
                <TableCell sx={{ width: 200 }}>
                  <TableSortLabel
                    active={sortBy === "last_result"}
                    direction={sortBy === "last_result" ? sortDir : "asc"}
                    onClick={() => handleSort("last_result")}
                  >
                    Last Result
                  </TableSortLabel>
                </TableCell>
                <TableCell sx={{ width: 100 }}>
                  <TableSortLabel
                    active={sortBy === "enabled"}
                    direction={sortBy === "enabled" ? sortDir : "asc"}
                    onClick={() => handleSort("enabled")}
                  >
                    Enabled
                  </TableSortLabel>
                </TableCell>
                <TableCell align="right" sx={{ width: 100 }}>
                  Actions
                </TableCell>
                <TableCell sx={{ width: 140 }}>
                  <TableSortLabel
                    active={sortBy === "note"}
                    direction={sortBy === "note" ? sortDir : "asc"}
                    onClick={() => handleSort("note")}
                  >
                    Note
                  </TableSortLabel>
                </TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {sortedTasks.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={10} align="center" sx={{ py: 4 }}>
                    <Typography sx={{
                      color: "text.secondary"
                    }}>
                      {tasks.length === 0
                        ? 'No check-in tasks yet. Click "Add Task" to get started.'
                        : "No tasks match the current filter."}
                    </Typography>
                  </TableCell>
                </TableRow>
              ) : (
                sortedTasks.map((t) => {
                  const assertionLabel = assertionName(t.assertion_id) || "HTTP 200-299";
                  const nextRunText = !t.enabled
                    ? "Next: disabled"
                    : t.next_run_at
                      ? `Next: ${new Date(t.next_run_at).toLocaleString()}`
                      : "Next: -";
                  const lastRunTime = t.last_run_at ? new Date(t.last_run_at).toLocaleString() : "";
                  const lastStatusSummary = t.last_status
                    ? `${t.last_http_status || "-"}${lastRunTime ? ` · ${lastRunTime}` : ""}`
                    : "pending · never run";
                  const isLastFailed = Boolean(t.last_status && t.last_status !== "success");
                  const lastSuccessText = t.last_success_at ? new Date(t.last_success_at).toLocaleString() : "Never";
                  const fav = isFavTask(t);

                  return (
                    <TableRow
                      key={t.id}
                      hover
                      sx={{
                        height: 60,
                        ...(fav
                          ? {
                              bgcolor: "rgba(255, 193, 7, 0.08)",
                              "&:hover": { bgcolor: "rgba(255, 193, 7, 0.14)" },
                            }
                          : {}),
                      }}
                    >
                      <TableCell sx={{ py: 1, verticalAlign: "middle" }}>
                        <Typography
                          variant="body2"
                          noWrap
                          sx={{
                            fontWeight: 600,
                            fontFamily: "monospace",
                            lineHeight: "20px",

                            color:
                              t.last_status === "success"
                                ? "success.main"
                                : t.last_status === "failed"
                                  ? "error.main"
                                  : "text.secondary"
                          }}>
                          #{t.id}
                        </Typography>
                        <Typography
                          variant="caption"
                          noWrap
                          sx={{
                            color: "text.secondary",
                            display: "block",
                            lineHeight: "20px"
                          }}>
                          {t.task_type === "js" ? "JS" : t.method}
                          {t.real_browser ? " · CDP" : ""}
                          {t.debug_mode ? " · DBG" : ""}
                        </Typography>
                      </TableCell>

                      <TableCell sx={{ py: 1, verticalAlign: "middle" }}>
                        <Typography
                          variant="body2"
                          noWrap
                          title={t.name}
                          sx={{
                            fontWeight: 600,
                            lineHeight: "20px",

                            color:
                              t.last_status === "success"
                                ? "success.main"
                                : t.last_status === "failed"
                                  ? "error.main"
                                  : "text.secondary"
                          }}>
                          {t.name}
                        </Typography>
                        <Typography
                          variant="caption"
                          color={t.tags && t.tags.length > 0 ? "text.secondary" : "text.disabled"}
                          noWrap
                          title={t.tags && t.tags.length > 0 ? t.tags.join(", ") : ""}
                          sx={{
                            display: "block",
                            lineHeight: "20px"
                          }}>
                          {t.tags && t.tags.length > 0 ? t.tags.join(", ") : "-"}
                        </Typography>
                      </TableCell>

                      <TableCell sx={{ py: 1, verticalAlign: "middle" }}>
                        <Box
                          sx={{
                            display: "-webkit-box",
                            WebkitLineClamp: 2,
                            WebkitBoxOrient: "vertical",
                            overflow: "hidden",
                            wordBreak: "break-all",
                            fontSize: "0.75rem",
                            lineHeight: "20px",
                            height: "40px",
                          }}
                          title={t.url || ""}
                        >
                          {t.url ? (
                            <a href={t.url} target="_blank" rel="noopener noreferrer">
                              {t.url}
                            </a>
                          ) : (
                            <Typography component="span" variant="caption" sx={{
                              color: "text.disabled"
                            }}>
                              -
                            </Typography>
                          )}
                        </Box>
                      </TableCell>

                      <TableCell sx={{ py: 1, verticalAlign: "middle" }}>
                        <Typography
                          variant="body2"
                          sx={{ lineHeight: "20px" }}
                          noWrap
                          title={profileName(t.profile_id)}
                        >
                          {profileName(t.profile_id)}
                        </Typography>
                        <Typography
                          variant="caption"
                          noWrap
                          sx={{
                            color: "text.disabled",
                            display: "block",
                            lineHeight: "20px"
                          }}>
                          #{t.profile_id}
                        </Typography>
                      </TableCell>

                      <TableCell sx={{ py: 1, verticalAlign: "middle" }}>
                        <Typography
                          variant="body2"
                          color={t.assertion_id ? "text.primary" : "text.secondary"}
                          sx={{ lineHeight: "20px" }}
                          noWrap
                          title={assertionLabel}
                        >
                          {t.task_type !== "js" ? assertionLabel : "-"}
                        </Typography>
                        <Typography
                          variant="caption"
                          noWrap
                          sx={{
                            color: "text.disabled",
                            display: "block",
                            lineHeight: "20px"
                          }}>
                          {t.task_type === "js" || t.assertion_id ? "Custom" : "Default"}
                        </Typography>
                      </TableCell>

                      <TableCell sx={{ py: 1, verticalAlign: "middle" }}>
                        <Typography
                          variant="body2"
                          sx={{ fontFamily: "monospace", fontSize: "0.8125rem", lineHeight: "20px" }}
                          noWrap
                          title={t.cron_expr}
                        >
                          {t.cron_expr}
                        </Typography>
                        <Typography
                          variant="caption"
                          noWrap
                          title={nextRunText}
                          sx={{
                            color: "text.secondary",
                            display: "block",
                            lineHeight: "20px"
                          }}>
                          {nextRunText}
                        </Typography>
                      </TableCell>

                      <TableCell sx={{ py: 1, verticalAlign: "middle" }}>
                        {isLastFailed ? (
                          <Tooltip
                            arrow
                            placement="top"
                            title={
                              <Box>
                                <Box>{t.last_status + ": " + lastStatusSummary}</Box>
                                <Box>Last success: {lastSuccessText}</Box>
                              </Box>
                            }
                          >
                            <Typography
                              variant="body2"
                              sx={{
                                fontSize: "0.8125rem",
                                lineHeight: "20px",
                                color: "error.main",
                                fontWeight: 500,
                              }}
                              noWrap
                            >
                              {lastStatusSummary}
                            </Typography>
                          </Tooltip>
                        ) : (
                          <Typography
                            variant="body2"
                            sx={{
                              fontSize: "0.8125rem",
                              lineHeight: "20px",
                              color: !t.last_status ? "text.secondary" : "success.main",
                              fontWeight: t.last_status ? 500 : 400,
                            }}
                            noWrap
                            title={t.last_status + ": " + lastStatusSummary}
                          >
                            {lastStatusSummary}
                          </Typography>
                        )}
                        <Typography
                          variant="caption"
                          noWrap
                          title={t.last_message || ""}
                          sx={{
                            color: "text.secondary",
                            display: "block",
                            lineHeight: "20px"
                          }}>
                          {t.last_message || "-"}
                        </Typography>
                      </TableCell>

                      <TableCell sx={{ py: 1, verticalAlign: "middle" }}>
                        <Switch
                          size="small"
                          checked={t.enabled}
                          disabled={togglingId === t.id}
                          onChange={(e) => handleToggleEnabled(t, e.target.checked)}
                        />
                      </TableCell>

                      <TableCell align="right" sx={{ py: 1, verticalAlign: "middle" }}>
                        <Stack direction="row" spacing={0.25} sx={{
                          justifyContent: "flex-end"
                        }}>
                          <IconButton
                            size="small"
                            color={fav ? "warning" : "default"}
                            title={fav ? "Remove from favourites" : "Add to favourites"}
                            disabled={favTogglingId === t.id}
                            onClick={() => handleToggleFav(t)}
                          >
                            {fav ? <StarIcon fontSize="small" /> : <StarBorderIcon fontSize="small" />}
                          </IconButton>
                          <IconButton
                            size="small"
                            color="primary"
                            title="Run now"
                            disabled={runningId === t.id}
                            onClick={() => handleRun(t, false)}
                          >
                            <PlayArrowIcon fontSize="small" />
                          </IconButton>
                          <IconButton size="small" title="Edit" onClick={() => openEdit(t)}>
                            <EditIcon fontSize="small" />
                          </IconButton>
                          <IconButton
                            size="small"
                            title="More actions"
                            aria-label="More actions"
                            onClick={(e) => setActionMenu({ anchorEl: e.currentTarget, task: t })}
                          >
                            <MoreHorizIcon fontSize="small" />
                          </IconButton>
                        </Stack>
                      </TableCell>
                      <TableCell sx={{ py: 1, verticalAlign: "middle" }}>
                        <Box
                          sx={{
                            display: "-webkit-box",
                            WebkitLineClamp: 2,
                            WebkitBoxOrient: "vertical",
                            overflow: "hidden",
                            wordBreak: "break-word",
                            fontSize: "0.8125rem",
                            lineHeight: "20px",
                            height: "40px",
                            color: t.note ? "text.secondary" : "text.disabled",
                          }}
                          title={t.note || ""}
                        >
                          {t.note || "-"}
                        </Box>
                      </TableCell>
                    </TableRow>
                  );
                })
              )}
            </TableBody>
          </Table>
        </TableContainer>
      </Card>

      <Menu
        anchorEl={actionMenu?.anchorEl}
        open={Boolean(actionMenu)}
        onClose={() => setActionMenu(null)}
        anchorOrigin={{ vertical: "bottom", horizontal: "right" }}
        transformOrigin={{ vertical: "top", horizontal: "right" }}
      >
        {actionMenu && [
          <MenuItem
            key="debug-run"
            disabled={runningId === actionMenu.task.id}
            onClick={() => {
              const t = actionMenu.task;
              setActionMenu(null);
              handleRun(t, true);
            }}
          >
            <ListItemIcon>
              <BugReportIcon fontSize="small" color="warning" />
            </ListItemIcon>
            <ListItemText>Run (Debug)</ListItemText>
          </MenuItem>,
          <MenuItem
            key="logs"
            component="a"
            href={`/logs?task_id=${actionMenu.task.id}`}
            onClick={(e: React.MouseEvent) => {
              const t = actionMenu.task;
              setActionMenu(null);
              if (!e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey && onViewLogs) {
                e.preventDefault();
                onViewLogs(t.id);
              }
            }}
          >
            <ListItemIcon>
              <HistoryIcon fontSize="small" />
            </ListItemIcon>
            <ListItemText>View logs</ListItemText>
          </MenuItem>,
          <MenuItem
            key="cookies"
            onClick={() => {
              const t = actionMenu.task;
              setActionMenu(null);
              handleOpenCachedCookie(t);
            }}
          >
            <ListItemIcon>
              <CookieIcon
                fontSize="small"
                color={
                  actionMenu.task.has_cached_cookie
                    ? actionMenu.task.cached_cookie_stale
                      ? "warning"
                      : "info"
                    : "inherit"
                }
              />
            </ListItemIcon>
            <ListItemText>
              {actionMenu.task.has_cached_cookie
                ? actionMenu.task.cached_cookie_stale
                  ? "View cached cookies (stale)"
                  : "View cached cookies"
                : "View cached cookies (empty)"}
            </ListItemText>
          </MenuItem>,
          <Divider key="divider" />,
          <MenuItem
            key="delete"
            sx={{ color: "error.main" }}
            onClick={() => {
              const t = actionMenu.task;
              setActionMenu(null);
              setDeleteTarget(t);
            }}
          >
            <ListItemIcon>
              <DeleteIcon fontSize="small" color="error" />
            </ListItemIcon>
            <ListItemText>Delete</ListItemText>
          </MenuItem>,
        ]}
      </Menu>

      <Dialog
        open={open}
        {...makeDirtyDialogProps(isFormFieldsDirty || tagInput !== "", closeFormDialog)}
        maxWidth="sm"
        fullWidth
      >
        <DialogTitle>{form.id ? "Edit Check-in Task" : "Add Check-in Task"}</DialogTitle>
        <DialogContent>
          <Stack spacing={2} sx={{ mt: 1 }}>
            <FormControl fullWidth>
              <InputLabel>Task Type</InputLabel>
              <Select
                label="Task Type"
                value={form.task_type}
                onChange={(e) => {
                  const nextType = e.target.value as "url" | "js";
                  setForm({
                    ...form,
                    task_type: nextType,
                    template_id: nextType === "js" ? form.template_id : "",
                  });
                }}
              >
                <MenuItem value="url">URL Request (url)</MenuItem>
                <MenuItem value="js">JavaScript (js)</MenuItem>
              </Select>
            </FormControl>

            <FormControl fullWidth>
              <InputLabel>Profile *</InputLabel>
              <Select
                label="Profile *"
                value={form.profile_id}
                onChange={(e) =>
                  setForm({
                    ...form,
                    profile_id: String(e.target.value) === "" ? "" : Number(e.target.value),
                  })
                }
              >
                {profiles.map((p) => (
                  <MenuItem key={p.id} value={p.id}>
                    {p.name} ({p.tls_profile})
                  </MenuItem>
                ))}
              </Select>
            </FormControl>

            {form.task_type === "js" && (
              <FormControl fullWidth>
                <InputLabel>Template (Optional)</InputLabel>
                <Select
                  label="Template (Optional)"
                  value={form.template_id}
                  onChange={(e) =>
                    setForm({
                      ...form,
                      template_id: String(e.target.value) === "" ? "" : Number(e.target.value),
                    })
                  }
                >
                  <MenuItem value="">None (Custom Script)</MenuItem>
                  {templates.map((tpl) => (
                    <MenuItem key={tpl.id} value={tpl.id}>
                      {tpl.name} ({tpl.type})
                    </MenuItem>
                  ))}
                </Select>
              </FormControl>
            )}

            {form.task_type === "js" && form.template_id === "" && (
              <TextFieldWithCopy
                label="JavaScript Code *"
                placeholder={`(async () => {\n  const res = await fetch("https://example.com/api/checkin", { method: "POST" });\n  console.log("status:", res.status);\n  return res.ok ? 0 : 1;\n})()`}
                value={form.script}
                onChange={(e) => setForm({ ...form, script: e.target.value })}
                multiline
                minRows={8}
                fullWidth
                autoFocus
                slotProps={{ input: { sx: { fontFamily: "monospace", fontSize: "0.875rem" } } }}
                helperText="Supports fetch() (profile TLS/HTTP2 fingerprint, per-run CookieJar seeded from Cookie Source and auto-updated by Set-Cookie, discarded after run), crypto (Web Crypto API: getRandomValues, randomUUID, subtle), TextEncoder/TextDecoder, console, setTimeout, Promises, and env globals (prefer globalThis.env?.VAR over bare env.VAR for compatibility). Top-level await/return works via an auto-wrapped async IIFE workaround, though an explicit async IIFE is still recommended. Return 0 (or resolve) for success, non-zero (or reject) for failure."
              />
            )}

            <TextFieldWithCopy
              label={form.task_type === "url" ? "Check-in URL *" : "URL (Optional)"}
              placeholder="https://example.com/api/checkin"
              value={form.url}
              onChange={(e) => setForm({ ...form, url: e.target.value })}
              fullWidth
              autoFocus={form.task_type === "url"}
              helperText={
                form.task_type === "js"
                  ? "Optional. Supports ${VAR} substitution and is exposed as globalThis.env?.URL."
                  : "Supports ${VAR} substitution and is also exposed as globalThis.env?.URL."
              }
            />

            {form.task_type === "url" && (
              <FormControl fullWidth>
                <InputLabel>Assertion</InputLabel>
                <Select
                  label="Assertion"
                  value={form.assertion_id}
                  onChange={(e) =>
                    setForm({
                      ...form,
                      assertion_id: String(e.target.value) === "" ? "" : Number(e.target.value),
                    })
                  }
                >
                  <MenuItem value="">Default (HTTP 200-299)</MenuItem>
                  {assertions.map((a) => (
                    <MenuItem key={a.id} value={a.id}>
                      {a.name} ({a.status_codes || "any"})
                    </MenuItem>
                  ))}
                </Select>
              </FormControl>
            )}

            <TextFieldWithCopy
              label="Task Name (Optional)"
              placeholder="Auto-derived from URL if empty"
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
              helperText="Optional. Auto-derived from URL if left blank."
              fullWidth
            />

            <TextFieldWithCopy
              label="Note (Optional)"
              placeholder="Optional custom note"
              value={form.note}
              onChange={(e) => setForm({ ...form, note: e.target.value })}
              multiline
              maxRows={3}
              fullWidth
            />

            <Autocomplete
              multiple
              freeSolo
              options={allTags}
              value={form.tags}
              inputValue={tagInput}
              onInputChange={(_, newInput) => setTagInput(newInput)}
              onChange={(_, newValue) =>
                setForm({
                  ...form,
                  tags: Array.from(new Set(newValue.map((v) => v.trim()).filter(Boolean))),
                })
              }
              renderValue={(value, getItemProps) =>
                value.map((option, index) => (
                  <Chip size="small" label={option} {...getItemProps({ index })} key={option} />
                ))
              }
              renderInput={(params) => (
                <TextField
                  {...params}
                  label="Tags (Optional)"
                  placeholder="Type a tag and press Enter"
                  helperText="Press Enter to add a tag, or select from existing tags."
                />
              )}
            />

            <TextFieldWithCopy
              label="Env (.env format, Optional)"
              placeholder={`HOST=example.com\nTOKEN=secret123`}
              value={form.env}
              onChange={(e) => setForm({ ...form, env: e.target.value })}
              multiline
              minRows={3}
              maxRows={8}
              fullWidth
              slotProps={{ input: { sx: { fontFamily: "monospace", fontSize: "0.875rem" } } }}
              helperText="Task-scope .env variables (KEY=VALUE). Merged with Profile Env (task overrides profile); task URL is auto-written to URL."
            />

            <TextFieldWithCopy
              label="Schedule (Cron)"
              value={form.cron_expr}
              onChange={(e) => setForm({ ...form, cron_expr: e.target.value })}
              helperText="Supports standard cron (0 8 * * *), OpenBSD random (~ 8 * * *, 0~3~ 8 * * *), and Jenkins hash (H 8 * * *)"
              fullWidth
            />

            <Accordion variant="outlined">
              <AccordionSummary expandIcon={<ExpandMoreIcon />}>
                <Typography variant="body2" sx={{
                  fontWeight: 600
                }}>
                  Advanced Options (Optional)
                </Typography>
              </AccordionSummary>
              <AccordionDetails>
                <Stack spacing={2}>
                  <TextFieldWithCopy
                    label="Max Retries (-1 = unlimited until next cron, 0 = disabled)"
                    type="number"
                    value={form.max_retries}
                    onChange={(e) => setForm({ ...form, max_retries: Number(e.target.value) })}
                    fullWidth
                  />
                  {form.task_type === "url" && (
                    <>
                      <FormControl fullWidth>
                        <InputLabel>HTTP Method</InputLabel>
                        <Select
                          label="HTTP Method"
                          value={form.method}
                          onChange={(e) => setForm({ ...form, method: e.target.value })}
                        >
                          {["GET", "POST", "PUT", "PATCH", "DELETE"].map((m) => (
                            <MenuItem key={m} value={m}>
                              {m}
                            </MenuItem>
                          ))}
                        </Select>
                      </FormControl>
                      <TextFieldWithCopy
                        label="Custom Headers (JSON)"
                        value={form.headersText}
                        onChange={(e) => setForm({ ...form, headersText: e.target.value })}
                        multiline
                        minRows={2}
                        fullWidth
                      />
                      <TextFieldWithCopy
                        label="Request Body"
                        value={form.body}
                        onChange={(e) => setForm({ ...form, body: e.target.value })}
                        multiline
                        minRows={2}
                        fullWidth
                      />
                    </>
                  )}
                  <FormControl fullWidth>
                    <InputLabel>Telegram Notify Policy</InputLabel>
                    <Select
                      label="Telegram Notify Policy"
                      value={form.notify_policy}
                      onChange={(e) =>
                        setForm({
                          ...form,
                          notify_policy: e.target.value as TaskForm["notify_policy"],
                        })
                      }
                    >
                      <MenuItem value="inherit">Inherit Global Setting</MenuItem>
                      <MenuItem value="on_failure">On Failure Only</MenuItem>
                      <MenuItem value="always">Always</MenuItem>
                      <MenuItem value="never">Never</MenuItem>
                    </Select>
                  </FormControl>
                  {form.task_type === "url" && (
                    <FormControlLabel
                      control={
                        <Switch
                          checked={form.follow_redirects}
                          onChange={(e) => setForm({ ...form, follow_redirects: e.target.checked })}
                        />
                      }
                      label="Follow Redirects"
                    />
                  )}
                  <FormControlLabel
                    control={
                      <Switch
                        checked={form.cache_cookie}
                        onChange={(e) => setForm({ ...form, cache_cookie: e.target.checked })}
                      />
                    }
                    label="Cache cookie (CloudCookie only; clears on HTTP failure)"
                  />
                  {form.task_type === "url" && (
                    <FormControlLabel
                      control={
                        <Switch
                          checked={form.real_browser}
                          onChange={(e) => setForm({ ...form, real_browser: e.target.checked })}
                        />
                      }
                      label="Real Browser (use CDP headless browser; waits for load & matches DOM innerHTML)"
                    />
                  )}
                  <FormControlLabel
                    control={
                      <Switch
                        checked={form.debug_mode}
                        onChange={(e) => setForm({ ...form, debug_mode: e.target.checked })}
                      />
                    }
                    label="Debug Mode (log full HTTP request/response)"
                  />
                  <FormControlLabel
                    control={
                      <Switch
                        checked={form.enabled}
                        onChange={(e) => setForm({ ...form, enabled: e.target.checked })}
                      />
                    }
                    label="Enabled"
                  />
                </Stack>
              </AccordionDetails>
            </Accordion>
          </Stack>
        </DialogContent>
        {saveError && (
          <Box sx={{ px: 3, pb: 1 }}>
            <Alert severity="error" onClose={() => setSaveError("")}>
              {saveError}
            </Alert>
          </Box>
        )}
        <DialogActions>
          <Button onClick={() => setOpen(false)}>Cancel</Button>
          <Button
            variant="contained"
            onClick={handleSave}
            disabled={
              form.profile_id === "" ||
              (form.task_type === "js" ? form.template_id === "" && !form.script.trim() : !form.url.trim())
            }
          >
            Save
          </Button>
        </DialogActions>
      </Dialog>

      <Dialog open={!!debugLogDialog} onClose={() => setDebugLogDialog(null)} maxWidth="md" fullWidth>
        <DialogTitle>
          Debug Log — {debugLogDialog?.task_name} ({debugLogDialog?.status} / HTTP {debugLogDialog?.http_status || "-"})
        </DialogTitle>
        <DialogContent>
          {debugLogDialog && (
            <Stack spacing={1.5} sx={{ mt: 1 }}>
              <Typography variant="body2">
                <strong>Message:</strong> {debugLogDialog.message}
              </Typography>
              <Box
                component="pre"
                sx={{
                  p: 1.5,
                  bgcolor: "action.hover",
                  borderRadius: 1,
                  overflow: "auto",
                  maxHeight: 460,
                  fontSize: 12,
                  whiteSpace: "pre-wrap",
                  wordBreak: "break-all",
                }}
              >
                {debugLogDialog.debug_log || "(empty)"}
              </Box>
            </Stack>
          )}
        </DialogContent>
        <DialogActions>
          {debugLogDialog?.debug_log && (
            <Button onClick={() => navigator.clipboard?.writeText(debugLogDialog.debug_log || "")}>Copy</Button>
          )}
          <Button onClick={() => setDebugLogDialog(null)}>Close</Button>
        </DialogActions>
      </Dialog>

      <Dialog open={!!cachedCookieDialog} onClose={() => setCachedCookieDialog(null)} maxWidth="md" fullWidth>
        <DialogTitle>Cached Cookies — {cachedCookieDialog?.task.name}</DialogTitle>
        <DialogContent>
          {cachedCookieDialog?.loading && (
            <Box
              sx={{
                display: "flex",
                justifyContent: "center",
                py: 4
              }}>
              <CircularProgress size={28} />
            </Box>
          )}
          {cachedCookieDialog?.error && (
            <Alert severity="error" sx={{ mt: 1 }}>
              {cachedCookieDialog.error}
            </Alert>
          )}
          {cachedCookieDialog?.data &&
            (() => {
              const d = cachedCookieDialog.data;
              const cookiesByDomain = d.payload?.cookies || {};
              const domainCount = Object.keys(cookiesByDomain).length;
              const cookieCount = Object.values(cookiesByDomain).reduce(
                (sum, list) => sum + (Array.isArray(list) ? list.length : 0),
                0,
              );
              const formattedJson = !d.payload
                ? d.raw_json || ""
                : cachedCookieFormat === "plain"
                  ? JSON.stringify(toPlainCookieArray(cookiesByDomain), null, 4)
                  : JSON.stringify(d.payload, null, 2);
              return (
                <Stack spacing={1.5} sx={{ mt: 1 }}>
                  <Stack
                    direction="row"
                    spacing={1}
                    useFlexGap
                    sx={{
                      flexWrap: "wrap",
                      alignItems: "center",
                      justifyContent: "space-between"
                    }}>
                    <Stack
                      direction="row"
                      spacing={1}
                      useFlexGap
                      sx={{
                        flexWrap: "wrap",
                        alignItems: "center"
                      }}>
                      <Chip
                        size="small"
                        label={d.cache_cookie ? "Cache Cookie: Enabled" : "Cache Cookie: Disabled"}
                        color={d.cache_cookie ? "primary" : "default"}
                        variant="outlined"
                      />
                      {d.has_cached_cookie ? (
                        <Chip
                          size="small"
                          label={d.stale ? "Stale" : "Fresh"}
                          color={d.stale ? "warning" : "success"}
                        />
                      ) : (
                        <Chip size="small" label="No Cached Data" variant="outlined" />
                      )}
                      {d.cached_cookie_source_id > 0 && (
                        <Chip size="small" label={`Cookie Source #${d.cached_cookie_source_id}`} variant="outlined" />
                      )}
                      {d.has_cached_cookie && (
                        <Chip
                          size="small"
                          label={`${cookieCount} cookie(s) / ${domainCount} domain(s)`}
                          variant="outlined"
                        />
                      )}
                    </Stack>
                    {d.has_cached_cookie && d.payload && (
                      <ToggleButtonGroup
                        size="small"
                        exclusive
                        value={cachedCookieFormat}
                        onChange={(_, val) => {
                          if (val) setCachedCookieFormat(val);
                        }}
                      >
                        <ToggleButton value="raw">Raw</ToggleButton>
                        <ToggleButton value="plain">Plain JSON</ToggleButton>
                      </ToggleButtonGroup>
                    )}
                  </Stack>
                  {d.stale && d.has_cached_cookie && (
                    <Alert severity="warning">
                      This cached cookie is marked as stale because the previous run failed. The next run will fetch
                      fresh cookies from the cookie source, and will only update this cache if the run succeeds.
                    </Alert>
                  )}
                  {d.has_cached_cookie ? (
                    <Box
                      component="pre"
                      sx={{
                        p: 1.5,
                        bgcolor: "action.hover",
                        borderRadius: 1,
                        overflow: "auto",
                        maxHeight: 460,
                        fontSize: 12,
                        whiteSpace: "pre-wrap",
                        wordBreak: "break-all",
                      }}
                    >
                      {formattedJson}
                    </Box>
                  ) : (
                    <Typography
                      variant="body2"
                      sx={{
                        color: "text.secondary",
                        py: 2
                      }}>
                      No cached cookies stored for this task.
                    </Typography>
                  )}
                </Stack>
              );
            })()}
        </DialogContent>
        <DialogActions>
          {cachedCookieDialog?.data?.has_cached_cookie && (
            <>
              <Button color="error" onClick={() => handleClearCachedCookie(cachedCookieDialog.task.id)}>
                Clear Cache
              </Button>
              <Button
                onClick={() => {
                  const d = cachedCookieDialog.data;
                  if (!d) return;
                  const text = !d.payload
                    ? d.raw_json
                    : cachedCookieFormat === "plain"
                      ? JSON.stringify(toPlainCookieArray(d.payload.cookies), null, 4)
                      : JSON.stringify(d.payload, null, 2);
                  navigator.clipboard?.writeText(text);
                }}
              >
                Copy JSON
              </Button>
            </>
          )}
          <Button onClick={() => setCachedCookieDialog(null)}>Close</Button>
        </DialogActions>
      </Dialog>

      <Dialog open={!!deleteTarget} onClose={() => !deleting && setDeleteTarget(null)} maxWidth="xs" fullWidth>
        <DialogTitle>Delete Task</DialogTitle>
        <DialogContent>
          <Typography>
            Are you sure you want to delete task &ldquo;{deleteTarget?.name}&rdquo; (#{deleteTarget?.id})? This action
            cannot be undone.
          </Typography>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setDeleteTarget(null)} disabled={deleting}>
            Cancel
          </Button>
          <Button color="error" variant="contained" onClick={confirmDelete} disabled={deleting}>
            {deleting ? "Deleting..." : "Delete"}
          </Button>
        </DialogActions>
      </Dialog>

      <Dialog
        open={runAllConfirmOpen}
        onClose={() => !runningBatch && setRunAllConfirmOpen(false)}
        maxWidth="xs"
        fullWidth
      >
        <DialogTitle>Confirm Run All</DialogTitle>
        <DialogContent>
          <Typography>
            You are about to queue <strong>{filteredTasks.length}</strong> filtered tasks for execution. Continue?
          </Typography>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setRunAllConfirmOpen(false)} disabled={runningBatch}>
            Cancel
          </Button>
          <Button
            color="primary"
            variant="contained"
            onClick={() => executeRunAll(filteredTasks.map((t) => t.id))}
            disabled={runningBatch}
          >
            {runningBatch ? "Queuing..." : `Run All (${filteredTasks.length})`}
          </Button>
        </DialogActions>
      </Dialog>

      <Dialog open={saveFilterOpen} onClose={() => !savingFilter && setSaveFilterOpen(false)} maxWidth="xs" fullWidth>
        <DialogTitle>Save Filter</DialogTitle>
        <DialogContent>
          <Stack spacing={1.5} sx={{ mt: 1 }}>
            <TextFieldWithCopy
              autoFocus
              fullWidth
              size="small"
              label="Filter Name"
              placeholder="e.g. Failed daily tasks"
              value={saveFilterName}
              onChange={(e) => setSaveFilterName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && saveFilterName.trim() && !savingFilter) {
                  handleConfirmSaveFilter();
                }
              }}
            />
            <Typography
              variant="caption"
              sx={{
                color: "text.secondary",
                wordBreak: "break-all"
              }}>
              Query: {currentQueryString ? `?${currentQueryString}` : "(default / all tasks)"}
            </Typography>
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setSaveFilterOpen(false)} disabled={savingFilter}>
            Cancel
          </Button>
          <Button
            variant="contained"
            onClick={handleConfirmSaveFilter}
            disabled={!saveFilterName.trim() || savingFilter}
          >
            {savingFilter ? "Saving..." : "Save"}
          </Button>
        </DialogActions>
      </Dialog>

      <Dialog open={editTagsOpen} onClose={() => !batchUpdating && setEditTagsOpen(false)} maxWidth="xs" fullWidth>
        <DialogTitle>Edit Tags ({filteredTasks.length} tasks)</DialogTitle>
        <DialogContent>
          <Stack spacing={2} sx={{ mt: 1 }}>
            <ToggleButtonGroup
              exclusive
              fullWidth
              size="small"
              value={editTagsAction}
              onChange={(_, val) => {
                if (val) setEditTagsAction(val);
              }}
            >
              <ToggleButton value="add_tag">Add Tag</ToggleButton>
              <ToggleButton value="remove_tag">Remove Tag</ToggleButton>
            </ToggleButtonGroup>
            <Autocomplete
              freeSolo
              options={allTags}
              inputValue={editTagsValue}
              onInputChange={(_, val) => setEditTagsValue(val)}
              renderInput={(params) => (
                <TextField
                  {...params}
                  autoFocus
                  size="small"
                  label="Tag"
                  placeholder="Enter or select tag"
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && editTagsValue.trim() && !batchUpdating) {
                      e.preventDefault();
                      handleConfirmEditTags();
                    }
                  }}
                />
              )}
            />
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setEditTagsOpen(false)} disabled={batchUpdating}>
            Cancel
          </Button>
          <Button variant="contained" onClick={handleConfirmEditTags} disabled={!editTagsValue.trim() || batchUpdating}>
            {batchUpdating ? "Applying..." : "Apply"}
          </Button>
        </DialogActions>
      </Dialog>

      <Snackbar
        open={toast !== null}
        autoHideDuration={5000}
        onClose={() => setToast(null)}
        anchorOrigin={{ vertical: "bottom", horizontal: "right" }}
      >
        {toast ? (
          <Alert
            severity={toast.severity}
            variant="filled"
            onClose={() => setToast(null)}
            action={
              toast.log?.debug_log ? (
                <Button
                  color="inherit"
                  size="small"
                  onClick={() => {
                    setDebugLogDialog(toast.log!);
                    setToast(null);
                  }}
                >
                  View Debug Log
                </Button>
              ) : undefined
            }
          >
            {toast.text}
          </Alert>
        ) : undefined}
      </Snackbar>
    </Stack>
  );
}
