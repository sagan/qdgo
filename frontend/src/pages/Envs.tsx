import { useEffect, useRef, useState } from "react";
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
  Divider,
  IconButton,
  Stack,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  Tooltip,
  Typography,
  useMediaQuery,
  useTheme,
} from "@mui/material";
import AddIcon from "@mui/icons-material/Add";
import EditIcon from "@mui/icons-material/Edit";
import DeleteIcon from "@mui/icons-material/Delete";
import VisibilityIcon from "@mui/icons-material/Visibility";
import VisibilityOffIcon from "@mui/icons-material/VisibilityOff";
import RefreshIcon from "@mui/icons-material/Refresh";
import { api, Env, formatSaveError } from "../api/client";
import { pageCache, useNavigationCache } from "../utils/pageCache";
import { loadWithSwr, readApiCache } from "../utils/apiCache";
import { useDirtyFormDialog } from "../utils/dirtyDialog";
import DirtyDialogTitle from "../components/DirtyDialogTitle";
import TextFieldWithCopy from "../components/TextFieldWithCopy";

interface VarRow {
  key: string;
  value: string;
}

interface EnvForm {
  id?: number;
  name: string;
  description: string;
  rows: VarRow[];
  updated_at?: string;
}

const emptyEnv: EnvForm = {
  name: "",
  description: "",
  rows: [{ key: "", value: "" }],
};

interface EnvsCacheData {
  envs: Env[];
}

