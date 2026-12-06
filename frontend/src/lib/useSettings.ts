import { useEffect } from 'react';
import { AppSettings, GetSettings, SaveSettings } from '../api';
import { applyTheme } from '../theme';

// App settings: the defaults, the one-way save, and the three effects that keep
// the OS theme, the CSS variables and the persisted choice in sync.
//
// Split out of App.tsx because settings touch three different stores (state, the
// backend file, the OS preference) and each has its own rule; keeping them in one
// hook makes "why did the theme change" answerable in one place.

export const defaultSettings: AppSettings = {
  showColumnComments: false,
  resultLimit: 1000,
  mcpAllowWrites: false,
  mcpMaxRows: 0,
  exportMaxRows: 0,
  theme: 'system',
  safeMode: 'off',
  // Auto-lock stays off until the user sets a passcode and asks for a timer;
  // LockOnSleep matches the backend default (a frozen process locks).
  idleLockMinutes: 0,
  lockOnHide: false,
  lockOnSleep: true,
  // W8: privacy mode is a screen-sharing aid, not a default posture. Turning it
  // on by default would blur every user's data for no reason.
  privacyMode: false,
  // Transaction governance matches the backend default: a 10-minute absolute
  // deadline, warning a minute ahead (the backend's built-in ratio). The
  // frontend mirrors these only for the settings input; the sweeper is server-side.
  txTimeoutMinutes: 10,
  txWarnAheadMinutes: 0,
  // W2-b/W2-c: modal editing off by default; the format layout starts at the
  // clause-per-line style the backend has always produced.
  vimMode: false,
  formatPreset: 'default',
  // P3: enforced read-only is opt-in — a user who turns it on is asking for a
  // guarantee, and the engines whose server cannot give one say so.
  enforceReadOnly: false,
};

// useSettingsEffect paints the theme and follows the OS preference while the
// choice is "system". Applying is a DOM write, so it happens in an effect rather
// than during render.
export function useSettingsEffect(settings: AppSettings) {
  useEffect(() => {
    applyTheme(settings.theme);
    if (settings.theme !== 'system' || typeof window.matchMedia !== 'function') return;
    const media = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = () => applyTheme('system');
    media.addEventListener('change', onChange);
    return () => media.removeEventListener('change', onChange);
  }, [settings.theme]);
}

// useLoadSettings reads the persisted settings once at startup.
export function useLoadSettings(onLoaded: (settings: AppSettings) => void) {
  useEffect(() => {
    GetSettings()
      .then(s => onLoaded({ ...defaultSettings, ...(s ?? {}) }))
      .catch(() => {});
    // Once, at startup: the callback identity is not a dependency.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
}

// saveSettings writes the choice through, logging instead of throwing: a failed
// save must not interrupt the interaction that changed the setting.
export function saveSettings(next: AppSettings) {
  SaveSettings(next).catch(error => console.error('Failed to save settings:', error));
}
