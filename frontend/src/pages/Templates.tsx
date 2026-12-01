import { useEffect, useState } from "react";
import {
  Alert,
  Box,
  Button,
  Card,
  Chip,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  FormControl,
  IconButton,
  InputLabel,
  MenuItem,
  Select,
  Stack,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  Tooltip,
  Typography,
} from "@mui/material";
import AddIcon from "@mui/icons-material/Add";
import EditIcon from "@mui/icons-material/Edit";
import DeleteIcon from "@mui/icons-material/Delete";
import { api, formatSaveError, Template } from "../api/client";
import { useDirtyFormDialog } from "../utils/dirtyDialog";
import TextFieldWithCopy from "../components/TextFieldWithCopy";

interface TemplateForm {
  id?: number;
  name: string;
  type: "js";
  script: string;
  note: string;
  updated_at?: string;
}

const emptyTemplate: TemplateForm = {
  name: "",
  type: "js",
  script: "",
  note: "",
};

export default function Templates() {
  const [templates, setTemplates] = useState<Template[]>([]);
  const { setOpen, form, setForm, openWith, dialogProps } = useDirtyFormDialog<TemplateForm>(emptyTemplate);
  const [deleteTarget, setDeleteTarget] = useState<Template | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState("");
  const [saveError, setSaveError] = useState("");

  const load = async () => {
    try {
      setTemplates(await api.listTemplates());
      setError("");
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  useEffect(() => {
    load();
  }, []);

  const handleSave = async () => {
    setSaveError("");
    try {
      const payload: Partial<Template> = {
        name: form.name.trim(),
        type: form.type,
        script: form.script,
        note: form.note,
        ...(form.id ? { updated_at: form.updated_at } : {}),
      };
      if (form.id) {
        await api.updateTemplate(form.id, payload);
      } else {
        await api.createTemplate(payload);
      }
      setOpen(false);
      await load();
    } catch (e: unknown) {
      setSaveError(formatSaveError(e));
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await api.deleteTemplate(deleteTarget.id);
      setDeleteTarget(null);
      await load();
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
      setDeleteTarget(null);
    } finally {
      setDeleting(false);
    }
  };

  return (
    <Stack spacing={2.5}>
      <Box
        sx={{
          display: "flex",
          justifyContent: "space-between",
          alignItems: "center",
          flexWrap: "wrap",
          gap: 1.5
        }}>
        <Box>
          <Typography variant="h5" sx={{
            fontWeight: 700
          }}>
            Templates
          </Typography>
          <Typography variant="body2" sx={{
            color: "text.secondary"
          }}>
            Reusable task property units. Currently supports JavaScript task scripts shared across tasks.
          </Typography>
        </Box>
        <Button
          variant="contained"
          startIcon={<AddIcon />}
          onClick={() => {
            setSaveError("");
            openWith({ ...emptyTemplate });
          }}
          sx={{ flexShrink: 0 }}
        >
          Add Template
        </Button>
      </Box>

      {error && (
        <Alert severity="error" onClose={() => setError("")}>
          {error}
        </Alert>
      )}

      <Card variant="outlined">
        <TableContainer>
          <Table size="small" sx={{ minWidth: 640 }}>
            <TableHead>
              <TableRow sx={{ "& th": { whiteSpace: "nowrap" } }}>
                <TableCell>Name</TableCell>
                <TableCell>Type</TableCell>
                <TableCell>Note</TableCell>
                <TableCell align="center">Tasks</TableCell>
                <TableCell align="right">Actions</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {templates.map((tpl) => {
                const taskCount = tpl.task_count ?? 0;
                const deleteDisabled = taskCount > 0;
                const deleteTooltip = deleteDisabled
                  ? `Cannot delete: used by ${taskCount} task(s)`
                  : "Delete template";
                return (
                  <TableRow key={tpl.id} hover>
                    <TableCell>
                      <Typography variant="body2" sx={{
                        fontWeight: 600
                      }}>
                        {tpl.name}
                      </Typography>
                    </TableCell>
                    <TableCell>
                      <Chip size="small" label={tpl.type || "js"} variant="outlined" />
                    </TableCell>
                    <TableCell>
                      <Typography
                        variant="body2"
                        noWrap
                        sx={{
                          color: "text.secondary",
                          maxWidth: 320
                        }}>
                        {tpl.note || "-"}
                      </Typography>
                    </TableCell>
                    <TableCell align="center">
                      <Chip size="small" label={taskCount} />
                    </TableCell>
                    <TableCell align="right">
                      <Tooltip title="Edit">
                        <IconButton
                          size="small"
                          onClick={() => {
                            setSaveError("");
                            openWith({
                              id: tpl.id,
                              name: tpl.name,
                              type: "js",
                              script: tpl.script,
                              note: tpl.note || "",
                              updated_at: tpl.updated_at,
                            });
                          }}
                        >
                          <EditIcon fontSize="small" />
                        </IconButton>
                      </Tooltip>
                      <Tooltip title={deleteTooltip}>
                        <span>
                          <IconButton
                            size="small"
                            color="error"
                            disabled={deleteDisabled}
                            onClick={() => setDeleteTarget(tpl)}
                          >
                            <DeleteIcon fontSize="small" />
                          </IconButton>
                        </span>
                      </Tooltip>
                    </TableCell>
                  </TableRow>
                );
              })}
              {templates.length === 0 && (
                <TableRow>
                  <TableCell colSpan={5} align="center" sx={{ py: 4 }}>
                    <Typography sx={{
                      color: "text.secondary"
                    }}>
                      No templates yet. Create a JavaScript template to reuse across tasks.
                    </Typography>
                  </TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </TableContainer>
      </Card>

      <Dialog {...dialogProps} maxWidth="md" fullWidth>
        <DialogTitle>{form.id ? "Edit Template" : "Add Template"}</DialogTitle>
        <DialogContent>
          <Stack spacing={2} sx={{ mt: 1 }}>
            <TextFieldWithCopy
              label="Name *"
              placeholder="e.g. Daily JSON Check-in"
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
              fullWidth
              autoFocus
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
              placeholder={`(async () => {\n  const res = await fetch(globalThis.env?.URL, { method: "POST" });\n  console.log("status:", res.status);\n  return res.ok ? 0 : 1;\n})()`}
              value={form.script}
              onChange={(e) => setForm({ ...form, script: e.target.value })}
              multiline
              minRows={10}
              fullWidth
              slotProps={{ input: { sx: { fontFamily: "monospace", fontSize: "0.875rem" } } }}
              helperText="Reusable JS script (per-run CookieJar seeded from Cookie Source and auto-updated by Set-Cookie, not persisted after run). Supports fetch(), crypto (Web Crypto API: getRandomValues, randomUUID, subtle), TextEncoder/TextDecoder, console, setTimeout, and Promises. Prefer globalThis.env?.URL and globalThis.env?.VAR over bare env.* for compatibility. Top-level await/return works via an auto-wrapped async IIFE workaround, though an explicit async IIFE is still recommended."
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
          <Button onClick={() => setOpen(false)}>Cancel</Button>
          <Button variant="contained" onClick={handleSave} disabled={!form.name.trim() || !form.script.trim()}>
            Save
          </Button>
        </DialogActions>
      </Dialog>

      <Dialog open={Boolean(deleteTarget)} onClose={() => !deleting && setDeleteTarget(null)} maxWidth="xs" fullWidth>
        <DialogTitle>Delete Template</DialogTitle>
        <DialogContent>
          <Typography>
            Are you sure you want to delete template &ldquo;{deleteTarget?.name}&rdquo; (#{deleteTarget?.id})? This
            action cannot be undone.
          </Typography>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setDeleteTarget(null)} disabled={deleting}>
            Cancel
          </Button>
          <Button
            color="error"
            variant="contained"
            onClick={handleDelete}
            disabled={deleting || (deleteTarget?.task_count ?? 0) > 0}
          >
            {deleting ? "Deleting..." : "Delete"}
          </Button>
        </DialogActions>
      </Dialog>
    </Stack>
  );
}
