/* A short device label from a User-Agent string for the sign-in sessions
 * list ("Chrome", "Windows"). Pure: runs under node --test. Unknown parts
 * are "" (the caller words them in the reader's language). */

export type DeviceParts = { browser: string; os: string };

const BROWSERS: [RegExp, string][] = [
  [/\bEdg(e|A|iOS)?\//, "Edge"],
  [/\bOPR\/|\bOpera\b/, "Opera"],
  [/\bcoc_coc_browser\//i, "Cốc Cốc"],
  [/\bSamsungBrowser\//, "Samsung Internet"],
  [/\bFirefox\/|\bFxiOS\//, "Firefox"],
  [/\bChrome\/|\bCriOS\/|\bChromium\//, "Chrome"],
  [/\bVersion\/[\d.]+.*\bSafari\//, "Safari"],
  [/^curl\//, "curl"],
];

const SYSTEMS: [RegExp, string][] = [
  [/\biPhone\b/, "iPhone"],
  [/\biPad\b/, "iPad"],
  [/\bAndroid\b/, "Android"],
  [/\bWindows\b/, "Windows"],
  [/\bCrOS\b/, "ChromeOS"],
  [/\bMac OS X\b|\bMacintosh\b/, "macOS"],
  [/\bLinux\b/, "Linux"],
];

export function deviceParts(userAgent: string): DeviceParts {
  const ua = (userAgent ?? "").trim();
  const browser = BROWSERS.find(([re]) => re.test(ua))?.[1] ?? "";
  const os = SYSTEMS.find(([re]) => re.test(ua))?.[1] ?? "";
  return { browser, os };
}
