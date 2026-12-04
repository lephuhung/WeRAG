"use client";

import { useEffect } from "react";

import { applyPreferences, readPreferences, PREFERENCES_EVENT } from "@/lib/ui-preferences";
import {
  applyUiTheme,
  bootUiTheme,
  dispatchUiThemeChanged,
  fetchUiTheme,
  subscribeUiTheme,
  DEFAULT_UI_THEME,
  UI_THEME_ATTR,
} from "@/lib/ui-theme";

/* Applies the SuperAdmin-selected global theme at runtime. The pre-paint
 * inline script in app/layout.tsx already set data-theme from cache; this
 * reconciles with the server value, follows in-page changes and re-checks
 * the server value whenever the tab is shown again. */
export function GlobalUiTheme() {
  useEffect(() => {
    let preferences = readPreferences();
    const sync = () => applyPreferences(preferences.theme, preferences.fontSize);
    const changed = (event: Event) => {
      preferences = (event as CustomEvent<ReturnType<typeof readPreferences>>).detail;
      sync();
    };
    const storage = () => { preferences = readPreferences(); sync(); };
    const system = matchMedia("(prefers-color-scheme: dark)");
    const systemChanged = () => { if (preferences.theme === "system") sync(); };
    sync();
    window.addEventListener(PREFERENCES_EVENT, changed);
    window.addEventListener("storage", storage);
    system.addEventListener("change", systemChanged);
    return () => {
      window.removeEventListener(PREFERENCES_EVENT, changed);
      window.removeEventListener("storage", storage);
      system.removeEventListener("change", systemChanged);
    };
  }, []);
  useEffect(() => {
    void bootUiTheme();
    const unsubscribe = subscribeUiTheme(applyUiTheme);
    /* A tab left open keeps the theme it booted with. When the SuperAdmin
     * picks another one, every open tab has to follow without a reload:
     * ask again each time the tab comes back to the front. Sent as the
     * change event so a local preview (the design page) can re-assert. */
    const recheck = () => {
      if (document.visibilityState !== "visible") return;
      void fetchUiTheme(5000).then((theme) => {
        if (theme === null) return;
        const shown = document.documentElement.getAttribute(UI_THEME_ATTR) ?? DEFAULT_UI_THEME;
        if (theme !== shown) dispatchUiThemeChanged(theme);
      });
    };
    document.addEventListener("visibilitychange", recheck);
    return () => {
      unsubscribe();
      document.removeEventListener("visibilitychange", recheck);
    };
  }, []);
  return null;
}
