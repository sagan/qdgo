import { useEffect, useMemo, useRef, useState } from "react";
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
  Snackbar,
  Stack,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  TableSortLabel,
  Tooltip,
  Typography,
  useMediaQuery,
  useTheme,
} from "@mui/material";
import AddIcon from "@mui/icons-material/Add";
import EditIcon from "@mui/icons-material/Edit";
import DeleteIcon from "@mui/icons-material/Delete";
import FileUploadIcon from "@mui/icons-material/FileUpload";
import RefreshIcon from "@mui/icons-material/Refresh";
import { api, Assertion, Profile, QDImportResult, Task, Template } from "../api/client";
import { pageCache, useNavigationCache } from "../utils/pageCache";
import { loadWithSwr, readApiCache } from "../utils/apiCache";
import ImportQDModal from "../components/ImportQDModal";
import TaskFormDialog, { emptyTaskForm, TaskForm } from "../components/TaskFormDialog";
import TemplateFormDialog, { emptyTemplateForm, TemplateForm, templateToForm } from "../components/TemplateFormDialog";

type SortKey = "id" | "name" | "type" | "note" | "task_count";
type SortDir = "asc" | "desc";

const VALID_SORT_KEYS: SortKey[] = ["id", "name", "type", "note", "task_count"];

function parseQueryState(search: string) {
  const normalized = search.startsWith("?") ? search : `?${search}`;
  const params = new URLSearchParams(normalized);
  const rawSort = params.get("sort") as SortKey | null;
  const sortBy: SortKey = rawSort && VALID_SORT_KEYS.includes(rawSort) ? rawSort : "id";
  const rawOrder = params.get("order");
  const sortDir: SortDir = rawOrder === "asc" || rawOrder === "desc" ? rawOrder : sortBy === "id" ? "desc" : "asc";
  return { sortBy, sortDir };
}

function buildQueryString(sortBy: SortKey, sortDir: SortDir) {
  const params = new URLSearchParams();
  if (sortBy !== "id" || sortDir !== "desc") {
    params.set("sort", sortBy);
    params.set("order", sortDir);
  }
  return params.toString();
}

interface TemplatesCacheData {
  templates: Template[];
  profiles: Profile[];
  assertions: Assertion[];
  tasks: Task[];
  sortBy: SortKey;
  sortDir: SortDir;
}

