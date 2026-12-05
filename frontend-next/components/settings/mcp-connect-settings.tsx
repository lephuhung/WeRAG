/* "Connect an agent (MCP)": a person's own MCP tokens and the apps they
 * connected by signing in (OAuth), where their package stands for MCP
 * calls, which knowledge bases an outside agent reaches, and how to plug
 * the address into each MCP client — by sign-in or with a token. Open to every
 * signed-in person, Guests included (the token routes admit them).
 *
 * The token itself is shown once, right after it is created, and lives
 * only in this component's state: never in storage, gone when the page
 * closes. */
"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import { ApiError } from "@/lib/api-client";
import { useAuth, useTenantRole } from "@/lib/auth";
import { useT, type LocaleKey } from "@/lib/i18n";
import { copyToClipboard } from "@/lib/clipboard";
import { formatDateTime } from "@/lib/datetime";
import { userErrorMessage } from "@/lib/user-error";
import { openBilling } from "@/lib/billing-intent";
import { getMyUsage, formatTokens, type UsageSummary } from "@/lib/api/usage";
import {
  MAX_LIVE_MCP_TOKENS,
  createMyMCPToken,
  listMyMCPTokens,
  revokeMyMCPToken,
  type MCPUserToken,
  type MCPUserTokenCreated,
} from "@/lib/api/mcp-tokens";
import {
  listMyMCPConnections,
  revokeMyMCPConnection,
  type MCPConnection,
} from "@/lib/api/mcp-connections";
import {
  MCP_TOKEN_EXPIRY_DAYS,
  agentConnectPrompt,
  antigravityConfig,
  antigravitySignInConfig,
  claudeCodeCommand,
  claudeCodeSignInCommand,
  cursorConfig,
  mcpBearer,
  mcpEndpointURL,
  mcpPackageStatus,
  mcpTokenHint,
  vscodeConfig,
  type MCPPackageReason,
} from "@/lib/mcp-connect";
import { useConfirm } from "@/components/confirm-dialog";
import { useToast } from "@/components/toast";
import { Select } from "@/components/select";
import { IconRefresh } from "@/components/icons";
import { useInModalNav } from "@/components/system/in-modal-nav";
import { ConsolePage } from "@/components/settings/console-page";
import { FieldLabel } from "@/components/settings/field";
import { InfoRow } from "@/components/settings/info-row";
import { Loading } from "@/components/settings/loading";
import { Notice } from "@/components/settings/notice";
import { SectionHeader } from "@/components/settings/section-header";
import { TabStrip } from "@/components/settings/tab-strip";

type ClientTab = "agent" | "claude-code" | "cursor" | "antigravity" | "vscode" | "claude" | "chatgpt";
type Method = "signin" | "token";

const REASON_KEYS: Record<Exclude<MCPPackageReason, "ok">, LocaleKey> = {
  noPackage: "mcpc.refused.noPackage",
  expired: "mcpc.refused.expired",
  noSeat: "mcpc.refused.noSeat",
  limitReached: "mcpc.refused.limitReached",
  dailyCapReached: "mcpc.refused.dailyCapReached",
};

/** The organization flag /auth/me carries (dto.TenantResponse). */
type TenantWithMCP = { name?: string; mcp_member_kb_access?: boolean } | null;

