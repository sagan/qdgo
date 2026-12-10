import { useEffect, useMemo, useState } from "react";
import {
  Alert,
  Box,
  Button,
  Chip,
  CircularProgress,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  InputAdornment,
  Link,
  Stack,
  Tab,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  Tabs,
  TextField,
  Typography,
  useMediaQuery,
  useTheme,
} from "@mui/material";
import UploadFileIcon from "@mui/icons-material/UploadFile";
import SearchIcon from "@mui/icons-material/Search";
import OpenInNewIcon from "@mui/icons-material/OpenInNew";
import { api, QDImportResult, QDRepoItem } from "../api/client";

const DEFAULT_QD_REPO_URL = "https://github.com/qd-today/templates";

interface ImportQDModalProps {
  open: boolean;
  onClose: () => void;
  onImported: (result: QDImportResult) => void;
}

type ImportTab = "file" | "paste" | "url" | "repo";

function parseRepoDateMs(raw?: string): number | null {
  const s = (raw ?? "").trim();
  if (!s) return null;
  const compact = s.match(/^(\d{4})(\d{2})(\d{2})(?:(\d{2})(\d{2})(\d{2}))?$/);
  if (compact) {
    return Date.UTC(
      Number(compact[1]),
      Number(compact[2]) - 1,
      Number(compact[3]),
      Number(compact[4] ?? 0),
      Number(compact[5] ?? 0),
      Number(compact[6] ?? 0),
    );
  }
  const isoLike = s.match(
    /^(\d{4})[-/](\d{1,2})[-/](\d{1,2})(?:[T ](\d{1,2}):(\d{1,2})(?::(\d{1,2}))?)?$/,
  );
  if (isoLike) {
    return Date.UTC(
      Number(isoLike[1]),
      Number(isoLike[2]) - 1,
      Number(isoLike[3]),
      Number(isoLike[4] ?? 0),
      Number(isoLike[5] ?? 0),
      Number(isoLike[6] ?? 0),
    );
  }
  const ms = Date.parse(s);
  return Number.isNaN(ms) ? null : ms;
}

function getRepoItemUpdatedAtMs(item: QDRepoItem): number | null {
  return parseRepoDateMs(item.date) ?? parseRepoDateMs(item.version);
}