export default function Templates({ onViewTasks }: { onViewTasks?: (templateId: number) => void }) {
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down("sm"));
  const { isPopState, navSeq, finishScrollRestore } = useNavigationCache();
  const [initialCached] = useState<TemplatesCacheData | undefined>(() =>
    isPopState ? pageCache.getData<TemplatesCacheData>(pageCache.getCurrentUrl()) : undefined,
  );
  const [initialQuery] = useState(() => parseQueryState(window.location.search));
  const [templates, setTemplates] = useState<Template[]>(() => initialCached?.templates ?? []);
  const [profiles, setProfiles] = useState<Profile[]>(() => initialCached?.profiles ?? []);
  const [assertions, setAssertions] = useState<Assertion[]>(() => initialCached?.assertions ?? []);
  const [tasks, setTasks] = useState<Task[]>(() => initialCached?.tasks ?? []);
  const hasLoadedRef = useRef(Boolean(initialCached));
  const [sortBy, setSortBy] = useState<SortKey>(() => initialCached?.sortBy ?? initialQuery.sortBy);
  const [sortDir, setSortDir] = useState<SortDir>(() => initialCached?.sortDir ?? initialQuery.sortDir);
  const [templateDialogOpen, setTemplateDialogOpen] = useState(false);
  const [templateInitialForm, setTemplateInitialForm] = useState<TemplateForm>(() => emptyTemplateForm());
  const [deleteTarget, setDeleteTarget] = useState<Template | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [importOpen, setImportOpen] = useState(false);
  const [importNotice, setImportNotice] = useState<QDImportResult | null>(null);
  const [taskDialogOpen, setTaskDialogOpen] = useState(false);
  const [taskInitialForm, setTaskInitialForm] = useState<TaskForm>(() => emptyTaskForm());
  const [toast, setToast] = useState<{ severity: "success" | "error"; text: string } | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");

  const load = async (options?: { signal?: AbortSignal; skipCache?: boolean }) => {
    await loadWithSwr<[Template[], Profile[], Assertion[], Task[]]>({
      signal: options?.signal,
      skipCache: options?.skipCache,
      readCache: async () => {
        const results = await Promise.all([
          readApiCache<Template[]>("/api/v1/templates"),
          readApiCache<Profile[]>("/api/v1/profiles"),
          readApiCache<Assertion[]>("/api/v1/assertions"),
          readApiCache<Task[]>("/api/v1/tasks"),
        ]);
        if (results.every((item) => item !== undefined)) {
          return results as [Template[], Profile[], Assertion[], Task[]];
        }
        return undefined;
      },
      fetchFresh: (signal) =>
        Promise.all([
          api.listTemplates(signal),
          api.listProfiles(signal),
          api.listAssertions(signal),
          api.listTasks(signal),
        ]),
      applyData: ([tpls, profs, asserts, taskList]) => {
        setTemplates(tpls);
        setProfiles(profs);
        setAssertions(asserts);
        setTasks(taskList);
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
      const cached = pageCache.getData<TemplatesCacheData>(url);
      if (cached) {
        setTemplates(cached.templates);
        setProfiles(cached.profiles);
        setAssertions(cached.assertions);
        setTasks(cached.tasks);
        setSortBy(cached.sortBy);
        setSortDir(cached.sortDir);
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
    const qs = buildQueryString(sortBy, sortDir);
    const target = qs ? `${window.location.pathname}?${qs}` : window.location.pathname;
    if (window.location.pathname + window.location.search !== target) {
      window.history.replaceState({}, "", target);
    }
    if (hasLoadedRef.current) {
      pageCache.setData<TemplatesCacheData>(pageCache.getCurrentUrl(), {
        templates,
        profiles,
        assertions,
        tasks,
        sortBy,
        sortDir,
      });
    }
  }, [templates, profiles, assertions, tasks, sortBy, sortDir]);

  const handleSort = (key: SortKey) => {
    if (sortBy === key) {
      setSortDir((prev) => (prev === "asc" ? "desc" : "asc"));
    } else {
      setSortBy(key);
      setSortDir(key === "id" ? "desc" : "asc");
    }
  };

  const sortedTemplates = useMemo(() => {
    const dir = sortDir === "asc" ? 1 : -1;
    const items = [...templates];
    items.sort((a, b) => {
      let cmp = 0;
      switch (sortBy) {
        case "id":
          cmp = a.id - b.id;
          break;
        case "name":
          cmp = (a.name || "").localeCompare(b.name || "");
          break;
        case "type":
          cmp = (a.type || "js").localeCompare(b.type || "js");
          break;
        case "note":
          cmp = (a.note || "").localeCompare(b.note || "");
          break;
        case "task_count":
          cmp = (a.task_count ?? 0) - (b.task_count ?? 0);
          break;
      }
      if (cmp !== 0) {
        return cmp * dir;
      }
      return (a.id - b.id) * dir;
    });
    return items;
  }, [templates, sortBy, sortDir]);

  const allTags = useMemo(
    () => Array.from(new Set(tasks.flatMap((t) => t.tags || []))).sort((a, b) => a.localeCompare(b)),
    [tasks],
  );

  const openCreateTask = (tpl: Template) => {
    const isURL = tpl.type === "url";
    setTaskInitialForm(
      emptyTaskForm(profiles[0]?.id ?? "", {
        task_type: isURL ? "url" : "js",
        template_id: tpl.id,
        name: tpl.name,
        real_browser: isURL,
      }),
    );
    setTaskDialogOpen(true);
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
            Templates
          </Typography>
          <Typography
            variant="body2"
            sx={{
              color: "text.secondary",
            }}
          >
            Reusable scripts shared across "js" tasks.
          </Typography>
        </Box>
        <Stack direction="row" spacing={1} useFlexGap sx={{ flexShrink: 0 }}>
          <Button variant="outlined" startIcon={<RefreshIcon />} onClick={handleRefresh} disabled={refreshing}>
            Refresh
          </Button>
          <Button
            variant="outlined"
            title="Import QD Template"
            startIcon={<FileUploadIcon />}
            onClick={() => setImportOpen(true)}
          >
            {isMobile ? "Import" : "Import QD"}
          </Button>
          <Button
            variant="contained"
            startIcon={<AddIcon />}
            title="Add Template"
            onClick={() => {
              setImportNotice(null);
              setTemplateInitialForm(emptyTemplateForm());
              setTemplateDialogOpen(true);
            }}
          >
            {isMobile ? "Add" : "Add Template"}
          </Button>
        </Stack>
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
                <TableCell sx={{ width: 80 }}>
                  <TableSortLabel
                    active={sortBy === "id"}
                    direction={sortBy === "id" ? sortDir : "asc"}
                    onClick={() => handleSort("id")}
                  >
                    ID
                  </TableSortLabel>
                </TableCell>
                <TableCell>
                  <TableSortLabel
                    active={sortBy === "name"}
                    direction={sortBy === "name" ? sortDir : "asc"}
                    onClick={() => handleSort("name")}
                  >
                    Name
                  </TableSortLabel>
                </TableCell>
                <TableCell>
                  <TableSortLabel
                    active={sortBy === "type"}
                    direction={sortBy === "type" ? sortDir : "asc"}
                    onClick={() => handleSort("type")}
                  >
                    Type
                  </TableSortLabel>
                </TableCell>
                <TableCell>
                  <TableSortLabel
                    active={sortBy === "note"}
                    direction={sortBy === "note" ? sortDir : "asc"}
                    onClick={() => handleSort("note")}
                  >
                    Note
                  </TableSortLabel>
                </TableCell>
                <TableCell align="center">
                  <TableSortLabel
                    active={sortBy === "task_count"}
                    direction={sortBy === "task_count" ? sortDir : "asc"}
                    onClick={() => handleSort("task_count")}
                  >
                    Tasks
                  </TableSortLabel>
                </TableCell>
                <TableCell align="right">Actions</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {sortedTemplates.map((tpl) => {
                const taskCount = tpl.task_count ?? 0;
                const deleteDisabled = taskCount > 0;
                const deleteTooltip = deleteDisabled
                  ? `Cannot delete: used by ${taskCount} task(s)`
                  : "Delete template";
                return (
                  <TableRow key={tpl.id} hover>
                    <TableCell>
                      <Typography
                        variant="body2"
                        sx={{
                          fontWeight: 600,
                          fontFamily: "monospace",
                          color: "text.secondary",
                        }}
                      >
                        #{tpl.id}
                      </Typography>
                    </TableCell>
                    <TableCell>
                      <Typography
                        variant="body2"
                        sx={{
                          fontWeight: 600,
                        }}
                      >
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
                          maxWidth: 320,
                        }}
                      >
                        {tpl.note || "-"}
                      </Typography>
                    </TableCell>
                    <TableCell align="center">
                      {taskCount > 0 ? (
                        <Tooltip title="View tasks using this template">
                          <Chip
                            size="small"
                            label={taskCount}
                            clickable
                            color="primary"
                            variant="outlined"
                            onClick={() => onViewTasks?.(tpl.id)}
                          />
                        </Tooltip>
                      ) : (
                        <Chip size="small" label={0} />
                      )}
                    </TableCell>
                    <TableCell align="right" sx={{ whiteSpace: "nowrap" }}>
                      <Tooltip title="Create Task From this template">
                        <IconButton size="small" onClick={() => openCreateTask(tpl)}>
                          <AddIcon fontSize="small" />
                        </IconButton>
                      </Tooltip>
                      <Tooltip title="Edit">
                        <IconButton
                          size="small"
                          onClick={() => {
                            setImportNotice(null);
                            setTemplateInitialForm(templateToForm(tpl));
                            setTemplateDialogOpen(true);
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
              {sortedTemplates.length === 0 && (
                <TableRow>
                  <TableCell colSpan={6} align="center" sx={{ py: 4 }}>
                    <Typography
                      sx={{
                        color: "text.secondary",
                      }}
                    >
                      No templates yet. Create a JavaScript or URL template to reuse across tasks.
                    </Typography>
                  </TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </TableContainer>
      </Card>

      <TemplateFormDialog
        open={templateDialogOpen}
        initialForm={templateInitialForm}
        importNotice={importNotice}
        onClose={() => setTemplateDialogOpen(false)}
        onSaved={async (message) => {
          await load();
          setToast({ severity: "success", text: message });
        }}
      />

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
      <ImportQDModal
        open={importOpen}
        onClose={() => setImportOpen(false)}
        onImported={(res) => {
          setImportNotice(res);
          setTemplateInitialForm(
            emptyTemplateForm({
              name: res.name,
              type: "js",
              script: res.script,
              note: res.note,
            }),
          );
          setTemplateDialogOpen(true);
        }}
      />
      <TaskFormDialog
        open={taskDialogOpen}
        initialForm={taskInitialForm}
        profiles={profiles}
        assertions={assertions}
        templates={templates}
        allTags={allTags}
        onClose={() => setTaskDialogOpen(false)}
        onSaved={async (message) => {
          await load();
          setToast({ severity: "success", text: message });
        }}
      />
      <Snackbar
        open={toast !== null}
        autoHideDuration={5000}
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
