import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Alert,
  Autocomplete,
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
  TextField,
  Typography,
} from "@mui/material";
import RefreshIcon from "@mui/icons-material/Refresh";
import DeleteSweepIcon from "@mui/icons-material/DeleteSweep";
import FirstPageIcon from "@mui/icons-material/FirstPage";
import NavigateBeforeIcon from "@mui/icons-material/NavigateBefore";
import NavigateNextIcon from "@mui/icons-material/NavigateNext";
import LastPageIcon from "@mui/icons-material/LastPage";
import { api, Task, TaskLog } from "../api/client";
import { pageCache, useNavigationCache } from "../utils/pageCache";

const PAGE_SIZE = 100;

function readTaskIdFromURL(): number {
  const raw = new URLSearchParams(window.location.search).get("task_id");
  const parsed = raw ? Number(raw) : 0;
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
}

function readPageFromURL(): number {
  const raw = new URLSearchParams(window.location.search).get("page");
  const parsed = raw ? Number(raw) : 1;
  return Number.isFinite(parsed) && parsed >= 1 ? Math.trunc(parsed) : 1;
}

function buildLogsURL(taskId: number, page: number): string {
  const params = new URLSearchParams();
  if (taskId > 0) params.set("task_id", String(taskId));
  if (page > 1) params.set("page", String(page));
  const qs = params.toString();
  return qs ? `/logs?${qs}` : "/logs";
}

interface TaskOption {
  id: number;
  name: string;
}

interface LogsCacheData {
  logs: TaskLog[];
  tasks: Task[];
  taskIdFilter: number;
  page: number;
  total: number;
}