export function MCPConnectSettings() {
  const { t, locale } = useT();
  const auth = useAuth();
  const { isGuest, isTenantAdmin } = useTenantRole();
  const inModalNav = useInModalNav();
  const confirm = useConfirm();
  const toast = useToast();

  const [usage, setUsage] = useState<UsageSummary | null>(null);
  const [tokens, setTokens] = useState<MCPUserToken[] | null>(null);
  const [connections, setConnections] = useState<MCPConnection[] | null>(null);
  const [method, setMethod] = useState<Method>("signin");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [name, setName] = useState("");
  const [nameError, setNameError] = useState("");
  const [expiry, setExpiry] = useState("0");
  const [created, setCreated] = useState<MCPUserTokenCreated | null>(null);
  const [tab, setTab] = useState<ClientTab>("claude-code");
  const [origin, setOrigin] = useState("");

  useEffect(() => setOrigin(window.location.origin), []);

  const load = useCallback(async () => {
    setError("");
    try {
      const [u, list, apps] = await Promise.all([
        getMyUsage().then((r) => r.data),
        listMyMCPTokens(),
        listMyMCPConnections(),
      ]);
      setUsage(u);
      setTokens(list);
      setConnections(apps);
    } catch (e) {
      setError(userErrorMessage(e, t, "mcpc.loadFailed"));
    }
  }, [t]);

  useEffect(() => {
    void load();
  }, [load]);

  const status = useMemo(() => mcpPackageStatus(usage), [usage]);
  const url = origin ? mcpEndpointURL(origin) : "/mcp";
  const token = created?.token ?? null;
  const live = (tokens ?? []).filter((x) => !x.expired).length;
  const tenant = auth.tenant as TenantWithMCP;
  const orgName = (id: number) => auth.memberships.find((m) => Number(m.tenant_id) === id)?.tenant_name ?? "";

  const goBuy = () => {
    if (!inModalNav?.("billing")) openBilling();
  };

  const create = async () => {
    const trimmed = name.trim();
    if (!trimmed) {
      setNameError(t("mcpc.nameRequired"));
      return;
    }
    setNameError("");
    setBusy(true);
    setError("");
    try {
      const tok = await createMyMCPToken(trimmed, Number(expiry));
      setCreated(tok);
      // show the paste-to-agent message for the token just made
      setMethod("token");
      setTab("agent");
      setName("");
      setTokens(await listMyMCPTokens());
    } catch (e) {
      setError(
        e instanceof ApiError && e.status === 409
          ? t("mcpc.limitReached", { n: MAX_LIVE_MCP_TOKENS })
          : userErrorMessage(e, t, "mcpc.createFailed"),
      );
    } finally {
      setBusy(false);
    }
  };

  const revoke = async (row: MCPUserToken) => {
    const ok = await confirm({
      title: t("mcpc.revokeTitle"),
      message: t("mcpc.revokeConfirm", { name: row.name }),
      confirmLabel: t("mcpc.revoke"),
      danger: true,
    });
    if (!ok) return;
    setBusy(true);
    setError("");
    try {
      await revokeMyMCPToken(row.id);
      if (created?.id === row.id) setCreated(null);
      setTokens(await listMyMCPTokens());
      toast.success(t("mcpc.revoked"));
    } catch (e) {
      setError(userErrorMessage(e, t, "mcpc.revokeFailed"));
    } finally {
      setBusy(false);
    }
  };

  const disconnect = async (row: MCPConnection) => {
    const ok = await confirm({
      title: t("mcpc.disconnectTitle"),
      message: t("mcpc.disconnectConfirm", { name: row.client_name }),
      confirmLabel: t("mcpc.disconnect"),
      danger: true,
    });
    if (!ok) return;
    setBusy(true);
    setError("");
    try {
      await revokeMyMCPConnection(row.id);
      setConnections(await listMyMCPConnections());
      toast.success(t("mcpc.disconnected"));
    } catch (e) {
      setError(userErrorMessage(e, t, "mcpc.disconnectFailed"));
    } finally {
      setBusy(false);
    }
  };

  const chooseMethod = (m: Method) => {
    setMethod(m);
    // each method lists its own clients; the token method opens on the
    // paste-to-agent message, sign-in has no token to paste
    if (m === "signin" && (tab === "agent" || tab === "cursor" || tab === "vscode")) setTab("claude-code");
    // Antigravity is in both methods, so it is kept
    if (m === "token" && tab !== "antigravity" && (method !== "token" || tab === "chatgpt")) setTab("agent");
  };

  const copy = async (text: string) => {
    if (await copyToClipboard(text)) toast.success(t("mcpc.copied"));
  };

  // Built on render only: the real token never leaves component state.
  const agentPrompt = (tok: string | null) =>
    agentConnectPrompt({ url, token: tok, locale, rules: t("mcpc.rulesText") });

  const snippet =
    tab === "claude-code"
      ? method === "signin"
        ? claudeCodeSignInCommand(url)
        : claudeCodeCommand(url, token)
      : tab === "antigravity"
        ? method === "signin"
          ? antigravitySignInConfig(url)
          : antigravityConfig(url, token)
        : tab === "cursor"
        ? cursorConfig(url, token)
        : tab === "vscode"
          ? vscodeConfig(url, token)
          : "";

  return (
    <ConsolePage size="form">
      <div className="space-y-8">
        <SectionHeader
          title={t("mcpc.title")}
          subtitle={t("mcpc.subtitle")}
          actions={
            <button type="button" className="btn btn-outline btn-sm" onClick={() => void load()}>
              <IconRefresh className="h-3.5 w-3.5" /> {t("common.refresh")}
            </button>
          }
        />

        <div className="space-y-2 text-[14px] leading-relaxed text-body">
          <p>{t("mcpc.introWhat")}</p>
        </div>

        {error && (
          <Notice
            tone="error"
            action={
              <button type="button" className="btn btn-outline btn-sm" onClick={() => void load()}>
                {t("common.retry")}
              </button>
            }
          >
            {error}
          </Notice>
        )}

        {/* package */}
        <section className="space-y-3">
          <h3 className="title-sm">{t("mcpc.packageTitle")}</h3>
          {/* MCP is in every package: its quota, the ×N charge, and a daily
              cap only when the plan sets one */}
          <p className="text-[14px] leading-relaxed text-body">{t("mcpc.introPrice", { n: status.multiplier })}</p>
          {!usage ? (
            <Loading />
          ) : (
            <>
              {status.enforced && status.reason !== "ok" && (
                <Notice
                  tone="warning"
                  action={
                    <button type="button" className="btn btn-primary btn-sm" onClick={goBuy}>
                      {t("acct.buyPlan")}
                    </button>
                  }
                >
                  {t(REASON_KEYS[status.reason], { cap: formatTokens(status.dailyCap) })}
                </Notice>
              )}
              {status.reason !== "noPackage" && (
                <div className="card divide-y divide-hairline">
                  <InfoRow label={t("mcpc.quota")} desc={t("mcpc.quotaDesc")} className="px-4">
                    <span className="caption text-body">
                      {(usage.entitlement?.limits ?? []).filter((l) => l.limit > 0).length === 0
                        ? t("mcpc.noQuota")
                        : (usage.entitlement?.limits ?? [])
                            .filter((l) => l.limit > 0)
                            .map((l) => {
                              const fmt = (n: number) => (l.metric === "tokens" ? formatTokens(n) : n.toLocaleString());
                              const metric = l.metric === "tokens" ? t("usg.metricTokens") : t("usg.metricQuestions");
                              const period = l.period === "day" ? t("usg.periodDay") : t("usg.periodMonth");
                              return `${fmt(l.used)} / ${fmt(l.limit)} ${metric}/${period}`;
                            })
                            .join(" · ")}
                    </span>
                  </InfoRow>
                  <InfoRow label={t("mcpc.today")} desc="" className="px-4">
                    <span className="caption text-body">
                      {t("mcpc.usageLine", { calls: status.today.calls.toLocaleString(), tokens: formatTokens(status.today.charged) })}
                    </span>
                  </InfoRow>
                  <InfoRow label={t("mcpc.month")} desc="" className="px-4">
                    <span className="caption text-body">
                      {t("mcpc.usageLine", { calls: status.month.calls.toLocaleString(), tokens: formatTokens(status.month.charged) })}
                    </span>
                  </InfoRow>
                  {status.dailyCap > 0 && (
                    <InfoRow label={t("mcpc.dailyCap")} desc={t("mcpc.dailyCapDesc")} className="px-4">
                      <span className="caption text-body">
                        {t("mcpc.dailyCapLine", { cap: formatTokens(status.dailyCap), left: formatTokens(status.leftToday ?? 0) })}
                      </span>
                    </InfoRow>
                  )}
                </div>
              )}
            </>
          )}
        </section>

        {/* scope */}
        <section className="space-y-2">
          <h3 className="title-sm">{t("mcpc.scopeTitle")}</h3>
          <p className="text-[14px] leading-relaxed text-body">{t("mcpc.scopePublic")}</p>
          {!isGuest && tenant && (
            <p className="text-[14px] leading-relaxed text-body">
              {tenant.mcp_member_kb_access
                ? t("mcpc.scopeOrgOn", { org: tenant.name ?? "" })
                : isTenantAdmin
                  ? t("mcpc.scopeOrgOffAdmin", { org: tenant.name ?? "" })
                  : t("mcpc.scopeOrgOff", { org: tenant.name ?? "" })}
            </p>
          )}
        </section>

        {/* tokens */}
        <section className="space-y-3">
          <h3 className="title-sm">{t("mcpc.tokensTitle")}</h3>

          {created && (
            <div className="space-y-2 rounded-xl border border-primary/30 bg-primary/5 p-4">
              <FieldLabel htmlFor="mcp-new-token" className="font-semibold text-primary">
                {t("mcpc.newToken", { name: created.name })}
              </FieldLabel>
              <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
                <input
                  id="mcp-new-token"
                  type="text"
                  readOnly
                  value={created.token}
                  autoComplete="off"
                  spellCheck={false}
                  className="input select-all font-mono text-xs"
                  onFocus={(e) => e.currentTarget.select()}
                />
                <button type="button" className="btn btn-primary btn-sm shrink-0" onClick={() => void copy(created.token)}>
                  {t("common.copy")}
                </button>
              </div>
              <p className="caption font-medium text-warning">{t("mcpc.newTokenOnce")}</p>
              <AgentPromptBlock text={agentPrompt(created.token)} onCopy={copy} />
              <button type="button" className="btn btn-tertiary btn-sm" onClick={() => setCreated(null)}>
                {t("mcpc.newTokenHide")}
              </button>
            </div>
          )}

          {tokens === null ? (
            <Loading />
          ) : tokens.length === 0 ? (
            <p className="caption text-muted">{t("mcpc.noTokens")}</p>
          ) : (
            <ul className="card divide-y divide-hairline">
              {tokens.map((row) => {
                const org = row.tenant_id ? orgName(row.tenant_id) : "";
                return (
                  <li key={row.id} className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="truncate text-[14px] font-medium text-ink">{row.name}</span>
                        <code className="font-mono text-[12px] text-muted">{mcpTokenHint(row.token_hint)}</code>
                        {row.expired && <span className="badge-pill text-[11px] text-error">{t("mcpc.expired")}</span>}
                      </div>
                      <div className="caption mt-0.5 text-muted">
                        {[
                          org && t("mcpc.tokenOrg", { org }),
                          t("mcpc.created", { at: formatDateTime(row.created_at, locale) }),
                          row.last_used_at
                            ? t("mcpc.lastUsed", { at: formatDateTime(row.last_used_at, locale) })
                            : t("mcpc.neverUsed"),
                          row.expires_at
                            ? t(row.expired ? "mcpc.expiredAt" : "mcpc.expiresAt", { at: formatDateTime(row.expires_at, locale) })
                            : t("mcpc.noExpiry"),
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </div>
                    </div>
                    <button
                      type="button"
                      className="btn btn-outline btn-sm shrink-0"
                      disabled={busy}
                      onClick={() => void revoke(row)}
                    >
                      {t("mcpc.revoke")}
                    </button>
                  </li>
                );
              })}
            </ul>
          )}

          <div className="card space-y-3 p-4">
            <div className="title-sm">{t("mcpc.createTitle")}</div>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-[minmax(0,1fr)_12rem]">
              <div>
                <FieldLabel htmlFor="mcp-token-name" required>
                  {t("mcpc.name")}
                </FieldLabel>
                <input
                  id="mcp-token-name"
                  className="input"
                  maxLength={100}
                  aria-required="true"
                  aria-invalid={nameError ? "true" : undefined}
                  placeholder={t("mcpc.namePh")}
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void create();
                  }}
                />
                {nameError && <p className="caption mt-1 text-error">{nameError}</p>}
              </div>
              <div>
                <FieldLabel htmlFor="mcp-token-expiry">{t("mcpc.expiry")}</FieldLabel>
                <Select
                  id="mcp-token-expiry"
                  value={expiry}
                  onChange={setExpiry}
                  options={MCP_TOKEN_EXPIRY_DAYS.map((d) => ({
                    value: String(d),
                    label: d === 0 ? t("mcpc.expiryNever") : t("mcpc.expiryDays", { n: d }),
                  }))}
                />
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-3">
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={busy || live >= MAX_LIVE_MCP_TOKENS}
                onClick={() => void create()}
              >
                {t("mcpc.create")}
              </button>
              <span className="caption text-muted">
                {live >= MAX_LIVE_MCP_TOKENS
                  ? t("mcpc.limitReached", { n: MAX_LIVE_MCP_TOKENS })
                  : t("mcpc.liveCount", { n: live, max: MAX_LIVE_MCP_TOKENS })}
              </span>
            </div>
          </div>
        </section>

        {/* apps connected by sign-in (OAuth) */}
        <section className="space-y-3">
          <h3 className="title-sm">{t("mcpc.connectionsTitle")}</h3>
          <p className="caption text-muted">{t("mcpc.connectionsDesc")}</p>
          {connections === null ? (
            <Loading />
          ) : connections.length === 0 ? (
            <p className="caption text-muted">{t("mcpc.noConnections")}</p>
          ) : (
            <ul className="card divide-y divide-hairline">
              {connections.map((row) => {
                const org = row.tenant_id ? orgName(row.tenant_id) : "";
                return (
                  <li key={row.id} className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
                    <div className="min-w-0 flex-1">
                      <span className="block truncate text-[14px] font-medium text-ink">{row.client_name}</span>
                      <div className="caption mt-0.5 text-muted">
                        {[
                          org && t("mcpc.tokenOrg", { org }),
                          t("mcpc.connectedAt", { at: formatDateTime(row.created_at, locale) }),
                          row.last_used_at
                            ? t("mcpc.lastUsed", { at: formatDateTime(row.last_used_at, locale) })
                            : t("mcpc.neverUsed"),
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </div>
                    </div>
                    <button
                      type="button"
                      className="btn btn-outline btn-sm shrink-0"
                      disabled={busy}
                      onClick={() => void disconnect(row)}
                    >
                      {t("mcpc.disconnect")}
                    </button>
                  </li>
                );
              })}
            </ul>
          )}
        </section>

        {/* connection guide */}
        <section className="space-y-3">
          <h3 className="title-sm">{t("mcpc.guideTitle")}</h3>
          <p className="caption text-muted">{t("mcpc.methodSame")}</p>
          <TabStrip<Method>
            ariaLabel={t("mcpc.guideTitle")}
            value={method}
            onChange={chooseMethod}
            tabs={[
              { id: "signin", label: t("mcpc.methodSignIn") },
              { id: "token", label: t("mcpc.methodToken") },
            ]}
          />
          <p className="caption text-muted">
            {method === "signin"
              ? t("mcpc.signInPublic")
              : token
                ? t("mcpc.guideWithToken")
                : tab === "agent"
                  ? t("mcpc.agentPlaceholder")
                  : t("mcpc.guidePlaceholder")}
          </p>
          <TabStrip<ClientTab>
            ariaLabel={t("mcpc.guideTitle")}
            value={tab}
            onChange={setTab}
            tabs={
              method === "signin"
                ? [
                    { id: "claude-code", label: "Claude Code" },
                    { id: "antigravity", label: "Antigravity" },
                    { id: "claude", label: t("mcpc.tabClaude") },
                    { id: "chatgpt", label: t("mcpc.tabChatGPT") },
                  ]
                : [
                    { id: "agent", label: t("mcpc.tabAgent") },
                    { id: "claude-code", label: "Claude Code" },
                    { id: "cursor", label: "Cursor" },
                    { id: "antigravity", label: "Antigravity" },
                    { id: "vscode", label: "VS Code" },
                    { id: "claude", label: t("mcpc.tabClaude") },
                  ]
            }
          />
          {method === "signin" ? (
            <div className="space-y-2 text-[14px] leading-relaxed text-body">
              {tab === "claude-code" ? (
                <>
                  <p>{t("mcpc.signInClaudeCode")}</p>
                  <CodeBlock text={snippet} onCopy={copy} copyLabel={t("common.copy")} />
                </>
              ) : tab === "antigravity" ? (
                <>
                  <p>{t("mcpc.signInAntigravity")}</p>
                  <p className="caption text-muted">{t("mcpc.antigravityHint")}</p>
                  <CodeBlock text={snippet} onCopy={copy} copyLabel={t("common.copy")} />
                </>
              ) : (
                <>
                  <p>{tab === "chatgpt" ? t("mcpc.signInChatGPT") : t("mcpc.signInClaude")}</p>
                  <CopyRow label={t("mcpc.claudeUrl")} value={url} onCopy={copy} />
                </>
              )}
            </div>
          ) : tab === "agent" ? (
            <div className="space-y-2 text-[14px] leading-relaxed text-body">
              <p>{t("mcpc.agentDesc")}</p>
              <AgentPromptBlock text={agentPrompt(token)} onCopy={copy} />
            </div>
          ) : tab === "claude" ? (
            <div className="space-y-2 text-[14px] leading-relaxed text-body">
              <p>{t("mcpc.claudeSteps")}</p>
              <CopyRow label={t("mcpc.claudeUrl")} value={url} onCopy={copy} />
              <CopyRow label={t("mcpc.claudeHeaderName")} value="Authorization" onCopy={copy} />
              <CopyRow label={t("mcpc.claudeHeaderValue")} value={mcpBearer(token)} onCopy={copy} />
            </div>
          ) : (
            <div className="space-y-2">
              {tab === "antigravity" ? (
                <p className="caption text-muted">{t("mcpc.antigravityHint")}</p>
              ) : (
                tab !== "claude-code" && (
                  <p className="caption text-muted">
                    {t("mcpc.fileHint", { file: tab === "cursor" ? "~/.cursor/mcp.json" : ".vscode/mcp.json" })}
                  </p>
                )
              )}
              <CodeBlock text={snippet} onCopy={copy} copyLabel={t("common.copy")} />
            </div>
          )}
        </section>

        <section className="space-y-3">
          <h3 className="title-sm">{t("mcpc.rulesTitle")}</h3>
          <p className="caption text-muted">{t("mcpc.rulesDesc")}</p>
          <CodeBlock text={t("mcpc.rulesText")} onCopy={copy} copyLabel={t("common.copy")} wrap />
        </section>
      </div>
    </ConsolePage>
  );
}

function CodeBlock({
  text,
  onCopy,
  copyLabel,
  wrap = false,
}: {
  text: string;
  onCopy: (s: string) => void;
  copyLabel: string;
  wrap?: boolean;
}) {
  return (
    <div className="relative">
      <pre
        className={`rounded-md bg-surface-strong p-3 pr-20 font-mono text-[12px] leading-relaxed text-ink ${
          wrap ? "whitespace-pre-wrap break-words" : "overflow-x-auto"
        }`}
      >
        {text}
      </pre>
      <button type="button" className="btn btn-outline btn-sm absolute right-2 top-2" onClick={() => onCopy(text)}>
        {copyLabel}
      </button>
    </div>
  );
}

/** The paste-to-agent message: one primary copy action, a warning, and the
 * text folded away until asked for. */
function AgentPromptBlock({ text, onCopy }: { text: string; onCopy: (s: string) => void }) {
  const { t } = useT();
  const [open, setOpen] = useState(false);
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        <button type="button" className="btn btn-primary btn-sm" onClick={() => onCopy(text)}>
          {t("mcpc.agentCopy")}
        </button>
        <button
          type="button"
          className="btn btn-tertiary btn-sm"
          aria-expanded={open}
          onClick={() => setOpen((v) => !v)}
        >
          {open ? t("mcpc.agentHide") : t("mcpc.agentShow")}
        </button>
      </div>
      <p className="caption text-warning">{t("mcpc.agentWarn")}</p>
      {open && <CodeBlock text={text} onCopy={onCopy} copyLabel={t("common.copy")} wrap />}
    </div>
  );
}

function CopyRow({ label, value, onCopy }: { label: string; value: string; onCopy: (s: string) => void }) {
  const { t } = useT();
  return (
    <div className="flex flex-col gap-1 sm:flex-row sm:items-center sm:gap-3">
      <span className="caption shrink-0 text-muted sm:w-44">{label}</span>
      <code className="min-w-0 flex-1 break-all rounded-md bg-surface-strong px-2 py-1 font-mono text-[12px] text-ink">
        {value}
      </code>
      <button type="button" className="btn btn-outline btn-sm shrink-0 self-start sm:self-auto" onClick={() => onCopy(value)}>
        {t("common.copy")}
      </button>
    </div>
  );
}

export default MCPConnectSettings;