export default function Envs() {
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down("sm"));
  const { isPopState, navSeq, finishScrollRestore } = useNavigationCache();
  const [initialCached] = useState<EnvsCacheData | undefined>(() =>
    isPopState ? pageCache.getData<EnvsCacheData>(pageCache.getCurrentUrl()) : undefined,
  );
  const [envs, setEnvs] = useState<Env[]>(() => initialCached?.envs ?? []);
  const hasLoadedRef = useRef(Boolean(initialCached));
  const { setOpen, form, setForm, openWith, isDirty, dialogProps } = useDirtyFormDialog<EnvForm>(emptyEnv);
  const [showValues, setShowValues] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<Env | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const [saveError, setSaveError] = useState("");

  const load = async (options?: { signal?: AbortSignal; skipCache?: boolean }) => {
    await loadWithSwr<Env[]>({
      signal: options?.signal,
      skipCache: options?.skipCache,
      readCache: () => readApiCache<Env[]>("/api/v1/envs"),
      fetchFresh: (signal) => api.listEnvs(signal),
      applyData: (data) => {
        setEnvs(data);
        hasLoadedRef.current = true;
        setError("");
      },
      onError: (e: unknown) => {
        setError(e instanceof Error ? e.message : String(e));
      },
    });
  };

  const handleRefresh = async () => {
    setRefreshing(true);
    try {
      await load({ skipCache: true });
    } finally {
      setRefreshing(false);
    }
  };

  useEffect(() => {
    const url = pageCache.getCurrentUrl();
    if (isPopState) {
      const cached = pageCache.getData<EnvsCacheData>(url);
      if (cached) {
        setEnvs(cached.envs);
        hasLoadedRef.current = true;
        pageCache.restoreScroll(url, finishScrollRestore);
        return;
      }
    }
    finishScrollRestore();
    const controller = new AbortController();
    load({ signal: controller.signal });
    return () => controller.abort();
  }, [navSeq]);

  useEffect(() => {
    if (!hasLoadedRef.current) return;
    pageCache.setData<EnvsCacheData>(pageCache.getCurrentUrl(), {
      envs,
    });
  }, [envs]);

  const openCreate = () => {
    setSaveError("");
    setShowValues(true);
    openWith({ name: "", description: "", rows: [{ key: "", value: "" }] });
  };

  const openEdit = (env: Env) => {
    setSaveError("");
    const entries = Object.entries(env.vars || {}).sort(([a], [b]) => a.localeCompare(b));
    setShowValues(false);
    openWith({
      id: env.id,
      name: env.name,
      description: env.description,
      rows: entries.length > 0 ? entries.map(([key, value]) => ({ key, value })) : [{ key: "", value: "" }],
      updated_at: env.updated_at,
    });
  };

  const handleRowChange = (index: number, field: "key" | "value", val: string) => {
    setForm((prev) => {
      const next = [...prev.rows];
      next[index] = { ...next[index], [field]: val };
      return { ...prev, rows: next };
    });
  };

  const handleAddRow = () => {
    setForm((prev) => ({ ...prev, rows: [...prev.rows, { key: "", value: "" }] }));
  };

  const handleRemoveRow = (index: number) => {
    setForm((prev) => {
      const next = prev.rows.filter((_, i) => i !== index);
      return { ...prev, rows: next.length > 0 ? next : [{ key: "", value: "" }] };
    });
  };

  const handleSave = async () => {
    setSaveError("");
    try {
      const vars: Record<string, string> = {};
      for (const row of form.rows) {
        const k = row.key.trim();
        if (k) {
          vars[k] = row.value;
        }
      }
      const payload: Partial<Env> = {
        name: form.name.trim(),
        description: form.description,
        vars,
        ...(form.id ? { updated_at: form.updated_at } : {}),
      };
      if (form.id) {
        await api.updateEnv(form.id, payload);
      } else {
        await api.createEnv(payload);
      }
      setOpen(false);
      await load();
    } catch (e: unknown) {
      setSaveError(formatSaveError(e));
    }
  };

  const confirmDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await api.deleteEnv(deleteTarget.id);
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
    <Stack spacing={1}>
      <Box
        sx={{
          display: "flex",
          justifyContent: "space-between",
          alignItems: "center",
          flexWrap: "wrap",
          gap: 1,
        }}
      >
        <Box>
          <Typography
            variant="h5"
            sx={{
              fontWeight: 700,
            }}
          >
            Envs
          </Typography>
          <Typography
            variant="body2"
            sx={{
              color: "text.secondary",
            }}
          >
            KV stores attached to Profiles. Expanded in "url" task fields via <code>{"${VAR}"}</code> and available in
            "js" task via <code>process.env.VAR</code>.
          </Typography>
        </Box>
        <Stack direction="row" spacing={1} sx={{ flexShrink: 0 }}>
          <Button variant="outlined" startIcon={<RefreshIcon />} onClick={handleRefresh} disabled={refreshing}>
            Refresh
          </Button>
          <Button variant="contained" startIcon={<AddIcon />} onClick={openCreate}>
            Add Env
          </Button>
        </Stack>
      </Box>

      {error && <Alert severity="error">{error}</Alert>}

      <Card>
        <TableContainer>
          <Table size="small" sx={{ minWidth: 640 }}>
            <TableHead>
              <TableRow sx={{ "& th": { whiteSpace: "nowrap" } }}>
                <TableCell>Name</TableCell>
                <TableCell>Variables</TableCell>
                <TableCell align="right">Actions</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {envs.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={3} align="center" sx={{ py: 4 }}>
                    <Typography
                      sx={{
                        color: "text.secondary",
                      }}
                    >
                      No Envs yet. Create an Env to store tokens or variables for your Profiles.
                    </Typography>
                  </TableCell>
                </TableRow>
              ) : (
                envs.map((env) => {
                  const keys = Object.keys(env.vars || {}).sort();
                  const profileCount = env.profile_count ?? 0;
                  const deleteDisabled = profileCount > 0;
                  const deleteTooltip = deleteDisabled
                    ? `Cannot delete: ${profileCount} profile(s) using this env`
                    : "Delete Env";
                  return (
                    <TableRow key={env.id}>
                      <TableCell>
                        <Typography
                          sx={{
                            fontWeight: 600,
                          }}
                        >
                          {env.name}
                        </Typography>
                        {env.description && (
                          <Typography
                            variant="caption"
                            sx={{
                              color: "text.secondary",
                            }}
                          >
                            {env.description}
                          </Typography>
                        )}
                        <Typography
                          variant="caption"
                          sx={{
                            display: "block",
                            color: "text.secondary",
                          }}
                        >
                          Profiles: {profileCount}
                        </Typography>
                      </TableCell>
                      <TableCell>
                        <Stack
                          direction="row"
                          spacing={0.5}
                          useFlexGap
                          sx={{
                            flexWrap: "wrap",
                          }}
                        >
                          <Chip
                            size="small"
                            label={`${keys.length} var${keys.length === 1 ? "" : "s"}`}
                            color="primary"
                            variant="outlined"
                          />
                          {keys.slice(0, 6).map((k) => (
                            <Chip key={k} size="small" label={k} sx={{ fontFamily: "monospace" }} />
                          ))}
                          {keys.length > 6 && (
                            <Chip size="small" label={`+${keys.length - 6} more`} variant="outlined" />
                          )}
                        </Stack>
                      </TableCell>
                      <TableCell align="right">
                        <IconButton onClick={() => openEdit(env)} title="Edit Env & Variables">
                          <EditIcon />
                        </IconButton>
                        <Tooltip title={deleteTooltip}>
                          <span>
                            <IconButton color="error" disabled={deleteDisabled} onClick={() => setDeleteTarget(env)}>
                              <DeleteIcon />
                            </IconButton>
                          </span>
                        </Tooltip>
                      </TableCell>
                    </TableRow>
                  );
                })
              )}
            </TableBody>
          </Table>
        </TableContainer>
      </Card>

      <Dialog {...dialogProps} maxWidth="md" fullWidth fullScreen={isMobile}>
        <DirtyDialogTitle isDirty={isDirty}>{form.id ? "Edit Env" : "Create Env"}</DirtyDialogTitle>
        <DialogContent sx={{ px: { xs: 2, sm: 3 } }}>
          <Stack spacing={1} sx={{ mt: 1 }}>
            <TextFieldWithCopy
              label="Env Name *"
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
              fullWidth
              autoFocus={!form.id}
            />
            <TextFieldWithCopy
              label="Description"
              value={form.description}
              onChange={(e) => setForm({ ...form, description: e.target.value })}
              fullWidth
            />
            <Divider />
            <Stack
              direction={{ xs: "column", sm: "row" }}
              spacing={1}
              sx={{
                justifyContent: "space-between",
                alignItems: { xs: "stretch", sm: "center" },
              }}
            >
              <Box>
                <Typography
                  variant="subtitle2"
                  sx={{
                    fontWeight: 700,
                  }}
                >
                  Variables (Key / Value)
                </Typography>
                <Typography
                  variant="caption"
                  sx={{
                    color: "text.secondary",
                  }}
                >
                  Use <code>{"${VAR}"}</code> or <code>{"${VAR:-default}"}</code> in URL, Headers, or Body of url tasks.
                </Typography>
              </Box>
              <Stack direction="row" spacing={1} sx={{ flexShrink: 0 }}>
                <Button
                  size="small"
                  startIcon={showValues ? <VisibilityOffIcon /> : <VisibilityIcon />}
                  onClick={() => setShowValues((v) => !v)}
                  sx={{ whiteSpace: "nowrap", flex: { xs: 1, sm: "initial" } }}
                >
                  {showValues ? "Hide Values" : "Show Values"}
                </Button>
                <Button
                  size="small"
                  variant="outlined"
                  startIcon={<AddIcon />}
                  onClick={handleAddRow}
                  sx={{ whiteSpace: "nowrap", flex: { xs: 1, sm: "initial" } }}
                >
                  Add Variable
                </Button>
              </Stack>
            </Stack>
            <Stack spacing={1.25}>
              {form.rows.map((row, idx) => (
                <Box
                  key={idx}
                  sx={{
                    display: "grid",
                    gridTemplateColumns: { xs: "1fr auto", sm: "1fr 2fr auto" },
                    gap: 1,
                    alignItems: "center",
                    p: { xs: 1.25, sm: 0 },
                    border: { xs: "1px solid", sm: "none" },
                    borderColor: { xs: "divider", sm: "transparent" },
                    borderRadius: { xs: 1.5, sm: 0 },
                  }}
                >
                  <TextFieldWithCopy
                    size="small"
                    label="Key"
                    placeholder="API_TOKEN"
                    value={row.key}
                    onChange={(e) => handleRowChange(idx, "key", e.target.value)}
                    fullWidth
                    sx={{ gridColumn: { xs: "1 / 2", sm: "auto" } }}
                    slotProps={{ htmlInput: { style: { fontFamily: "monospace" } } }}
                  />
                  <TextFieldWithCopy
                    size="small"
                    label="Value"
                    type={showValues ? "text" : "password"}
                    value={row.value}
                    onChange={(e) => handleRowChange(idx, "value", e.target.value)}
                    fullWidth
                    sx={{
                      gridColumn: { xs: "1 / -1", sm: "auto" },
                      order: { xs: 3, sm: 0 },
                    }}
                  />
                  <IconButton
                    size="small"
                    color="error"
                    onClick={() => handleRemoveRow(idx)}
                    title="Remove variable"
                    sx={{
                      gridColumn: { xs: "2 / 3", sm: "auto" },
                      order: { xs: 2, sm: 0 },
                    }}
                  >
                    <DeleteIcon fontSize="small" />
                  </IconButton>
                </Box>
              ))}
            </Stack>
          </Stack>
        </DialogContent>
        {saveError && (
          <Box sx={{ px: { xs: 2, sm: 3 }, pb: 1 }}>
            <Alert severity="error" onClose={() => setSaveError("")}>
              {saveError}
            </Alert>
          </Box>
        )}
        <DialogActions sx={{ px: { xs: 2, sm: 3 }, py: { xs: 1.5, sm: 1 } }}>
          <Button onClick={() => setOpen(false)}>Cancel</Button>
          <Button variant="contained" onClick={handleSave} disabled={!form.name.trim()}>
            Save
          </Button>
        </DialogActions>
      </Dialog>

      <Dialog open={!!deleteTarget} onClose={() => !deleting && setDeleteTarget(null)} maxWidth="xs" fullWidth>
        <DialogTitle>Delete Env</DialogTitle>
        <DialogContent>
          <Typography>
            Are you sure you want to delete env &ldquo;{deleteTarget?.name}&rdquo; (#{deleteTarget?.id})? This action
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
    </Stack>
  );
}
