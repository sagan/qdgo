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
  IconButton,
  Stack,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableRow,
  TextField,
  Typography,
} from '@mui/material';
import AddIcon from '@mui/icons-material/Add';
import EditIcon from '@mui/icons-material/Edit';
import DeleteIcon from '@mui/icons-material/Delete';
import { api, Assertion } from '../api/client';

interface AssertionForm {
  id?: number;
  name: string;
  description: string;
  status_codes: string;
  body_regex: string;
  body_not_regex: string;
  header_regex: string;
}

const emptyAssertion: AssertionForm = {
  name: '',
  description: '',
  status_codes: '200-299',
  body_regex: '',
  body_not_regex: '',
  header_regex: '',
};

export default function Assertions() {
  const [assertions, setAssertions] = useState<Assertion[]>([]);
  const [open, setOpen] = useState(false);
  const [form, setForm] = useState<AssertionForm>(emptyAssertion);
  const [error, setError] = useState('');

  const load = async () => {
    try {
      setAssertions(await api.listAssertions());
      setError('');
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  useEffect(() => {
    load();
  }, []);

  const handleSave = async () => {
    try {
      const payload: Partial<Assertion> = {
        name: form.name.trim(),
        description: form.description,
        status_codes: form.status_codes.trim(),
        body_regex: form.body_regex,
        body_not_regex: form.body_not_regex,
        header_regex: form.header_regex,
      };
      if (form.id) {
        await api.updateAssertion(form.id, payload);
      } else {
        await api.createAssertion(payload);
      }
      setOpen(false);
      await load();
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <Stack spacing={2.5}>
      <Box display="flex" justifyContent="space-between" alignItems="center">
        <Box>
          <Typography variant="h5" fontWeight={700}>
            Assertions
          </Typography>
          <Typography variant="body2" color="text.secondary">
            Reusable HTTP status &amp; response regex rules to verify whether check-in requests actually succeeded.
          </Typography>
        </Box>
        <Button
          variant="contained"
          startIcon={<AddIcon />}
          onClick={() => {
            setForm(emptyAssertion);
            setOpen(true);
          }}
        >
          Add Assertion
        </Button>
      </Box>

      {error && <Alert severity="error">{error}</Alert>}

      <Card>
        <Table size="small">
          <TableHead>
            <TableRow>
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
                  <Typography color="text.secondary">
                    No reusable assertions yet. Create one to share assertion rules across tasks.
                  </Typography>
                </TableCell>
              </TableRow>
            ) : (
              assertions.map((a) => (
                <TableRow key={a.id}>
                  <TableCell>
                    <Typography fontWeight={600}>{a.name}</Typography>
                    {a.description && (
                      <Typography variant="caption" color="text.secondary">
                        {a.description}
                      </Typography>
                    )}
                  </TableCell>
                  <TableCell>
                    {a.status_codes ? (
                      <Chip size="small" label={a.status_codes} color="primary" variant="outlined" />
                    ) : (
                      '-'
                    )}
                  </TableCell>
                  <TableCell>
                    <code>{a.body_regex || '-'}</code>
                  </TableCell>
                  <TableCell>
                    <code>{a.body_not_regex || '-'}</code>
                  </TableCell>
                  <TableCell>
                    <code>{a.header_regex || '-'}</code>
                  </TableCell>
                  <TableCell align="right">
                    <IconButton
                      onClick={() => {
                        setForm({
                          id: a.id,
                          name: a.name,
                          description: a.description,
                          status_codes: a.status_codes,
                          body_regex: a.body_regex,
                          body_not_regex: a.body_not_regex,
                          header_regex: a.header_regex,
                        });
                        setOpen(true);
                      }}
                    >
                      <EditIcon />
                    </IconButton>
                    <IconButton
                      color="error"
                      onClick={async () => {
                        await api.deleteAssertion(a.id);
                        await load();
                      }}
                    >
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
        <DialogTitle>{form.id ? 'Edit Assertion' : 'Create Assertion'}</DialogTitle>
        <DialogContent>
          <Stack spacing={2} sx={{ mt: 1 }}>
            <TextField
              label="Assertion Name *"
              placeholder="e.g. JSON ok:true"
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
              fullWidth
              autoFocus
            />
            <TextField
              label="Description"
              value={form.description}
              onChange={(e) => setForm({ ...form, description: e.target.value })}
              fullWidth
            />
            <TextField
              label="Expected HTTP Status Codes"
              placeholder="200-299 or 200,201,302 (empty = ignore)"
              value={form.status_codes}
              onChange={(e) => setForm({ ...form, status_codes: e.target.value })}
              fullWidth
            />
            <TextField
              label="Body Must Match (Go Regex)"
              placeholder={`e.g. "code"\\s*:\\s*0|签到成功`}
              value={form.body_regex}
              onChange={(e) => setForm({ ...form, body_regex: e.target.value })}
              fullWidth
            />
            <TextField
              label="Body Must NOT Match (Go Regex)"
              placeholder="e.g. login required|unauthorized|已过期"
              value={form.body_not_regex}
              onChange={(e) => setForm({ ...form, body_not_regex: e.target.value })}
              fullWidth
            />
            <TextField
              label="Response Header Match (Go Regex)"
              placeholder="e.g. Location: /dashboard"
              value={form.header_regex}
              onChange={(e) => setForm({ ...form, header_regex: e.target.value })}
              fullWidth
            />
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setOpen(false)}>Cancel</Button>
          <Button variant="contained" onClick={handleSave} disabled={!form.name.trim()}>
            Save
          </Button>
        </DialogActions>
      </Dialog>
    </Stack>
  );
}
