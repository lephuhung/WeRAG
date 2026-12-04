/* Platform-wide UI theme (SuperAdmin-selected, global). Shared by the web app
 * and the Word add-in via scripts/shared-files.json.
 *
 * The value lives in the system setting `ui.theme`, read from the public
 * endpoint GET /api/v1/system/ui-theme. `data-theme` on <html> selects a
 * CSS preset (styles/theme-*.css); absence means the built-in ElevenLabs
 * theme. A new preset is added here, in the backend enum of `ui.theme`
 * (system_setting.go) and in the boot script of app/layout.tsx.
 * Independent from the per-user light/dark `html.dark` class.
 *
 * No imports: the module must stay loadable by `node --test` (see the test). */

export const UI_THEMES = ["elevenlabs", "anthropic", "white"] as const;
export type UiTheme = (typeof UI_THEMES)[number];

export const UI_THEME_ATTR = "data-theme";
export const UI_THEME_STORAGE_KEY = "weknora_ui_theme";
export const UI_THEME_CHANGED_EVENT = "weknora:ui-theme-changed";
export const UI_THEME_ENDPOINT = "/api/v1/system/ui-theme";
export const DEFAULT_UI_THEME: UiTheme = "elevenlabs";

/** Coerce an arbitrary stored/API value to a known theme. */
export function normalizeUiTheme(value: unknown): UiTheme {
  return (UI_THEMES as readonly unknown[]).includes(value) ? (value as UiTheme) : DEFAULT_UI_THEME;
}

/** Apply a theme to <html> and cache it for the next pre-paint boot. */
export function applyUiTheme(theme: UiTheme): void {
  if (typeof document === "undefined") return;
  const root = document.documentElement;
  if (theme === DEFAULT_UI_THEME) {
    root.removeAttribute(UI_THEME_ATTR);
  } else {
    root.setAttribute(UI_THEME_ATTR, theme);
  }
  try {
    localStorage.setItem(UI_THEME_STORAGE_KEY, theme);
  } catch {
    /* private mode / storage disabled */
  }
}

/** Read the cached theme (used by the pre-paint inline script). */
export function readCachedUiTheme(): UiTheme {
  if (typeof localStorage === "undefined") return DEFAULT_UI_THEME;
  try {
    return normalizeUiTheme(localStorage.getItem(UI_THEME_STORAGE_KEY));
  } catch {
    return DEFAULT_UI_THEME;
  }
}

/** Fetch the authoritative global theme; null when the server did not
 * answer (nothing to apply or cache then). Never throws. */
export async function fetchUiTheme(timeoutMs = 0): Promise<UiTheme | null> {
  try {
    const controller = timeoutMs > 0 ? new AbortController() : undefined;
    const timer = controller ? setTimeout(() => controller.abort(), timeoutMs) : undefined;
    const res = await fetch(UI_THEME_ENDPOINT, { cache: "no-store", signal: controller?.signal });
    if (timer) clearTimeout(timer);
    if (!res.ok) return null;
    const body = (await res.json()) as { data?: { theme?: unknown } } | null;
    return normalizeUiTheme(body?.data?.theme);
  } catch {
    return null;
  }
}

/** Notify listeners that the theme changed (admin selector). */
export function dispatchUiThemeChanged(theme: UiTheme): void {
  if (typeof window === "undefined") return;
  window.dispatchEvent(new CustomEvent(UI_THEME_CHANGED_EVENT, { detail: theme }));
}

/** Subscribe to in-page theme changes. Returns an unsubscribe fn. */
export function subscribeUiTheme(listener: (theme: UiTheme) => void): () => void {
  if (typeof window === "undefined") return () => {};
  const handler = (e: Event) => listener(normalizeUiTheme((e as CustomEvent).detail));
  window.addEventListener(UI_THEME_CHANGED_EVENT, handler);
  return () => window.removeEventListener(UI_THEME_CHANGED_EVENT, handler);
}

/** Boot: reconcile the page with the server value. The cache is only ever
 * used to ADD a theme before paint (the inline boot script does that);
 * nothing here removes the attribute before the server answers — the web
 * app renders data-theme on the server, and resetting it to the default
 * from a missing or stale cache re-styled the page twice (fonts swapped,
 * the hero reflowed). A failed fetch changes nothing and caches nothing. */
export async function bootUiTheme(): Promise<UiTheme> {
  const cached = readCachedUiTheme();
  if (cached !== DEFAULT_UI_THEME) applyUiTheme(cached);
  const theme = await fetchUiTheme();
  if (theme === null) return cached;
  applyUiTheme(theme);
  return theme;
}
