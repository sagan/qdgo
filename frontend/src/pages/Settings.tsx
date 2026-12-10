import { useEffect, useRef, useState } from "react";
import {
  Alert,
  Autocomplete,
  Box,
  Button,
  Card,
  CardContent,
  Chip,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  FormControl,
  InputLabel,
  Link,
  MenuItem,
  Select,
  Snackbar,
  Stack,
  Tab,
  Tabs,
  TextField,
  Typography,
} from "@mui/material";
import CheckIcon from "@mui/icons-material/Check";
import ContentCopyIcon from "@mui/icons-material/ContentCopy";
import SaveIcon from "@mui/icons-material/Save";
import SendIcon from "@mui/icons-material/Send";
import KeyIcon from "@mui/icons-material/Key";
import CachedIcon from "@mui/icons-material/Cached";
import DownloadIcon from "@mui/icons-material/Download";
import GitHubIcon from "@mui/icons-material/GitHub";
import SearchIcon from "@mui/icons-material/Search";
import TuneIcon from "@mui/icons-material/Tune";
import MemoryIcon from "@mui/icons-material/Memory";
import NotificationsIcon from "@mui/icons-material/Notifications";
import SecurityIcon from "@mui/icons-material/Security";
import InfoIcon from "@mui/icons-material/Info";
import CleaningServicesIcon from "@mui/icons-material/CleaningServices";
import RefreshIcon from "@mui/icons-material/Refresh";
import { api, AuthStatus, BunRuntimeInfo, DatabaseStats, Settings } from "../api/client";
import { pageCache, useNavigationCache } from "../utils/pageCache";
import { loadWithSwr, readApiCache } from "../utils/apiCache";
import TextFieldWithCopy from "../components/TextFieldWithCopy";
import { flushCacheAndServiceWorker } from "../utils/flushCache";

type SettingsTab = "general" | "runtime" | "notifications" | "security" | "about";
type SaveSection = "concurrency" | "retention" | "cdp" | "bun" | "ai" | "telegram";

interface ToastMessage {
  severity: "success" | "info" | "warning" | "error";
  text: string;
}

interface SettingsCacheData {
  cfg: Settings;
  savedCfg: Settings;
  authStatus: AuthStatus | null;
  dbStats: DatabaseStats | null;
  activeTab: SettingsTab;
}

const DEFAULT_SETTINGS: Settings = {
  telegram_bot_token: "",
  telegram_chat_id: "",
  telegram_notify_mode: "on_failure",
  browser_cdp_url: "",
  bun_path: "",
  detected_bun_path: "",
  log_retention_days: 31,
  max_concurrent_tasks: 20,
  max_concurrent_browser_tasks: 2,
  max_concurrent_bun_tasks: 3,
  scheduler_timezone: "",
  ai_base_url: "",
  ai_api_token: "",
  ai_model_id: "",
};

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  const val = bytes / 1024 ** i;
  return `${val >= 100 || i === 0 ? val.toFixed(0) : val.toFixed(2)} ${units[i]}`;
}

