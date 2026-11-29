import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Alert,
  AppBar,
  Box,
  Button,
  Card,
  CardContent,
  CircularProgress,
  CssBaseline,
  Drawer,
  IconButton,
  List,
  ListItemButton,
  ListItemIcon,
  ListItemText,
  Stack,
  TextField,
  ThemeProvider,
  Toolbar,
  Typography,
  createTheme,
  useMediaQuery,
} from '@mui/material';
import TaskAltIcon from '@mui/icons-material/TaskAlt';
import PersonOutlineIcon from '@mui/icons-material/PersonOutline';
import CookieIcon from '@mui/icons-material/Cookie';
import DataObjectIcon from '@mui/icons-material/DataObject';
import RuleIcon from '@mui/icons-material/Rule';
import LayersIcon from '@mui/icons-material/Layers';
import HistoryIcon from '@mui/icons-material/History';
import SettingsIcon from '@mui/icons-material/Settings';
import MenuIcon from '@mui/icons-material/Menu';
import Brightness4Icon from '@mui/icons-material/Brightness4';
import Brightness7Icon from '@mui/icons-material/Brightness7';
import LogoutIcon from '@mui/icons-material/Logout';
import LockOutlinedIcon from '@mui/icons-material/LockOutlined';

import { version as VERSION } from "../package.json"
import { api, AuthStatus } from './api/client';
import { NavigationCacheContext, pageCache } from './utils/pageCache';
import Tasks from './pages/Tasks';
import Profiles from './pages/Profiles';
import CookieSources from './pages/CookieSources';
import Envs from './pages/Envs';
import Assertions from './pages/Assertions';
import Templates from './pages/Templates';
import Logs from './pages/Logs';
import SettingsPage from './pages/Settings';

const drawerWidth = 210;

type NavKey = 'tasks' | 'templates' | 'profiles' | 'cookies' | 'envs' | 'assertions' | 'logs' | 'settings';

const NAV_ITEMS: { key: NavKey; path: string; label: string; icon: React.ReactNode }[] = [
  { key: 'tasks', path: '/tasks', label: 'Tasks', icon: <TaskAltIcon /> },
  { key: 'templates', path: '/templates', label: 'Templates', icon: <LayersIcon /> },
  { key: 'profiles', path: '/profiles', label: 'Profiles', icon: <PersonOutlineIcon /> },
  { key: 'cookies', path: '/cookies', label: 'Cookies', icon: <CookieIcon /> },
  { key: 'envs', path: '/envs', label: 'Envs', icon: <DataObjectIcon /> },
  { key: 'assertions', path: '/assertions', label: 'Assertions', icon: <RuleIcon /> },
  { key: 'logs', path: '/logs', label: 'Logs', icon: <HistoryIcon /> },
  { key: 'settings', path: '/settings', label: 'Settings', icon: <SettingsIcon /> },
];

function pathToNavKey(pathname: string): NavKey {
  const clean = pathname.replace(/\/+$/, '') || '/';
  const found = NAV_ITEMS.find((item) => item.path === clean);
  return found ? found.key : 'tasks';
}

