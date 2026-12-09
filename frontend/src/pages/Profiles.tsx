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
  FormControl,
  IconButton,
  InputLabel,
  Link,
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
  useMediaQuery,
  useTheme,
} from "@mui/material";
import AddIcon from "@mui/icons-material/Add";
import EditIcon from "@mui/icons-material/Edit";
import DeleteIcon from "@mui/icons-material/Delete";
import NetworkCheckIcon from "@mui/icons-material/NetworkCheck";
import RefreshIcon from "@mui/icons-material/Refresh";
import { api, CookieSource, Env, formatSaveError, Profile, TLSProfileInfo } from "../api/client";
import { pageCache, useNavigationCache } from "../utils/pageCache";
import { loadWithSwr, readApiCache } from "../utils/apiCache";
import { useDirtyFormDialog } from "../utils/dirtyDialog";
import DirtyDialogTitle from "../components/DirtyDialogTitle";
import TextFieldWithCopy from "../components/TextFieldWithCopy";

interface ProfileForm {
  id?: number;
  name: string;
  description: string;
  tls_profile: string;
  user_agent: string;
  accept_language: string;
  cookie_source_id: number | "";
  env_id: number | "";
  proxy_url: string;
  updated_at?: string;
}

const emptyProfile: ProfileForm = {
  name: "",
  description: "",
  tls_profile: "latest",
  user_agent: "",
  accept_language: "en-US,en;q=0.9",
  cookie_source_id: "",
  env_id: "",
  proxy_url: "",
};

interface ProfilesCacheData {
  profiles: Profile[];
  sources: CookieSource[];
  envs: Env[];
  tlsProfiles: TLSProfileInfo[];
}