export default function ImportQDModal({ open, onClose, onImported }: ImportQDModalProps) {
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down("sm"));
  const [tab, setTab] = useState<ImportTab>("file");
  const [name, setName] = useState("");
  const [fileName, setFileName] = useState("");
  const [fileContent, setFileContent] = useState("");
  const [pasteContent, setPasteContent] = useState("");
  const [harUrl, setHarUrl] = useState("");

  const [repoUrl, setRepoUrl] = useState(DEFAULT_QD_REPO_URL);
  const [repoItems, setRepoItems] = useState<QDRepoItem[]>([]);
  const [repoVersion, setRepoVersion] = useState("");
  const [repoLoadedFor, setRepoLoadedFor] = useState("");
  const [repoLoading, setRepoLoading] = useState(false);
  const [repoSearch, setRepoSearch] = useState("");
  const [importingKey, setImportingKey] = useState("");

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  const loadRepo = async (targetUrl: string) => {
    setRepoLoading(true);
    setError("");
    try {
      const res = await api.listQDRepo(targetUrl.trim() || DEFAULT_QD_REPO_URL);
      setRepoItems(res.items || []);
      setRepoVersion(res.version || "");
      setRepoLoadedFor(targetUrl.trim() || DEFAULT_QD_REPO_URL);
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setRepoLoading(false);
    }
  };

  useEffect(() => {
    if (open && tab === "repo" && repoLoadedFor === "" && !repoLoading) {
      loadRepo(repoUrl);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, tab]);

  const filteredRepoItems = useMemo(() => {
    const q = repoSearch.trim().toLowerCase();
    const list = q
      ? repoItems.filter(
          (item) =>
            item.name.toLowerCase().includes(q) ||
            item.author.toLowerCase().includes(q) ||
            item.comments.toLowerCase().includes(q) ||
            item.filename.toLowerCase().includes(q),
        )
      : [...repoItems];
    list.sort((a, b) => {
      const ta = getRepoItemUpdatedAtMs(a);
      const tb = getRepoItemUpdatedAtMs(b);
      if (ta !== null && tb !== null && ta !== tb) return tb - ta;
      if (ta !== null && tb === null) return -1;
      if (ta === null && tb !== null) return 1;
      const nameCmp = a.name.toLowerCase().localeCompare(b.name.toLowerCase());
      if (nameCmp !== 0) return nameCmp;
      return a.key.localeCompare(b.key);
    });
    return list.slice(0, 150);
  }, [repoItems, repoSearch]);

  const handleFileChange = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    setError("");
    setFileName(file.name);
    if (!name.trim()) {
      setName(file.name.replace(/\.(har|json)$/i, ""));
    }
    try {
      const text = await file.text();
      setFileContent(text);
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : String(err));
    }
  };

  const handleImport = async () => {
    setError("");
    setSubmitting(true);
    try {
      let res: QDImportResult;
      if (tab === "file") {
        res = await api.importQDTemplate({
          source_type: "content",
          content: fileContent,
          name: name.trim() || undefined,
        });
      } else if (tab === "paste") {
        res = await api.importQDTemplate({
          source_type: "content",
          content: pasteContent,
          name: name.trim() || undefined,
        });
      } else if (tab === "url") {
        res = await api.importQDTemplate({
          source_type: "url",
          url: harUrl.trim(),
          name: name.trim() || undefined,
        });
      } else {
        return;
      }
      onImported(res);
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSubmitting(false);
    }
  };

  const handleImportRepoItem = async (item: QDRepoItem) => {
    setError("");
    setImportingKey(item.key);
    try {
      const res = await api.importQDTemplate({
        source_type: "repo_item",
        repo_url: repoUrl.trim() || DEFAULT_QD_REPO_URL,
        item_key: item.key,
      });
      onImported(res);
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setImportingKey("");
    }
  };

  const canSubmit =
    !submitting &&
    ((tab === "file" && fileContent.trim().length > 0) ||
      (tab === "paste" && pasteContent.trim().length > 0) ||
      (tab === "url" && harUrl.trim().length > 0));

  return (
    <Dialog
      open={open}
      onClose={() => !submitting && !importingKey && onClose()}
      maxWidth="lg"
      fullWidth
      fullScreen={isMobile}
    >
      <DialogTitle>
        Import{" "}
        <Link href="https://github.com/qd-today/qd" underline="hover" target="_blank" rel="noopener noreferrer">
          QD
        </Link>{" "}
        HAR Template
      </DialogTitle>
      <DialogContent>
        <Tabs
          value={tab}
          onChange={(_, v: ImportTab) => {
            setTab(v);
            setError("");
          }}
          variant="scrollable"
          scrollButtons="auto"
          sx={{ borderBottom: 1, borderColor: "divider", mb: 2 }}
        >
          <Tab value="file" label="Upload File" />
          <Tab value="paste" label="Paste Content" />
          <Tab value="url" label="From URL" />
          <Tab value="repo" label="QD Repository" />
        </Tabs>

        {error && (
          <Alert severity="error" onClose={() => setError("")} sx={{ mb: 2 }}>
            {error}
          </Alert>
        )}

        {tab === "file" && (
          <Stack spacing={1}>
            <TextField
              label="Template Name (Optional)"
              placeholder="Defaults to filename"
              value={name}
              onChange={(e) => setName(e.target.value)}
              fullWidth
            />
            <Box>
              <Button variant="outlined" component="label" startIcon={<UploadFileIcon />}>
                Choose .har or .json File
                <input type="file" hidden accept=".har,.json,application/json" onChange={handleFileChange} />
              </Button>
              {fileName && (
                <Typography variant="body2" sx={{ mt: 1, color: "text.secondary" }}>
                  Selected: <strong>{fileName}</strong> ({fileContent.length.toLocaleString()} chars)
                </Typography>
              )}
            </Box>
          </Stack>
        )}

        {tab === "paste" && (
          <Stack spacing={1}>
            <TextField
              label="Template Name (Optional)"
              placeholder="e.g. Imported Site Check-in"
              value={name}
              onChange={(e) => setName(e.target.value)}
              fullWidth
            />
            <TextField
              label="HAR / JSON Content *"
              placeholder="Paste QD HAR JSON array, standard HAR 1.2 JSON, or base64 content..."
              value={pasteContent}
              onChange={(e) => setPasteContent(e.target.value)}
              multiline
              minRows={10}
              maxRows={16}
              fullWidth
              slotProps={{ input: { sx: { fontFamily: "monospace", fontSize: "0.85rem" } } }}
            />
          </Stack>
        )}

        {tab === "url" && (
          <Stack spacing={1}>
            <TextField
              label="HAR Template URL *"
              placeholder="https://github.com/qd-today/templates/blob/master/SSDForum.har"
              value={harUrl}
              onChange={(e) => setHarUrl(e.target.value)}
              fullWidth
              helperText="Supports direct raw URLs and GitHub blob URLs (automatically converted to raw.githubusercontent.com)."
            />
            <TextField
              label="Template Name (Optional)"
              placeholder="Defaults to filename from URL"
              value={name}
              onChange={(e) => setName(e.target.value)}
              fullWidth
            />
          </Stack>
        )}

        {tab === "repo" && (
          <Stack spacing={1}>
            <Stack direction={{ xs: "column", sm: "row" }} spacing={1}>
              <TextField
                label="QD Repository URL"
                value={repoUrl}
                onChange={(e) => setRepoUrl(e.target.value)}
                fullWidth
                size="small"
                helperText="Indexed via tpls_history.json at the repository root."
              />
              <Button
                variant="outlined"
                onClick={() => loadRepo(repoUrl)}
                disabled={repoLoading}
                sx={{ height: 40, flexShrink: 0 }}
              >
                {repoLoading ? "Loading..." : "Load"}
              </Button>
            </Stack>

            <Stack direction="row" spacing={1} sx={{ alignItems: "center", justifyContent: "space-between" }}>
              <TextField
                placeholder="Search templates by name, author, or comments..."
                value={repoSearch}
                onChange={(e) => setRepoSearch(e.target.value)}
                size="small"
                fullWidth
                slotProps={{
                  input: {
                    startAdornment: (
                      <InputAdornment position="start">
                        <SearchIcon fontSize="small" />
                      </InputAdornment>
                    ),
                  },
                }}
              />
              {repoItems.length > 0 && (
                <Chip
                  size="small"
                  label={`${repoItems.length} templates${repoVersion ? ` (v${repoVersion})` : ""}`}
                  sx={{ flexShrink: 0 }}
                />
              )}
            </Stack>

            {repoLoading ? (
              <Box sx={{ display: "flex", justifyContent: "center", py: 5 }}>
                <CircularProgress size={28} />
              </Box>
            ) : (
              <TableContainer
                sx={{
                  maxHeight: 380,
                  overflowX: "hidden",
                  border: 1,
                  borderColor: "divider",
                  borderRadius: 1,
                }}
              >
                <Table size="small" stickyHeader sx={{ tableLayout: "fixed", width: "100%" }}>
                  <TableHead>
                    <TableRow>
                      <TableCell sx={{ width: "30%" }}>Name</TableCell>
                      <TableCell>Comments</TableCell>
                      <TableCell align="right" sx={{ width: 100 }}>
                        Action
                      </TableCell>
                    </TableRow>
                  </TableHead>
                  <TableBody>
                    {filteredRepoItems.map((item) => (
                      <TableRow key={item.key} hover>
                        <TableCell sx={{ verticalAlign: "top", overflowWrap: "anywhere" }}>
                          <Stack direction="row" spacing={0.5} sx={{ alignItems: "center", flexWrap: "wrap" }}>
                            <Typography variant="body2" sx={{ fontWeight: 600 }}>
                              {item.name}
                            </Typography>
                            {item.commenturl && (
                              <Link
                                href={item.commenturl}
                                target="_blank"
                                rel="noopener noreferrer"
                                title="Open discussion"
                                sx={{ display: "inline-flex", color: "text.secondary" }}
                              >
                                <OpenInNewIcon sx={{ fontSize: 14 }} />
                              </Link>
                            )}
                          </Stack>
                          {(item.author || item.version || item.date) && (
                            <Typography variant="caption" sx={{ color: "text.secondary", display: "block", mt: 0.25 }}>
                              {[item.author, item.version || item.date].filter(Boolean).join(" · ")}
                            </Typography>
                          )}
                        </TableCell>
                        <TableCell sx={{ verticalAlign: "top", overflowWrap: "anywhere", wordBreak: "break-word" }}>
                          <Typography variant="caption" sx={{ color: "text.secondary", display: "block" }}>
                            {item.comments ? item.comments.replace(/<br\s*\/?>/gi, " · ") : "-"}
                          </Typography>
                        </TableCell>
                        <TableCell align="right" sx={{ verticalAlign: "middle" }}>
                          <Button
                            size="small"
                            variant="contained"
                            disabled={Boolean(importingKey)}
                            onClick={() => handleImportRepoItem(item)}
                          >
                            {importingKey === item.key ? "..." : "Import"}
                          </Button>
                        </TableCell>
                      </TableRow>
                    ))}
                    {filteredRepoItems.length === 0 && (
                      <TableRow>
                        <TableCell colSpan={3} align="center" sx={{ py: 4 }}>
                          <Typography variant="body2" sx={{ color: "text.secondary" }}>
                            {repoItems.length === 0 ? "No templates loaded." : "No matching templates."}
                          </Typography>
                        </TableCell>
                      </TableRow>
                    )}
                  </TableBody>
                </Table>
              </TableContainer>
            )}
          </Stack>
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose} disabled={submitting || Boolean(importingKey)}>
          Cancel
        </Button>
        {tab !== "repo" && (
          <Button variant="contained" onClick={handleImport} disabled={!canSubmit}>
            {submitting ? "Converting..." : "Convert & Preview"}
          </Button>
        )}
      </DialogActions>
    </Dialog>
  );
}
