import { useEffect, useState } from 'react';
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
  InputAdornment,
  Stack,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  TextField,
  Tooltip,
  Typography,
} from '@mui/material';
import AddIcon from '@mui/icons-material/Add';
import EditIcon from '@mui/icons-material/Edit';
import DeleteIcon from '@mui/icons-material/Delete';
import VisibilityIcon from '@mui/icons-material/Visibility';
import VisibilityOffIcon from '@mui/icons-material/VisibilityOff';
import { api, Env } from '../api/client';
import { useDirtyFormDialog } from '../utils/dirtyDialog';

interface VarRow {
  key: string;
  value: string;
}

interface EnvForm {
  id?: number;
  name: string;
  description: string;
  rows: VarRow[];
}

const emptyEnv: EnvForm = {
  name: '',
  description: '',
  rows: [{ key: '', value: '' }],
};

export default function Envs() {
  const [envs, setEnvs] = useState<Env[]>([]);
  const { setOpen, form, setForm, openWith, dialogProps } = useDirtyFormDialog<EnvForm>(emptyEnv);
  const [showValues, setShowValues] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<Env | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState('');

  const load = async () => {
    try {
      setEnvs(await api.listEnvs());
      setError('');
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  useEffect(() => {
    load();
  }, []);

  const openCreate = () => {
    setShowValues(true);
    openWith({ name: '', description: '', rows: [{ key: '', value: '' }] });
  };

  const openEdit = (env: Env) => {
    const entries = Object.entries(env.vars || {}).sort(([a], [b]) => a.localeCompare(b));
    setShowValues(false);
    openWith({
      id: env.id,
      name: env.name,
      description: env.description,
      rows:
        entries.length > 0
          ? entries.map(([key, value]) => ({ key, value }))
          : [{ key: '', value: '' }],
    });
  };

  const handleRowChange = (index: number, field: 'key' | 'value', val: string) => {
    setForm((prev) => {
      const next = [...prev.rows];
      next[index] = { ...next[index], [field]: val };
      return { ...prev, rows: next };
    });
  };

  const handleAddRow = () => {
    setForm((prev) => ({ ...prev, rows: [...prev.rows, { key: '', value: '' }] }));
  };

  const handleRemoveRow = (index: number) => {
    setForm((prev) => {
      const next = prev.rows.filter((_, i) => i !== index);
      return { ...prev, rows: next.length > 0 ? next : [{ key: '', value: '' }] };
    });
  };

  const handleSave = async () => {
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
      };
      if (form.id) {
        await api.updateEnv(form.id, payload);
      } else {
        await api.createEnv(payload);
      }
      setOpen(false);
      await load();
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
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
    <Stack spacing={2.5}>
      <Box display="flex" justifyContent="space-between" alignItems="center" flexWrap="wrap" gap={1.5}>
        <Box>
          <Typography variant="h5" fontWeight={700}>
            Envs
          </Typography>
          <Typography variant="body2" color="text.secondary">
            Key-value variable stores (e.g. API tokens, non-cookie secrets) attached to Profiles and expanded in URL tasks via{' '}
            <code>{'${VAR}'}</code> or <code>{'${VAR:-default}'}</code>.
          </Typography>
        </Box>
        <Button variant="contained" startIcon={<AddIcon />} onClick={openCreate} sx={{ flexShrink: 0 }}>
          Add Env
        </Button>
      </Box>

      {error && <Alert severity="error">{error}</Alert>}

      <Card>
        <TableContainer>
          <Table size="small" sx={{ minWidth: 640 }}>
            <TableHead>
              <TableRow sx={{ '& th': { whiteSpace: 'nowrap' } }}>
                <TableCell>Name</TableCell>
                <TableCell>Variables</TableCell>
                <TableCell align="right">Actions</TableCell>
              </TableRow>
            </TableHead>
          <TableBody>
            {envs.length === 0 ? (
              <TableRow>
                <TableCell colSpan={3} align="center" sx={{ py: 4 }}>
                  <Typography color="text.secondary">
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
                  : 'Delete Env';
                return (
                  <TableRow key={env.id}>
                    <TableCell>
                      <Typography fontWeight={600}>{env.name}</Typography>
                      {env.description && (
                        <Typography variant="caption" color="text.secondary">
                          {env.description}
                        </Typography>
                      )}
                      <Typography variant="caption" display="block" color="text.secondary">
                        Profiles: {profileCount}
                      </Typography>
                    </TableCell>
                    <TableCell>
                      <Stack direction="row" spacing={0.5} flexWrap="wrap" useFlexGap>
                        <Chip
                          size="small"
                          label={`${keys.length} var${keys.length === 1 ? '' : 's'}`}
                          color="primary"
                          variant="outlined"
                        />
                        {keys.slice(0, 6).map((k) => (
                          <Chip
                            key={k}
                            size="small"
                            label={k}
                            sx={{ fontFamily: 'monospace' }}
                          />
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
                          <IconButton
                            color="error"
                            disabled={deleteDisabled}
                            onClick={() => setDeleteTarget(env)}
                          >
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

      <Dialog {...dialogProps} maxWidth="md" fullWidth>
        <DialogTitle>{form.id ? 'Edit Env' : 'Create Env'}</DialogTitle>
        <DialogContent>
          <Stack spacing={2} sx={{ mt: 1 }}>
            <TextField
              label="Env Name *"
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
              fullWidth
            />
            <TextField
              label="Description"
              value={form.description}
              onChange={(e) => setForm({ ...form, description: e.target.value })}
              fullWidth
            />
            <Divider />
            <Box display="flex" justifyContent="space-between" alignItems="center">
              <Box>
                <Typography variant="subtitle2" fontWeight={700}>
                  Variables (Key / Value)
                </Typography>
                <Typography variant="caption" color="text.secondary">
                  Use <code>{'${VAR}'}</code> or <code>{'${VAR:-default}'}</code> in URL, Headers, or Body of url tasks.
                </Typography>
              </Box>
              <Stack direction="row" spacing={1}>
                <Button
                  size="small"
                  startIcon={showValues ? <VisibilityOffIcon /> : <VisibilityIcon />}
                  onClick={() => setShowValues((v) => !v)}
                >
                  {showValues ? 'Hide Values' : 'Show Values'}
                </Button>
                <Button size="small" variant="outlined" startIcon={<AddIcon />} onClick={handleAddRow}>
                  Add Variable
                </Button>
              </Stack>
            </Box>
            <Stack spacing={1.25}>
              {form.rows.map((row, idx) => (
                <Stack key={idx} direction="row" spacing={1} alignItems="center">
                  <TextField
                    size="small"
                    label="Key"
                    placeholder="API_TOKEN"
                    value={row.key}
                    onChange={(e) => handleRowChange(idx, 'key', e.target.value)}
                    sx={{ flex: 1 }}
                    inputProps={{ style: { fontFamily: 'monospace' } }}
                  />
                  <TextField
                    size="small"
                    label="Value"
                    type={showValues ? 'text' : 'password'}
                    value={row.value}
                    onChange={(e) => handleRowChange(idx, 'value', e.target.value)}
                    sx={{ flex: 2 }}
                    InputProps={{
                      endAdornment: !showValues ? (
                        <InputAdornment position="end">
                          <IconButton size="small" onClick={() => setShowValues(true)}>
                            <VisibilityIcon fontSize="small" />
                          </IconButton>
                        </InputAdornment>
                      ) : undefined,
                    }}
                  />
                  <IconButton
                    size="small"
                    color="error"
                    onClick={() => handleRemoveRow(idx)}
                    title="Remove variable"
                  >
                    <DeleteIcon fontSize="small" />
                  </IconButton>
                </Stack>
              ))}
            </Stack>
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setOpen(false)}>Cancel</Button>
          <Button variant="contained" onClick={handleSave} disabled={!form.name.trim()}>
            Save
          </Button>
        </DialogActions>
      </Dialog>

      <Dialog
        open={!!deleteTarget}
        onClose={() => !deleting && setDeleteTarget(null)}
        maxWidth="xs"
        fullWidth
      >
        <DialogTitle>Delete Env</DialogTitle>
        <DialogContent>
          <Typography>
            Are you sure you want to delete env &ldquo;{deleteTarget?.name}&rdquo; (#{deleteTarget?.id})? This action cannot be undone.
          </Typography>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setDeleteTarget(null)} disabled={deleting}>
            Cancel
          </Button>
          <Button
            color="error"
            variant="contained"
            onClick={confirmDelete}
            disabled={deleting}
          >
            {deleting ? 'Deleting...' : 'Delete'}
          </Button>
        </DialogActions>
      </Dialog>
    </Stack>
  );
}