export default function Logs({ onViewTask }: { onViewTask?: (taskId: number) => void }) {
  const { isPopState, navSeq, finishScrollRestore } = useNavigationCache();
  const [initialCached] = useState<LogsCacheData | undefined>(() =>
    isPopState ? pageCache.getData<LogsCacheData>(pageCache.getCurrentUrl()) : undefined,
  );
  const [logs, setLogs] = useState<TaskLog[]>(() => initialCached?.logs ?? []);
  const [tasks, setTasks] = useState<Task[]>(() => initialCached?.tasks ?? []);
  const [taskIdFilter, setTaskIdFilter] = useState<number>(() => initialCached?.taskIdFilter ?? readTaskIdFromURL());
  const [page, setPage] = useState<number>(() => initialCached?.page ?? readPageFromURL());
  const [total, setTotal] = useState<number>(() => initialCached?.total ?? 0);
  const hasLoadedRef = useRef(Boolean(initialCached));
  const [selected, setSelected] = useState<TaskLog | null>(null);
  const [loadingDetail, setLoadingDetail] = useState(false);
  const [copied, setCopied] = useState(false);
  const [confirmClearOpen, setConfirmClearOpen] = useState(false);
  const [clearing, setClearing] = useState(false);
  const [error, setError] = useState("");

  const load = useCallback(
    async (filterTaskId = taskIdFilter, targetPage = page) => {
      try {
        const [logPage, taskItems] = await Promise.all([
          api.listLogsPage(filterTaskId, targetPage, PAGE_SIZE),
          api.listTasks(),
        ]);
        setLogs(logPage.items);
        setTotal(logPage.total);
        setPage(logPage.page);
        setTasks(taskItems);
        hasLoadedRef.current = true;
        setError("");
      } catch (e: unknown) {
        setError(e instanceof Error ? e.message : String(e));
      }
    },
    [taskIdFilter, page],
  );

  const syncURL = (nextTaskId: number, nextPage: number) => {
    const url = buildLogsURL(nextTaskId, nextPage);
    if (window.location.pathname + window.location.search !== url) {
      window.history.replaceState({}, "", url);
    }
  };

  const handleTaskFilterChange = (nextId: number) => {
    setTaskIdFilter(nextId);
    setPage(1);
    syncURL(nextId, 1);
    load(nextId, 1);
  };

  const handlePageChange = (nextPage: number) => {
    setPage(nextPage);
    syncURL(taskIdFilter, nextPage);
    load(taskIdFilter, nextPage);
    window.scrollTo({ top: 0, behavior: "smooth" });
  };

  const handleClearAll = async () => {
    setClearing(true);
    try {
      await api.clearLogs();
      setConfirmClearOpen(false);
      setPage(1);
      syncURL(taskIdFilter, 1);
      await load(taskIdFilter, 1);
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setClearing(false);
    }
  };

  const openDetail = async (l: TaskLog) => {
    setSelected(l);
    setCopied(false);
    if (l.has_debug_log && !l.debug_log) {
      setLoadingDetail(true);
      try {
        const full = await api.getLog(l.id);
        setSelected(full);
      } catch (e: unknown) {
        setError(e instanceof Error ? e.message : String(e));
      } finally {
        setLoadingDetail(false);
      }
    }
  };

  useEffect(() => {
    const url = pageCache.getCurrentUrl();
    if (isPopState) {
      const cached = pageCache.getData<LogsCacheData>(url);
      if (cached) {
        setLogs(cached.logs);
        setTasks(cached.tasks);
        setTaskIdFilter(cached.taskIdFilter);
        setPage(cached.page ?? 1);
        setTotal(cached.total ?? cached.logs.length);
        hasLoadedRef.current = true;
        pageCache.restoreScroll(url, finishScrollRestore);
        return;
      }
    }
    finishScrollRestore();
    const nextFilter = readTaskIdFromURL();
    const nextPage = readPageFromURL();
    setTaskIdFilter(nextFilter);
    setPage(nextPage);
    load(nextFilter, nextPage);
  }, [navSeq]);

  useEffect(() => {
    if (!hasLoadedRef.current) return;
    pageCache.setData<LogsCacheData>(pageCache.getCurrentUrl(), {
      logs,
      tasks,
      taskIdFilter,
      page,
      total,
    });
  }, [logs, tasks, taskIdFilter, page, total]);

  const taskOptions = useMemo<TaskOption[]>(() => {
    const list: TaskOption[] = tasks.map((t) => ({ id: t.id, name: t.name }));
    if (taskIdFilter > 0 && !list.some((t) => t.id === taskIdFilter)) {
      list.unshift({ id: taskIdFilter, name: `Task #${taskIdFilter}` });
    }
    return list;
  }, [tasks, taskIdFilter]);

  const selectedTaskOption = useMemo(
    () => taskOptions.find((t) => t.id === taskIdFilter) ?? null,
    [taskOptions, taskIdFilter],
  );

  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const rangeStart = total === 0 ? 0 : (page - 1) * PAGE_SIZE + 1;
  const rangeEnd = Math.min(total, (page - 1) * PAGE_SIZE + logs.length);

  return (
    <Stack spacing={2.5}>
      <Box
        sx={{
          display: "flex",
          justifyContent: "space-between",
          alignItems: "center",
          flexWrap: "wrap",
          gap: 1.5,
        }}
      >
        <Typography
          variant="h5"
          sx={{
            fontWeight: 700,
          }}
        >
          Execution Logs
        </Typography>
        <Stack
          direction="row"
          spacing={1.5}
          useFlexGap
          sx={{
            alignItems: "center",
            flexWrap: "wrap",
          }}
        >
          <Autocomplete
            size="small"
            autoHighlight
            sx={{ minWidth: { xs: "100%", sm: 280 } }}
            options={taskOptions}
            value={selectedTaskOption}
            onChange={(_, val) => handleTaskFilterChange(val ? val.id : 0)}
            getOptionLabel={(opt) => `#${opt.id} — ${opt.name}`}
            isOptionEqualToValue={(a, b) => a.id === b.id}
            filterOptions={(options, state) => {
              const q = state.inputValue.trim().toLowerCase();
              if (!q) return options;
              const qNoHash = q.startsWith("#") ? q.slice(1) : q;
              return options.filter((opt) => String(opt.id).includes(qNoHash) || opt.name.toLowerCase().includes(q));
            }}
            clearOnEscape
            renderInput={(params) => (
              <TextField {...params} label="Filter by Task" placeholder="Search by ID or name..." />
            )}
          />
          <Button startIcon={<RefreshIcon />} onClick={() => load(taskIdFilter, page)}>
            Refresh
          </Button>
          <Button
            color="error"
            variant="outlined"
            startIcon={<DeleteSweepIcon />}
            onClick={() => setConfirmClearOpen(true)}
            disabled={logs.length === 0 && taskIdFilter === 0}
          >
            Clear All Logs
          </Button>
        </Stack>
      </Box>

      {error && <Alert severity="error">{error}</Alert>}

      <Card>
        {total > 0 && (
          <>
            <Box
              sx={{
                display: "flex",
                justifyContent: "space-between",
                alignItems: "center",
                flexWrap: "wrap",
                gap: 1.5,
                px: 2,
                py: 1.5,
              }}
            >
              <Typography
                variant="body2"
                sx={{
                  color: "text.secondary",
                }}
              >
                Showing {rangeStart}–{rangeEnd} of {total} logs
              </Typography>
              <Stack direction="row" spacing={0.5} sx={{ alignItems: "center" }}>
                <IconButton
                  size="small"
                  aria-label="Go to first page"
                  disabled={page <= 1}
                  onClick={() => handlePageChange(1)}
                >
                  <FirstPageIcon fontSize="small" />
                </IconButton>
                <IconButton
                  size="small"
                  aria-label="Go to previous page"
                  disabled={page <= 1}
                  onClick={() => handlePageChange(page - 1)}
                >
                  <NavigateBeforeIcon fontSize="small" />
                </IconButton>
                <IconButton
                  size="small"
                  aria-label="Go to next page"
                  disabled={page >= totalPages}
                  onClick={() => handlePageChange(page + 1)}
                >
                  <NavigateNextIcon fontSize="small" />
                </IconButton>
                <IconButton
                  size="small"
                  aria-label="Go to last page"
                  disabled={page >= totalPages}
                  onClick={() => handlePageChange(totalPages)}
                >
                  <LastPageIcon fontSize="small" />
                </IconButton>
              </Stack>
            </Box>
            <Divider />
          </>
        )}
        <TableContainer>
          <Table size="small" sx={{ minWidth: 880 }}>
            <TableHead>
              <TableRow sx={{ "& th": { whiteSpace: "nowrap" } }}>
                <TableCell>Time</TableCell>
                <TableCell>Task</TableCell>
                <TableCell>Profile</TableCell>
                <TableCell>Trigger</TableCell>
                <TableCell>Cookies</TableCell>
                <TableCell>Duration</TableCell>
                <TableCell>Status</TableCell>
                <TableCell>Message</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {logs.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={8} align="center" sx={{ py: 4 }}>
                    <Typography
                      sx={{
                        color: "text.secondary",
                      }}
                    >
                      No execution logs recorded yet.
                    </Typography>
                  </TableCell>
                </TableRow>
              ) : (
                logs.map((l) => (
                  <TableRow key={l.id} hover sx={{ cursor: "pointer" }} onClick={() => openDetail(l)}>
                    <TableCell>{new Date(l.created_at).toLocaleString()}</TableCell>
                    <TableCell
                      onClick={
                        onViewTask && l.task_id > 0
                          ? (e) => {
                              e.stopPropagation();
                              onViewTask(l.task_id);
                            }
                          : undefined
                      }
                      sx={
                        onViewTask && l.task_id > 0
                          ? { "&:hover .task-link-text": { textDecoration: "underline" } }
                          : undefined
                      }
                    >
                      <Typography
                        variant="body2"
                        className="task-link-text"
                        sx={{ color: l.status === "success" ? "success.main" : "error.main" }}
                      >
                        <Typography
                          component="span"
                          variant="caption"
                          sx={{
                            mr: 0.75,
                            fontFamily: "monospace",
                          }}
                        >
                          #{l.task_id}
                        </Typography>
                        {l.task_name}
                      </Typography>
                    </TableCell>
                    <TableCell>{l.profile_name}</TableCell>
                    <TableCell>
                      <Chip size="small" label={l.triggered_by} variant="outlined" />
                      {l.has_debug_log && (
                        <Chip size="small" label="debug" color="warning" variant="outlined" sx={{ ml: 0.75 }} />
                      )}
                    </TableCell>
                    <TableCell>{l.cookies_used}</TableCell>
                    <TableCell>{l.duration_ms}ms</TableCell>
                    <TableCell>
                      <Chip
                        size="small"
                        label={`${l.status} (${l.http_status || "-"})`}
                        color={l.status === "success" ? "success" : "error"}
                      />
                    </TableCell>
                    <TableCell>{l.message}</TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </TableContainer>
      </Card>

      <Dialog open={!!selected} onClose={() => setSelected(null)} maxWidth="md" fullWidth>
        <DialogTitle>Log Detail #{selected?.id}</DialogTitle>
        <DialogContent>
          {selected && (
            <Stack spacing={1.5} sx={{ mt: 1 }}>
              <Typography variant="body2">
                <strong>Task:</strong> {selected.task_name} | <strong>Profile:</strong> {selected.profile_name}
              </Typography>
              <Typography variant="body2">
                <strong>Status:</strong> {selected.status} (HTTP {selected.http_status}) — {selected.message}
              </Typography>
              <Typography variant="subtitle2">Response Snippet:</Typography>
              <Box
                component="pre"
                sx={{
                  p: 1.5,
                  bgcolor: "action.hover",
                  borderRadius: 1,
                  overflow: "auto",
                  maxHeight: 240,
                  fontSize: 12,
                }}
              >
                {selected.response_snippet || "(empty)"}
              </Box>
              {(loadingDetail || selected.debug_log) && (
                <>
                  <Box
                    sx={{
                      display: "flex",
                      justifyContent: "space-between",
                      alignItems: "center",
                    }}
                  >
                    <Typography variant="subtitle2">Debug Log (HTTP Request &amp; Response):</Typography>
                    {selected.debug_log && (
                      <Button
                        size="small"
                        onClick={() => {
                          navigator.clipboard?.writeText(selected.debug_log || "");
                          setCopied(true);
                        }}
                      >
                        {copied ? "Copied" : "Copy"}
                      </Button>
                    )}
                  </Box>
                  <Box
                    component="pre"
                    sx={{
                      p: 1.5,
                      bgcolor: "action.hover",
                      borderRadius: 1,
                      overflow: "auto",
                      maxHeight: 420,
                      fontSize: 12,
                      whiteSpace: "pre-wrap",
                      wordBreak: "break-all",
                    }}
                  >
                    {loadingDetail ? "Loading debug log..." : selected.debug_log}
                  </Box>
                </>
              )}
            </Stack>
          )}
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setSelected(null)}>Close</Button>
        </DialogActions>
      </Dialog>

      <Dialog open={confirmClearOpen} onClose={() => !clearing && setConfirmClearOpen(false)} maxWidth="xs" fullWidth>
        <DialogTitle>Clear All Logs</DialogTitle>
        <DialogContent>
          <Typography variant="body2">
            Are you sure you want to delete all execution logs? This action cannot be undone.
          </Typography>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setConfirmClearOpen(false)} disabled={clearing}>
            Cancel
          </Button>
          <Button color="error" variant="contained" onClick={handleClearAll} disabled={clearing}>
            {clearing ? "Clearing..." : "Clear All"}
          </Button>
        </DialogActions>
      </Dialog>
    </Stack>
  );
}
