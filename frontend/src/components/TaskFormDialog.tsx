import { useEffect, useMemo, useState } from "react";
import {
  Accordion,
  AccordionDetails,
  AccordionSummary,
  Alert,
  Autocomplete,
  Box,
  Button,
  Chip,
  Dialog,
  DialogActions,
  DialogContent,
  FormControl,
  FormControlLabel,
  InputLabel,
  MenuItem,
  Select,
  Stack,
  Switch,
  TextField,
  Typography,
  useMediaQuery,
  useTheme,
} from "@mui/material";
import ExpandMoreIcon from "@mui/icons-material/ExpandMore";
import { api, Assertion, formatSaveError, Profile, Task, Template } from "../api/client";
import { makeDirtyDialogProps } from "../utils/dirtyDialog";
import { parseDotEnv, parseTemplateParams, updateDotEnvVar } from "../utils/templateParams";
import DirtyDialogTitle from "./DirtyDialogTitle";
import TextFieldWithCopy from "./TextFieldWithCopy";

export interface TaskForm {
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
  full_runtime: boolean;
  updated_at?: string;
}

export const emptyTaskForm = (defaultProfileId: number | "" = "", overrides?: Partial<TaskForm>): TaskForm => ({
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
  full_runtime: false,
  ...overrides,
});

export function taskToForm(t: Task): TaskForm {
  return {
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
    full_runtime: Boolean(t.full_runtime),
    updated_at: t.updated_at,
  };
}

interface TaskFormDialogProps {
  open: boolean;
  initialForm: TaskForm;
  profiles: Profile[];
  assertions: Assertion[];
  templates: Template[];
  allTags?: string[];
  onClose: () => void;
  onSaved: (message: string) => void | Promise<void>;
}

