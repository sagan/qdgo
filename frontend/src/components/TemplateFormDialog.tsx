import { useEffect, useMemo, useState } from "react";
import {
  Alert,
  Box,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  FormControl,
  FormControlLabel,
  InputLabel,
  MenuItem,
  Select,
  Stack,
  Switch,
  Typography,
  useMediaQuery,
  useTheme,
} from "@mui/material";
import { api, ApiError, formatSaveError, QDImportResult, Template } from "../api/client";
import { makeDirtyDialogProps } from "../utils/dirtyDialog";
import DirtyDialogTitle from "./DirtyDialogTitle";
import TextFieldWithCopy from "./TextFieldWithCopy";

export interface TemplateForm {
  id?: number;
  name: string;
  type: "js" | "url";
  script: string;
  note: string;
  full_runtime: boolean;
  updated_at?: string;
}

export const emptyTemplateForm = (overrides?: Partial<TemplateForm>): TemplateForm => ({
  name: "",
  type: "js",
  script: "",
  note: "",
  full_runtime: false,
  ...overrides,
});

export function templateToForm(tpl: Template): TemplateForm {
  return {
    id: tpl.id,
    name: tpl.name,
    type: tpl.type === "url" ? "url" : "js",
    script: tpl.script,
    note: tpl.note || "",
    full_runtime: tpl.type === "url" ? false : Boolean(tpl.full_runtime),
    updated_at: tpl.updated_at,
  };
}

interface TemplateFormDialogProps {
  open: boolean;
  initialForm: TemplateForm;
  importNotice?: QDImportResult | null;
  onClose: () => void;
  onSaved: (message: string) => void | Promise<void>;
}

