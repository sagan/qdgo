import { useEffect, useState } from "react";
import { Box, Button, Dialog, DialogActions, DialogContent, DialogTitle, Stack, Typography } from "@mui/material";
import { api, TaskLog } from "../api/client";

interface LogDetailDialogProps {
  log: TaskLog | null;
  onClose: () => void;
  onError?: (message: string) => void;
}

function formatExecutionTime(detail: TaskLog): string {
  const createdMs = Date.parse(detail.created_at);
  const startedLabel = Number.isFinite(createdMs)
    ? new Date(createdMs - Math.max(0, detail.duration_ms || 0)).toLocaleString()
    : detail.created_at;
  return `${startedLabel} (${detail.duration_ms}ms)`;
}

export default function LogDetailDialog({ log, onClose, onError }: LogDetailDialogProps) {
  const [fullLog, setFullLog] = useState<TaskLog | null>(null);
  const [cachedDetail, setCachedDetail] = useState<TaskLog | null>(null);
  const [loadingDetail, setLoadingDetail] = useState(false);
  const [copied, setCopied] = useState(false);
  const [screenshotError, setScreenshotError] = useState(false);

  useEffect(() => {
    setCopied(false);
    setScreenshotError(false);
    if (!log || !log.has_debug_log || log.debug_log) {
      setLoadingDetail(false);
      return;
    }
    let cancelled = false;
    setLoadingDetail(true);
    api
      .getLog(log.id)
      .then((full) => {
        if (!cancelled) {
          setFullLog(full);
        }
      })
      .catch((e: unknown) => {
        if (!cancelled) {
          onError?.(e instanceof Error ? e.message : String(e));
        }
      })
      .finally(() => {
        if (!cancelled) {
          setLoadingDetail(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [log, onError]);

  const detail = log && fullLog && fullLog.id === log.id ? fullLog : log;

  useEffect(() => {
    if (detail) {
      setCachedDetail(detail);
    }
  }, [detail]);

  const displayDetail = detail ?? cachedDetail;

  return (
    <Dialog
      open={!!log}
      onClose={onClose}
      maxWidth="md"
      fullWidth
      slotProps={{
        transition: {
          onExited: () => {
            setCachedDetail(null);
            setFullLog(null);
          },
        },
      }}
    >
      <DialogTitle
        sx={{
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          gap: 1,
          flexWrap: "wrap",
        }}
      >
        <span>Log Detail #{displayDetail?.id}</span>
        {displayDetail && (
          <Typography variant="body2" color="text.secondary" component="span">
            {formatExecutionTime(displayDetail)}
          </Typography>
        )}
      </DialogTitle>
      <DialogContent>
        {displayDetail && (
          <Stack spacing={1} sx={{ mt: 1 }}>
            <Typography variant="body2">
              <strong>Task:</strong>{" "}
              <Box component="span" sx={{ color: displayDetail.status === "success" ? "success.main" : "error.main" }}>
                #{displayDetail.task_id} {displayDetail.task_name}
              </Box>{" "}
              | <strong>Profile:</strong> {displayDetail.profile_name}
            </Typography>
            <Typography variant="body2">
              <strong>Status:</strong>{" "}
              <Box component="span" sx={{ color: displayDetail.status === "success" ? "success.main" : "error.main" }}>
                {displayDetail.status}
              </Box>{" "}
              (HTTP {displayDetail.http_status}) — {displayDetail.message}
            </Typography>
            {displayDetail.has_screenshot && (
              <>
                <Box
                  sx={{
                    display: "flex",
                    justifyContent: "space-between",
                    alignItems: "center",
                  }}
                >
                  <Typography variant="subtitle2">Screenshot:</Typography>
                  {!screenshotError && (
                    <Button
                      size="small"
                      component="a"
                      href={api.getLogScreenshotUrl(displayDetail.id)}
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      Open Full Size
                    </Button>
                  )}
                </Box>
                {screenshotError ? (
                  <Typography variant="body2" color="text.secondary">
                    (screenshot unavailable)
                  </Typography>
                ) : (
                  <Box
                    sx={{
                      p: 1,
                      bgcolor: "action.hover",
                      borderRadius: 1,
                      border: "1px solid",
                      borderColor: "divider",
                    }}
                  >
                    <Box
                      component="img"
                      src={api.getLogScreenshotUrl(displayDetail.id)}
                      alt={`Screenshot for log #${displayDetail.id}`}
                      onError={() => setScreenshotError(true)}
                      sx={{
                        display: "block",
                        maxWidth: "100%",
                        maxHeight: 480,
                        objectFit: "contain",
                        mx: "auto",
                        borderRadius: 0.5,
                      }}
                    />
                  </Box>
                )}
              </>
            )}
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
              {displayDetail.response_snippet || "(empty)"}
            </Box>
            {(loadingDetail || displayDetail.debug_log) && (
              <>
                <Box
                  sx={{
                    display: "flex",
                    justifyContent: "space-between",
                    alignItems: "center",
                  }}
                >
                  <Typography variant="subtitle2">Debug Log (HTTP Request &amp; Response):</Typography>
                  {displayDetail.debug_log && (
                    <Button
                      size="small"
                      onClick={() => {
                        navigator.clipboard?.writeText(displayDetail.debug_log || "");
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
                  {loadingDetail ? "Loading debug log..." : displayDetail.debug_log}
                </Box>
              </>
            )}
          </Stack>
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose}>Close</Button>
      </DialogActions>
    </Dialog>
  );
}
