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
  IconButton,
  Link,
  Stack,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  Tooltip,
  Typography,
  useTheme,
  useMediaQuery,
} from "@mui/material";
import AddIcon from "@mui/icons-material/Add";
import EditIcon from "@mui/icons-material/Edit";
import DeleteIcon from "@mui/icons-material/Delete";
import RefreshIcon from "@mui/icons-material/Refresh";
import { api, Assertion, formatSaveError } from "../api/client";
import { pageCache, useNavigationCache } from "../utils/pageCache";
import { loadWithSwr, readApiCache } from "../utils/apiCache";
import { useDirtyFormDialog } from "../utils/dirtyDialog";
import DirtyDialogTitle from "../components/DirtyDialogTitle";
import TextFieldWithCopy from "../components/TextFieldWithCopy";

interface AssertionForm {
  id?: number;
  name: string;
  description: string;
  status_codes: string;
  body_regex: string;
  body_not_regex: string;
  header_regex: string;
  updated_at?: string;
}

const emptyAssertion: AssertionForm = {
  name: "",
  description: "",
  status_codes: "200-299",
  body_regex: "",
  body_not_regex: "",
  header_regex: "",
};

interface AssertionsCacheData {
  assertions: Assertion[];
}

export default function Assertions({ onViewTasks }: { onViewTasks?: (assertionId: number) => void }) {
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down("sm"));
  const { isPopState, navSeq, finishScrollRestore } = useNavigationCache();
  const [initialCached] = useState<AssertionsCacheData | undefined>(() =>
    isPopState ? pageCache.getData<AssertionsCacheData>(pageCache.getCurrentUrl()) : undefined,
  );
  const [assertions, setAssertions] = useState<Assertion[]>(() => initialCached?.assertions ?? []);
  const hasLoadedRef = useRef(Boolean(initialCached));
  const { setOpen, form, setForm, openWith, isDirty, dialogProps } = useDirtyFormDialog<AssertionForm>(emptyAssertion);
  const [deleteTarget, setDeleteTarget] = useState<Assertion | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const [saveError, setSaveError] = useState("");

  const load = async (options?: { signal?: AbortSignal; skipCache?: boolean }) => {
    await loadWithSwr<Assertion[]>({
      signal: options?.signal,
      skipCache: options?.skipCache,
      readCache: () => readApiCache<Assertion[]>("/api/v1/assertions"),
      fetchFresh: (signal) => api.listAssertions(signal),
      applyData: (data) => {
        setAssertions(data);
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
      const cached = pageCache.getData<AssertionsCacheData>(url);
      if (cached) {
        setAssertions(cached.assertions);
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
    pageCache.setData<AssertionsCacheData>(pageCache.getCurrentUrl(), {
      assertions,
    });
  }, [assertions]);

  const handleSave = async () => {
    setSaveError("");
    try {
      const payload: Partial<Assertion> = {
        name: form.name.trim(),
        description: form.description,
        status_codes: form.status_codes.trim(),
        body_regex: form.body_regex,
        body_not_regex: form.body_not_regex,
        header_regex: form.header_regex,
        ...(form.id ? { updated_at: form.updated_at } : {}),
      };
      if (form.id) {
        await api.updateAssertion(form.id, payload);
      } else {
        await api.createAssertion(payload);
      }
      setOpen(false);
      await load();
    } catch (e: unknown) {
      setSaveError(formatSaveError(e));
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
            Assertions
          </Typography>
          <Typography
            variant="body2"
            sx={{
              color: "text.secondary",
            }}
          >
            Reusable HTTP status &amp; response regex rules to verify whether tasks actually succeeded.
          </Typography>
        </Box>
        <Stack direction="row" spacing={1} sx={{ flexShrink: 0 }}>
          <Button variant="outlined" startIcon={<RefreshIcon />} onClick={handleRefresh} disabled={refreshing}>
            Refresh
          </Button>
          <Button
            variant="contained"
            startIcon={<AddIcon />}
            onClick={() => {
              setSaveError("");
              openWith(emptyAssertion);
            }}
          >
            Add Assertion
          </Button>
        </Stack>
      </Box>

      {error && <Alert severity="error">{error}</Alert>}

      <Card>
        <TableContainer>
          <Table size="small" sx={{ minWidth: 780 }}>
            <TableHead>
              <TableRow sx={{ "& th": { whiteSpace: "nowrap" } }}>
                <TableCell>Name</TableCell>
                <TableCell>Status Codes</TableCell>
                <TableCell>Body Must Match (Regex)</TableCell>
                <TableCell>Body Must NOT Match</TableCell>
                <TableCell>Header Match</TableCell>
                <TableCell align="right">Actions</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {assertions.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={6} align="center" sx={{ py: 4 }}>
                    <Typography
                      sx={{
                        color: "text.secondary",
                      }}
                    >
                      No reusable assertions yet. Create one to share assertion rules across tasks.
                    </Typography>
                  </TableCell>
                </TableRow>
              ) : (
                assertions.map((a) => {
                  const taskCount = a.task_count ?? 0;
                  const deleteDisabled = taskCount > 0;
                  const deleteTooltip = deleteDisabled
                    ? `Cannot delete: ${taskCount} task(s) using this assertion`
                    : "Delete assertion";
                  return (
                    <TableRow key={a.id}>
                      <TableCell>
                        <Typography
                          sx={{
                            fontWeight: 600,
                          }}
                        >
                          {a.name}
                        </Typography>
                        {a.description && (
                          <Typography
                            variant="caption"
                            sx={{
                              color: "text.secondary",
                            }}
                          >
                            {a.description}
                          </Typography>
                        )}
                        <Typography
                          variant="caption"
                          sx={{
                            display: "block",
                            color: "text.secondary",
                          }}
                        >
                          Tasks:{" "}
                          {taskCount > 0 ? (
                            <Tooltip title="View tasks using this assertion">
                              <Link
                                href={`/tasks?assertion=${a.id}`}
                                underline="hover"
                                onClick={(e) => {
                                  e.preventDefault();
                                  onViewTasks?.(a.id);
                                }}
                                sx={{ fontWeight: 600 }}
                              >
                                {taskCount}
                              </Link>
                            </Tooltip>
                          ) : (
                            taskCount
                          )}
                        </Typography>
                      </TableCell>
                      <TableCell>
                        {a.status_codes ? (
                          <Chip size="small" label={a.status_codes} color="primary" variant="outlined" />
                        ) : (
                          "-"
                        )}
                      </TableCell>
                      <TableCell>
                        <code>{a.body_regex || "-"}</code>
                      </TableCell>
                      <TableCell>
                        <code>{a.body_not_regex || "-"}</code>
                      </TableCell>
                      <TableCell>
                        <code>{a.header_regex || "-"}</code>
                      </TableCell>
                      <TableCell align="right">
                        <IconButton
                          onClick={() => {
                            setSaveError("");
                            openWith({
                              id: a.id,
                              name: a.name,
                              description: a.description,
                              status_codes: a.status_codes,
                              body_regex: a.body_regex,
                              body_not_regex: a.body_not_regex,
                              header_regex: a.header_regex,
                              updated_at: a.updated_at,
                            });
                          }}
                        >
                          <EditIcon />
                        </IconButton>
                        <Tooltip title={deleteTooltip}>
                          <span>
                            <IconButton color="error" disabled={deleteDisabled} onClick={() => setDeleteTarget(a)}>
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

      <Dialog {...dialogProps} maxWidth="sm" fullWidth fullScreen={isMobile}>
        <DirtyDialogTitle isDirty={isDirty}>{form.id ? "Edit Assertion" : "Create Assertion"}</DirtyDialogTitle>
        <DialogContent>
          <Stack spacing={1} sx={{ mt: 1 }}>
            <TextFieldWithCopy
              label="Assertion Name *"
              placeholder="e.g. JSON ok:true"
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
            <TextFieldWithCopy
              label="Expected HTTP Status Codes"
              placeholder="200-299 or 200,201,302 (empty = ignore)"
              value={form.status_codes}
              onChange={(e) => setForm({ ...form, status_codes: e.target.value })}
              fullWidth
            />
            <TextFieldWithCopy
              label="Body Must Match (Go Regex)"
              placeholder={`e.g. "code"\\s*:\\s*0|签到成功`}
              value={form.body_regex}
              onChange={(e) => setForm({ ...form, body_regex: e.target.value })}
              fullWidth
            />
            <TextFieldWithCopy
              label="Body Must NOT Match (Go Regex)"
              placeholder="e.g. login required|unauthorized|已过期"
              value={form.body_not_regex}
              onChange={(e) => setForm({ ...form, body_not_regex: e.target.value })}
              fullWidth
            />
            <TextFieldWithCopy
              label="Response Header Match (Go Regex)"
              placeholder="e.g. Location: /dashboard"
              value={form.header_regex}
              onChange={(e) => setForm({ ...form, header_regex: e.target.value })}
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
          <Button variant="contained" onClick={handleSave} disabled={!form.name.trim()}>
            Save
          </Button>
        </DialogActions>
      </Dialog>

      <Dialog open={!!deleteTarget} onClose={() => !deleting && setDeleteTarget(null)} maxWidth="xs" fullWidth>
        <DialogTitle>Delete Assertion</DialogTitle>
        <DialogContent>
          <Typography>
            Are you sure you want to delete assertion &ldquo;{deleteTarget?.name}&rdquo; (#{deleteTarget?.id})? This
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
            disabled={deleting}
            onClick={async () => {
              if (!deleteTarget) return;
              setDeleting(true);
              try {
                await api.deleteAssertion(deleteTarget.id);
                setDeleteTarget(null);
                await load();
              } catch (e: unknown) {
                setError(e instanceof Error ? e.message : String(e));
                setDeleteTarget(null);
              } finally {
                setDeleting(false);
              }
            }}
          >
            {deleting ? "Deleting..." : "Delete"}
          </Button>
        </DialogActions>
      </Dialog>
    </Stack>
  );
}
