import { useCallback, useEffect, useState } from 'react';

export type ThemeMode = 'system' | 'light' | 'dark';

const STORAGE_KEY = 'color-scheme';

function readStoredMode(): ThemeMode {
  try {
    const v = localStorage.getItem(STORAGE_KEY);
    if (v === 'light' || v === 'dark') return v;
  } catch {
    // ignore storage errors
  }
  return 'system';
}

function getSystemScheme(): 'light' | 'dark' {
  if (typeof window === 'undefined' || !window.matchMedia) return 'dark';
  return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

function applyMetaScheme(mode: ThemeMode) {
  const meta = document.querySelector<HTMLMetaElement>('meta[name="color-scheme"]');
  if (meta) {
    meta.content = mode === 'system' ? 'light dark' : mode;
  }
}

export function useTheme() {
  const [mode, setModeState] = useState<ThemeMode>(() => readStoredMode());
  const [systemScheme, setSystemScheme] = useState<'light' | 'dark'>(() => getSystemScheme());

  const setMode = useCallback((next: ThemeMode) => {
    setModeState(next);
    applyMetaScheme(next);
    try {
      if (next === 'system') {
        localStorage.removeItem(STORAGE_KEY);
      } else {
        localStorage.setItem(STORAGE_KEY, next);
      }
    } catch {
      // ignore storage errors
    }
  }, []);

  // Two-state quick toggle per Modern Web Guidance:
  // flip rendered scheme; if target equals OS preference, clear stored override to follow system again.
  const quickToggle = useCallback(() => {
    const resolved = mode === 'system' ? systemScheme : mode;
    const target: 'light' | 'dark' = resolved === 'dark' ? 'light' : 'dark';
    if (target === systemScheme) {
      setMode('system');
    } else {
      setMode(target);
    }
  }, [mode, systemScheme, setMode]);

  useEffect(() => {
    applyMetaScheme(mode);
  }, [mode]);

  useEffect(() => {
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const onMQChange = (e: MediaQueryListEvent) => {
      setSystemScheme(e.matches ? 'dark' : 'light');
    };
    const onStorage = (e: StorageEvent) => {
      if (e.key === STORAGE_KEY) {
        const next = readStoredMode();
        setModeState(next);
        applyMetaScheme(next);
      }
    };
    mq.addEventListener('change', onMQChange);
    window.addEventListener('storage', onStorage);
    return () => {
      mq.removeEventListener('change', onMQChange);
      window.removeEventListener('storage', onStorage);
    };
  }, []);

  const resolved: 'light' | 'dark' = mode === 'system' ? systemScheme : mode;

  return { mode, systemScheme, resolved, setMode, quickToggle };
}