export default function TemplateFormDialog({
  open,
  initialForm,
  importNotice = null,
  onClose,
  onSaved,
}: TemplateFormDialogProps) {
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down("sm"));
  const [form, setForm] = useState<TemplateForm>(initialForm);
  const [initialSnapshot, setInitialSnapshot] = useState(() => JSON.stringify(initialForm));
  const [saveError, setSaveError] = useState("");
  const [saving, setSaving] = useState(false);
  const [overwriteTarget, setOverwriteTarget] = useState<Template | null>(null);

  useEffect(() => {
    if (open) {
      setForm(initialForm);
      setInitialSnapshot(JSON.stringify(initialForm));
      setSaveError("");
      setSaving(false);
      setOverwriteTarget(null);
    }
  }, [open, initialForm]);

  const isDirty = useMemo(() => open && JSON.stringify(form) !== initialSnapshot, [open, form, initialSnapshot]);

  const buildPayload = (updatedAt?: string): Partial<Template> => ({
    name: form.name.trim(),
    type: form.type,
    script: form.script,
    note: form.note,
    full_runtime: form.full_runtime,
    ...(updatedAt ? { updated_at: updatedAt } : {}),
  });

  const handleSave = async () => {
    setSaveError("");
    setSaving(true);
    try {
      const isEdit = Boolean(form.id);
      const payload = buildPayload(form.id ? form.updated_at : undefined);
      if (isEdit) {
        await api.updateTemplate(form.id!, payload);
      } else {
        await api.createTemplate(payload);
      }
      onClose();
      await onSaved(`${payload.name} template ${isEdit ? "updated" : "created"}.`);
    } catch (e: unknown) {
      if (
        !form.id &&
        e instanceof ApiError &&
        e.status === 409 &&
        e.code === "duplicate_name" &&
        e.data?.existing &&
        typeof (e.data.existing as Template).id === "number"
      ) {
        setOverwriteTarget(e.data.existing as Template);
        return;
      }
      setSaveError(formatSaveError(e));
    } finally {
      setSaving(false);
    }
  };

  const handleConfirmOverwrite = async () => {
    if (!overwriteTarget) return;
    setSaveError("");
    setSaving(true);
    try {
      const payload = buildPayload(overwriteTarget.updated_at);
      await api.updateTemplate(overwriteTarget.id, payload);
      setOverwriteTarget(null);
      onClose();
      await onSaved(`${payload.name} template overwritten (#${overwriteTarget.id}).`);
    } catch (e: unknown) {
      setOverwriteTarget(null);
      setSaveError(formatSaveError(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog
      open={open}
      {...makeDirtyDialogProps(isDirty, onClose)}
      maxWidth="md"
      fullWidth
      fullScreen={isMobile}
      sx={{ zIndex: (theme) => theme.zIndex.modal + 1 }}
    >
      <DirtyDialogTitle isDirty={isDirty}>{form.id ? `Edit Template #${form.id}` : "Create Template"}</DirtyDialogTitle>
      <DialogContent>
        <Stack spacing={1} sx={{ mt: 1 }}>
          {importNotice?.broken && (
            <Alert severity="warning">
              This QD template uses unsupported APIs ({importNotice.unsupported_apis.join(", ")}). Dummy functions
              throwing <code>Error(&quot;not supported&quot;)</code> were generated and the name was prefixed with{" "}
              <code>(broken) </code>.
            </Alert>
          )}
          {importNotice && !importNotice.broken && importNotice.variables.length > 0 && (
            <Alert severity="info">
              Detected environment variables (<code>process.env</code>):{" "}
              <strong>{importNotice.variables.join(", ")}</strong>
            </Alert>
          )}
          <TextFieldWithCopy
            label="Name *"
            placeholder="e.g. Daily JSON Check-in"
            value={form.name}
            onChange={(e) => setForm({ ...form, name: e.target.value })}
            fullWidth
            autoFocus={!form.id}
          />
          <FormControl fullWidth>
            <InputLabel>Type</InputLabel>
            <Select
              label="Type"
              value={form.type}
              MenuProps={{ sx: { zIndex: (theme) => theme.zIndex.modal + 2 } }}
              onChange={(e) => {
                const nextType = e.target.value as "js" | "url";
                setForm({
                  ...form,
                  type: nextType,
                  full_runtime: nextType === "url" ? false : form.full_runtime,
                });
              }}
            >
              <MenuItem value="js">JavaScript (js)</MenuItem>
              <MenuItem value="url">URL Page Script (url)</MenuItem>
            </Select>
          </FormControl>
          <TextFieldWithCopy
            label="JavaScript Code *"
            placeholder={
              form.type === "url"
                ? `(async () => {
  await page.waitForSelector("#checkin-btn");
  await page.click("#checkin-btn");
  return { exit_status: 0, update_cookies: true };
})();`
                : `(async () => {
  globalThis.process = globalThis.process || {};
  process.env = process.env || {};

  const res = await fetch(process.env.URL);
  console.log("status:", res.status);
  return res.ok ? 0 : 1;
})();`
            }
            value={form.script}
            onChange={(e) => setForm({ ...form, script: e.target.value })}
            multiline
            minRows={10}
            fullWidth
            slotProps={{ input: { sx: { fontFamily: "monospace", fontSize: "0.875rem" } } }}
            helperText={
              form.type === "url"
                ? "Reusable page script for Real Browser URL tasks (tasks using this template auto-enable Real Browser and require a URL). Executed in an isolated world (transparent to page JS) via CDP after the load event; returned Promises are awaited. Exposes `process.env` (merged Profile & Task Env, plus URL/TASK_*/PROFILE_*), Playwright/Puppeteer-style `page` (click, dblclick, hover, fill, type, press, focus, waitForSelector, waitForTimeout, evaluate, mouse, keyboard), `Input` (dispatchMouseEvent, dispatchKeyEvent, insertText) for isTrusted=true events, `cdpCall(method, params)`, and `cdpEval(expr)` (runs in page main world). Throwing/rejecting or returning a non-zero number (or { exit_status }) fails the task; { exit_status, update_env, update_cookies, clear_cookies, update_local_storage, clear_local_storage } are handled like JS tasks, JSON return values are recorded in the task log, and the task Assertion is still checked afterwards."
                : "Reusable JS script (per-run CookieJar seeded from self-cached cookies or Cookie Source and auto-updated by Set-Cookie). Supports fetch(), crypto (Web Crypto API: getRandomValues, randomUUID, subtle), TextEncoder/TextDecoder, console, setTimeout, Promises, and 'process.env' globals (including process.env.OCR_URL for multimodal OCR via POST/PUT with image URL, data URL, binary bytes, or base64). Prefer adding a mininal 'process.env' polyfill for compatibility. Return 0 (or resolve) for success, non-zero (or reject) for failure, or return { exit_status?: number, update_env?: Record<string, string>, update_cookies?: boolean, clear_cookies?: boolean } to update task env / persist or clear cached cookies. Top-level await/return works via an auto-wrapped async IIFE workaround, though an explicit async IIFE is still recommended. Declare template required variables in header JSDoc block '@param' directive."
            }
          />
          {form.type === "js" && (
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
          <TextFieldWithCopy
            label="Note (Optional)"
            placeholder="Optional description or usage notes"
            value={form.note}
            onChange={(e) => setForm({ ...form, note: e.target.value })}
            multiline
            maxRows={4}
            fullWidth
          />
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
        <Button onClick={onClose} disabled={saving}>
          Cancel
        </Button>
        <Button
          variant="contained"
          onClick={handleSave}
          disabled={saving || !form.name.trim() || !form.script.trim()}
        >
          Save
        </Button>
      </DialogActions>

      <Dialog
        open={Boolean(overwriteTarget)}
        onClose={() => !saving && setOverwriteTarget(null)}
        maxWidth="xs"
        fullWidth
        sx={{ zIndex: (theme) => theme.zIndex.modal + 2 }}
      >
        <DialogTitle>Overwrite Existing Template?</DialogTitle>
        <DialogContent>
          <Typography>
            A template named &ldquo;{overwriteTarget?.name}&rdquo; (#{overwriteTarget?.id}) already exists. Do you want
            to overwrite it? Its original ID (#{overwriteTarget?.id}) will be preserved and its content will be
            replaced.
          </Typography>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setOverwriteTarget(null)} disabled={saving}>
            Cancel
          </Button>
          <Button variant="contained" color="warning" onClick={handleConfirmOverwrite} disabled={saving}>
            Overwrite
          </Button>
        </DialogActions>
      </Dialog>
    </Dialog>
  );
}