export default function TaskFormDialog({
  open,
  initialForm,
  profiles,
  assertions,
  templates,
  allTags = [],
  onClose,
  onSaved,
}: TaskFormDialogProps) {
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down("sm"));
  const [form, setForm] = useState<TaskForm>(initialForm);
  const [initialSnapshot, setInitialSnapshot] = useState(() => JSON.stringify(initialForm));
  const [tagInput, setTagInput] = useState("");
  const [rawEnvMode, setRawEnvMode] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [schedulerTimezone, setSchedulerTimezone] = useState("");

  useEffect(() => {
    if (open) {
      setForm(initialForm);
      setInitialSnapshot(JSON.stringify(initialForm));
      setTagInput("");
      setRawEnvMode(false);
      setSaveError("");
    }
  }, [open, initialForm]);

  useEffect(() => {
    if (!open || schedulerTimezone) return;
    let active = true;
    api
      .getSettings()
      .then((cfg) => {
        if (active && cfg.scheduler_timezone) {
          setSchedulerTimezone(cfg.scheduler_timezone);
        }
      })
      .catch(() => {
        // Ignore; cron helper text still renders without timezone suffix.
      });
    return () => {
      active = false;
    };
  }, [open, schedulerTimezone]);

  useEffect(() => {
    setRawEnvMode(false);
  }, [form.template_id, open]);

  const isFormFieldsDirty = useMemo(
    () => open && JSON.stringify(form) !== initialSnapshot,
    [open, form, initialSnapshot],
  );

  const sortedTemplates = useMemo(
    () =>
      templates
        .filter((t) => (t.type || "js") === form.task_type)
        .sort((a, b) => b.id - a.id),
    [templates, form.task_type],
  );

  const selectedTemplate = useMemo(
    () =>
      form.template_id !== ""
        ? (sortedTemplates.find((t) => t.id === Number(form.template_id)) ?? null)
        : null,
    [form.template_id, sortedTemplates],
  );

  const templateParams = useMemo(
    () => (selectedTemplate ? parseTemplateParams(selectedTemplate.script) : []),
    [selectedTemplate],
  );

  const parsedEnv = useMemo(() => parseDotEnv(form.env), [form.env]);

  const otherEnvKeys = useMemo(() => {
    if (templateParams.length === 0) return [];
    const paramSet = new Set(templateParams.map((p) => p.name));
    return Object.keys(parsedEnv).filter((k) => !paramSet.has(k));
  }, [parsedEnv, templateParams]);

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
        template_id: form.template_id !== "" ? Number(form.template_id) : null,
        url: form.url.trim(),
        script: form.template_id !== "" ? "" : form.script,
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
        real_browser: form.task_type === "url" ? (selectedTemplate?.type === "url" ? true : form.real_browser) : false,
        full_runtime: form.task_type === "js" ? form.full_runtime : false,
        ...(form.id ? { updated_at: form.updated_at } : {}),
      };
      if (form.id) {
        await api.updateTask(form.id, payload);
      } else {
        await api.createTask(payload);
      }
      onClose();
      await onSaved(
        form.id ? `${payload.name || payload.url} Task updated.` : `${payload.name || payload.url} Task created.`,
      );
    } catch (e: unknown) {
      setSaveError(formatSaveError(e));
    }
  };

  const isDirty = isFormFieldsDirty || tagInput !== "";

  return (
    <Dialog open={open} {...makeDirtyDialogProps(isDirty, onClose)} maxWidth="sm" fullWidth fullScreen={isMobile}>
      <DirtyDialogTitle isDirty={isDirty}>{form.id ? "Edit Task #" + form.id : "Create Task"}</DirtyDialogTitle>
      <DialogContent>
        <Stack spacing={1} sx={{ mt: 1 }}>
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
                  template_id: nextType === form.task_type ? form.template_id : "",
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

          <Autocomplete
            autoHighlight
            options={sortedTemplates}
            value={selectedTemplate}
            onChange={(_, val) =>
              setForm({
                ...form,
                template_id: val ? val.id : "",
                real_browser: val && (val.type || "js") === "url" ? true : form.real_browser,
              })
            }
            getOptionLabel={(opt) => `#${opt.id} — ${opt.name} (${opt.type})`}
            isOptionEqualToValue={(a, b) => a.id === b.id}
            filterOptions={(options, state) => {
              const q = state.inputValue.trim().toLowerCase();
              if (!q) return options;
              const qNoHash = q.startsWith("#") ? q.slice(1) : q;
              return options.filter((opt) => String(opt.id).includes(qNoHash) || opt.name.toLowerCase().includes(q));
            }}
            clearOnEscape
            renderInput={(params) => (
              <TextField
                {...params}
                label="Template (Optional)"
                placeholder="Search by ID or name (leave empty for custom script)..."
              />
            )}
          />

          {form.task_type === "js" && form.template_id === "" && (
            <TextFieldWithCopy
              label="JavaScript Code *"
              placeholder={`(async () => {\n  const res = await fetch("https://example.com/api/checkin", { method: "POST" });\n  console.log("status:", res.status);\n  return res.ok ? 0 : 1;\n})()`}
              value={form.script}
              onChange={(e) => setForm({ ...form, script: e.target.value })}
              multiline
              minRows={8}
              fullWidth
              autoFocus={!form.id}
              slotProps={{ input: { sx: { fontFamily: "monospace", fontSize: "0.875rem" } } }}
              helperText="Supports fetch() (profile TLS/HTTP2 fingerprint, per-run CookieJar seeded from self-cached cookies or Cookie Source and auto-updated by Set-Cookie), crypto (Web Crypto API: getRandomValues, randomUUID, subtle), TextEncoder/TextDecoder, console, setTimeout, Promises, and 'process.env' globals (including process.env.OCR_URL for multimodal OCR via POST/PUT with image URL, data URL, binary bytes, or base64). Top-level await/return works via an auto-wrapped async IIFE workaround, though an explicit async IIFE is still recommended. Return 0 (or resolve) for success, non-zero (or reject) for failure, or return { exit_status?: number, update_env?: Record<string, string>, update_cookies?: boolean, clear_cookies?: boolean } to update task env / persist or clear cached cookies."
            />
          )}

          <TextFieldWithCopy
            label={form.task_type === "url" ? "Task URL *" : "URL (Optional)"}
            placeholder="https://example.com/api/checkin"
            value={form.url}
            onChange={(e) => setForm({ ...form, url: e.target.value })}
            fullWidth
            autoFocus={!form.id && form.task_type === "url"}
            helperText={
              form.task_type === "js"
                ? "Optional. Supports ${VAR} substitution and is exposed as process.env.URL."
                : "Supports ${VAR} substitution and is also exposed as process.env.URL."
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

          {templateParams.length > 0 && !rawEnvMode ? (
            <Stack spacing={1}>
              <Stack direction="row" sx={{ alignItems: "center", justifyContent: "space-between" }}>
                <Typography variant="body2" sx={{ fontWeight: 600 }}>
                  Template Variables (Env)
                </Typography>
                <Button size="small" onClick={() => setRawEnvMode(true)}>
                  Edit raw Env
                </Button>
              </Stack>
              {templateParams.map((param) => (
                <TextFieldWithCopy
                  key={param.name}
                  label={param.name}
                  value={parsedEnv[param.name] ?? ""}
                  onChange={(e) =>
                    setForm({
                      ...form,
                      env: updateDotEnvVar(form.env, param.name, e.target.value),
                    })
                  }
                  helperText={param.description}
                  fullWidth
                />
              ))}
              {otherEnvKeys.length > 0 && (
                <Typography variant="caption" sx={{ color: "text.secondary" }}>
                  Other raw Env variables preserved: {otherEnvKeys.join(", ")}
                </Typography>
              )}
            </Stack>
          ) : (
            <Stack spacing={0.5}>
              {templateParams.length > 0 && (
                <Box sx={{ display: "flex", justifyContent: "flex-end" }}>
                  <Button size="small" onClick={() => setRawEnvMode(false)}>
                    Use template fields
                  </Button>
                </Box>
              )}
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
            </Stack>
          )}

          <TextFieldWithCopy
            label="Schedule (Cron)"
            value={form.cron_expr}
            onChange={(e) => setForm({ ...form, cron_expr: e.target.value })}
            helperText={
              schedulerTimezone
                ? `Supports standard cron (0 8 * * *), OpenBSD random (~ 8 * * *, 0~3~ 8 * * *), and Jenkins hash (H 8 * * *). Timezone: ${schedulerTimezone}`
                : "Supports standard cron (0 8 * * *), OpenBSD random (~ 8 * * *, 0~3~ 8 * * *), and Jenkins hash (H 8 * * *)"
            }
            fullWidth
          />

          <Accordion variant="outlined">
            <AccordionSummary expandIcon={<ExpandMoreIcon />}>
              <Typography
                variant="body2"
                sx={{
                  fontWeight: 600,
                }}
              >
                Advanced Options (Optional)
              </Typography>
            </AccordionSummary>
            <AccordionDetails>
              <Stack spacing={1}>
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
                  <>
                    <FormControlLabel
                      control={
                        <Switch
                          checked={form.real_browser || selectedTemplate?.type === "url"}
                          disabled={selectedTemplate?.type === "url"}
                          onChange={(e) => setForm({ ...form, real_browser: e.target.checked })}
                        />
                      }
                      label={
                        selectedTemplate?.type === "url"
                          ? "Real Browser (required by URL template; waits for load, runs template script, & matches DOM innerHTML)"
                          : "Real Browser (use CDP headless browser; waits for load, optionally runs Script Code, & matches DOM innerHTML)"
                      }
                    />
                    {(form.real_browser || selectedTemplate?.type === "url") && form.template_id === "" && (
                      <TextFieldWithCopy
                        label="Script Code (Optional)"
                        placeholder={`(async () => {\n  await page.waitForSelector("#checkin-btn");\n  await page.click("#checkin-btn");\n  return { exit_status: 0, update_cookies: true };\n})()`}
                        value={form.script}
                        onChange={(e) => setForm({ ...form, script: e.target.value })}
                        multiline
                        minRows={6}
                        fullWidth
                        slotProps={{ input: { sx: { fontFamily: "monospace", fontSize: "0.875rem" } } }}
                        helperText="Optional page script injected into an isolated world (transparent to page JS) via CDP after the load event (returned Promises are awaited). Exposes `process.env` (merged Profile & Task Env, plus URL/TASK_*/PROFILE_*), Playwright/Puppeteer-style `page` (click, dblclick, hover, fill, type, press, focus, waitForSelector, waitForTimeout, evaluate, mouse, keyboard), `Input` (dispatchMouseEvent, dispatchKeyEvent, insertText) for isTrusted=true events, `cdpCall(method, params)`, and `cdpEval(expr)` (runs in page main world). Throwing/rejecting or returning a non-zero number (or { exit_status }) fails the task; { exit_status, update_env, update_cookies, clear_cookies, update_local_storage, clear_local_storage } are handled like JS tasks, JSON return values are recorded in the task log, and the task Assertion is still checked afterwards."
                      />
                    )}
                  </>
                )}
                {form.task_type === "js" && (
                  <FormControlLabel
                    control={
                      <Switch
                        checked={form.full_runtime}
                        onChange={(e) => setForm({ ...form, full_runtime: e.target.checked })}
                      />
                    }
                    label="Full JavaScript Runtime (run with Bun; supports npm imports)"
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
      <DialogActions sx={{ justifyContent: "space-between", px: 3, pb: 2 }}>
        <FormControlLabel
          control={<Switch checked={form.enabled} onChange={(e) => setForm({ ...form, enabled: e.target.checked })} />}
          label="Enabled"
          sx={{ ml: 0 }}
        />
        <Box sx={{ display: "flex", gap: 1 }}>
          <Button onClick={onClose}>Cancel</Button>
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
        </Box>
      </DialogActions>
    </Dialog>
  );
}
