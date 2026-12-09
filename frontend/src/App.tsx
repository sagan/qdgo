import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import {
  Alert,
  AppBar,
  Box,
  Button,
  Card,
  CardContent,
  CircularProgress,
  CssBaseline,
  Divider,
  Drawer,
  Fade,
  GlobalStyles,
  IconButton,
  Link,
  List,
  ListItemButton,
  ListItemIcon,
  ListItemText,
  Paper,
  Stack,
  TextField,
  ThemeProvider,
  Toolbar,
  Typography,
  alpha,
  createTheme,
  useMediaQuery,
} from "@mui/material";
import TaskAltIcon from "@mui/icons-material/TaskAlt";
import PersonOutlineIcon from "@mui/icons-material/PersonOutlineOutlined";
import CookieIcon from "@mui/icons-material/Cookie";
import DataObjectIcon from "@mui/icons-material/DataObject";
import RuleIcon from "@mui/icons-material/Rule";
import LayersIcon from "@mui/icons-material/Layers";
import HistoryIcon from "@mui/icons-material/History";
import SettingsIcon from "@mui/icons-material/Settings";
import MenuIcon from "@mui/icons-material/Menu";
import CloseIcon from "@mui/icons-material/Close";
import Brightness4Icon from "@mui/icons-material/Brightness4";
import Brightness7Icon from "@mui/icons-material/Brightness7";
import LogoutIcon from "@mui/icons-material/Logout";
import LockOutlinedIcon from "@mui/icons-material/LockOutlined";
import CachedIcon from "@mui/icons-material/Cached";
import GitHubIcon from "@mui/icons-material/GitHub";

import { version as VERSION } from "../package.json";
import { api, AuthStatus } from "./api/client";
import { NavigationCacheContext, pageCache } from "./utils/pageCache";
import { flushCacheAndServiceWorker } from "./utils/flushCache";
import { getBackgroundRefreshCount, subscribeBackgroundRefresh } from "./utils/apiCache";
import Tasks from "./pages/Tasks";
import Profiles from "./pages/Profiles";
import CookieSources from "./pages/CookieSources";
import Envs from "./pages/Envs";
import Assertions from "./pages/Assertions";
import Templates from "./pages/Templates";
import Logs from "./pages/Logs";
import SettingsPage from "./pages/Settings";

const drawerWidth = 250;
const DEFAULT_TITLE = "qdgo — Check-in Automation";

type NavKey = "tasks" | "templates" | "profiles" | "cookies" | "envs" | "assertions" | "logs" | "settings";

const NAV_ITEMS: { key: NavKey; path: string; label: string; icon: React.ReactNode }[] = [
  { key: "tasks", path: "/tasks", label: "Tasks", icon: <TaskAltIcon fontSize="small" /> },
  { key: "templates", path: "/templates", label: "Templates", icon: <LayersIcon fontSize="small" /> },
  { key: "profiles", path: "/profiles", label: "Profiles", icon: <PersonOutlineIcon fontSize="small" /> },
  { key: "cookies", path: "/cookies", label: "Cookies", icon: <CookieIcon fontSize="small" /> },
  { key: "envs", path: "/envs", label: "Envs", icon: <DataObjectIcon fontSize="small" /> },
  { key: "assertions", path: "/assertions", label: "Assertions", icon: <RuleIcon fontSize="small" /> },
  { key: "logs", path: "/logs", label: "Logs", icon: <HistoryIcon fontSize="small" /> },
  { key: "settings", path: "/settings", label: "Settings", icon: <SettingsIcon fontSize="small" /> },
];

function resolveNavFromLocation(): NavKey {
  const clean = window.location.pathname.replace(/\/+$/, "") || "/";
  const found = NAV_ITEMS.find((item) => item.path === clean);
  if (!found) {
    window.history.replaceState({}, "", "/tasks");
    return "tasks";
  }
  return found.key;
}

