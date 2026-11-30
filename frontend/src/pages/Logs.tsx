import { useCallback, useEffect, useRef, useState } from "react";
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
  Typography,
} from "@mui/material";
import RefreshIcon from "@mui/icons-material/Refresh";
import DeleteSweepIcon from "@mui/icons-material/DeleteSweep";
import { api, Task, TaskLog } from "../api/client";
import { pageCache, useNavigationCache } from "../utils/pageCache";

function readTaskIdFromURL(): number {
  const raw = new URLSearchParams(window.location.search).get("task_id");
  const parsed = raw ? Number(raw) : 0;
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
}

interface LogsCacheData {
  logs: TaskLog[];
  tasks: Task[];
  taskIdFilter: number;
}

export default function Logs() {
  const { isPopState, navSeq, finishScrollRestore } = useNavigationCache();
  const [initialCached] = useState<LogsCacheData | undefined>(() =>
    isPopState ? pageCache.getData<LogsCacheData>(pageCache.getCurrentUrl()) : undefined,
  );
  const [logs, setLogs] = useState<TaskLog[]>(() => initialCached?.logs ?? []);
  const [tasks, setTasks] = useState<Task[]>(() => initialCached?.tasks ?? []);
  const [taskIdFilter, setTaskIdFilter] = useState<number>(() => initialCached?.taskIdFilter ?? readTaskIdFromURL());
  const hasLoadedRef = useRef(Boolean(initialCached));
  const [selected, setSelected] = useState<TaskLog | null>(null);
  const [loadingDetail, setLoadingDetail] = useState(false);
  const [copied, setCopied] = useState(false);
  const [confirmClearOpen, setConfirmClearOpen] = useState(false);
  const [clearing, setClearing] = useState(false);
  const [error, setError] = useState("");

  const load = useCallback(
    async (filterTaskId = taskIdFilter) => {
      try {
        const [logItems, taskItems] = await Promise.all([api.listLogs(filterTaskId, 100), api.listTasks()]);
        setLogs(logItems);
        setTasks(taskItems);
        hasLoadedRef.current = true;
        setError("");
      } catch (e: unknown) {
        setError(e instanceof Error ? e.message : String(e));
      }
    },
    [taskIdFilter],
  );

  const handleTaskFilterChange = (nextId: number) => {
    setTaskIdFilter(nextId);
    const url = nextId > 0 ? `/logs?task_id=${nextId}` : "/logs";
    if (window.location.pathname + window.location.search !== url) {
      window.history.replaceState({}, "", url);
    }
    load(nextId);
  };

  const handleClearAll = async () => {
    setClearing(true);
    try {
      await api.clearLogs();
      setConfirmClearOpen(false);
      await load(taskIdFilter);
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
        hasLoadedRef.current = true;
        pageCache.restoreScroll(url, finishScrollRestore);
        return;
      }
    }
    finishScrollRestore();
    const nextFilter = readTaskIdFromURL();
    setTaskIdFilter(nextFilter);
    load(nextFilter);
  }, [navSeq]);

  useEffect(() => {
    if (!hasLoadedRef.current) return;
    pageCache.setData<LogsCacheData>(pageCache.getCurrentUrl(), {
      logs,
      tasks,
      taskIdFilter,
    });
  }, [logs, tasks, taskIdFilter]);

  return (
    <Stack spacing={2.5}>
      <Box display="flex" justifyContent="space-between" alignItems="center" flexWrap="wrap" gap={1.5}>
        <Typography variant="h5" fontWeight={700}>
          Execution Logs
        </Typography>
        <Stack direction="row" spacing={1.5} alignItems="center" flexWrap="wrap" useFlexGap>
          <FormControl size="small" sx={{ minWidth: { xs: "100%", sm: 240 } }}>
            <InputLabel>Filter by Task</InputLabel>
            <Select
              label="Filter by Task"
              value={taskIdFilter}
              onChange={(e) => handleTaskFilterChange(Number(e.target.value))}
            >
              <MenuItem value={0}>All Tasks</MenuItem>
              {tasks.map((t) => (
                <MenuItem key={t.id} value={t.id}>
                  #{t.id} — {t.name}
                </MenuItem>
              ))}
              {taskIdFilter > 0 && !tasks.some((t) => t.id === taskIdFilter) && (
                <MenuItem value={taskIdFilter}>Task #{taskIdFilter}</MenuItem>
              )}
            </Select>
          </FormControl>
          <Button startIcon={<RefreshIcon />} onClick={() => load(taskIdFilter)}>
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
        <TableContainer>
          <Table size="small" sx={{ minWidth: 880 }}>
            <TableHead>
              <TableRow sx={{ "& th": { whiteSpace: "nowrap" } }}>
                <TableCell>Time</TableCell>
                <TableCell>Task</TableCell>
                <TableCell>Profile</TableCell>
                <TableCell>Trigger</TableCell>
                <TableCell>Status</TableCell>
                <TableCell>Cookies</TableCell>
                <TableCell>Duration</TableCell>
                <TableCell>Message</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {logs.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={8} align="center" sx={{ py: 4 }}>
                    <Typography color="text.secondary">No execution logs recorded yet.</Typography>
                  </TableCell>
                </TableRow>
              ) : (
                logs.map((l) => (
                  <TableRow key={l.id} hover sx={{ cursor: "pointer" }} onClick={() => openDetail(l)}>
                    <TableCell>{new Date(l.created_at).toLocaleString()}</TableCell>
                    <TableCell>
                      <Typography variant="body2">
                        <Typography
                          component="span"
                          variant="caption"
                          color="text.secondary"
                          sx={{ mr: 0.75, fontFamily: "monospace" }}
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
                    <TableCell>
                      <Chip
                        size="small"
                        label={`${l.status} (${l.http_status || "-"})`}
                        color={l.status === "success" ? "success" : "error"}
                      />
                    </TableCell>
                    <TableCell>{l.cookies_used}</TableCell>
                    <TableCell>{l.duration_ms}ms</TableCell>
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
                  <Box display="flex" justifyContent="space-between" alignItems="center">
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