export default function Profiles({ onViewTasks }: { onViewTasks?: (profileId: number) => void }) {
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down("sm"));
  const { isPopState, navSeq, finishScrollRestore } = useNavigationCache();
  const [initialCached] = useState<ProfilesCacheData | undefined>(() =>
    isPopState ? pageCache.getData<ProfilesCacheData>(pageCache.getCurrentUrl()) : undefined,
  );
  const [profiles, setProfiles] = useState<Profile[]>(() => initialCached?.profiles ?? []);
  const [sources, setSources] = useState<CookieSource[]>(() => initialCached?.sources ?? []);
  const [envs, setEnvs] = useState<Env[]>(() => initialCached?.envs ?? []);
  const [tlsProfiles, setTlsProfiles] = useState<TLSProfileInfo[]>(() => initialCached?.tlsProfiles ?? []);
  const hasLoadedRef = useRef(Boolean(initialCached));
  const { setOpen, form, setForm, openWith, isDirty, dialogProps } = useDirtyFormDialog<ProfileForm>(emptyProfile);
  const [deleteTarget, setDeleteTarget] = useState<Profile | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [testingProxyId, setTestingProxyId] = useState<number | null>(null);
  const [proxyTestResults, setProxyTestResults] = useState<Record<number, { ok: boolean; message: string }>>({});
  const [error, setError] = useState("");
  const [saveError, setSaveError] = useState("");

  const load = async (options?: { signal?: AbortSignal; skipCache?: boolean }) => {
    await loadWithSwr<[Profile[], CookieSource[], Env[], TLSProfileInfo[]]>({
      signal: options?.signal,
      skipCache: options?.skipCache,
      readCache: async () => {
        const results = await Promise.all([
          readApiCache<Profile[]>("/api/v1/profiles"),
          readApiCache<CookieSource[]>("/api/v1/cookies"),
          readApiCache<Env[]>("/api/v1/envs"),
          readApiCache<TLSProfileInfo[]>("/api/v1/tls-profiles"),
        ]);
        if (results.every((item) => item !== undefined)) {
          return results as [Profile[], CookieSource[], Env[], TLSProfileInfo[]];
        }
        return undefined;
      },
      fetchFresh: (signal) =>
        Promise.all([
          api.listProfiles(signal),
          api.listCookieSources(signal),
          api.listEnvs(signal),
          api.listTLSProfiles(signal),
        ]),
      applyData: ([p, cs, envList, tls]) => {
        setProfiles(p);
        setSources(cs);
        setEnvs(envList);
        setTlsProfiles(tls);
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
      const cached = pageCache.getData<ProfilesCacheData>(url);
      if (cached) {
        setProfiles(cached.profiles);
        setSources(cached.sources);
        setEnvs(cached.envs);
        setTlsProfiles(cached.tlsProfiles);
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
    pageCache.setData<ProfilesCacheData>(pageCache.getCurrentUrl(), {
      profiles,
      sources,
      envs,
      tlsProfiles,
    });
  }, [profiles, sources, envs, tlsProfiles]);

  const handleSave = async () => {
    setSaveError("");
    try {
      const payload: Partial<Profile> = {
        name: form.name.trim(),
        description: form.description,
        tls_profile: form.tls_profile,
        user_agent: form.user_agent.trim(),
        accept_language: form.accept_language.trim() || "en-US,en;q=0.9",
        cookie_source_id: form.cookie_source_id === "" ? null : Number(form.cookie_source_id),
        env_id: form.env_id === "" ? null : Number(form.env_id),
        proxy_url: form.proxy_url.trim(),
        ...(form.id ? { updated_at: form.updated_at } : {}),
      };
      if (form.id) {
        await api.updateProfile(form.id, payload);
      } else {
        await api.createProfile(payload);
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
      await api.deleteProfile(deleteTarget.id);
      setDeleteTarget(null);
      await load();
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
      setDeleteTarget(null);
    } finally {
      setDeleting(false);
    }
  };

  const sourceName = (id: number | null) => (id ? sources.find((s) => s.id === id)?.name || `#${id}` : "None");

  const envName = (id: number | null) => (id ? envs.find((e) => e.id === id)?.name || `#${id}` : "None");

  const handleTestProxy = async (p: Profile) => {
    setTestingProxyId(p.id);
    setProxyTestResults((prev) => {
      const next = { ...prev };
      delete next[p.id];
      return next;
    });
    try {
      const res = await api.testProfileProxy(p.id);
      const parts = [
        res.ip ? `Exit IP: ${res.ip}${res.location ? ` (${res.location})` : ""}` : "Connected",
        `${res.latency_ms} ms`,
        `HTTP ${res.status_code}`,
      ];
      setProxyTestResults((prev) => ({
        ...prev,
        [p.id]: { ok: true, message: parts.join(" · ") },
      }));
    } catch (e: unknown) {
      setProxyTestResults((prev) => ({
        ...prev,
        [p.id]: { ok: false, message: e instanceof Error ? e.message : String(e) },
      }));
    } finally {
      setTestingProxyId(null);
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
            Profiles
          </Typography>
          <Typography
            variant="body2"
            sx={{
              color: "text.secondary",
            }}
          >
            Manage multiple identities with distinct fingerprints, proxies, and cookies.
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
              openWith(emptyProfile);
            }}
          >
            Add Profile
          </Button>
        </Stack>
      </Box>

      {error && (
        <Alert severity="error" onClose={() => setError("")}>
          {error}
        </Alert>
      )}

      <Card>
        <TableContainer>
          <Table sx={{ minWidth: 900, tableLayout: "fixed" }}>
            <TableHead>
              <TableRow sx={{ "& th": { whiteSpace: "nowrap" } }}>
                <TableCell sx={{ width: "16%" }}>Name / Description</TableCell>
                <TableCell sx={{ width: "24%" }}>TLS / HTTP2 Fingerprint</TableCell>
                <TableCell sx={{ width: "16%" }}>Cookie Source / Env</TableCell>
                <TableCell>Language / Proxy</TableCell>
                <TableCell align="right" sx={{ width: 240 }}>
                  Actions
                </TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {profiles.map((p) => {
                const taskCount = p.task_count ?? 0;
                const deleteDisabled = profiles.length <= 1 || taskCount > 0;
                const deleteTooltip =
                  profiles.length <= 1
                    ? "Cannot delete the last remaining profile"
                    : taskCount > 0
                      ? `Cannot delete: ${taskCount} task(s) using this profile`
                      : "Delete profile";
                return (
                  <TableRow key={p.id}>
                    <TableCell>
                      <Typography
                        sx={{
                          fontWeight: 600,
                        }}
                      >
                        {p.name}
                      </Typography>
                      {p.description && (
                        <Typography
                          variant="caption"
                          sx={{
                            display: "block",
                            color: "text.secondary",
                          }}
                        >
                          {p.description}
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
                          <Tooltip title="View tasks using this profile">
                            <Link
                              href={`/tasks?profile=${p.id}`}
                              underline="hover"
                              onClick={(e) => {
                                e.preventDefault();
                                onViewTasks?.(p.id);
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
                      <Chip size="small" label={p.tls_profile} color="primary" variant="outlined" />
                      <Typography
                        variant="caption"
                        sx={{
                          display: "block",
                          color: "text.secondary",
                          mt: 0.5,
                        }}
                      >
                        {p.user_agent ? p.user_agent : "Auto Win11 x86_64 Chrome UA"}
                      </Typography>
                    </TableCell>
                    <TableCell>
                      <Typography variant="body2">{sourceName(p.cookie_source_id)}</Typography>
                      <Typography
                        variant="caption"
                        sx={{
                          color: "text.secondary",
                        }}
                      >
                        Env: {envName(p.env_id)}
                      </Typography>
                    </TableCell>
                    <TableCell>
                      <Typography variant="body2">{p.accept_language}</Typography>
                      <Typography
                        variant="caption"
                        sx={{
                          display: "block",
                          color: "text.secondary",
                          overflowWrap: "anywhere",
                        }}
                      >
                        Proxy: {p.proxy_url || "None"}
                      </Typography>
                      {proxyTestResults[p.id] && (
                        <Alert
                          severity={proxyTestResults[p.id].ok ? "success" : "error"}
                          onClose={() =>
                            setProxyTestResults((prev) => {
                              const next = { ...prev };
                              delete next[p.id];
                              return next;
                            })
                          }
                          sx={{
                            mt: 0.75,
                            py: 0,
                            px: 1,
                            fontSize: "0.75rem",
                            "& .MuiAlert-icon": { py: 0.5, mr: 0.75, fontSize: "1rem" },
                            "& .MuiAlert-message": {
                              py: 0.5,
                              minWidth: 0,
                              overflowWrap: "anywhere",
                              wordBreak: "break-word",
                            },
                            "& .MuiAlert-action": { pt: 0, pl: 0.5 },
                          }}
                        >
                          {proxyTestResults[p.id].message}
                        </Alert>
                      )}
                    </TableCell>
                    <TableCell align="right">
                      <Stack direction="row" spacing={0.5} sx={{ justifyContent: "flex-end", alignItems: "center" }}>
                        {p.proxy_url?.trim() && (
                          <Button
                            size="small"
                            variant="outlined"
                            startIcon={<NetworkCheckIcon />}
                            onClick={() => handleTestProxy(p)}
                            disabled={testingProxyId !== null}
                            sx={{ whiteSpace: "nowrap", mr: 0.5 }}
                          >
                            {testingProxyId === p.id ? "Testing..." : "Test Proxy"}
                          </Button>
                        )}
                        <IconButton
                          onClick={() => {
                            setSaveError("");
                            openWith({
                              id: p.id,
                              name: p.name,
                              description: p.description,
                              tls_profile:
                                tlsProfiles.length > 0 && !tlsProfiles.some((tp) => tp.id === p.tls_profile)
                                  ? tlsProfiles[0].id
                                  : p.tls_profile,
                              user_agent: p.user_agent,
                              accept_language: p.accept_language,
                              cookie_source_id: p.cookie_source_id ?? "",
                              env_id: p.env_id ?? "",
                              proxy_url: p.proxy_url,
                              updated_at: p.updated_at,
                            });
                          }}
                        >
                          <EditIcon />
                        </IconButton>
                        <Tooltip title={deleteTooltip}>
                          <span>
                            <IconButton color="error" disabled={deleteDisabled} onClick={() => setDeleteTarget(p)}>
                              <DeleteIcon />
                            </IconButton>
                          </span>
                        </Tooltip>
                      </Stack>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </TableContainer>
      </Card>

      <Dialog {...dialogProps} maxWidth="sm" fullWidth fullScreen={isMobile}>
        <DirtyDialogTitle isDirty={isDirty}>{form.id ? "Edit Profile" : "Create Profile"}</DirtyDialogTitle>
        <DialogContent>
          <Stack spacing={1} sx={{ mt: 1 }}>
            <TextFieldWithCopy
              label="Profile Name *"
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
            <FormControl fullWidth>
              <InputLabel>TLS / HTTP2 Fingerprint</InputLabel>
              <Select
                label="TLS / HTTP2 Fingerprint"
                value={
                  tlsProfiles.some((tp) => tp.id === form.tls_profile)
                    ? form.tls_profile
                    : (tlsProfiles[0]?.id ?? "")
                }
                onChange={(e) => setForm({ ...form, tls_profile: e.target.value })}
              >
                {tlsProfiles.map((tp) => (
                  <MenuItem key={tp.id} value={tp.id}>
                    {tp.label}
                  </MenuItem>
                ))}
              </Select>
            </FormControl>
            <FormControl fullWidth>
              <InputLabel>Cookie Source</InputLabel>
              <Select
                label="Cookie Source"
                value={form.cookie_source_id}
                onChange={(e) =>
                  setForm({
                    ...form,
                    cookie_source_id: String(e.target.value) === "" ? "" : Number(e.target.value),
                  })
                }
              >
                <MenuItem value="">None</MenuItem>
                {sources.map((s) => (
                  <MenuItem key={s.id} value={s.id}>
                    {s.name} ({s.type})
                  </MenuItem>
                ))}
              </Select>
            </FormControl>
            <FormControl fullWidth>
              <InputLabel>Env</InputLabel>
              <Select
                label="Env"
                value={form.env_id}
                onChange={(e) =>
                  setForm({
                    ...form,
                    env_id: String(e.target.value) === "" ? "" : Number(e.target.value),
                  })
                }
              >
                <MenuItem value="">None</MenuItem>
                {envs.map((env) => (
                  <MenuItem key={env.id} value={env.id}>
                    {env.name} ({Object.keys(env.vars || {}).length} vars)
                  </MenuItem>
                ))}
              </Select>
            </FormControl>
            <TextFieldWithCopy
              label="Custom User-Agent (optional)"
              placeholder="Leave empty to auto-match Windows 11 x86_64 Chrome"
              value={form.user_agent}
              onChange={(e) => setForm({ ...form, user_agent: e.target.value })}
              fullWidth
            />
            <TextFieldWithCopy
              label="Accept-Language"
              value={form.accept_language}
              onChange={(e) => setForm({ ...form, accept_language: e.target.value })}
              fullWidth
            />
            <TextFieldWithCopy
              label="Proxy URL (optional)"
              placeholder="http://127.0.0.1:7890 or socks5://127.0.0.1:1080"
              value={form.proxy_url}
              onChange={(e) => setForm({ ...form, proxy_url: e.target.value })}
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
        <DialogTitle>Delete Profile</DialogTitle>
        <DialogContent>
          <Typography>
            Are you sure you want to delete profile &ldquo;{deleteTarget?.name}&rdquo; (#{deleteTarget?.id})? This
            action cannot be undone.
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