export default function App() {
  const [nav, setNav] = useState<NavKey>(() => resolveNavFromLocation());
  const [navMeta, setNavMeta] = useState<{ isPopState: boolean; navSeq: number }>({
    isPopState: false,
    navSeq: 0,
  });
  const isTransitioningRef = useRef(false);
  const mainScrollRef = useRef<HTMLDivElement | null>(null);
  const [mobileOpen, setMobileOpen] = useState(false);
  const [darkMode, setDarkMode] = useState<boolean>(() => {
    try {
      return window.localStorage.getItem("qdgo-dark-mode") === "true";
    } catch {
      return false;
    }
  });
  const [auth, setAuth] = useState<AuthStatus | null>(null);
  const [tokenInput, setTokenInput] = useState("");
  const [loginError, setLoginError] = useState("");
  const [loggingIn, setLoggingIn] = useState(false);
  const [flushing, setFlushing] = useState(false);
  const isMobile = useMediaQuery("(max-width:900px)");
  const bgRefreshCount = useSyncExternalStore(subscribeBackgroundRefresh, getBackgroundRefreshCount, () => 0);

  const setMainScrollRef = useCallback((el: HTMLDivElement | null) => {
    mainScrollRef.current = el;
    pageCache.setScrollContainer(el);
  }, []);

  const handleMainScroll = useCallback(() => {
    if (isTransitioningRef.current) return;
    const pos = pageCache.getScrollPosition();
    pageCache.saveScroll(pageCache.getCurrentUrl(), pos.x, pos.y);
  }, []);

  const finishScrollRestore = useCallback(() => {
    isTransitioningRef.current = false;
  }, []);

  const navigate = useCallback((key: NavKey, query = "") => {
    const basePath = NAV_ITEMS.find((i) => i.key === key)?.path || "/tasks";
    const target = query ? `${basePath}?${query}` : basePath;
    if (window.location.pathname + window.location.search !== target) {
      const pos = pageCache.getScrollPosition();
      pageCache.saveScroll(pageCache.getCurrentUrl(), pos.x, pos.y);
      isTransitioningRef.current = true;
      window.history.pushState({}, "", target);
      if (mainScrollRef.current) {
        mainScrollRef.current.scrollTo(0, 0);
      } else {
        window.scrollTo(0, 0);
      }
      window.requestAnimationFrame(() => {
        isTransitioningRef.current = false;
      });
    }
    setNav(key);
    setNavMeta((prev) => ({ isPopState: false, navSeq: prev.navSeq + 1 }));
    setMobileOpen(false);
  }, []);

  useEffect(() => {
    if (nav === "tasks") {
      document.title = DEFAULT_TITLE;
      return;
    }
    const label = NAV_ITEMS.find((item) => item.key === nav)?.label;
    document.title = label ? `${label} · qdgo` : DEFAULT_TITLE;
  }, [nav]);

  useEffect(() => {
    if ("scrollRestoration" in window.history) {
      window.history.scrollRestoration = "manual";
    }
    const onPopState = () => {
      isTransitioningRef.current = true;
      setNav(resolveNavFromLocation());
      setNavMeta((prev) => ({ isPopState: true, navSeq: prev.navSeq + 1 }));
      window.setTimeout(() => {
        isTransitioningRef.current = false;
      }, 200);
    };
    window.addEventListener("popstate", onPopState);
    return () => {
      window.removeEventListener("popstate", onPopState);
    };
  }, []);

  const navCacheValue = useMemo(
    () => ({
      isPopState: navMeta.isPopState,
      navSeq: navMeta.navSeq,
      finishScrollRestore,
    }),
    [navMeta.isPopState, navMeta.navSeq, finishScrollRestore],
  );

  const theme = useMemo(
    () =>
      createTheme({
        palette: {
          mode: darkMode ? "dark" : "light",
          primary: { main: "#2563eb" },
          secondary: { main: "#0891b2" },
        },
        shape: { borderRadius: 8 },
      }),
    [darkMode],
  );

  useEffect(() => {
    try {
      window.localStorage.setItem("qdgo-dark-mode", String(darkMode));
    } catch {
      // Ignore storage errors (e.g., private mode or quota exceeded)
    }
  }, [darkMode]);

  useEffect(() => {
    api
      .authStatus()
      .then(setAuth)
      .catch(() => setAuth({ authenticated: false, admin_configured: false, mcp_configured: false }));
  }, []);

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoggingIn(true);
    setLoginError("");
    try {
      const status = await api.login(tokenInput.trim());
      setAuth(status);
      setTokenInput("");
    } catch (err: unknown) {
      setLoginError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoggingIn(false);
    }
  };

  const handleLogout = async () => {
    await api.logout();
    pageCache.clear();
    setAuth((prev) => (prev ? { ...prev, authenticated: false } : null));
  };

  const handleFlushCache = async () => {
    setFlushing(true);
    try {
      await flushCacheAndServiceWorker();
    } catch (err: unknown) {
      setLoginError(err instanceof Error ? err.message : String(err));
      setFlushing(false);
    }
  };

  const drawerContent = (
    <Box sx={{ p: 1.5, display: "flex", flexDirection: "column", height: "100%" }}>
      <Box sx={{ display: "flex", justifyContent: "space-between", alignItems: "center", px: 0.5, pb: 1 }}>
        <Typography
          variant="h6"
          noWrap
          sx={{
            fontWeight: 700,
          }}
        >
          qdgo v{VERSION}
        </Typography>
        <IconButton size="small" onClick={() => setMobileOpen(false)} aria-label="close navigation">
          <CloseIcon fontSize="small" />
        </IconButton>
      </Box>
      <Divider sx={{ mb: 1 }} />
      <List dense sx={{ p: 0 }}>
        {NAV_ITEMS.map((item) => {
          const isActive = nav === item.key;
          return (
            <ListItemButton
              key={item.key}
              component="a"
              href={item.path}
              selected={isActive}
              onClick={(e: React.MouseEvent) => {
                if (!e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey) {
                  e.preventDefault();
                  navigate(item.key);
                }
              }}
              sx={{
                borderRadius: 1,
                mb: 0.5,
                color: isActive ? "primary.main" : "text.primary",
                "&.Mui-selected": {
                  bgcolor: (t) => alpha(t.palette.primary.main, t.palette.mode === "dark" ? 0.16 : 0.1),
                  "&:hover": {
                    bgcolor: (t) => alpha(t.palette.primary.main, t.palette.mode === "dark" ? 0.24 : 0.16),
                  },
                },
              }}
            >
              <ListItemIcon sx={{ minWidth: 36, color: isActive ? "primary.main" : "text.secondary" }}>
                {item.icon}
              </ListItemIcon>
              <ListItemText
                primary={item.label}
                slotProps={{ primary: { sx: { fontSize: "0.9rem", fontWeight: 500 } } }}
              />
            </ListItemButton>
          );
        })}
      </List>
    </Box>
  );

  return (
    <ThemeProvider theme={theme}>
      <CssBaseline />
      <GlobalStyles
        styles={{
          "html, body": {
            overflow: "hidden",
            height: "100%",
            overscrollBehavior: "none",
          },
        }}
      />
      {auth === null ? (
        <Box
          sx={{
            display: "flex",
            justifyContent: "center",
            alignItems: "center",
            minHeight: "100vh",
          }}
        >
          <CircularProgress />
        </Box>
      ) : !auth.authenticated ? (
        <Box
          sx={{
            display: "flex",
            justifyContent: "center",
            alignItems: "center",
            minHeight: "100vh",
            bgcolor: "background.default",
            p: 2,
          }}
        >
          <Card sx={{ maxWidth: 420, width: "100%" }}>
            <CardContent sx={{ p: 4 }}>
              <form onSubmit={handleLogin}>
                <Stack spacing={1}>
                  <Box
                    sx={{
                      display: "flex",
                      alignItems: "center",
                      gap: 1,
                    }}
                  >
                    <LockOutlinedIcon color="primary" />
                    <Typography
                      variant="h5"
                      sx={{
                        fontWeight: 700,
                      }}
                    >
                      qdgo v{VERSION} Sign In
                    </Typography>
                  </Box>
                  {!auth.admin_configured && (
                    <Alert severity="info">
                      No persistent admin token is set yet. Enter the ephemeral token printed to <code>stderr</code> on
                      startup, then set a permanent token in Settings.
                    </Alert>
                  )}
                  {loginError && <Alert severity="error">{loginError}</Alert>}
                  <TextField
                    label="Admin Token"
                    type="password"
                    value={tokenInput}
                    onChange={(e) => setTokenInput(e.target.value)}
                    fullWidth
                    autoFocus
                  />
                  <Button type="submit" variant="contained" size="large" disabled={loggingIn || !tokenInput.trim()}>
                    {loggingIn ? "Signing in..." : "Sign In"}
                  </Button>
                  <Button
                    type="button"
                    variant="outlined"
                    color="warning"
                    size="small"
                    startIcon={<CachedIcon />}
                    onClick={handleFlushCache}
                    disabled={flushing}
                  >
                    {flushing ? "Flushing..." : "Flush cache & service worker"}
                  </Button>
                  <Box
                    sx={{
                      display: "flex",
                      justifyContent: "center",
                      pt: 0.5,
                    }}
                  >
                    <Link
                      href="https://github.com/sagan/qdgo"
                      target="_blank"
                      rel="noopener noreferrer"
                      underline="hover"
                      variant="body2"
                      sx={{
                        color: "text.secondary",
                        display: "inline-flex",
                        alignItems: "center",
                        gap: 0.75,
                      }}
                    >
                      <GitHubIcon fontSize="small" />
                      github.com/sagan/qdgo
                    </Link>
                  </Box>
                </Stack>
              </form>
            </CardContent>
          </Card>
        </Box>
      ) : (
        <Box sx={{ display: "flex", flexDirection: "column", height: "100dvh", overflow: "hidden" }}>
          <AppBar
            position="static"
            elevation={0}
            sx={{
              bgcolor: "background.paper",
              color: "text.primary",
              borderBottom: 1,
              borderColor: "divider",
              zIndex: (t) => t.zIndex.appBar,
              overflowX: "auto",
            }}
          >
            <Toolbar variant="dense" sx={{ minHeight: { xs: 52, sm: 56 }, justifyContent: "space-between", gap: 1 }}>
              <Box sx={{ display: "flex", alignItems: "center", gap: 1, minWidth: 0 }}>
                {isMobile && (
                  <IconButton
                    color="inherit"
                    edge="start"
                    onClick={() => setMobileOpen(true)}
                    aria-label="open navigation"
                  >
                    <MenuIcon />
                  </IconButton>
                )}
                <Typography
                  variant="subtitle1"
                  noWrap
                  onClick={() => navigate("tasks")}
                  sx={{
                    fontWeight: 700,
                    cursor: "pointer",
                    userSelect: "none",
                  }}
                >
                  qdgo v{VERSION}
                </Typography>

                {!isMobile && (
                  <Box sx={{ display: "flex", alignItems: "center", gap: 0.5, ml: 1.5 }}>
                    {NAV_ITEMS.map((item) => {
                      const isActive = nav === item.key;
                      return (
                        <Button
                          key={item.key}
                          component="a"
                          href={item.path}
                          startIcon={item.icon}
                          onClick={(e: React.MouseEvent) => {
                            if (!e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey) {
                              e.preventDefault();
                              navigate(item.key);
                            }
                          }}
                          sx={{
                            px: 1.1,
                            py: 0.65,
                            minWidth: "auto",
                            borderRadius: 1,
                            fontSize: "0.82rem",
                            fontWeight: 500,
                            textTransform: "none",
                            whiteSpace: "nowrap",
                            color: isActive ? "primary.main" : "text.secondary",
                            bgcolor: (t) =>
                              isActive
                                ? alpha(t.palette.primary.main, t.palette.mode === "dark" ? 0.16 : 0.1)
                                : "transparent",
                            "&:hover": {
                              bgcolor: (t) =>
                                isActive
                                  ? alpha(t.palette.primary.main, t.palette.mode === "dark" ? 0.24 : 0.16)
                                  : t.palette.action.hover,
                              color: isActive ? "primary.main" : "text.primary",
                            },
                          }}
                        >
                          {item.label}
                        </Button>
                      );
                    })}
                  </Box>
                )}
              </Box>

              <Box sx={{ display: "flex", alignItems: "center", gap: 0.5, flexShrink: 0 }}>
                <IconButton color="inherit" onClick={() => setDarkMode((prev) => !prev)} title="Toggle theme">
                  {darkMode ? <Brightness7Icon /> : <Brightness4Icon />}
                </IconButton>
                <IconButton color="inherit" onClick={handleLogout} title="Sign out">
                  <LogoutIcon />
                </IconButton>
              </Box>
            </Toolbar>
          </AppBar>

          {isMobile && (
            <Drawer
              anchor="left"
              variant="temporary"
              open={mobileOpen}
              onClose={() => setMobileOpen(false)}
              sx={{ "& .MuiDrawer-paper": { width: drawerWidth, boxSizing: "border-box" } }}
            >
              {drawerContent}
            </Drawer>
          )}

          <Box
            component="main"
            ref={setMainScrollRef}
            onScroll={handleMainScroll}
            sx={{
              flex: 1,
              minHeight: 0,
              minWidth: 0,
              overflowY: "auto",
              overscrollBehaviorY: "contain",
              p: { xs: 1.5, sm: 2.5 },
            }}
          >
            <NavigationCacheContext.Provider value={navCacheValue}>
              {nav === "tasks" && <Tasks onViewLogs={(taskId) => navigate("logs", `task_id=${taskId}`)} />}
              {nav === "templates" && (
                <Templates onViewTasks={(templateId) => navigate("tasks", `template=${templateId}`)} />
              )}
              {nav === "profiles" && <Profiles onViewTasks={(profileId) => navigate("tasks", `profile=${profileId}`)} />}
              {nav === "cookies" && <CookieSources />}
              {nav === "envs" && <Envs />}
              {nav === "assertions" && (
                <Assertions onViewTasks={(assertionId) => navigate("tasks", `assertion=${assertionId}`)} />
              )}
              {nav === "logs" && <Logs onViewTask={(taskId) => navigate("tasks", `id=${taskId}`)} />}
              {nav === "settings" && <SettingsPage />}
            </NavigationCacheContext.Provider>
          </Box>

          <Fade in={bgRefreshCount > 0} unmountOnExit>
            <Paper
              elevation={3}
              aria-live="polite"
              aria-label="Refreshing data"
              sx={{
                position: "fixed",
                right: 16,
                bottom: 16,
                zIndex: (t) => t.zIndex.snackbar,
                display: "flex",
                alignItems: "center",
                gap: 1,
                px: 1.5,
                py: 0.75,
                borderRadius: 999,
                pointerEvents: "none",
                bgcolor: (t) => alpha(t.palette.background.paper, 0.9),
                backdropFilter: "blur(8px)",
                border: 1,
                borderColor: "divider",
              }}
            >
              <CircularProgress size={16} thickness={5} />
              <Typography variant="caption" color="text.secondary" sx={{ fontWeight: 500 }}>
                Syncing...
              </Typography>
            </Paper>
          </Fade>
        </Box>
      )}
    </ThemeProvider>
  );
}
