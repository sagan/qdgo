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
  useMediaQuery,
  useTheme,
} from "@mui/material";
import { api, formatSaveError, QDImportResult, Template } from "../api/client";
import { makeDirtyDialogProps } from "../utils/dirtyDialog";
import TextFieldWithCopy from "./TextFieldWithCopy";

export interface TemplateForm {
  id?: number;
  name: string;
  type: "js";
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
    type: "js",
    script: tpl.script,
    note: tpl.note || "",
    full_runtime: Boolean(tpl.full_runtime),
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

  useEffect(() => {
    if (open) {
      setForm(initialForm);
      setInitialSnapshot(JSON.stringify(initialForm));
      setSaveError("");
    }
  }, [open, initialForm]);

  const isDirty = useMemo(() => open && JSON.stringify(form) !== initialSnapshot, [open, form, initialSnapshot]);

  const handleSave = async () => {
    setSaveError("");
    try {
      const isEdit = Boolean(form.id);
      const payload: Partial<Template> = {
        name: form.name.trim(),
        type: form.type,
        script: form.script,
        note: form.note,
        full_runtime: form.full_runtime,
        ...(form.id ? { updated_at: form.updated_at } : {}),
      };
      if (isEdit) {
        await api.updateTemplate(form.id!, payload);
      } else {
        await api.createTemplate(payload);
      }
      onClose();
      await onSaved(`${payload.name} template ${isEdit ? "updated" : "created"}.`);
    } catch (e: unknown) {
      setSaveError(formatSaveError(e));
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
      <DialogTitle>{form.id ? `Edit Template #${form.id}` : "Create Template"}</DialogTitle>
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
              disabled
              onChange={(e) => setForm({ ...form, type: e.target.value as "js" })}
            >
              <MenuItem value="js">JavaScript (js)</MenuItem>
            </Select>
          </FormControl>
          <TextFieldWithCopy
            label="JavaScript Code *"
            placeholder={`(async () => {
  globalThis.process = globalThis.process || {};
  process.env = process.env || {};

  const res = await fetch(process.env.URL);
  console.log("status:", res.status);
  return res.ok ? 0 : 1;
})();`}
            value={form.script}
            onChange={(e) => setForm({ ...form, script: e.target.value })}
            multiline
            minRows={10}
            fullWidth
            slotProps={{ input: { sx: { fontFamily: "monospace", fontSize: "0.875rem" } } }}
            helperText="Reusable JS script (per-run CookieJar seeded from self-cached cookies or Cookie Source and auto-updated by Set-Cookie). Supports fetch(), crypto (Web Crypto API: getRandomValues, randomUUID, subtle), TextEncoder/TextDecoder, console, setTimeout, Promises, and 'process.env' globals (including process.env.OCR_URL for multimodal OCR via POST/PUT with image URL, data URL, binary bytes, or base64). Prefer adding a mininal 'process.env' polyfill for compatibility. Return 0 (or resolve) for success, non-zero (or reject) for failure, or return { exit_status?: number, update_env?: Record<string, string>, update_cookies?: boolean, clear_cookies?: boolean } to update task env / persist or clear cached cookies. Top-level await/return works via an auto-wrapped async IIFE workaround, though an explicit async IIFE is still recommended. Declare template required variables in header JSDoc block '@param' directive."
          />
          <FormControlLabel
            control={
              <Switch
                checked={form.full_runtime}
                onChange={(e) => setForm({ ...form, full_runtime: e.target.checked })}
              />
            }
            label="Full JavaScript Runtime (run with Bun; supports npm imports)"
          />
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
        <Button onClick={onClose}>Cancel</Button>
        <Button variant="contained" onClick={handleSave} disabled={!form.name.trim() || !form.script.trim()}>
          Save
        </Button>
      </DialogActions>
    </Dialog>
  );
}
