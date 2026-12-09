/* The referral code a visitor arrived with (/register?ref=CODE, or ?ref= on
 * the landing page), kept in localStorage for 30 days so a sign-up a few
 * visits later still carries it. Pure (no imports), so node --test runs it
 * as is: node --experimental-strip-types --test lib/referral-ref.test.ts */

export const REFERRAL_REF_KEY = "werag:referral-ref";
export const REFERRAL_REF_TTL_MS = 30 * 24 * 60 * 60 * 1000;

const CODE_RE = /^[A-Z2-9]{6,16}$/;

export interface RefStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

/** Trimmed, upper-case; "" when the text is not a referral code. */
export function normalizeReferralCode(raw: string | null | undefined): string {
  const code = (raw ?? "").trim().toUpperCase();
  return CODE_RE.test(code) ? code : "";
}

/** Trimmed and upper-cased only (what a person is typing), not validated. */
export function tidyReferralInput(raw: string): string {
  return raw.trim().toUpperCase();
}

export function isReferralCode(raw: string | null | undefined): boolean {
  return normalizeReferralCode(raw) !== "";
}

/** Remembers a valid code (a later link replaces an earlier one). */
export function rememberReferralCode(storage: RefStorage | null | undefined, raw: string | null | undefined, now = Date.now()): boolean {
  const code = normalizeReferralCode(raw);
  if (!code || !storage) return false;
  try {
    storage.setItem(REFERRAL_REF_KEY, JSON.stringify({ code, at: now }));
    return true;
  } catch {
    return false;
  }
}

/** The remembered code, "" when none, malformed or older than 30 days
 * (an expired or malformed entry is removed). */
export function storedReferralCode(storage: RefStorage | null | undefined, now = Date.now()): string {
  if (!storage) return "";
  let raw: string | null;
  try {
    raw = storage.getItem(REFERRAL_REF_KEY);
  } catch {
    return "";
  }
  if (!raw) return "";
  let parsed: { code?: unknown; at?: unknown };
  try {
    parsed = JSON.parse(raw);
  } catch {
    clearReferralCode(storage);
    return "";
  }
  const code = typeof parsed?.code === "string" ? normalizeReferralCode(parsed.code) : "";
  const at = typeof parsed?.at === "number" ? parsed.at : NaN;
  if (!code || !Number.isFinite(at) || now - at > REFERRAL_REF_TTL_MS || at - now > REFERRAL_REF_TTL_MS) {
    clearReferralCode(storage);
    return "";
  }
  return code;
}

export function clearReferralCode(storage: RefStorage | null | undefined): void {
  if (!storage) return;
  try {
    storage.removeItem(REFERRAL_REF_KEY);
  } catch {
    /* storage blocked: nothing to clear */
  }
}

/** window.localStorage, or null where it cannot be reached (SSR, blocked). */
export function browserRefStorage(): RefStorage | null {
  try {
    return typeof window !== "undefined" ? window.localStorage : null;
  } catch {
    return null;
  }
}

/** Reads ?ref= from a query string and remembers it; the code or "". */
export function captureReferralFromSearch(search: string, storage: RefStorage | null | undefined, now = Date.now()): string {
  let ref: string | null = null;
  try {
    ref = new URLSearchParams(search).get("ref");
  } catch {
    return "";
  }
  const code = normalizeReferralCode(ref);
  if (code) rememberReferralCode(storage, code, now);
  return code;
}