export default function App() {
  const [nav, setNav] = useState<NavKey>(() => pathToNavKey(window.location.pathname));
  const [navMeta, setNavMeta] = useState<{ isPopState: boolean; navSeq: number }>({
    isPopState: false,
    navSeq: 0,
  });
  const isTransitioningRef = useRef(false);
  const [mobileOpen, setMobileOpen] = useState(false);
  const [darkMode, setDarkMode] = useState(false);
  const [auth, setAuth] = useState<AuthStatus | null>(null);
  const [tokenInput, setTokenInput] = useState('');
  const [loginError, setLoginError] = useState('');
  const [loggingIn, setLoggingIn] = useState(false);
  const isMobile = useMediaQuery('(max-width:900px)');

  const finishScrollRestore = useCallback(() => {
    isTransitioningRef.current = false;
  }, []);

  const navigate = useCallback((key: NavKey, query = '') => {
    const basePath = NAV_ITEMS.find((i) => i.key === key)?.path || '/tasks';
    const target = query ? `${basePath}?${query}` : basePath;
    if (window.location.pathname + window.location.search !== target) {
      pageCache.saveScroll(pageCache.getCurrentUrl(), window.scrollX, window.scrollY);
      isTransitioningRef.current = true;
      window.history.pushState({}, '', target);
      window.scrollTo(0, 0);
      window.requestAnimationFrame(() => {
        isTransitioningRef.current = false;
      });
    }
    setNav(key);
    setNavMeta((prev) => ({ isPopState: false, navSeq: prev.navSeq + 1 }));
    setMobileOpen(false);
  }, []);

  useEffect(() => {
    if ('scrollRestoration' in window.history) {
      window.history.scrollRestoration = 'manual';
    }
    if (window.location.pathname === '/' || window.location.pathname === '') {
      window.history.replaceState({}, '', '/tasks');
    }
    const onScroll = () => {
      if (isTransitioningRef.current) return;
      pageCache.saveScroll(pageCache.getCurrentUrl(), window.scrollX, window.scrollY);
    };
    const onPopState = () => {
      isTransitioningRef.current = true;
      setNav(pathToNavKey(window.location.pathname));
      setNavMeta((prev) => ({ isPopState: true, navSeq: prev.navSeq + 1 }));
      window.setTimeout(() => {
        isTransitioningRef.current = false;
      }, 200);
    };
    window.addEventListener('scroll', onScroll, { passive: true });
    window.addEventListener('popstate', onPopState);
    return () => {
      window.removeEventListener('scroll', onScroll);
      window.removeEventListener('popstate', onPopState);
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
          mode: darkMode ? 'dark' : 'light',
          primary: { main: '#2563eb' },
          secondary: { main: '#0891b2' },
        },
        shape: { borderRadius: 8 },
      }),
    [darkMode],
  );

  useEffect(() => {
    api
      .authStatus()
      .then(setAuth)
      .catch(() =>
        setAuth({ authenticated: false, admin_configured: false, mcp_configured: false }),
      );
  }, []);

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoggingIn(true);
    setLoginError('');
    try {
      const status = await api.login(tokenInput.trim());
      setAuth(status);
      setTokenInput('');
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

  const drawerContent = (
    <Box>
      <Toolbar>
        <Typography variant="h6" fontWeight={700} noWrap>
          qdgo v{VERSION}
        </Typography>
      </Toolbar>
      <List dense>
        {NAV_ITEMS.map((item) => (
          <ListItemButton
            key={item.key}
            component="a"
            href={item.path}
            selected={nav === item.key}
            onClick={(e: React.MouseEvent) => {
              if (!e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey) {
                e.preventDefault();
                navigate(item.key);
              }
            }}
          >
            <ListItemIcon sx={{ minWidth: 38 }}>{item.icon}</ListItemIcon>
            <ListItemText primary={item.label} />
          </ListItemButton>
        ))}
      </List>
    </Box>
  );

  return (
    <ThemeProvider theme={theme}>
      <CssBaseline />
      {auth === null ? (
        <Box display="flex" justifyContent="center" alignItems="center" minHeight="100vh">
          <CircularProgress />
        </Box>
      ) : !auth.authenticated ? (
        <Box
          display="flex"
          justifyContent="center"
          alignItems="center"
          minHeight="100vh"
          bgcolor="background.default"
          p={2}
        >
          <Card sx={{ maxWidth: 420, width: '100%' }}>
            <CardContent sx={{ p: 4 }}>
              <form onSubmit={handleLogin}>
                <Stack spacing={2.5}>
                  <Box display="flex" alignItems="center" gap={1}>
                    <LockOutlinedIcon color="primary" />
                    <Typography variant="h5" fontWeight={700}>
                      qdgo Sign In
                    </Typography>
                  </Box>
                  {!auth.admin_configured && (
                    <Alert severity="info">
                      No persistent admin token is set yet. Enter the ephemeral token printed to{' '}
                      <code>stderr</code> on startup, then set a permanent token in Settings.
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
                  <Button
                    type="submit"
                    variant="contained"
                    size="large"
                    disabled={loggingIn || !tokenInput.trim()}
                  >
                    {loggingIn ? 'Signing in...' : 'Sign In'}
                  </Button>
                </Stack>
              </form>
            </CardContent>
          </Card>
        </Box>
      ) : (
        <Box sx={{ display: 'flex', minHeight: '100vh' }}>
          <AppBar position="fixed" sx={{ zIndex: (t) => t.zIndex.drawer + 1 }} elevation={1}>
            <Toolbar variant="dense">
              {isMobile && (
                <IconButton
                  color="inherit"
                  edge="start"
                  onClick={() => setMobileOpen(!mobileOpen)}
                  sx={{ mr: 2 }}
                >
                  <MenuIcon />
                </IconButton>
              )}
              <Typography variant="subtitle1" fontWeight={700} sx={{ flexGrow: 1 }}>
                qdgo v{VERSION}
              </Typography>
              <IconButton color="inherit" onClick={() => setDarkMode(!darkMode)} title="Toggle theme">
                {darkMode ? <Brightness7Icon /> : <Brightness4Icon />}
              </IconButton>
              <IconButton color="inherit" onClick={handleLogout} title="Sign out">
                <LogoutIcon />
              </IconButton>
            </Toolbar>
          </AppBar>

          {isMobile ? (
            <Drawer
              variant="temporary"
              open={mobileOpen}
              onClose={() => setMobileOpen(false)}
              sx={{ '& .MuiDrawer-paper': { width: drawerWidth } }}
            >
              {drawerContent}
            </Drawer>
          ) : (
            <Drawer
              variant="permanent"
              sx={{
                width: drawerWidth,
                flexShrink: 0,
                '& .MuiDrawer-paper': { width: drawerWidth, boxSizing: 'border-box' },
              }}
            >
              {drawerContent}
            </Drawer>
          )}

          <Box component="main" sx={{ flexGrow: 1, minWidth: 0, p: 2.5, mt: 6 }}>
            <NavigationCacheContext.Provider value={navCacheValue}>
              {nav === 'tasks' && <Tasks onViewLogs={(taskId) => navigate('logs', `task_id=${taskId}`)} />}
              {nav === 'templates' && <Templates />}
              {nav === 'profiles' && <Profiles />}
              {nav === 'cookies' && <CookieSources />}
              {nav === 'envs' && <Envs />}
              {nav === 'assertions' && <Assertions />}
              {nav === 'logs' && <Logs />}
              {nav === 'settings' && <SettingsPage />}
            </NavigationCacheContext.Provider>
          </Box>
        </Box>
      )}
    </ThemeProvider>
  );
}
