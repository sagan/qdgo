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
  Divider,
  FormControl,
  FormControlLabel,
  IconButton,
  InputLabel,
  MenuItem,
  Select,
  Stack,
  Switch,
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
import SyncIcon from "@mui/icons-material/Sync";
import StorageIcon from "@mui/icons-material/Storage";
import { api, CloudCookieSlotSummary, CookieSource, CookieStoreEntry } from "../api/client";
import { useDirtyFormDialog } from "../utils/dirtyDialog";
import TextFieldWithCopy from "../components/TextFieldWithCopy";

interface CSForm {
  id?: number;
  name: string;
  type: "cloudcookie" | "cookie_store" | "none";
  server_url: string;
  e2e_key: string;
  slot: number;
}

const emptyCS: CSForm = {
  name: "",
  type: "cloudcookie",
  server_url: "https://cloudcookie.sagan.me",
  e2e_key: "",
  slot: 0,
};

export default function CookieSources() {
  const [sources, setSources] = useState<CookieSource[]>([]);
  const { setOpen, form, setForm, openWith, dialogProps } = useDirtyFormDialog<CSForm>(emptyCS);
  const [deleteTarget, setDeleteTarget] = useState<CookieSource | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState("");
  const [testResult, setTestResult] = useState<{
    name: string;
    client_id?: string;
    slots?: CloudCookieSlotSummary[];
  } | null>(null);

  // Cookie Store manager dialog state
  const [storeSource, setStoreSource] = useState<CookieSource | null>(null);
  const [entries, setEntries] = useState<CookieStoreEntry[]>([]);
  const [newDomain, setNewDomain] = useState("");
  const [newPath, setNewPath] = useState("/");
  const [newName, setNewName] = useState("");
  const [newValue, setNewValue] = useState("");
  const [newSecure, setNewSecure] = useState(true);
  const [importTarget, setImportTarget] = useState("");
  const [importHeader, setImportHeader] = useState("");

  const load = async () => {
    try {
      setSources(await api.listCookieSources());
      setError("");
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  useEffect(() => {
    load();
  }, []);

  const loadEntries = async (sourceId: number) => {
    try {
      setEntries(await api.listCookieStoreEntries(sourceId));
      setError("");
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const openStoreManager = async (cs: CookieSource) => {
    setStoreSource(cs);
    await loadEntries(cs.id);
  };

  const handleSave = async () => {
    try {
      const payload: Partial<CookieSource> = {
        name: form.name.trim(),
        type: form.type,
        server_url: form.server_url.trim(),
        e2e_key: form.e2e_key.trim(),
        slot: Number(form.slot) || 0,
      };
      if (form.id) {
        await api.updateCookieSource(form.id, payload);
      } else {
        await api.createCookieSource(payload);
      }
      setOpen(false);
      await load();
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const handleTest = async (cs: CookieSource) => {
    setError("");
    setTestResult(null);
    try {
      const res = await api.testCookieSource(cs.id);
      setTestResult({ name: cs.name, client_id: res.client_id, slots: res.slots });
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const handleAddEntry = async () => {
    if (!storeSource) return;
    try {
      await api.upsertCookieStoreEntry(storeSource.id, {
        domain: newDomain.trim(),
        path: newPath.trim() || "/",
        name: newName.trim(),
        value: newValue,
        secure: newSecure,
      });
      setNewName("");
      setNewValue("");
      await loadEntries(storeSource.id);
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const handleBulkImport = async () => {
    if (!storeSource) return;
    try {
      await api.importCookieStoreHeader(storeSource.id, {
        target: importTarget.trim(),
        cookie_header: importHeader.trim(),
      });
      setImportHeader("");
      await loadEntries(storeSource.id);
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <Stack spacing={2.5}>
      <Box display="flex" justifyContent="space-between" alignItems="center" flexWrap="wrap" gap={1.5}>
        <Box>
          <Typography variant="h5" fontWeight={700}>
            Cookies
          </Typography>
          <Typography variant="body2" color="text.secondary">
            Use CloudCookie for zero-knowledge browser sync, or a built-in domain-scoped Cookie Store.
          </Typography>
        </Box>
        <Button variant="contained" startIcon={<AddIcon />} onClick={() => openWith(emptyCS)} sx={{ flexShrink: 0 }}>
          Add Cookie Source
        </Button>
      </Box>

      {error && <Alert severity="error">{error}</Alert>}
      {testResult && (
        <Alert severity="success" onClose={() => setTestResult(null)}>
          <Typography fontWeight={600}>
            Connected to {testResult.name} (client_id: {testResult.client_id?.slice(0, 16)}...)
          </Typography>
          {testResult.slots && testResult.slots.length > 0 ? (
            <Typography variant="body2">
              Active slots: {testResult.slots.map((s) => `#${s.slot} (${s.name})`).join(", ")}
            </Typography>
          ) : (
            <Typography variant="body2">Connected, no active slots found yet.</Typography>
          )}
        </Alert>
      )}

      <Card>
        <TableContainer>
          <Table size="small" sx={{ minWidth: 720 }}>
            <TableHead>
              <TableRow sx={{ "& th": { whiteSpace: "nowrap" } }}>
                <TableCell>Name</TableCell>
                <TableCell>Type</TableCell>
                <TableCell>Endpoint / Details</TableCell>
                <TableCell>Slot</TableCell>
                <TableCell align="right">Actions</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {sources.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={5} align="center" sx={{ py: 4 }}>
                    <Typography color="text.secondary">
                      No cookie sources configured yet. Add a CloudCookie or Built-in Cookie Store.
                    </Typography>
                  </TableCell>
                </TableRow>
              ) : (
                sources.map((cs) => {
                  const profileCount = cs.profile_count ?? 0;
                  const deleteDisabled = profileCount > 0;
                  const deleteTooltip = deleteDisabled
                    ? `Cannot delete: ${profileCount} profile(s) using this cookie source`
                    : "Delete cookie source";
                  return (
                    <TableRow key={cs.id}>
                      <TableCell>
                        <Typography fontWeight={600}>{cs.name}</Typography>
                        <Typography variant="caption" display="block" color="text.secondary">
                          Profiles: {profileCount}
                        </Typography>
                      </TableCell>
                      <TableCell>
                        <Chip
                          size="small"
                          label={cs.type === "cookie_store" ? "Cookie Store" : cs.type}
                          color="secondary"
                          variant="outlined"
                        />
                      </TableCell>
                      <TableCell>
                        {cs.type === "cloudcookie" ? (
                          <>
                            <Typography variant="body2">{cs.server_url}</Typography>
                            {cs.client_id && (
                              <Typography
                                variant="caption"
                                display="block"
                                color="text.secondary"
                                sx={{ fontFamily: "monospace", wordBreak: "break-all" }}
                              >
                                client_id: {cs.client_id}
                              </Typography>
                            )}
                          </>
                        ) : cs.type === "cookie_store" ? (
                          "Domain-scoped SQLite Cookie Store"
                        ) : (
                          "No cookies"
                        )}
                      </TableCell>
                      <TableCell>
                        {cs.type === "cloudcookie" ? (cs.slot === 0 ? "Auto" : `#${cs.slot}`) : "-"}
                      </TableCell>
                      <TableCell align="right">
                        {cs.type === "cloudcookie" && (
                          <IconButton color="primary" title="Test & List Slots" onClick={() => handleTest(cs)}>
                            <SyncIcon />
                          </IconButton>
                        )}
                        {cs.type === "cookie_store" && (
                          <Button
                            size="small"
                            variant="outlined"
                            startIcon={<StorageIcon />}
                            onClick={() => openStoreManager(cs)}
                            sx={{ mr: 1 }}
                          >
                            Manage Cookies
                          </Button>
                        )}
                        <IconButton
                          onClick={() =>
                            openWith({
                              id: cs.id,
                              name: cs.name,
                              type: cs.type,
                              server_url: cs.server_url,
                              e2e_key: cs.e2e_key,
                              slot: cs.slot,
                            })
                          }
                        >
                          <EditIcon />
                        </IconButton>
                        <Tooltip title={deleteTooltip}>
                          <span>
                            <IconButton color="error" disabled={deleteDisabled} onClick={() => setDeleteTarget(cs)}>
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

      {/* Add / Edit Cookie Source */}
      <Dialog {...dialogProps} maxWidth="sm" fullWidth>
        <DialogTitle>{form.id ? "Edit Cookie Source" : "Add Cookie Source"}</DialogTitle>
        <DialogContent>
          <Stack spacing={2} sx={{ mt: 1 }}>
            <TextFieldWithCopy
              label="Name *"
              placeholder="My Chrome CloudCookie"
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
              fullWidth
            />
            <FormControl fullWidth>
              <InputLabel>Type</InputLabel>
              <Select
                label="Type"
                value={form.type}
                onChange={(e) => setForm({ ...form, type: e.target.value as CSForm["type"] })}
              >
                <MenuItem value="cloudcookie">CloudCookie (Recommended)</MenuItem>
                <MenuItem value="cookie_store">Built-in Cookie Store</MenuItem>
                <MenuItem value="none">None</MenuItem>
              </Select>
            </FormControl>

            {form.type === "cloudcookie" && (
              <>
                <TextFieldWithCopy
                  label="CloudCookie Server URL *"
                  placeholder="https://cloudcookie.sagan.me"
                  value={form.server_url}
                  onChange={(e) => setForm({ ...form, server_url: e.target.value })}
                  fullWidth
                />
                <TextFieldWithCopy
                  label="E2E Root Key (64-char hex) *"
                  value={form.e2e_key}
                  onChange={(e) => setForm({ ...form, e2e_key: e.target.value })}
                  fullWidth
                />
                <TextFieldWithCopy
                  label="Slot ID (0 = auto-select latest active slot)"
                  type="number"
                  value={form.slot}
                  onChange={(e) => setForm({ ...form, slot: Number(e.target.value) })}
                  fullWidth
                />
              </>
            )}
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setOpen(false)}>Cancel</Button>
          <Button variant="contained" onClick={handleSave} disabled={!form.name.trim()}>
            Save
          </Button>
        </DialogActions>
      </Dialog>

      {/* Built-in Cookie Store Manager */}
      <Dialog open={!!storeSource} onClose={() => setStoreSource(null)} maxWidth="md" fullWidth>
        <DialogTitle>Cookie Store: {storeSource?.name}</DialogTitle>
        <DialogContent>
          <Stack spacing={2.5} sx={{ mt: 1 }}>
            <Typography variant="subtitle2" fontWeight={700}>
              Add Cookie (Domain or URL scoped)
            </Typography>
            <Box
              display="grid"
              gridTemplateColumns={{ xs: "1fr", sm: "2fr 1fr 1.5fr 2fr auto" }}
              gap={1.5}
              alignItems="center"
            >
              <TextFieldWithCopy
                size="small"
                label="Domain or URL *"
                placeholder=".example.com or https://example.com"
                value={newDomain}
                onChange={(e) => setNewDomain(e.target.value)}
              />
              <TextFieldWithCopy
                size="small"
                label="Path"
                value={newPath}
                onChange={(e) => setNewPath(e.target.value)}
              />
              <TextFieldWithCopy
                size="small"
                label="Name *"
                value={newName}
                onChange={(e) => setNewName(e.target.value)}
              />
              <TextFieldWithCopy
                size="small"
                label="Value"
                value={newValue}
                onChange={(e) => setNewValue(e.target.value)}
              />
              <Button
                variant="contained"
                size="small"
                disabled={!newDomain.trim() || !newName.trim()}
                onClick={handleAddEntry}
              >
                Add
              </Button>
            </Box>
            <FormControlLabel
              control={<Switch size="small" checked={newSecure} onChange={(e) => setNewSecure(e.target.checked)} />}
              label="Secure (HTTPS only)"
            />

            <Divider />

            <Typography variant="subtitle2" fontWeight={700}>
              Bulk Import from Cookie Header
            </Typography>
            <Box
              display="grid"
              gridTemplateColumns={{ xs: "1fr", sm: "1.5fr 2.5fr auto" }}
              gap={1.5}
              alignItems="center"
            >
              <TextFieldWithCopy
                size="small"
                label="Target URL or Domain *"
                placeholder="https://example.com"
                value={importTarget}
                onChange={(e) => setImportTarget(e.target.value)}
              />
              <TextFieldWithCopy
                size="small"
                label="Cookie Header (k1=v1; k2=v2)"
                value={importHeader}
                onChange={(e) => setImportHeader(e.target.value)}
              />
              <Button
                variant="outlined"
                size="small"
                disabled={!importTarget.trim() || !importHeader.trim()}
                onClick={handleBulkImport}
              >
                Import
              </Button>
            </Box>

            <Divider />

            <TableContainer>
              <Table size="small" sx={{ minWidth: 560 }}>
                <TableHead>
                  <TableRow sx={{ "& th": { whiteSpace: "nowrap" } }}>
                    <TableCell>Domain</TableCell>
                    <TableCell>Path</TableCell>
                    <TableCell>Name</TableCell>
                    <TableCell>Value</TableCell>
                    <TableCell>Secure</TableCell>
                    <TableCell align="right">Delete</TableCell>
                  </TableRow>
                </TableHead>
                <TableBody>
                  {entries.length === 0 ? (
                    <TableRow>
                      <TableCell colSpan={6} align="center">
                        <Typography variant="body2" color="text.secondary">
                          No cookies in this store yet.
                        </Typography>
                      </TableCell>
                    </TableRow>
                  ) : (
                    entries.map((e) => (
                      <TableRow key={e.id}>
                        <TableCell>
                          <code>{e.domain}</code>
                        </TableCell>
                        <TableCell>
                          <code>{e.path}</code>
                        </TableCell>
                        <TableCell>
                          <strong>{e.name}</strong>
                        </TableCell>
                        <TableCell
                          sx={{ maxWidth: 220, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}
                        >
                          {e.value}
                        </TableCell>
                        <TableCell>{e.secure ? "Yes" : "No"}</TableCell>
                        <TableCell align="right">
                          <IconButton
                            size="small"
                            color="error"
                            onClick={async () => {
                              if (!storeSource) return;
                              await api.deleteCookieStoreEntry(storeSource.id, e.id);
                              await loadEntries(storeSource.id);
                            }}
                          >
                            <DeleteIcon fontSize="small" />
                          </IconButton>
                        </TableCell>
                      </TableRow>
                    ))
                  )}
                </TableBody>
              </Table>
            </TableContainer>
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setStoreSource(null)}>Close</Button>
        </DialogActions>
      </Dialog>

      <Dialog open={!!deleteTarget} onClose={() => !deleting && setDeleteTarget(null)} maxWidth="xs" fullWidth>
        <DialogTitle>Delete Cookie Source</DialogTitle>
        <DialogContent>
          <Typography>
            Are you sure you want to delete cookie source &ldquo;{deleteTarget?.name}&rdquo; (#{deleteTarget?.id})? This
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
                await api.deleteCookieSource(deleteTarget.id);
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
