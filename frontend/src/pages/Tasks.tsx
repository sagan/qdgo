import { useEffect, useState } from 'react';
import {
  Accordion,
  AccordionDetails,
  AccordionSummary,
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
  FormControl,
  FormControlLabel,
  IconButton,
  InputAdornment,
  InputLabel,
  MenuItem,
  Select,
  Snackbar,
  Stack,
  Switch,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableRow,
  TextField,
  Typography,
} from '@mui/material';
import AddIcon from '@mui/icons-material/Add';
import ClearIcon from '@mui/icons-material/Clear';
import PlayArrowIcon from '@mui/icons-material/PlayArrow';
import BugReportIcon from '@mui/icons-material/BugReport';
import EditIcon from '@mui/icons-material/Edit';
import DeleteIcon from '@mui/icons-material/Delete';
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import SearchIcon from '@mui/icons-material/Search';
import HistoryIcon from '@mui/icons-material/History';
import { api, Assertion, Profile, Task, TaskLog } from '../api/client';

interface TaskForm {
  id?: number;
  task_type: 'url' | 'js';
  url: string;
  script: string;
  name: string;
  tags: string[];
  profile_id: number | '';
  assertion_id: number | '';
  method: string;
  headersText: string;
  body: string;
  cron_expr: string;
  timeout_seconds: number;
  follow_redirects: boolean;
  max_retries: number;
  notify_policy: 'inherit' | 'always' | 'on_failure' | 'never';
  enabled: boolean;
  debug_mode: boolean;
  cache_cookie: boolean;
}

const emptyForm = (defaultProfileId: number | '' = ''): TaskForm => ({
  task_type: 'url',
  url: '',
  script: '',
  name: '',
  tags: [],
  profile_id: defaultProfileId,
  assertion_id: '',
  method: 'GET',
  headersText: '{}',
  body: '',
  cron_expr: '~ 8 * * *',
  timeout_seconds: 30,
  follow_redirects: true,
  max_retries: -1,
  notify_policy: 'inherit',
  enabled: true,
  debug_mode: false,
  cache_cookie: true,
});