export default function SettingsPage() {
  const { isPopState, navSeq, finishScrollRestore } = useNavigationCache();
  const [initialCached] = useState<SettingsCacheData | undefined>(() =>
    isPopState ? pageCache.getData<SettingsCacheData>(pageCache.getCurrentUrl()) : undefined,
  );
  const [activeTab, setActiveTab] = useState<SettingsTab>(() => initialCached?.activeTab ?? "general");
  const [cfg, setCfg] = useState<Settings>(() => initialCached?.cfg ?? DEFAULT_SETTINGS);
  const [savedCfg, setSavedCfg] = useState<Settings>(() => initialCached?.savedCfg ?? DEFAULT_SETTINGS);
  const [savingSection, setSavingSection] = useState<SaveSection | null>(null);
  const [testingTelegram, setTestingTelegram] = useState(false);
  const [testingCDP, setTestingCDP] = useState(false);
  const [cdpMsg, setCdpMsg] = useState<{ severity: "success" | "warning" | "error"; text: string } | null>(null);
  const [detectedBuns, setDetectedBuns] = useState<BunRuntimeInfo[] | null>(null);
  const [detectingBun, setDetectingBun] = useState(false);
  const [downloadingBun, setDownloadingBun] = useState(false);
  const [bunMsg, setBunMsg] = useState<{ severity: "success" | "warning" | "error"; text: string } | null>(null);
  const [aiModels, setAiModels] = useState<string[]>([]);
  const [listingAIModels, setListingAIModels] = useState(false);
  const [testingAIModel, setTestingAIModel] = useState(false);
  const [aiMsg, setAiMsg] = useState<{ severity: "success" | "warning" | "error"; text: string } | null>(null);
  const [authStatus, setAuthStatus] = useState<AuthStatus | null>(() => initialCached?.authStatus ?? null);
  const [dbStats, setDbStats] = useState<DatabaseStats | null>(() => initialCached?.dbStats ?? null);
  const [loadingDBStats, setLoadingDBStats] = useState(false);
  const [vacuumingDB, setVacuumingDB] = useState(false);
  const [dbMsg, setDbMsg] = useState<{ severity: "success" | "info" | "error"; text: string } | null>(null);
  const hasLoadedRef = useRef(Boolean(initialCached));
  const [generatedAdmin, setGeneratedAdmin] = useState("");
  const [generatedMCP, setGeneratedMCP] = useState("");
  const [copiedKey, setCopiedKey] = useState<"admin" | "mcp" | null>(null);
  const [toast, setToast] = useState<ToastMessage | null>(null);
  const [resetTarget, setResetTarget] = useState<"admin" | "mcp" | null>(null);
  const [currentAdminToken, setCurrentAdminToken] = useState("");
  const [resetError, setResetError] = useState("");
  const [resetting, setResetting] = useState(false);
  const [flushing, setFlushing] = useState(false);

  useEffect(() => {
    const url = pageCache.getCurrentUrl();
    if (isPopState) {
      const cached = pageCache.getData<SettingsCacheData>(url);
      if (cached) {
        setCfg(cached.cfg);
        setSavedCfg(cached.savedCfg ?? cached.cfg);
        setAuthStatus(cached.authStatus);
        setDbStats(cached.dbStats ?? null);
        setActiveTab(cached.activeTab ?? "general");
        hasLoadedRef.current = true;
        pageCache.restoreScroll(url, finishScrollRestore);
        return;
      }
    }
    finishScrollRestore();
    const controller = new AbortController();
    loadWithSwr<{ settings: Settings; auth?: AuthStatus; db?: DatabaseStats }>({
      signal: controller.signal,
      readCache: async () => {
        const cachedSettings = await readApiCache<Settings>("/api/v1/settings");
        return cachedSettings ? { settings: cachedSettings } : undefined;
      },
      fetchFresh: async (signal) => {
        const [settings, auth, db] = await Promise.all([
          api.getSettings(signal),
          api.authStatus(signal),
          api.getDatabaseStats(signal),
        ]);
        return { settings, auth, db };
      },
      applyData: ({ settings, auth, db }) => {
        setCfg(settings);
        setSavedCfg(settings);
        if (auth !== undefined) setAuthStatus(auth);
        if (db !== undefined) setDbStats(db);
        hasLoadedRef.current = true;
      },
      onError: (e) => setToast({ severity: "error", text: String(e) }),
    });
    return () => controller.abort();
  }, [navSeq]);

  useEffect(() => {
    if (!hasLoadedRef.current) return;
    pageCache.setData<SettingsCacheData>(pageCache.getCurrentUrl(), {
      cfg,
      savedCfg,
      authStatus,
      dbStats,
      activeTab,
    });
  }, [cfg, savedCfg, authStatus, dbStats, activeTab]);

  const mergeSavedFields = (saved: Settings, patch: Partial<Settings>) => {
    const applyPatch = (prev: Settings) => {
      const next = { ...prev };
      for (const key of Object.keys(patch) as Array<keyof Settings>) {
        if (key in saved) {
          (next as Record<string, unknown>)[key] = saved[key];
        }
      }
      return next;
    };
    setCfg(applyPatch);
    setSavedCfg(applyPatch);
  };

  const handleSaveSection = async (section: SaveSection, patch: Partial<Settings>, successText: string) => {
    setSavingSection(section);
    try {
      const saved = await api.saveSettings(patch);
      mergeSavedFields(saved, patch);
      setToast({ severity: "success", text: successText });
    } catch (e: unknown) {
      setToast({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setSavingSection(null);
    }
  };

  const handleTestTelegram = async () => {
    setTestingTelegram(true);
    const patch: Partial<Settings> = {
      telegram_bot_token: cfg.telegram_bot_token,
      telegram_chat_id: cfg.telegram_chat_id,
      telegram_notify_mode: cfg.telegram_notify_mode,
    };
    try {
      const saved = await api.saveSettings(patch);
      mergeSavedFields(saved, patch);
      await api.testTelegram();
      setToast({ severity: "success", text: "Telegram settings saved & test notification sent!" });
    } catch (e: unknown) {
      setToast({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setTestingTelegram(false);
    }
  };

  const handleTestCDP = async () => {
    setTestingCDP(true);
    setCdpMsg(null);
    try {
      const res = await api.testBrowserCDP({ browser_cdp_url: cfg.browser_cdp_url });
      setCdpMsg({
        severity: "success",
        text: `CDP connection succeeded${res.product ? ` (${res.product})` : ""}.`,
      });
    } catch (e: unknown) {
      setCdpMsg({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setTestingCDP(false);
    }
  };

  const handleDetectBun = async () => {
    setDetectingBun(true);
    setBunMsg(null);
    try {
      const res = await api.detectBun();
      const runtimes = res.runtimes || [];
      const detectedPath = res.detected_bun_path ?? (runtimes.length > 0 ? runtimes[0].path : "");
      setDetectedBuns(runtimes);
      setCfg((prev) => ({ ...prev, detected_bun_path: detectedPath }));
      setBunMsg({
        severity: runtimes.length > 0 ? "success" : "warning",
        text:
          runtimes.length > 0
            ? `Detected ${runtimes.length} Bun runtime(s).`
            : "No Bun runtime detected on this system. You can click Download Bun below.",
      });
    } catch (e: unknown) {
      setBunMsg({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setDetectingBun(false);
    }
  };

  const handleDownloadBun = async () => {
    setDownloadingBun(true);
    setBunMsg(null);
    try {
      const info = await api.downloadBun();
      setCfg((prev) => ({ ...prev, bun_path: info.path, detected_bun_path: info.path }));
      setSavedCfg((prev) => ({ ...prev, bun_path: info.path, detected_bun_path: info.path }));
      setDetectedBuns([info]);
      const msgText = `Downloaded Bun v${info.version} to ${info.path} and saved to settings.`;
      setBunMsg({ severity: "success", text: msgText });
      setToast({ severity: "success", text: msgText });
    } catch (e: unknown) {
      setBunMsg({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setDownloadingBun(false);
    }
  };

  const handleListAIModels = async () => {
    setListingAIModels(true);
    setAiMsg(null);
    try {
      const res = await api.listAIModels({
        ai_base_url: cfg.ai_base_url,
        ai_api_token: cfg.ai_api_token,
      });
      const models = res.models || [];
      setAiModels(models);
      if (models.length > 0 && !cfg.ai_model_id) {
        setCfg((prev) => ({ ...prev, ai_model_id: models[0] }));
      }
      setAiMsg({
        severity: models.length > 0 ? "success" : "warning",
        text: models.length > 0 ? `Loaded ${models.length} model(s)` : "No models returned by the endpoint.",
      });
    } catch (e: unknown) {
      setAiMsg({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setListingAIModels(false);
    }
  };

  const handleTestAIModel = async () => {
    setTestingAIModel(true);
    setAiMsg(null);
    try {
      const res = await api.testAIModel({
        ai_base_url: cfg.ai_base_url,
        ai_api_token: cfg.ai_api_token,
        ai_model_id: cfg.ai_model_id,
      });
      setAiMsg({
        severity: "success",
        text: `Model test succeeded${res.reply ? ` (reply: ${res.reply})` : ""}.`,
      });
    } catch (e: unknown) {
      setAiMsg({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setTestingAIModel(false);
    }
  };

  const openResetDialog = (target: "admin" | "mcp") => {
    setResetTarget(target);
    setCurrentAdminToken("");
    setResetError("");
  };

  const handleConfirmReset = async () => {
    if (!resetTarget || !currentAdminToken.trim()) return;
    setResetting(true);
    setResetError("");
    try {
      const res = await api.updateAuthSettings({
        current_admin_token: currentAdminToken.trim(),
        ...(resetTarget === "admin" ? { generate_admin_token: true } : { generate_mcp_token: true }),
      });
      setAuthStatus((prev) => ({
        authenticated: prev?.authenticated ?? true,
        admin_configured: res.admin_configured,
        mcp_configured: res.mcp_configured,
      }));
      if (resetTarget === "admin" && res.generated_admin_token) {
        setGeneratedAdmin(res.generated_admin_token);
        setToast({
          severity: "success",
          text: "Admin Token reset and session cookie refreshed. Copy it below!",
        });
      }
      if (resetTarget === "mcp" && res.generated_mcp_token) {
        setGeneratedMCP(res.generated_mcp_token);
        setToast({ severity: "success", text: "MCP Bearer token reset. Copy it below!" });
      }
      setResetTarget(null);
      setCurrentAdminToken("");
    } catch (e: unknown) {
      setResetError(e instanceof Error ? e.message : String(e));
    } finally {
      setResetting(false);
    }
  };

  const handleCopyToken = async (kind: "admin" | "mcp", value: string) => {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(value);
      } else {
        const textarea = document.createElement("textarea");
        textarea.value = value;
        textarea.style.position = "fixed";
        textarea.style.opacity = "0";
        document.body.appendChild(textarea);
        textarea.select();
        document.execCommand("copy");
        document.body.removeChild(textarea);
      }
      setCopiedKey(kind);
      window.setTimeout(() => {
        setCopiedKey((prev) => (prev === kind ? null : prev));
      }, 2000);
    } catch (e: unknown) {
      setToast({ severity: "error", text: e instanceof Error ? e.message : "Failed to copy token" });
    }
  };

  const handleFlushCache = async () => {
    setFlushing(true);
    try {
      await flushCacheAndServiceWorker();
    } catch (e: unknown) {
      setToast({ severity: "error", text: e instanceof Error ? e.message : String(e) });
      setFlushing(false);
    }
  };

  const handleRefreshDBStats = async () => {
    setLoadingDBStats(true);
    setDbMsg(null);
    try {
      const stats = await api.getDatabaseStats();
      setDbStats(stats);
    } catch (e: unknown) {
      const text = e instanceof Error ? e.message : String(e);
      setDbMsg({ severity: "error", text });
      setToast({ severity: "error", text });
    } finally {
      setLoadingDBStats(false);
    }
  };

  const handleVacuumDB = async () => {
    setVacuumingDB(true);
    setDbMsg(null);
    try {
      const res = await api.vacuumDatabase();
      setDbStats(res.stats);
      const severity = res.reclaimed_bytes > 0 ? "success" : "info";
      const text =
        res.reclaimed_bytes > 0
          ? `Database vacuumed successfully. Reclaimed ${formatBytes(res.reclaimed_bytes)}.`
          : "Database vacuumed successfully. No additional disk space needed to be reclaimed.";
      setDbMsg({ severity, text });
      setToast({ severity, text });
    } catch (e: unknown) {
      const text = e instanceof Error ? e.message : String(e);
      setDbMsg({ severity: "error", text });
      setToast({ severity: "error", text });
    } finally {
      setVacuumingDB(false);
    }
  };

  const mcpURL = `${window.location.origin}/mcp`;

  return (
    <Stack spacing={1.5}>
      <Typography variant="h5" sx={{ fontWeight: 700 }}>
        Settings
      </Typography>

      <Box sx={{ borderBottom: 1, borderColor: "divider" }}>
        <Tabs
          value={activeTab}
          onChange={(_, v: SettingsTab) => setActiveTab(v)}
          variant="scrollable"
          scrollButtons="auto"
        >
          <Tab value="general" icon={<TuneIcon fontSize="small" />} iconPosition="start" label="General" />
          <Tab value="runtime" icon={<MemoryIcon fontSize="small" />} iconPosition="start" label="Runtime" />
          <Tab
            value="notifications"
            icon={<NotificationsIcon fontSize="small" />}
            iconPosition="start"
            label="Notifications"
          />
          <Tab value="security" icon={<SecurityIcon fontSize="small" />} iconPosition="start" label="Security" />
          <Tab value="about" icon={<InfoIcon fontSize="small" />} iconPosition="start" label="About" />
        </Tabs>
      </Box>

      {activeTab === "general" && (
        <Stack spacing={1.5}>
          <Card>
            <CardContent>
              <Stack spacing={1}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  Scheduler
                </Typography>
                <Typography variant="body2" sx={{ color: "text.secondary" }}>
                  Cron expressions are evaluated using the backend process timezone (configured via the <code>TZ</code>{" "}
                  environment variable, or the system local timezone if unset).
                </Typography>
                <TextField
                  label="Active Scheduler Timezone"
                  value={cfg.scheduler_timezone || "Loading..."}
                  slotProps={{ input: { readOnly: true } }}
                  fullWidth
                />
              </Stack>
            </CardContent>
          </Card>

          <Card>
            <CardContent>
              <Stack spacing={1}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  Task Queue Concurrency
                </Typography>
                <Typography variant="body2" sx={{ color: "text.secondary" }}>
                  Maximum number of tasks executed concurrently across the global queue (cron, retry, and batch runs).
                  Single manual runs and MCP triggers execute immediately without waiting in the queue. Excess queued
                  tasks wait in line, and each task can appear in the waiting queue at most once.
                </Typography>
                <TextField
                  label="Max Concurrent Tasks"
                  type="number"
                  slotProps={{ htmlInput: { min: 1, step: 1 } }}
                  value={cfg.max_concurrent_tasks}
                  onChange={(e) => {
                    const raw = e.target.value;
                    if (raw === "") {
                      setCfg({ ...cfg, max_concurrent_tasks: 1 });
                      return;
                    }
                    const parsed = Number(raw);
                    if (Number.isFinite(parsed)) {
                      setCfg({ ...cfg, max_concurrent_tasks: Math.max(1, Math.trunc(parsed)) });
                    }
                  }}
                  helperText={`Up to ${cfg.max_concurrent_tasks} queued task(s) can run at the same time across all types. Default is 20.`}
                  fullWidth
                />
                <TextField
                  label="Max Concurrent Browser Tasks"
                  type="number"
                  slotProps={{ htmlInput: { min: 1, step: 1 } }}
                  value={cfg.max_concurrent_browser_tasks}
                  onChange={(e) => {
                    const raw = e.target.value;
                    if (raw === "") {
                      setCfg({ ...cfg, max_concurrent_browser_tasks: 1 });
                      return;
                    }
                    const parsed = Number(raw);
                    if (Number.isFinite(parsed)) {
                      setCfg({ ...cfg, max_concurrent_browser_tasks: Math.max(1, Math.trunc(parsed)) });
                    }
                  }}
                  helperText={`Up to ${cfg.max_concurrent_browser_tasks} real_browser URL task(s) can run at the same time (also capped by Max Concurrent Tasks). Default is 2.`}
                  fullWidth
                />
                <TextField
                  label="Max Concurrent Full-Runtime JS Tasks"
                  type="number"
                  slotProps={{ htmlInput: { min: 1, step: 1 } }}
                  value={cfg.max_concurrent_bun_tasks}
                  onChange={(e) => {
                    const raw = e.target.value;
                    if (raw === "") {
                      setCfg({ ...cfg, max_concurrent_bun_tasks: 1 });
                      return;
                    }
                    const parsed = Number(raw);
                    if (Number.isFinite(parsed)) {
                      setCfg({ ...cfg, max_concurrent_bun_tasks: Math.max(1, Math.trunc(parsed)) });
                    }
                  }}
                  helperText={`Up to ${cfg.max_concurrent_bun_tasks} full_runtime Bun JS task(s) can run at the same time (also capped by Max Concurrent Tasks). Default is 3.`}
                  fullWidth
                />
                <Box sx={{ display: "flex", alignItems: "center", gap: 1.5, flexWrap: "wrap" }}>
                  <Button
                    variant="contained"
                    startIcon={<SaveIcon />}
                    onClick={() =>
                      handleSaveSection(
                        "concurrency",
                        {
                          max_concurrent_tasks: cfg.max_concurrent_tasks,
                          max_concurrent_browser_tasks: cfg.max_concurrent_browser_tasks,
                          max_concurrent_bun_tasks: cfg.max_concurrent_bun_tasks,
                        },
                        "Task Queue Concurrency settings saved.",
                      )
                    }
                    disabled={savingSection !== null}
                  >
                    {savingSection === "concurrency" ? "Saving..." : "Save"}
                  </Button>
                  {hasLoadedRef.current &&
                    (cfg.max_concurrent_tasks !== savedCfg.max_concurrent_tasks ||
                      cfg.max_concurrent_browser_tasks !== savedCfg.max_concurrent_browser_tasks ||
                      cfg.max_concurrent_bun_tasks !== savedCfg.max_concurrent_bun_tasks) && (
                      <Chip size="small" color="warning" variant="outlined" label="Unsaved" title="Unsaved change" />
                    )}
                </Box>
              </Stack>
            </CardContent>
          </Card>

          <Card>
            <CardContent>
              <Stack spacing={1}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  Execution Log Retention
                </Typography>
                <Typography variant="body2" sx={{ color: "text.secondary" }}>
                  Automatically delete task execution logs older than the configured number of days. Default is 31 days.
                  Set to 0 or -1 to retain logs permanently.
                </Typography>
                <TextField
                  label="Log Retention Days"
                  type="number"
                  slotProps={{ htmlInput: { min: -1, step: 1 } }}
                  value={cfg.log_retention_days}
                  onChange={(e) => {
                    const raw = e.target.value;
                    if (raw === "" || raw === "-") {
                      setCfg({ ...cfg, log_retention_days: 0 });
                      return;
                    }
                    const parsed = Number(raw);
                    if (Number.isFinite(parsed)) {
                      setCfg({ ...cfg, log_retention_days: Math.max(-1, Math.trunc(parsed)) });
                    }
                  }}
                  helperText={
                    cfg.log_retention_days <= 0
                      ? "Logs will be retained permanently until manually cleared."
                      : `Logs older than ${cfg.log_retention_days} day(s) will be automatically deleted.`
                  }
                  fullWidth
                />
                <Box sx={{ display: "flex", alignItems: "center", gap: 1.5, flexWrap: "wrap" }}>
                  <Button
                    variant="contained"
                    startIcon={<SaveIcon />}
                    onClick={() =>
                      handleSaveSection(
                        "retention",
                        { log_retention_days: cfg.log_retention_days },
                        "Execution Log Retention settings saved.",
                      )
                    }
                    disabled={savingSection !== null}
                  >
                    {savingSection === "retention" ? "Saving..." : "Save"}
                  </Button>
                  {hasLoadedRef.current && cfg.log_retention_days !== savedCfg.log_retention_days && (
                    <Chip size="small" color="warning" variant="outlined" label="Unsaved" title="Unsaved change" />
                  )}
                </Box>
              </Stack>
            </CardContent>
          </Card>
        </Stack>
      )}

      {activeTab === "runtime" && (
        <Stack spacing={1.5}>
          <Card>
            <CardContent>
              <Stack spacing={1}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  Real Browser Mode (CDP)
                </Typography>
                <Typography variant="body2" sx={{ color: "text.secondary" }}>
                  Optional: connect to your own headless Chrome/Chromium instance via Chrome DevTools Protocol (CDP) for
                  tasks with Real Browser enabled.
                </Typography>
                <TextFieldWithCopy
                  label="Browser CDP URL"
                  placeholder="http://127.0.0.1:9222"
                  helperText="HTTP or WebSocket CDP endpoint (e.g. http://127.0.0.1:9222)"
                  value={cfg.browser_cdp_url}
                  onChange={(e) => setCfg({ ...cfg, browser_cdp_url: e.target.value })}
                  fullWidth
                />
                {cdpMsg && (
                  <Alert severity={cdpMsg.severity} onClose={() => setCdpMsg(null)}>
                    {cdpMsg.text}
                  </Alert>
                )}
                <Box sx={{ display: "flex", alignItems: "center", gap: 1.5, flexWrap: "wrap" }}>
                  <Button variant="outlined" startIcon={<SendIcon />} onClick={handleTestCDP} disabled={testingCDP}>
                    {testingCDP ? "Testing..." : "Test"}
                  </Button>
                  <Button
                    variant="contained"
                    startIcon={<SaveIcon />}
                    onClick={() =>
                      handleSaveSection(
                        "cdp",
                        { browser_cdp_url: cfg.browser_cdp_url },
                        "Real Browser (CDP) settings saved.",
                      )
                    }
                    disabled={savingSection !== null}
                  >
                    {savingSection === "cdp" ? "Saving..." : "Save"}
                  </Button>
                  {hasLoadedRef.current && cfg.browser_cdp_url !== savedCfg.browser_cdp_url && (
                    <Chip size="small" color="warning" variant="outlined" label="Unsaved" title="Unsaved change" />
                  )}
                </Box>
              </Stack>
            </CardContent>
          </Card>

          <Card>
            <CardContent>
              <Stack spacing={1}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  Full JavaScript Runtime (Bun)
                </Typography>
                <Typography variant="body2" sx={{ color: "text.secondary" }}>
                  Optional: configure or download{" "}
                  <Link
                    href="https://github.com/oven-sh/bun"
                    underline="hover"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    Bun
                  </Link>{" "}
                  for JS tasks with Full Runtime enabled (supports npm packages such as <code>puppeteer-core</code>,
                  standard <code>import</code>, and <code>process.env.CDP_URL</code>).
                </Typography>
                <TextFieldWithCopy
                  label="Bun Binary Path"
                  placeholder="/usr/local/bin/bun"
                  helperText="Leave empty to auto-detect from PATH, /usr/local/bin, /usr/bin, or <data-dir>/bin/bun"
                  value={cfg.bun_path}
                  onChange={(e) => setCfg({ ...cfg, bun_path: e.target.value })}
                  fullWidth
                />
                {!cfg.bun_path.trim() && (
                  <Box sx={{ display: "flex", alignItems: "center", gap: 1, flexWrap: "wrap" }}>
                    <Typography variant="body2" sx={{ color: "text.secondary" }}>
                      Detected System Bun Path:
                    </Typography>
                    {cfg.detected_bun_path ? (
                      <Chip size="small" label={cfg.detected_bun_path} color="success" variant="outlined" />
                    ) : (
                      <Chip size="small" label="Not Found" color="default" variant="outlined" />
                    )}
                  </Box>
                )}
                {detectedBuns && detectedBuns.length > 0 && (
                  <Box sx={{ display: "flex", gap: 1, flexWrap: "wrap", alignItems: "center" }}>
                    <Typography variant="body2" sx={{ color: "text.secondary" }}>
                      Detected:
                    </Typography>
                    {detectedBuns.map((rt) => (
                      <Chip
                        key={rt.path}
                        label={`${rt.path} (v${rt.version})`}
                        color={cfg.bun_path === rt.path ? "primary" : "default"}
                        variant={cfg.bun_path === rt.path ? "filled" : "outlined"}
                        onClick={() => setCfg({ ...cfg, bun_path: rt.path })}
                      />
                    ))}
                  </Box>
                )}
                {bunMsg && (
                  <Alert severity={bunMsg.severity} onClose={() => setBunMsg(null)}>
                    {bunMsg.text}
                  </Alert>
                )}
                <Box sx={{ display: "flex", alignItems: "center", gap: 1.5, flexWrap: "wrap" }}>
                  <Button
                    variant="outlined"
                    startIcon={<SearchIcon />}
                    onClick={handleDetectBun}
                    disabled={detectingBun || downloadingBun}
                  >
                    {detectingBun ? "Detecting..." : "Detect Bun"}
                  </Button>
                  <Button
                    variant="outlined"
                    startIcon={<DownloadIcon />}
                    onClick={handleDownloadBun}
                    disabled={downloadingBun || detectingBun}
                  >
                    {downloadingBun ? "Downloading..." : "Download Bun"}
                  </Button>
                  <Button
                    variant="contained"
                    startIcon={<SaveIcon />}
                    onClick={() => handleSaveSection("bun", { bun_path: cfg.bun_path }, "Bun runtime settings saved.")}
                    disabled={savingSection !== null}
                  >
                    {savingSection === "bun" ? "Saving..." : "Save"}
                  </Button>
                  {hasLoadedRef.current && cfg.bun_path !== savedCfg.bun_path && (
                    <Chip size="small" color="warning" variant="outlined" label="Unsaved" title="Unsaved change" />
                  )}
                </Box>
              </Stack>
            </CardContent>
          </Card>

          <Card>
            <CardContent>
              <Stack spacing={1}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  AI Settings
                </Typography>
                <Typography variant="body2" sx={{ color: "text.secondary" }}>
                  Optional: configure an OpenAI-compatible multimodal LLM for OCR in JS tasks via{" "}
                  <code>process.env.OCR_URL</code>. JS scripts can <code>POST</code> or <code>PUT</code> an image URL,
                  data URL (<code>data:[&lt;media-type&gt;][;base64],&lt;data&gt;</code>), raw binary image bytes, or
                  base64-encoded image data to <code>process.env.OCR_URL</code> to get the recognized text.
                </Typography>
                <TextFieldWithCopy
                  label="API Base URL"
                  placeholder="https://ai.example.com/v1"
                  helperText="OpenAI-compatible base URL (e.g. https://ai.example.com/v1)"
                  value={cfg.ai_base_url}
                  onChange={(e) => setCfg({ ...cfg, ai_base_url: e.target.value })}
                  fullWidth
                />
                <TextField
                  label="API Token (Optional)"
                  type="password"
                  placeholder="sk-..."
                  helperText="Optional Bearer token for the AI API endpoint"
                  value={cfg.ai_api_token}
                  onChange={(e) => setCfg({ ...cfg, ai_api_token: e.target.value })}
                  fullWidth
                />
                <Autocomplete
                  freeSolo
                  options={aiModels}
                  value={cfg.ai_model_id}
                  onInputChange={(_, newValue) => setCfg({ ...cfg, ai_model_id: newValue })}
                  onChange={(_, newValue) =>
                    setCfg({ ...cfg, ai_model_id: typeof newValue === "string" ? newValue : "" })
                  }
                  renderInput={(params) => (
                    <TextField
                      {...params}
                      label="Model ID"
                      placeholder="gpt-4o"
                      helperText="Multimodal model ID (click List Models to fetch available models, or enter manually)"
                      fullWidth
                    />
                  )}
                />
                {aiModels.length > 0 && (
                  <Box sx={{ display: "flex", gap: 1, flexWrap: "wrap", alignItems: "center" }}>
                    <Typography variant="body2" sx={{ color: "text.secondary" }}>
                      Available models:
                    </Typography>
                    {aiModels.map((m) => (
                      <Chip
                        key={m}
                        label={m}
                        size="small"
                        color={cfg.ai_model_id === m ? "primary" : "default"}
                        variant={cfg.ai_model_id === m ? "filled" : "outlined"}
                        onClick={() => setCfg({ ...cfg, ai_model_id: m })}
                      />
                    ))}
                  </Box>
                )}
                {aiMsg && (
                  <Alert severity={aiMsg.severity} onClose={() => setAiMsg(null)}>
                    {aiMsg.text}
                  </Alert>
                )}
                <Box sx={{ display: "flex", alignItems: "center", gap: 1.5, flexWrap: "wrap" }}>
                  <Button
                    variant="outlined"
                    startIcon={<SearchIcon />}
                    onClick={handleListAIModels}
                    disabled={listingAIModels || testingAIModel || savingSection === "ai"}
                  >
                    {listingAIModels ? "Listing..." : "List Models"}
                  </Button>
                  <Button
                    variant="outlined"
                    title="Test Model"
                    startIcon={<SendIcon />}
                    onClick={handleTestAIModel}
                    disabled={testingAIModel || listingAIModels || savingSection === "ai"}
                  >
                    {testingAIModel ? "Testing..." : "Test"}
                  </Button>
                  <Button
                    variant="contained"
                    startIcon={<SaveIcon />}
                    onClick={() =>
                      handleSaveSection(
                        "ai",
                        {
                          ai_base_url: cfg.ai_base_url,
                          ai_api_token: cfg.ai_api_token,
                          ai_model_id: cfg.ai_model_id,
                        },
                        "AI settings saved.",
                      )
                    }
                    disabled={savingSection !== null || listingAIModels || testingAIModel}
                  >
                    {savingSection === "ai" ? "Saving..." : "Save"}
                  </Button>
                  {hasLoadedRef.current &&
                    (cfg.ai_base_url !== savedCfg.ai_base_url ||
                      cfg.ai_api_token !== savedCfg.ai_api_token ||
                      cfg.ai_model_id !== savedCfg.ai_model_id) && (
                      <Chip size="small" color="warning" variant="outlined" label="Unsaved" title="Unsaved change" />
                    )}
                </Box>
              </Stack>
            </CardContent>
          </Card>
        </Stack>
      )}

      {activeTab === "notifications" && (
        <Stack spacing={1.5}>
          <Card>
            <CardContent>
              <Stack spacing={1}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  Telegram Bot Notifications
                </Typography>
                <TextFieldWithCopy
                  label="Telegram Bot Token"
                  value={cfg.telegram_bot_token}
                  onChange={(e) => setCfg({ ...cfg, telegram_bot_token: e.target.value })}
                  fullWidth
                />
                <TextFieldWithCopy
                  label="Telegram Chat ID"
                  value={cfg.telegram_chat_id}
                  onChange={(e) => setCfg({ ...cfg, telegram_chat_id: e.target.value })}
                  fullWidth
                />
                <FormControl fullWidth>
                  <InputLabel>Default Notification Mode</InputLabel>
                  <Select
                    label="Default Notification Mode"
                    value={cfg.telegram_notify_mode}
                    onChange={(e) =>
                      setCfg({
                        ...cfg,
                        telegram_notify_mode: e.target.value as Settings["telegram_notify_mode"],
                      })
                    }
                  >
                    <MenuItem value="on_failure">On Failure Only</MenuItem>
                    <MenuItem value="always">Always (Success &amp; Failure)</MenuItem>
                    <MenuItem value="never">Never</MenuItem>
                  </Select>
                </FormControl>
                <Box sx={{ display: "flex", alignItems: "center", gap: 1.5, flexWrap: "wrap" }}>
                  <Button
                    variant="outlined"
                    title="Save and Send Test Message"
                    startIcon={<SendIcon />}
                    onClick={handleTestTelegram}
                    disabled={testingTelegram || savingSection === "telegram"}
                  >
                    {testingTelegram ? "Sending..." : "Test"}
                  </Button>
                  <Button
                    variant="contained"
                    startIcon={<SaveIcon />}
                    onClick={() =>
                      handleSaveSection(
                        "telegram",
                        {
                          telegram_bot_token: cfg.telegram_bot_token,
                          telegram_chat_id: cfg.telegram_chat_id,
                          telegram_notify_mode: cfg.telegram_notify_mode,
                        },
                        "Telegram notification settings saved.",
                      )
                    }
                    disabled={savingSection !== null || testingTelegram}
                  >
                    {savingSection === "telegram" ? "Saving..." : "Save"}
                  </Button>
                  {hasLoadedRef.current &&
                    (cfg.telegram_bot_token !== savedCfg.telegram_bot_token ||
                      cfg.telegram_chat_id !== savedCfg.telegram_chat_id ||
                      cfg.telegram_notify_mode !== savedCfg.telegram_notify_mode) && (
                      <Chip size="small" color="warning" variant="outlined" label="Unsaved" title="Unsaved change" />
                    )}
                </Box>
              </Stack>
            </CardContent>
          </Card>
        </Stack>
      )}

      {activeTab === "security" && (
        <Stack spacing={1.5}>
          <Card>
            <CardContent>
              <Stack spacing={1}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  Authentication &amp; Security Tokens
                </Typography>
                <Typography variant="body2" sx={{ color: "text.secondary" }}>
                  Token hashes are stored in SQLite. Changing the Admin Token invalidates previous browser cookies.
                </Typography>
                <Box
                  sx={{
                    display: "flex",
                    justifyContent: "space-between",
                    alignItems: "center",
                    gap: 2,
                  }}
                >
                  <Box>
                    <Typography variant="subtitle2" sx={{ fontWeight: 600 }}>
                      Admin Token
                    </Typography>
                    <Typography variant="body2" sx={{ color: "text.secondary" }}>
                      {authStatus?.admin_configured
                        ? "Already configured (hash stored in SQLite)."
                        : "Not configured yet (currently using an ephemeral token for this run)."}
                    </Typography>
                  </Box>
                  <Button
                    variant="contained"
                    startIcon={<KeyIcon />}
                    onClick={() => openResetDialog("admin")}
                    sx={{ whiteSpace: "nowrap", flexShrink: 0 }}
                  >
                    Reset
                  </Button>
                </Box>
                {generatedAdmin && (
                  <Alert severity="warning" onClose={() => setGeneratedAdmin("")}>
                    <Stack direction="row" spacing={1} useFlexGap sx={{ alignItems: "center", flexWrap: "wrap" }}>
                      <Box>
                        Copy your new Admin Token now (it will not be shown again): <code>{generatedAdmin}</code>
                      </Box>
                      <Button
                        size="small"
                        variant="outlined"
                        color="inherit"
                        startIcon={copiedKey === "admin" ? <CheckIcon /> : <ContentCopyIcon />}
                        onClick={() => handleCopyToken("admin", generatedAdmin)}
                      >
                        {copiedKey === "admin" ? "Copied" : "Copy"}
                      </Button>
                    </Stack>
                  </Alert>
                )}

                <Box
                  sx={{
                    display: "flex",
                    justifyContent: "space-between",
                    alignItems: "center",
                    gap: 2,
                  }}
                >
                  <Box>
                    <Typography variant="subtitle2" sx={{ fontWeight: 600 }}>
                      MCP Bearer Token
                    </Typography>
                    <Typography variant="body2" sx={{ color: "text.secondary" }}>
                      {authStatus?.mcp_configured
                        ? "Already configured (hash stored in SQLite)."
                        : "Not configured yet."}
                    </Typography>
                  </Box>
                  <Button
                    variant="contained"
                    color="secondary"
                    startIcon={<KeyIcon />}
                    onClick={() => openResetDialog("mcp")}
                    sx={{ whiteSpace: "nowrap", flexShrink: 0 }}
                  >
                    Reset
                  </Button>
                </Box>
                {generatedMCP && (
                  <Alert severity="warning" onClose={() => setGeneratedMCP("")}>
                    <Stack direction="row" spacing={1} useFlexGap sx={{ alignItems: "center", flexWrap: "wrap" }}>
                      <Box>
                        Copy your new MCP Bearer Token now (it will not be shown again): <code>{generatedMCP}</code>
                      </Box>
                      <Button
                        size="small"
                        variant="outlined"
                        color="inherit"
                        startIcon={copiedKey === "mcp" ? <CheckIcon /> : <ContentCopyIcon />}
                        onClick={() => handleCopyToken("mcp", generatedMCP)}
                      >
                        {copiedKey === "mcp" ? "Copied" : "Copy"}
                      </Button>
                    </Stack>
                  </Alert>
                )}
              </Stack>
            </CardContent>
          </Card>

          <Card>
            <CardContent>
              <Stack spacing={1}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  Built-in MCP Server (AI Native)
                </Typography>
                <Typography variant="body2" sx={{ color: "text.secondary" }}>
                  AI agents can manage profiles, cookie sources, tasks, logs, and trigger check-ins via Streamable HTTP
                  (requires <code>Authorization: Bearer &lt;mcp_token&gt;</code>):
                </Typography>
                <Typography variant="subtitle2">Streamable HTTP Endpoint:</Typography>
                <Box component="pre" sx={{ p: 1.5, bgcolor: "action.hover", borderRadius: 1, fontSize: 13 }}>
                  <TextFieldWithCopy fullWidth size="small" value={mcpURL} />
                </Box>
              </Stack>
            </CardContent>
          </Card>
        </Stack>
      )}

      {activeTab === "about" && (
        <Stack spacing={1.5}>
          <Card>
            <CardContent>
              <Stack spacing={1.5}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  Database Maintenance
                </Typography>
                <Typography variant="body2" sx={{ color: "text.secondary" }}>
                  Inspect SQLite disk usage and run <code>VACUUM</code> to rebuild the database file and reclaim unused
                  free space.
                </Typography>
                {dbStats ? (
                  <Stack spacing={1}>
                    <Box sx={{ display: "flex", gap: 1, flexWrap: "wrap" }}>
                      <Chip
                        label={`Total Disk Usage: ${formatBytes(dbStats.total_size_bytes)}`}
                        color="primary"
                        variant="outlined"
                      />
                      <Chip label={`Main DB: ${formatBytes(dbStats.db_size_bytes)}`} variant="outlined" />
                      {dbStats.wal_size_bytes > 0 && (
                        <Chip label={`WAL: ${formatBytes(dbStats.wal_size_bytes)}`} variant="outlined" />
                      )}
                      {dbStats.shm_size_bytes > 0 && (
                        <Chip label={`SHM: ${formatBytes(dbStats.shm_size_bytes)}`} variant="outlined" />
                      )}
                      <Chip
                        label={`Reclaimable: ${formatBytes(dbStats.reclaimable_bytes)} (${dbStats.freelist_count} free page(s))`}
                        color={dbStats.reclaimable_bytes > 0 ? "warning" : "default"}
                        variant="outlined"
                      />
                      <Chip label={`Journal Mode: ${dbStats.journal_mode.toUpperCase()}`} variant="outlined" />
                      <Chip
                        label={`Pages: ${dbStats.page_count} × ${formatBytes(dbStats.page_size)}`}
                        variant="outlined"
                      />
                    </Box>
                    <Typography variant="caption" sx={{ color: "text.secondary", wordBreak: "break-all" }}>
                      Database Path: <code>{dbStats.db_path}</code>
                    </Typography>
                  </Stack>
                ) : (
                  <Typography variant="body2" sx={{ color: "text.secondary" }}>
                    Loading database statistics...
                  </Typography>
                )}
                {dbMsg && (
                  <Alert severity={dbMsg.severity} onClose={() => setDbMsg(null)}>
                    {dbMsg.text}
                  </Alert>
                )}
                <Box sx={{ display: "flex", gap: 2, flexWrap: "wrap" }}>
                  <Button
                    variant="outlined"
                    startIcon={<RefreshIcon />}
                    onClick={handleRefreshDBStats}
                    disabled={loadingDBStats || vacuumingDB}
                  >
                    {loadingDBStats ? "Refreshing..." : "Refresh"}
                  </Button>
                  <Button
                    variant="contained"
                    color="warning"
                    startIcon={<CleaningServicesIcon />}
                    onClick={handleVacuumDB}
                    disabled={vacuumingDB || loadingDBStats}
                  >
                    {vacuumingDB ? "Reclaiming..." : "Reclaim Space"}
                  </Button>
                </Box>
              </Stack>
            </CardContent>
          </Card>

          <Card>
            <CardContent>
              <Stack spacing={1}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  Cache &amp; Service Worker
                </Typography>
                <Typography variant="body2" sx={{ color: "text.secondary" }}>
                  Unregister the active service worker, clear all browser caches, and reload the page.
                </Typography>
                <Box sx={{ display: "flex", gap: 2 }}>
                  <Button
                    variant="outlined"
                    color="warning"
                    startIcon={<CachedIcon />}
                    onClick={handleFlushCache}
                    disabled={flushing}
                  >
                    {flushing ? "Flushing..." : "Flush cache & service worker"}
                  </Button>
                </Box>
              </Stack>
            </CardContent>
          </Card>

          <Card>
            <CardContent>
              <Stack spacing={1}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  About
                </Typography>
                <Box sx={{ display: "flex", alignItems: "center", gap: 1 }}>
                  <GitHubIcon fontSize="small" color="action" />
                  <Link
                    href="https://github.com/sagan/qdgo"
                    target="_blank"
                    rel="noopener noreferrer"
                    underline="hover"
                    variant="body2"
                  >
                    https://github.com/sagan/qdgo
                  </Link>
                </Box>
              </Stack>
            </CardContent>
          </Card>
        </Stack>
      )}

      <Dialog open={resetTarget !== null} onClose={() => !resetting && setResetTarget(null)} maxWidth="xs" fullWidth>
        <DialogTitle>{resetTarget === "admin" ? "Reset Admin Token" : "Reset MCP Bearer Token"}</DialogTitle>
        <DialogContent>
          <Stack spacing={1} sx={{ mt: 1 }}>
            <Typography variant="body2" sx={{ color: "text.secondary" }}>
              Please enter your current Admin Token to verify this action.
            </Typography>
            {resetError && <Alert severity="error">{resetError}</Alert>}
            <TextField
              autoFocus
              fullWidth
              size="small"
              type="password"
              label="Current Admin Token"
              value={currentAdminToken}
              onChange={(e) => setCurrentAdminToken(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && currentAdminToken.trim() && !resetting) {
                  handleConfirmReset();
                }
              }}
            />
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setResetTarget(null)} disabled={resetting}>
            Cancel
          </Button>
          <Button
            variant="contained"
            color={resetTarget === "mcp" ? "secondary" : "primary"}
            onClick={handleConfirmReset}
            disabled={!currentAdminToken.trim() || resetting}
          >
            {resetting ? "Resetting..." : "Confirm Reset"}
          </Button>
        </DialogActions>
      </Dialog>

      <Snackbar
        open={toast !== null}
        autoHideDuration={4000}
        onClose={() => setToast(null)}
        anchorOrigin={{ vertical: "bottom", horizontal: "right" }}
      >
        {toast ? (
          <Alert severity={toast.severity} variant="filled" onClose={() => setToast(null)}>
            {toast.text}
          </Alert>
        ) : undefined}
      </Snackbar>
    </Stack>
  );
}
