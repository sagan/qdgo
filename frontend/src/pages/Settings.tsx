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
  Stack,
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
import { api, AuthStatus, BunRuntimeInfo, Settings } from "../api/client";
import { pageCache, useNavigationCache } from "../utils/pageCache";
import TextFieldWithCopy from "../components/TextFieldWithCopy";
import { flushCacheAndServiceWorker } from "../utils/flushCache";

interface SettingsCacheData {
  cfg: Settings;
  authStatus: AuthStatus | null;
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
  ai_base_url: "",
  ai_api_token: "",
  ai_model_id: "",
};

export default function SettingsPage() {
  const { isPopState, navSeq, finishScrollRestore } = useNavigationCache();
  const [initialCached] = useState<SettingsCacheData | undefined>(() =>
    isPopState ? pageCache.getData<SettingsCacheData>(pageCache.getCurrentUrl()) : undefined,
  );
  const [cfg, setCfg] = useState<Settings>(() => initialCached?.cfg ?? DEFAULT_SETTINGS);
  const [testingCDP, setTestingCDP] = useState(false);
  const [cdpMsg, setCdpMsg] = useState<{ severity: "success" | "warning" | "error"; text: string } | null>(null);
  const [detectedBuns, setDetectedBuns] = useState<BunRuntimeInfo[] | null>(null);
  const [detectingBun, setDetectingBun] = useState(false);
  const [downloadingBun, setDownloadingBun] = useState(false);
  const [bunMsg, setBunMsg] = useState<{ severity: "success" | "warning" | "error"; text: string } | null>(null);
  const [aiModels, setAiModels] = useState<string[]>([]);
  const [listingAIModels, setListingAIModels] = useState(false);
  const [testingAIModel, setTestingAIModel] = useState(false);
  const [savingAI, setSavingAI] = useState(false);
  const [aiMsg, setAiMsg] = useState<{ severity: "success" | "warning" | "error"; text: string } | null>(null);
  const [authStatus, setAuthStatus] = useState<AuthStatus | null>(() => initialCached?.authStatus ?? null);
  const hasLoadedRef = useRef(Boolean(initialCached));
  const [generatedAdmin, setGeneratedAdmin] = useState("");
  const [generatedMCP, setGeneratedMCP] = useState("");
  const [copiedKey, setCopiedKey] = useState<"admin" | "mcp" | null>(null);
  const [msg, setMsg] = useState<{ severity: "success" | "error"; text: string } | null>(null);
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
        setAuthStatus(cached.authStatus);
        hasLoadedRef.current = true;
        pageCache.restoreScroll(url, finishScrollRestore);
        return;
      }
    }
    finishScrollRestore();
    Promise.all([api.getSettings(), api.authStatus()])
      .then(([settings, auth]) => {
        setCfg(settings);
        setAuthStatus(auth);
        hasLoadedRef.current = true;
      })
      .catch((e) => setMsg({ severity: "error", text: String(e) }));
  }, [navSeq]);

  useEffect(() => {
    if (!hasLoadedRef.current) return;
    pageCache.setData<SettingsCacheData>(pageCache.getCurrentUrl(), {
      cfg,
      authStatus,
    });
  }, [cfg, authStatus]);

  const handleSave = async () => {
    try {
      const saved = await api.saveSettings(cfg);
      setCfg(saved);
      setMsg({ severity: "success", text: "Settings saved." });
    } catch (e: unknown) {
      setMsg({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    }
  };

  const handleTest = async () => {
    try {
      await api.saveSettings(cfg);
      await api.testTelegram();
      setMsg({ severity: "success", text: "Test Telegram notification sent!" });
    } catch (e: unknown) {
      setMsg({ severity: "error", text: e instanceof Error ? e.message : String(e) });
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
      setDetectedBuns([info]);
      setBunMsg({
        severity: "success",
        text: `Downloaded Bun v${info.version} to ${info.path} and saved to settings.`,
      });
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

  const handleSaveAISettings = async () => {
    setSavingAI(true);
    setAiMsg(null);
    try {
      const saved = await api.saveSettings(cfg);
      setCfg(saved);
      setAiMsg({ severity: "success", text: "AI Settings saved." });
    } catch (e: unknown) {
      setAiMsg({ severity: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setSavingAI(false);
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
        setMsg({
          severity: "success",
          text: "Admin Token reset and session cookie refreshed. Copy it below!",
        });
      }
      if (resetTarget === "mcp" && res.generated_mcp_token) {
        setGeneratedMCP(res.generated_mcp_token);
        setMsg({ severity: "success", text: "MCP Bearer token reset. Copy it below!" });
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
      setMsg({ severity: "error", text: e instanceof Error ? e.message : "Failed to copy token" });
    }
  };

  const handleFlushCache = async () => {
    setFlushing(true);
    try {
      await flushCacheAndServiceWorker();
    } catch (e: unknown) {
      setMsg({ severity: "error", text: e instanceof Error ? e.message : String(e) });
      setFlushing(false);
    }
  };

  const mcpURL = `${window.location.origin}/mcp`;

  return (
    <Stack spacing={1}>
      <Typography
        variant="h5"
        sx={{
          fontWeight: 700,
        }}
      >
        Settings &amp; AI / MCP Integration
      </Typography>

      {msg && (
        <Alert severity={msg.severity} onClose={() => setMsg(null)}>
          {msg.text}
        </Alert>
      )}

      <Card>
        <CardContent>
          <Stack spacing={1}>
            <Typography
              variant="h6"
              sx={{
                fontWeight: 600,
              }}
            >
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
            <Box
              sx={{
                display: "flex",
                gap: 2,
              }}
            >
              <Button variant="outlined" title="Send Test Message" startIcon={<SendIcon />} onClick={handleTest}>
                Test
              </Button>
              <Button variant="contained" startIcon={<SaveIcon />} onClick={handleSave}>
                Save Settings
              </Button>
            </Box>
          </Stack>
        </CardContent>
      </Card>

      <Card>
        <CardContent>
          <Stack spacing={1}>
            <Typography
              variant="h6"
              sx={{
                fontWeight: 600,
              }}
            >
              Real Browser Mode (CDP)
            </Typography>
            <Typography
              variant="body2"
              sx={{
                color: "text.secondary",
              }}
            >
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
            <Box
              sx={{
                display: "flex",
                gap: 2,
                flexWrap: "wrap",
              }}
            >
              <Button variant="outlined" startIcon={<SendIcon />} onClick={handleTestCDP} disabled={testingCDP}>
                {testingCDP ? "Testing..." : "Test"}
              </Button>
              <Button variant="contained" startIcon={<SaveIcon />} onClick={handleSave}>
                Save Settings
              </Button>
            </Box>
          </Stack>
        </CardContent>
      </Card>

      <Card>
        <CardContent>
          <Stack spacing={1}>
            <Typography
              variant="h6"
              sx={{
                fontWeight: 600,
              }}
            >
              Full JavaScript Runtime (Bun)
            </Typography>
            <Typography
              variant="body2"
              sx={{
                color: "text.secondary",
              }}
            >
              Optional: configure or download{" "}
              <Link href="https://github.com/oven-sh/bun" underline="hover" target="_blank" rel="noopener noreferrer">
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
            <Box
              sx={{
                display: "flex",
                gap: 2,
                flexWrap: "wrap",
              }}
            >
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
              <Button variant="contained" startIcon={<SaveIcon />} onClick={handleSave}>
                Save Settings
              </Button>
            </Box>
          </Stack>
        </CardContent>
      </Card>

      <Card>
        <CardContent>
          <Stack spacing={1}>
            <Typography
              variant="h6"
              sx={{
                fontWeight: 600,
              }}
            >
              AI Settings
            </Typography>
            <Typography
              variant="body2"
              sx={{
                color: "text.secondary",
              }}
            >
              Optional: configure an OpenAI-compatible multimodal LLM for OCR in JS tasks via{" "}
              <code>process.env.OCR_URL</code>. JS scripts can <code>POST</code> or <code>PUT</code> an image URL, data
              URL (<code>data:[&lt;media-type&gt;][;base64],&lt;data&gt;</code>), raw binary image bytes, or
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
              onChange={(_, newValue) => setCfg({ ...cfg, ai_model_id: typeof newValue === "string" ? newValue : "" })}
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
            <Box
              sx={{
                display: "flex",
                gap: 2,
                flexWrap: "wrap",
              }}
            >
              <Button
                variant="outlined"
                startIcon={<SearchIcon />}
                onClick={handleListAIModels}
                disabled={listingAIModels || testingAIModel || savingAI}
              >
                {listingAIModels ? "Listing..." : "List Models"}
              </Button>
              <Button
                variant="outlined"
                title="Test Model"
                startIcon={<SendIcon />}
                onClick={handleTestAIModel}
                disabled={testingAIModel || listingAIModels || savingAI}
              >
                {testingAIModel ? "Testing..." : "Test"}
              </Button>
              <Button
                variant="contained"
                startIcon={<SaveIcon />}
                onClick={handleSaveAISettings}
                disabled={savingAI || listingAIModels || testingAIModel}
              >
                {savingAI ? "Saving..." : "Save Settings"}
              </Button>
            </Box>
          </Stack>
        </CardContent>
      </Card>

      <Card>
        <CardContent>
          <Stack spacing={1}>
            <Typography
              variant="h6"
              sx={{
                fontWeight: 600,
              }}
            >
              Execution Log Retention
            </Typography>
            <Typography
              variant="body2"
              sx={{
                color: "text.secondary",
              }}
            >
              Automatically delete task execution logs older than the configured number of days. Default is 31 days. Set
              to 0 or -1 to retain logs permanently.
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
            <Box
              sx={{
                display: "flex",
                gap: 2,
              }}
            >
              <Button variant="contained" startIcon={<SaveIcon />} onClick={handleSave}>
                Save Settings
              </Button>
            </Box>
          </Stack>
        </CardContent>
      </Card>

      <Card>
        <CardContent>
          <Stack spacing={1}>
            <Typography variant="h6">Task Queue Concurrency</Typography>
            <Typography
              variant="body2"
              sx={{
                color: "text.secondary",
              }}
            >
              Maximum number of tasks executed concurrently across the global queue (cron, retry, and batch runs).
              Single manual runs and MCP triggers execute immediately without waiting in the queue. Excess queued tasks
              wait in line, and each task can appear in the waiting queue at most once.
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
              helperText={`Up to ${cfg.max_concurrent_tasks} queued task(s) can run at the same time. Default is 20.`}
              fullWidth
            />
            <Box
              sx={{
                display: "flex",
                gap: 2,
              }}
            >
              <Button variant="contained" startIcon={<SaveIcon />} onClick={handleSave}>
                Save Settings
              </Button>
            </Box>
          </Stack>
        </CardContent>
      </Card>

      <Card>
        <CardContent>
          <Stack spacing={1}>
            <Typography
              variant="h6"
              sx={{
                fontWeight: 600,
              }}
            >
              Authentication &amp; Security Tokens
            </Typography>
            <Typography
              variant="body2"
              sx={{
                color: "text.secondary",
              }}
            >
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
                <Typography
                  variant="subtitle2"
                  sx={{
                    fontWeight: 600,
                  }}
                >
                  Admin Token
                </Typography>
                <Typography
                  variant="body2"
                  sx={{
                    color: "text.secondary",
                  }}
                >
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
                <Stack
                  direction="row"
                  spacing={1}
                  useFlexGap
                  sx={{
                    alignItems: "center",
                    flexWrap: "wrap",
                  }}
                >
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
                <Typography
                  variant="subtitle2"
                  sx={{
                    fontWeight: 600,
                  }}
                >
                  MCP Bearer Token
                </Typography>
                <Typography
                  variant="body2"
                  sx={{
                    color: "text.secondary",
                  }}
                >
                  {authStatus?.mcp_configured ? "Already configured (hash stored in SQLite)." : "Not configured yet."}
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
                <Stack
                  direction="row"
                  spacing={1}
                  useFlexGap
                  sx={{
                    alignItems: "center",
                    flexWrap: "wrap",
                  }}
                >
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
            <Typography
              variant="h6"
              sx={{
                fontWeight: 600,
              }}
            >
              Built-in MCP Server (AI Native)
            </Typography>
            <Typography
              variant="body2"
              sx={{
                color: "text.secondary",
              }}
            >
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

      <Card>
        <CardContent>
          <Stack spacing={1}>
            <Typography
              variant="h6"
              sx={{
                fontWeight: 600,
              }}
            >
              Cache &amp; Service Worker
            </Typography>
            <Typography
              variant="body2"
              sx={{
                color: "text.secondary",
              }}
            >
              Unregister the active service worker, clear all browser caches, and reload the page.
            </Typography>
            <Box
              sx={{
                display: "flex",
                gap: 2,
              }}
            >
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
            <Typography
              variant="h6"
              sx={{
                fontWeight: 600,
              }}
            >
              About
            </Typography>
            <Box
              sx={{
                display: "flex",
                alignItems: "center",
                gap: 1,
              }}
            >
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

      <Dialog open={resetTarget !== null} onClose={() => !resetting && setResetTarget(null)} maxWidth="xs" fullWidth>
        <DialogTitle>{resetTarget === "admin" ? "Reset Admin Token" : "Reset MCP Bearer Token"}</DialogTitle>
        <DialogContent>
          <Stack spacing={1} sx={{ mt: 1 }}>
            <Typography
              variant="body2"
              sx={{
                color: "text.secondary",
              }}
            >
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
    </Stack>
  );
}