export default function Tasks({ onViewLogs }: { onViewLogs?: (taskId: number) => void }) {
  const [tasks, setTasks] = useState<Task[]>([]);
  const [profiles, setProfiles] = useState<Profile[]>([]);
  const [assertions, setAssertions] = useState<Assertion[]>([]);
  const [open, setOpen] = useState(false);
  const [form, setForm] = useState<TaskForm>(emptyForm());
  const [tagInput, setTagInput] = useState('');
  const [searchQuery, setSearchQuery] = useState('');
  const [profileFilter, setProfileFilter] = useState('all');
  const [statusFilter, setStatusFilter] = useState<'all' | 'success' | 'failed' | 'pending'>('all');
  const [selectedTags, setSelectedTags] = useState<string[]>([]);
  const [error, setError] = useState('');
  const [banner, setBanner] = useState<{ severity: 'success' | 'error'; text: string } | null>(null);
  const [toast, setToast] = useState<{ severity: 'success' | 'error'; text: string } | null>(null);
  const [runningId, setRunningId] = useState<number | null>(null);
  const [togglingId, setTogglingId] = useState<number | null>(null);
  const [debugLogDialog, setDebugLogDialog] = useState<TaskLog | null>(null);
  const [lastRunLog, setLastRunLog] = useState<TaskLog | null>(null);

  const load = async () => {
    try {
      const [t, p, a] = await Promise.all([
        api.listTasks(),
        api.listProfiles(),
        api.listAssertions(),
      ]);
      setTasks(t);
      setProfiles(p);
      setAssertions(a);
      setError('');
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  useEffect(() => {
    load();
  }, []);

  const openCreate = () => {
    setForm(emptyForm(profiles[0]?.id ?? ''));
    setTagInput('');
    setOpen(true);
  };

  const openEdit = (t: Task) => {
    setForm({
      id: t.id,
      task_type: t.task_type === 'js' ? 'js' : 'url',
      url: t.url,
      script: t.script || '',
      name: t.name,
      tags: t.tags || [],
      profile_id: t.profile_id,
      assertion_id: t.assertion_id ?? '',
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
    });
    setTagInput('');
    setOpen(true);
  };

  const handleSave = async () => {
    try {
      let headers: Record<string, string> = {};
      if (form.headersText.trim()) {
        headers = JSON.parse(form.headersText);
      }
      const pendingTag = tagInput.trim();
      const tags =
        pendingTag && !form.tags.includes(pendingTag)
          ? [...form.tags, pendingTag]
          : form.tags;
      const payload: Partial<Task> = {
        task_type: form.task_type,
        url: form.url.trim(),
        script: form.script,
        name: form.name.trim(),
        tags,
        profile_id: Number(form.profile_id),
        assertion_id: form.assertion_id === '' ? null : Number(form.assertion_id),
        method: form.method,
        headers,
        body: form.body,
        cron_expr: form.cron_expr.trim() || '~ 8 * * *',
        timeout_seconds: Number(form.timeout_seconds) || 30,
        follow_redirects: form.follow_redirects,
        max_retries: Number(form.max_retries),
        notify_policy: form.notify_policy,
        enabled: form.enabled,
        debug_mode: form.debug_mode,
        cache_cookie: form.cache_cookie,
      };
      if (form.id) {
        await api.updateTask(form.id, payload);
      } else {
        await api.createTask(payload);
      }
      setOpen(false);
      await load();
      setToast({ severity: 'success', text: form.id ? 'Task updated.' : 'Task created.' });
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const handleDelete = async (t: Task) => {
    try {
      await api.deleteTask(t.id);
      await load();
      setToast({ severity: 'success', text: `Task "${t.name}" deleted.` });
    } catch (e: unknown) {
      const msg = e instanceof Error ? e.message : String(e);
      setError(msg);
      setToast({ severity: 'error', text: msg });
    }
  };

  const handleToggleEnabled = async (t: Task, enabled: boolean) => {
    setTogglingId(t.id);
    try {
      await api.updateTask(t.id, { enabled });
      await load();
      setToast({
        severity: 'success',
        text: `Task "${t.name}" ${enabled ? 'enabled' : 'disabled'}.`,
      });
    } catch (e: unknown) {
      setToast({ severity: 'error', text: e instanceof Error ? e.message : String(e) });
    } finally {
      setTogglingId(null);
    }
  };

  const handleRun = async (t: Task, debug = false) => {
    setRunningId(t.id);
    setBanner(null);
    setLastRunLog(null);
    try {
      const log = await api.runTask(t.id, debug);
      setLastRunLog(log);
      setBanner({
        severity: log.status === 'success' ? 'success' : 'error',
        text: `[${t.name}] ${log.status.toUpperCase()} — HTTP ${log.http_status} (${log.duration_ms}ms, ${log.cookies_used} cookies): ${log.message}`,
      });
      if (debug && log.debug_log) {
        setDebugLogDialog(log);
      }
      await load();
    } catch (e: unknown) {
      setBanner({ severity: 'error', text: e instanceof Error ? e.message : String(e) });
    } finally {
      setRunningId(null);
    }
  };

  const profileName = (id: number) => profiles.find((p) => p.id === id)?.name || `#${id}`;

  const assertionName = (id: number | null) =>
    id ? assertions.find((a) => a.id === id)?.name || `#${id}` : null;

  const allTags = Array.from(new Set(tasks.flatMap((t) => t.tags || []))).sort((a, b) =>
    a.localeCompare(b),
  );

  const toggleTag = (tag: string) => {
    setSelectedTags((prev) =>
      prev.includes(tag) ? prev.filter((item) => item !== tag) : [...prev, tag],
    );
  };

  const normalizedQuery = searchQuery.trim().toLowerCase();
  const filteredTasks = tasks.filter((t) => {
    if (normalizedQuery) {
      const nameMatch = (t.name || '').toLowerCase().includes(normalizedQuery);
      const urlMatch = (t.url || '').toLowerCase().includes(normalizedQuery);
      if (!nameMatch && !urlMatch) {
        return false;
      }
    }
    if (profileFilter !== 'all') {
      if (t.profile_id !== Number(profileFilter)) {
        return false;
      }
    }
    if (statusFilter !== 'all') {
      if (statusFilter === 'pending') {
        if (t.last_status) {
          return false;
        }
      } else if (t.last_status !== statusFilter) {
        return false;
      }
    }
    if (selectedTags.length > 0) {
      const taskTags = t.tags || [];
      if (!selectedTags.every((tag) => taskTags.includes(tag))) {
        return false;
      }
    }
    return true;
  });
  const hasActiveFilter =
    normalizedQuery !== '' ||
    profileFilter !== 'all' ||
    statusFilter !== 'all' ||
    selectedTags.length > 0;

  return (
    <Stack spacing={2.5}>
      <Box display="flex" justifyContent="space-between" alignItems="center">
        <Box>
          <Typography variant="h5" fontWeight={700}>
            Tasks
          </Typography>
          <Typography variant="body2" color="text.secondary">
            Add a new url / js task
          </Typography>
        </Box>
        <Button variant="contained" startIcon={<AddIcon />} onClick={openCreate}>
          Add Task
        </Button>
      </Box>

      <Card variant="outlined" sx={{ p: 2 }}>
        <Stack spacing={1.5}>
          <Stack direction={{ xs: 'column', sm: 'row' }} spacing={1.5} alignItems={{ sm: 'center' }}>
            <TextField
              size="small"
              fullWidth
              placeholder="Filter tasks by name or URL..."
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              InputProps={{
                startAdornment: (
                  <InputAdornment position="start">
                    <SearchIcon fontSize="small" color="action" />
                  </InputAdornment>
                ),
                endAdornment: searchQuery ? (
                  <InputAdornment position="end">
                    <IconButton size="small" aria-label="Clear search" onClick={() => setSearchQuery('')}>
                      <ClearIcon fontSize="small" />
                    </IconButton>
                  </InputAdornment>
                ) : null,
              }}
            />
            <FormControl size="small" sx={{ minWidth: { sm: 220 }, flexShrink: 0 }}>
              <InputLabel>Profile</InputLabel>
              <Select
                label="Profile"
                value={profileFilter}
                onChange={(e) => setProfileFilter(e.target.value)}
              >
                <MenuItem value="all">All Profiles</MenuItem>
                {profiles.map((p) => (
                  <MenuItem key={p.id} value={String(p.id)}>
                    {p.name}
                  </MenuItem>
                ))}
              </Select>
            </FormControl>
            <Button
              size="small"
              onClick={() => {
                setSearchQuery('');
                setProfileFilter('all');
                setStatusFilter('all');
                setSelectedTags([]);
              }}
              disabled={!hasActiveFilter}
              sx={{ flexShrink: 0 }}
            >
              Clear all ({filteredTasks.length}/{tasks.length})
            </Button>
            )
          </Stack>

          <Stack direction="row" spacing={1} flexWrap="wrap" useFlexGap alignItems="center">
            <Typography variant="caption" color="text.secondary" sx={{ mr: 0.5 }}>
              Status:
            </Typography>
            {(
              [
                { value: 'all', label: 'All', color: 'primary' },
                { value: 'success', label: 'Success', color: 'success' },
                { value: 'failed', label: 'Failed', color: 'error' },
                { value: 'pending', label: 'Pending', color: 'default' },
              ] as const
            ).map((opt) => (
              <Chip
                key={opt.value}
                size="small"
                label={opt.label}
                clickable
                color={statusFilter === opt.value ? opt.color : 'default'}
                variant={statusFilter === opt.value ? 'filled' : 'outlined'}
                onClick={() => setStatusFilter(opt.value)}
              />
            ))}
          </Stack>

          {allTags.length > 0 && (
            <Stack direction="row" spacing={1} flexWrap="wrap" useFlexGap alignItems="center">
              <Typography variant="caption" color="text.secondary" sx={{ mr: 0.5 }}>
                Tags:
              </Typography>
              <Chip
                size="small"
                label="All"
                clickable
                color={selectedTags.length === 0 ? 'primary' : 'default'}
                variant={selectedTags.length === 0 ? 'filled' : 'outlined'}
                onClick={() => setSelectedTags([])}
              />
              {allTags.map((tag) => {
                const active = selectedTags.includes(tag);
                return (
                  <Chip
                    key={tag}
                    size="small"
                    label={tag}
                    clickable
                    color={active ? 'primary' : 'default'}
                    variant={active ? 'filled' : 'outlined'}
                    onClick={() => toggleTag(tag)}
                  />
                );
              })}
            </Stack>
          )}
        </Stack>
      </Card>

      {error && <Alert severity="error">{error}</Alert>}
      {banner && (
        <Alert
          severity={banner.severity}
          onClose={() => {
            setBanner(null);
            setLastRunLog(null);
          }}
          action={
            lastRunLog?.debug_log ? (
              <Button color="inherit" size="small" onClick={() => setDebugLogDialog(lastRunLog)}>
                View Debug Log
              </Button>
            ) : undefined
          }
        >
          {banner.text}
        </Alert>
      )}

      <Card>
        <Table>
          <TableHead>
            <TableRow>
              <TableCell>Task / URL</TableCell>
              <TableCell>Profile</TableCell>
              <TableCell>Assertion</TableCell>
              <TableCell>Cron</TableCell>
              <TableCell>Last Result</TableCell>
              <TableCell>Enabled</TableCell>
              <TableCell align="right">Actions</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {filteredTasks.length === 0 ? (
              <TableRow>
                <TableCell colSpan={8} align="center" sx={{ py: 4 }}>
                  <Typography color="text.secondary">
                    {tasks.length === 0
                      ? 'No check-in tasks yet. Click "Add Task" to get started.'
                      : 'No tasks match the current filter.'}
                  </Typography>
                </TableCell>
              </TableRow>
            ) : (
              filteredTasks.map((t) => (
                <TableRow key={t.id}>
                  <TableCell>
                    <Typography fontWeight={600}>
                      <Chip
                        size="small"
                        label={`#${t.id}`}
                        variant="outlined"
                        sx={{ mr: 0.75, fontFamily: 'monospace' }}
                      />
                      <Chip
                        size="small"
                        label={t.task_type === 'js' ? 'JS' : t.method}
                        color={t.task_type === 'js' ? 'secondary' : 'default'}
                        sx={{ mr: 1 }}
                      />
                      {t.name}
                      {t.debug_mode && (
                        <Chip
                          size="small"
                          label="DEBUG"
                          color="warning"
                          variant="outlined"
                          sx={{ ml: 1 }}
                        />
                      )}
                    </Typography>
                    <Typography variant="caption" color="text.secondary" sx={{ wordBreak: 'break-all' }}>
                      {t.task_type === 'js'
                        ? (t.script || '').slice(0, 80) + ((t.script || '').length > 80 ? '...' : '')
                        : t.url ? <a href={t.url} target="_blank" rel="noopener noreferrer">{t.url}</a> : ""}
                    </Typography>
                    {t.tags && t.tags.length > 0 && (
                      <Stack direction="row" spacing={0.5} flexWrap="wrap" useFlexGap sx={{ mt: 0.75 }}>
                        {t.tags.map((tag) => (
                          <Chip
                            key={tag}
                            size="small"
                            label={tag}
                            variant={selectedTags.includes(tag) ? 'filled' : 'outlined'}
                            color={selectedTags.includes(tag) ? 'primary' : 'default'}
                            onClick={() => toggleTag(tag)}
                            sx={{ height: 20, fontSize: '0.7rem' }}
                          />
                        ))}
                      </Stack>
                    )}
                  </TableCell>
                  <TableCell>{profileName(t.profile_id)}</TableCell>
                  <TableCell>
                    {assertionName(t.assertion_id) ? (
                      <Chip size="small" label={assertionName(t.assertion_id)} variant="outlined" color="info" />
                    ) : (
                      <Typography variant="caption" color="text.secondary">
                        HTTP 200-299
                      </Typography>
                    )}
                  </TableCell>
                  <TableCell>
                    <code>{t.cron_expr}</code>
                    <Typography variant="caption" color="text.secondary" display="block">
                      Next:{' '}
                      {!t.enabled
                        ? 'disabled'
                        : t.next_run_at
                          ? new Date(t.next_run_at).toLocaleString()
                          : '-'}
                    </Typography>
                  </TableCell>
                  <TableCell>
                    {t.last_status ? (
                      <Stack spacing={0.5}>
                        <Chip
                          size="small"
                          label={`${t.last_status} (${t.last_http_status || '-'})`}
                          color={t.last_status === 'success' ? 'success' : 'error'}
                        />
                        {t.last_run_at && (
                          <Typography variant="caption" color="text.secondary">
                            Last: {new Date(t.last_run_at).toLocaleString()}
                          </Typography>
                        )}
                        <Typography variant="caption" color="text.secondary">
                          {t.last_message}
                        </Typography>
                      </Stack>
                    ) : (
                      <Chip size="small" label="pending" />
                    )}
                  </TableCell>
                  <TableCell>
                    <Switch
                      checked={t.enabled}
                      disabled={togglingId === t.id}
                      onChange={(e) => handleToggleEnabled(t, e.target.checked)}
                    />
                  </TableCell>
                  <TableCell align="right">
                    <IconButton
                      color="primary"
                      title="Run now"
                      disabled={runningId === t.id}
                      onClick={() => handleRun(t, false)}
                    >
                      <PlayArrowIcon />
                    </IconButton>
                    <IconButton
                      color="warning"
                      title="Run (Debug)"
                      disabled={runningId === t.id}
                      onClick={() => handleRun(t, true)}
                    >
                      <BugReportIcon />
                    </IconButton>
                    <IconButton
                      component="a"
                      href={`/logs?task_id=${t.id}`}
                      title="View logs"
                      onClick={(e: React.MouseEvent) => {
                        if (!e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey && onViewLogs) {
                          e.preventDefault();
                          onViewLogs(t.id);
                        }
                      }}
                    >
                      <HistoryIcon />
                    </IconButton>
                    <IconButton title="Edit" onClick={() => openEdit(t)}>
                      <EditIcon />
                    </IconButton>
                    <IconButton color="error" title="Delete" onClick={() => handleDelete(t)}>
                      <DeleteIcon />
                    </IconButton>
                  </TableCell>
                </TableRow>
              ))
            )}
          </TableBody>
        </Table>
      </Card>

      <Dialog open={open} onClose={() => setOpen(false)} maxWidth="sm" fullWidth>
        <DialogTitle>{form.id ? 'Edit Check-in Task' : 'Add Check-in Task'}</DialogTitle>
        <DialogContent>
          <Stack spacing={2} sx={{ mt: 1 }}>
            <FormControl fullWidth>
              <InputLabel>Task Type</InputLabel>
              <Select
                label="Task Type"
                value={form.task_type}
                onChange={(e) =>
                  setForm({ ...form, task_type: e.target.value as 'url' | 'js' })
                }
              >
                <MenuItem value="url">URL Request (url)</MenuItem>
                <MenuItem value="js">JavaScript (js)</MenuItem>
              </Select>
            </FormControl>

            {form.task_type === 'js' ? (
              <TextField
                label="JavaScript Code *"
                placeholder={`(async () => {\n  const res = await fetch("https://example.com/api/checkin", { method: "POST" });\n  console.log("status:", res.status);\n  return res.ok ? 0 : 1;\n})()`}
                value={form.script}
                onChange={(e) => setForm({ ...form, script: e.target.value })}
                multiline
                minRows={8}
                fullWidth
                autoFocus
                InputProps={{ sx: { fontFamily: 'monospace', fontSize: '0.875rem' } }}
                helperText="Supports fetch() (with profile TLS/HTTP2 fingerprint & auto cookies), console, setTimeout, Promises, and profile env globals. Return 0 (or resolve) for success, non-zero (or reject) for failure."
              />
            ) : (
              <TextField
                label="Check-in URL *"
                placeholder="https://example.com/api/checkin"
                value={form.url}
                onChange={(e) => setForm({ ...form, url: e.target.value })}
                fullWidth
                autoFocus
              />
            )}

            <TextField
              label="Task Name (Optional)"
              placeholder="Auto-derived from URL if empty"
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
              helperText="Optional. Auto-derived from URL if left blank."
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
                  tags: Array.from(
                    new Set(newValue.map((v) => v.trim()).filter(Boolean)),
                  ),
                })
              }
              renderTags={(value, getTagProps) =>
                value.map((option, index) => (
                  <Chip size="small" label={option} {...getTagProps({ index })} key={option} />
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

            <FormControl fullWidth>
              <InputLabel>Profile *</InputLabel>
              <Select
                label="Profile *"
                value={form.profile_id}
                onChange={(e) =>
                  setForm({
                    ...form,
                    profile_id: e.target.value === '' ? '' : Number(e.target.value),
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

            {form.task_type === 'url' && <FormControl fullWidth>
              <InputLabel>Assertion</InputLabel>
              <Select
                label="Assertion"
                value={form.assertion_id}
                onChange={(e) =>
                  setForm({
                    ...form,
                    assertion_id: e.target.value === '' ? '' : Number(e.target.value),
                  })
                }
              >
                <MenuItem value="">Default (HTTP 200-299)</MenuItem>
                {assertions.map((a) => (
                  <MenuItem key={a.id} value={a.id}>
                    {a.name} ({a.status_codes || 'any'})
                  </MenuItem>
                ))}
              </Select>
            </FormControl>}

            <TextField
              label="Schedule (Cron)"
              value={form.cron_expr}
              onChange={(e) => setForm({ ...form, cron_expr: e.target.value })}
              helperText="Supports standard cron (~ 8 * * *), OpenBSD random (~ 8 * * *, 0~3~ 8 * * *), and Jenkins hash (H 8 * * *)"
              fullWidth
            />

            <Accordion variant="outlined">
              <AccordionSummary expandIcon={<ExpandMoreIcon />}>
                <Typography variant="body2" fontWeight={600}>
                  Advanced Options (Optional)
                </Typography>
              </AccordionSummary>
              <AccordionDetails>
                <Stack spacing={2}>
                  <TextField
                    label="Max Retries (-1 = unlimited until next cron, 0 = disabled)"
                    type="number"
                    value={form.max_retries}
                    onChange={(e) => setForm({ ...form, max_retries: Number(e.target.value) })}
                    fullWidth
                  />
                  {form.task_type === 'url' && <>
                    <FormControl fullWidth>
                      <InputLabel>HTTP Method</InputLabel>
                      <Select
                        label="HTTP Method"
                        value={form.method}
                        onChange={(e) => setForm({ ...form, method: e.target.value })}
                      >
                        {['GET', 'POST', 'PUT', 'PATCH', 'DELETE'].map((m) => (
                          <MenuItem key={m} value={m}>
                            {m}
                          </MenuItem>
                        ))}
                      </Select>
                    </FormControl>
                    <TextField
                      label="Custom Headers (JSON)"
                      value={form.headersText}
                      onChange={(e) => setForm({ ...form, headersText: e.target.value })}
                      multiline
                      minRows={2}
                      fullWidth
                    />
                    <TextField
                      label="Request Body"
                      value={form.body}
                      onChange={(e) => setForm({ ...form, body: e.target.value })}
                      multiline
                      minRows={2}
                      fullWidth
                    />
                  </>}
                  <FormControl fullWidth>
                    <InputLabel>Telegram Notify Policy</InputLabel>
                    <Select
                      label="Telegram Notify Policy"
                      value={form.notify_policy}
                      onChange={(e) =>
                        setForm({
                          ...form,
                          notify_policy: e.target.value as TaskForm['notify_policy'],
                        })
                      }
                    >
                      <MenuItem value="inherit">Inherit Global Setting</MenuItem>
                      <MenuItem value="on_failure">On Failure Only</MenuItem>
                      <MenuItem value="always">Always</MenuItem>
                      <MenuItem value="never">Never</MenuItem>
                    </Select>
                  </FormControl>
                  {form.task_type === 'url' && <FormControlLabel
                    control={
                      <Switch
                        checked={form.follow_redirects}
                        onChange={(e) => setForm({ ...form, follow_redirects: e.target.checked })}
                      />
                    }
                    label="Follow Redirects"
                  />}
                  <FormControlLabel
                    control={
                      <Switch
                        checked={form.enabled}
                        onChange={(e) => setForm({ ...form, enabled: e.target.checked })}
                      />
                    }
                    label="Enabled"
                  />
                  <FormControlLabel
                    control={
                      <Switch
                        checked={form.cache_cookie}
                        onChange={(e) => setForm({ ...form, cache_cookie: e.target.checked })}
                      />
                    }
                    label="Cache cookie (CloudCookie only; clears on HTTP failure)"
                  />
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
        <DialogActions>
          <Button onClick={() => setOpen(false)}>Cancel</Button>
          <Button
            variant="contained"
            onClick={handleSave}
            disabled={
              form.profile_id === '' ||
              (form.task_type === 'js' ? !form.script.trim() : !form.url.trim())
            }
          >
            Save
          </Button>
        </DialogActions>
      </Dialog>

      <Dialog open={!!debugLogDialog} onClose={() => setDebugLogDialog(null)} maxWidth="md" fullWidth>
        <DialogTitle>
          Debug Log — {debugLogDialog?.task_name} ({debugLogDialog?.status} / HTTP {debugLogDialog?.http_status || '-'})
        </DialogTitle>
        <DialogContent>
          {debugLogDialog && (
            <Stack spacing={1.5} sx={{ mt: 1 }}>
              <Typography variant="body2">
                <strong>Message:</strong> {debugLogDialog.message}
              </Typography>
              <Box
                component="pre"
                sx={{
                  p: 1.5,
                  bgcolor: 'action.hover',
                  borderRadius: 1,
                  overflow: 'auto',
                  maxHeight: 460,
                  fontSize: 12,
                  whiteSpace: 'pre-wrap',
                  wordBreak: 'break-all',
                }}
              >
                {debugLogDialog.debug_log || '(empty)'}
              </Box>
            </Stack>
          )}
        </DialogContent>
        <DialogActions>
          {debugLogDialog?.debug_log && (
            <Button onClick={() => navigator.clipboard?.writeText(debugLogDialog.debug_log || '')}>
              Copy
            </Button>
          )}
          <Button onClick={() => setDebugLogDialog(null)}>Close</Button>
        </DialogActions>
      </Dialog>

      <Snackbar
        open={toast !== null}
        autoHideDuration={3000}
        onClose={() => setToast(null)}
        anchorOrigin={{ vertical: 'bottom', horizontal: 'right' }}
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
