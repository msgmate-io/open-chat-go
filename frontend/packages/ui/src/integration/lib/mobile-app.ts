export type MobileServerConfig = {
  id: string;
  label: string;
  upstreamUrl: string;
  routeApiWsToUpstream: boolean;
  runtimeEnv: Record<string, string>;
  isAuthenticated?: boolean;
  hasOpencodeConfig?: boolean;
  opencodeConfigName?: string;
  opencodeConfigUpdatedAtUnix?: number;
};

export type MobileAppConfig = {
  servers: MobileServerConfig[];
  activeServerId: string;
};

type MobileBridge = {
  isMobileApp?: () => boolean;
  isDeviceOnline?: () => boolean;
  getConfig?: () => string;
  applyConfig?: (upstreamUrl: string, routeApiWsToUpstream: boolean) => string;
  addServer?: (
    url: string,
    label: string,
    routeApiWsToUpstream: boolean,
    runtimeEnvJson: string,
  ) => string;
  setActiveServer?: (serverId: string) => string;
  setServerRuntimeEnv?: (serverId: string, runtimeEnvJson: string) => string;
  getServerLogs?: (serverId: string, maxLines: number) => string;
  removeServer?: (serverId: string) => string;
  selectServerOpencodeConfig?: (serverId: string) => string;
  clearServerOpencodeConfig?: (serverId: string) => string;
  updateServer?: (
    serverId: string,
    url: string,
    label: string,
    routeApiWsToUpstream: boolean,
    runtimeEnvJson: string,
  ) => string;
  restartServer?: (serverId: string) => string;
  getServerOpencodeConfig?: (serverId: string, maxChars: number) => string;
  resetServerData?: (serverId: string) => string;
  backupServerData?: (serverId: string) => string;
  getPendingJsonImports?: () => string;
  applyPendingJsonImportAsDefault?: (index: number) => string;
  registerPendingJsonImportAsServer?: (index: number) => string;
  clearPendingJsonImports?: () => string;
  getRuntimeErrorState?: () => string;
  clearRuntimeErrorState?: () => string;
  retryActiveServerStart?: () => string;
  getPendingSharedItems?: () => string;
  readPendingSharedFileBase64?: (index: number, maxBytes: number) => string;
  clearPendingSharedItems?: () => string;
};

export type PendingMobileSharedItemKind = "file" | "link" | "text";

export type PendingMobileSharedItem = {
  index: number;
  name: string;
  mimeType: string;
  size: number;
  kind: PendingMobileSharedItemKind;
  text: string;
  isImage: boolean;
};

export type MobileSharedFileContent = {
  ok: boolean;
  data?: string;
  name?: string;
  mimeType?: string;
  size?: number;
  message?: string;
};

export type PendingMobileJsonImport = {
  index: number;
  fileName: string;
  previewContent: string;
  hostUrl: string;
  parseError?: string;
  wasPreviewTruncated: boolean;
  canSetAsDefault: boolean;
  canApply: boolean;
};

export type MobileRuntimeErrorState = {
  source: string;
  message: string;
  serverId: string;
  serverLabel: string;
  upstreamUrl: string;
  failingUrl: string;
  webErrorCode?: number;
  happenedAtUnixMs: number;
};

declare global {
  interface Window {
    OpenChatMobileBridge?: MobileBridge;
  }
}

const defaultConfig: MobileAppConfig = {
  servers: [
    {
      id: "local-server",
      label: "Local app server",
      upstreamUrl: "http://localhost:1984",
      routeApiWsToUpstream: false,
      runtimeEnv: {},
    },
    {
      id: "msgmate-default",
      label: "msgmate.io",
      upstreamUrl: "https://msgmate.io",
      routeApiWsToUpstream: true,
      runtimeEnv: {},
    },
  ],
  activeServerId: "msgmate-default",
};

export function isMobileAppRuntime(): boolean {
  if (typeof window === "undefined") {
    return false;
  }
  const userAgent = window.navigator?.userAgent ?? "";
  const isAndroidWebView = /Android/i.test(userAgent) && /\bwv\b/i.test(userAgent);
  if (!isAndroidWebView) {
    return false;
  }
  return Boolean(window.OpenChatMobileBridge?.isMobileApp?.());
}

// The desktop shell hosts the same UI as the Android app: a native window that
// loads the embedded runtime from loopback. It marks the first navigation with
// ?native=desktop and a one-time host token; both are persisted here so client
// side routing keeps recognising the runtime.
const DESKTOP_RUNTIME_KEY = "openchat.native.runtime";
const DESKTOP_TOKEN_KEY = "openchat.native.token";

let desktopConfigCache: MobileAppConfig | null = null;

function bootstrapDesktopRuntime(): void {
  if (typeof window === "undefined") {
    return;
  }
  try {
    const params = new URLSearchParams(window.location.search);
    if (params.get("native") === "desktop") {
      window.localStorage.setItem(DESKTOP_RUNTIME_KEY, "desktop");
      const token = params.get("hostToken");
      if (token) {
        window.sessionStorage.setItem(DESKTOP_TOKEN_KEY, token);
      }
      // Drop the token from the visible URL and history entry; the frontend
      // keeps it in sessionStorage for the host API calls.
      params.delete("hostToken");
      params.delete("native");
      const query = params.toString();
      window.history.replaceState(
        {},
        "",
        `${window.location.pathname}${query ? `?${query}` : ""}${window.location.hash}`,
      );
    }
  } catch {
    // Storage/history can be unavailable in restricted webviews; the runtime
    // then simply stays in web mode.
  }
}

export function isDesktopAppRuntime(): boolean {
  if (typeof window === "undefined") {
    return false;
  }
  bootstrapDesktopRuntime();
  try {
    return window.localStorage.getItem(DESKTOP_RUNTIME_KEY) === "desktop";
  } catch {
    return false;
  }
}

// isNativeAppRuntime is true for every bundled shell (Android and desktop).
export function isNativeAppRuntime(): boolean {
  return isMobileAppRuntime() || isDesktopAppRuntime();
}

function desktopHostToken(): string {
  if (typeof window === "undefined") {
    return "";
  }
  try {
    return window.sessionStorage.getItem(DESKTOP_TOKEN_KEY) || "";
  } catch {
    return "";
  }
}

async function hostRequest<T = Record<string, unknown>>(
  method: string,
  path: string,
  body?: unknown,
): Promise<T & { ok?: boolean; message?: string }> {
  try {
    const response = await fetch(`/__openchat_host/v1${path}`, {
      method,
      credentials: "same-origin",
      headers: {
        Accept: "application/json",
        "Content-Type": "application/json",
        "X-OpenChat-Host-Token": desktopHostToken(),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    return (await response.json()) as T & { ok?: boolean; message?: string };
  } catch (error) {
    return {
      ok: false,
      message: error instanceof Error ? error.message : "Native host unavailable",
    } as T & { ok?: boolean; message?: string };
  }
}

function reloadDesktopWindow(): void {
  if (typeof window === "undefined") {
    return;
  }
  window.setTimeout(() => window.location.reload(), 250);
}

// loadNativeAppConfig refreshes the cached configuration. Mobile reads its
// native bridge synchronously; desktop asks the loopback host API.
export async function loadNativeAppConfig(): Promise<MobileAppConfig> {
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest<Partial<MobileAppConfig>>("GET", "/config");
    const parsed = parseMobileAppConfigPayload(payload);
    if (parsed.servers.length > 0) {
      desktopConfigCache = parsed;
      return parsed;
    }
    return desktopConfigCache ?? defaultConfig;
  }
  return readMobileAppConfig();
}

export function isDeviceOnlineRuntime(): boolean {
  if (typeof window === "undefined") {
    return true;
  }

  const activeServer = getActiveMobileServerConfig();
  if (activeServer && !activeServer.routeApiWsToUpstream) {
    return true;
  }

  try {
    const mobileCheck = window.OpenChatMobileBridge?.isDeviceOnline;
    if (typeof mobileCheck === "function") {
      return Boolean(mobileCheck());
    }
  } catch {
  }

  return navigator.onLine;
}

export function getActiveMobileServerConfig(): MobileServerConfig | null {
  const config = readMobileAppConfig();
  return config.servers.find((server) => server.id === config.activeServerId) || config.servers[0] || null;
}

export function isMobileServerAuthenticated(server: MobileServerConfig | null | undefined): boolean {
  return Boolean(server && server.isAuthenticated === true);
}

// isMobileServerAuthenticatedWithProbe resolves a server's auth state from the
// native cookie hint plus a live same-origin session probe. The native host
// derives `isAuthenticated` from the WebView cookie jar, which can miss on a
// cold start, when the cookie is committed slightly after the first paint, or
// when a Google-login callback replied through a different code path. The probe
// (`probeActiveMobileServerAuthenticated`) confirms the *active* server's real
// session against `/api/v1/user/self`, so a successful login reliably flips the
// server selector to "Auth" without requiring a background/foreground cycle.
// The probe never *clears* a native positive hint, so a server authenticated in
// a previous session still shows as authenticated before the probe resolves.
export function isMobileServerAuthenticatedWithProbe(
  server: MobileServerConfig | null | undefined,
  activeServerId: string,
  activeServerProbeAuthenticated: boolean,
): boolean {
  if (!server) {
    return false;
  }
  if (server.isAuthenticated === true) {
    return true;
  }
  return activeServerProbeAuthenticated && server.id === activeServerId;
}

// A per-server map of the last live-probe result. Unlike a single active-server
// flag, this keeps each server's own last-known auth state, so switching servers
// no longer has to re-derive (and briefly blank) another server's badge.
export type MobileServerAuthProbeState = Record<string, boolean | undefined>;

// resolveMobileServerAuthenticated combines a server's native cookie hint with
// its own live-probe result. The native host derives `isAuthenticated` from the
// WebView cookie jar, which can miss on a cold start or when a Google-login
// callback replied through a different path; the per-server probe covers that.
export function resolveMobileServerAuthenticated(
  server: MobileServerConfig | null | undefined,
  probeState: MobileServerAuthProbeState,
): boolean {
  if (!server) {
    return false;
  }
  if (server.isAuthenticated === true) {
    return true;
  }
  return probeState[server.id] === true;
}

// recordMobileServerAuthProbe stores a probe result for one server. A
// known-authenticated server is sticky: a transient probe failure (the runtime
// proxy restarts during a server switch, or the share sheet resumes and races
// the session cookie commit) must not flip a server that was authenticated
// moments before back to "No auth". A later successful probe still confirms it,
// so the state self-heals on the next focus/switch probe.
export function recordMobileServerAuthProbe(
  state: MobileServerAuthProbeState,
  serverId: string,
  authenticated: boolean,
): MobileServerAuthProbeState {
  if (!serverId) {
    return state;
  }
  if (state[serverId] === true && !authenticated) {
    return state;
  }
  if (state[serverId] === authenticated) {
    return state;
  }
  return { ...state, [serverId]: authenticated };
}

// probeActiveMobileServerAuthenticated performs a lightweight same-origin probe
// of the currently active server's session. In the native app the WebView is
// fronted by the local runtime proxy, so `/api/v1/user/self` is rewritten to the
// active upstream and answers 200 only when a valid session cookie is present.
export async function probeActiveMobileServerAuthenticated(): Promise<boolean> {
  if (typeof window === "undefined") {
    return false;
  }
  try {
    const response = await fetch("/api/v1/user/self", {
      credentials: "include",
      headers: { Accept: "application/json" },
    });
    return response.ok;
  } catch {
    return false;
  }
}

export type MobileServerAuthSelection = {
  active: MobileServerConfig | null;
  activeIsAuthenticated: boolean;
  authenticated: MobileServerConfig[];
  recommended: MobileServerConfig | null;
};

// resolveMobileServerAuthSelection inspects the native server config and picks
// the server the share flow should use. "Already authenticated" servers are
// identified from the persisted session cookie the native host reads out of the
// WebView jar (not an ephemeral in-memory flag), so a server authenticated in a
// previous session stays selected. When the active server is not authenticated
// but another one is, `recommended` points at it so the caller can switch.
export function resolveMobileServerAuthSelection(config: MobileAppConfig): MobileServerAuthSelection {
  const active =
    config.servers.find((server) => server.id === config.activeServerId) || config.servers[0] || null;
  const authenticated = config.servers.filter((server) => isMobileServerAuthenticated(server));
  const activeIsAuthenticated = isMobileServerAuthenticated(active);
  return {
    active,
    activeIsAuthenticated,
    authenticated,
    recommended: activeIsAuthenticated ? active : authenticated[0] || null,
  };
}

function parseMobileAppConfigPayload(parsed: Partial<MobileAppConfig>): MobileAppConfig {
  const servers = Array.isArray(parsed.servers)
    ? parsed.servers
        .map((server) => {
          if (!server || typeof server !== "object") {
            return null;
          }
          const candidate = server as Partial<MobileServerConfig>;
          if (
            typeof candidate.id !== "string" ||
            typeof candidate.label !== "string" ||
            typeof candidate.upstreamUrl !== "string" ||
            typeof candidate.routeApiWsToUpstream !== "boolean"
          ) {
            return null;
          }
          const opencodeConfigName =
            typeof (candidate as { opencodeConfigName?: unknown }).opencodeConfigName === "string"
              ? String((candidate as { opencodeConfigName?: string }).opencodeConfigName).trim()
              : "";
          const opencodeConfigPath =
            typeof (candidate as { opencodeConfigPath?: unknown }).opencodeConfigPath === "string"
              ? String((candidate as { opencodeConfigPath?: string }).opencodeConfigPath).trim()
              : "";
          return {
            id: candidate.id.trim(),
            label: candidate.label.trim() || candidate.upstreamUrl.trim(),
            upstreamUrl: candidate.upstreamUrl.trim(),
            routeApiWsToUpstream: candidate.routeApiWsToUpstream,
            runtimeEnv: parseRuntimeEnv((candidate as { runtimeEnv?: unknown }).runtimeEnv),
            isAuthenticated:
              typeof (candidate as { isAuthenticated?: unknown }).isAuthenticated === "boolean"
                ? Boolean((candidate as { isAuthenticated?: unknown }).isAuthenticated)
                : undefined,
            hasOpencodeConfig:
              typeof (candidate as { hasOpencodeConfig?: unknown }).hasOpencodeConfig === "boolean"
                ? Boolean((candidate as { hasOpencodeConfig?: unknown }).hasOpencodeConfig)
                : Boolean(opencodeConfigName || opencodeConfigPath),
            opencodeConfigName: opencodeConfigName || undefined,
            opencodeConfigUpdatedAtUnix:
              typeof (candidate as { opencodeConfigUpdatedAtUnix?: unknown }).opencodeConfigUpdatedAtUnix === "number"
                ? Number((candidate as { opencodeConfigUpdatedAtUnix?: number }).opencodeConfigUpdatedAtUnix)
                : undefined,
          };
        })
        .filter((server): server is MobileServerConfig => {
          return Boolean(server?.id && server.upstreamUrl);
        })
    : [];

  if (servers.length === 0) {
    return defaultConfig;
  }

  const activeServerId =
    typeof parsed.activeServerId === "string" &&
    servers.some((server) => server.id === parsed.activeServerId)
      ? parsed.activeServerId
      : servers[0].id;

  return {
    servers,
    activeServerId,
  };
}

export function readMobileAppConfig(): MobileAppConfig {
  if (typeof window === "undefined") {
    return defaultConfig;
  }
  if (isDesktopAppRuntime()) {
    return desktopConfigCache ?? defaultConfig;
  }
  const raw = window.OpenChatMobileBridge?.getConfig?.();
  if (!raw) {
    return defaultConfig;
  }
  try {
    return parseMobileAppConfigPayload(JSON.parse(raw) as Partial<MobileAppConfig>);
  } catch {
    return defaultConfig;
  }
}

export function applyMobileAppConfig(config: MobileAppConfig): { ok: boolean; message?: string } {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  const activeServer = config.servers.find((server) => server.id === config.activeServerId);
  if (!activeServer) {
    return { ok: false, message: "Active server not found" };
  }
  const raw = window.OpenChatMobileBridge?.applyConfig?.(
    activeServer.upstreamUrl,
    activeServer.routeApiWsToUpstream,
  );
  if (!raw) {
    return { ok: false, message: "Mobile bridge unavailable" };
  }
  try {
    const parsed = JSON.parse(raw) as { ok?: boolean; message?: string };
    return {
      ok: Boolean(parsed.ok),
      message: typeof parsed.message === "string" ? parsed.message : undefined,
    };
  } catch {
    return { ok: false, message: "Invalid mobile bridge response" };
  }
}

type BridgeResult = { ok: boolean; message?: string; serverId?: string };

function parseRuntimeEnv(value: unknown): Record<string, string> {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    return {};
  }

  const entries = Object.entries(value as Record<string, unknown>)
    .map(([key, rawValue]) => {
      const normalizedKey = key.trim().toUpperCase();
      if (!normalizedKey) {
        return null;
      }
      return [normalizedKey, String(rawValue ?? "").trim()] as const;
    })
    .filter((entry): entry is readonly [string, string] => Boolean(entry));

  return Object.fromEntries(entries);
}

function parseBridgeResult(raw: string | undefined): BridgeResult {
  if (!raw) {
    return { ok: false, message: "Mobile bridge unavailable" };
  }
  try {
    const parsed = JSON.parse(raw) as { ok?: boolean; message?: string; serverId?: string };
    return {
      ok: Boolean(parsed.ok),
      message: typeof parsed.message === "string" ? parsed.message : undefined,
      serverId: typeof parsed.serverId === "string" ? parsed.serverId : undefined,
    };
  } catch {
    return { ok: false, message: "Invalid mobile bridge response" };
  }
}

// isActiveNativeServer reports whether a mutation touches the running runtime.
// Desktop reloads the window after such a change because the loopback server
// restarts underneath the page (the Android shell reloads its WebView itself).
function isActiveNativeServer(serverId: string): boolean {
  return readMobileAppConfig().activeServerId === serverId;
}

export async function addMobileServer(
  url: string,
  label: string,
  routeApiWsToUpstream: boolean,
  runtimeEnv: Record<string, string> = {},
): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest<{ serverId?: string }>("POST", "/servers", {
      url,
      label,
      routeApiWsToUpstream,
      runtimeEnv: parseRuntimeEnv(runtimeEnv),
    });
    await loadNativeAppConfig();
    return { ok: Boolean(payload.ok), message: payload.message, serverId: payload.serverId };
  }
  const raw = window.OpenChatMobileBridge?.addServer?.(
    url,
    label,
    routeApiWsToUpstream,
    JSON.stringify(parseRuntimeEnv(runtimeEnv)),
  );
  return parseBridgeResult(raw);
}

export async function setActiveMobileServer(serverId: string): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest("POST", `/servers/${encodeURIComponent(serverId)}/activate`);
    await loadNativeAppConfig();
    if (payload.ok) {
      reloadDesktopWindow();
    }
    return { ok: Boolean(payload.ok), message: payload.message };
  }
  const raw = window.OpenChatMobileBridge?.setActiveServer?.(serverId);
  return parseBridgeResult(raw);
}

export async function removeMobileServer(serverId: string): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const wasActive = isActiveNativeServer(serverId);
    const payload = await hostRequest("DELETE", `/servers/${encodeURIComponent(serverId)}`);
    await loadNativeAppConfig();
    if (payload.ok && wasActive) {
      reloadDesktopWindow();
    }
    return { ok: Boolean(payload.ok), message: payload.message };
  }
  const raw = window.OpenChatMobileBridge?.removeServer?.(serverId);
  return parseBridgeResult(raw);
}

export async function selectMobileServerOpencodeConfig(serverId: string): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const wasActive = isActiveNativeServer(serverId);
    const payload = await hostRequest("POST", `/servers/${encodeURIComponent(serverId)}/opencode-config/pick`);
    await loadNativeAppConfig();
    if (payload.ok && wasActive) {
      reloadDesktopWindow();
    }
    return { ok: Boolean(payload.ok), message: payload.message };
  }
  const raw = window.OpenChatMobileBridge?.selectServerOpencodeConfig?.(serverId);
  return parseBridgeResult(raw);
}

export async function clearMobileServerOpencodeConfig(serverId: string): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const wasActive = isActiveNativeServer(serverId);
    const payload = await hostRequest("DELETE", `/servers/${encodeURIComponent(serverId)}/opencode-config`);
    await loadNativeAppConfig();
    if (payload.ok && wasActive) {
      reloadDesktopWindow();
    }
    return { ok: Boolean(payload.ok), message: payload.message };
  }
  const raw = window.OpenChatMobileBridge?.clearServerOpencodeConfig?.(serverId);
  return parseBridgeResult(raw);
}

export async function setMobileServerRuntimeEnv(
  serverId: string,
  runtimeEnv: Record<string, string>,
): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const wasActive = isActiveNativeServer(serverId);
    const payload = await hostRequest("PUT", `/servers/${encodeURIComponent(serverId)}/runtime-env`, {
      runtimeEnv: parseRuntimeEnv(runtimeEnv),
    });
    await loadNativeAppConfig();
    if (payload.ok && wasActive) {
      reloadDesktopWindow();
    }
    return { ok: Boolean(payload.ok), message: payload.message };
  }
  const raw = window.OpenChatMobileBridge?.setServerRuntimeEnv?.(
    serverId,
    JSON.stringify(parseRuntimeEnv(runtimeEnv)),
  );
  return parseBridgeResult(raw);
}

export async function updateMobileServer(
  serverId: string,
  payload: {
    url: string;
    label: string;
    routeApiWsToUpstream: boolean;
    runtimeEnv: Record<string, string>;
  },
): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const wasActive = isActiveNativeServer(serverId);
    const result = await hostRequest("PATCH", `/servers/${encodeURIComponent(serverId)}`, {
      url: payload.url,
      label: payload.label,
      routeApiWsToUpstream: payload.routeApiWsToUpstream,
      runtimeEnv: parseRuntimeEnv(payload.runtimeEnv),
    });
    await loadNativeAppConfig();
    if (result.ok && wasActive) {
      reloadDesktopWindow();
    }
    return { ok: Boolean(result.ok), message: result.message };
  }
  const raw = window.OpenChatMobileBridge?.updateServer?.(
    serverId,
    payload.url,
    payload.label,
    payload.routeApiWsToUpstream,
    JSON.stringify(parseRuntimeEnv(payload.runtimeEnv)),
  );
  return parseBridgeResult(raw);
}

export async function readMobileServerLogs(
  serverId: string,
  maxLines = 300,
): Promise<{ ok: boolean; logs: string; active: boolean; message?: string }> {
  if (typeof window === "undefined") {
    return { ok: false, logs: "", active: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest<{ logs?: string; active?: boolean }>(
      "GET",
      `/servers/${encodeURIComponent(serverId)}/logs?maxLines=${maxLines}`,
    );
    return {
      ok: Boolean(payload.ok),
      logs: typeof payload.logs === "string" ? payload.logs : "",
      active: Boolean(payload.active),
      message: payload.message,
    };
  }
  const raw = window.OpenChatMobileBridge?.getServerLogs?.(serverId, maxLines);
  if (!raw) {
    return { ok: false, logs: "", active: false, message: "Mobile bridge unavailable" };
  }
  try {
    const parsed = JSON.parse(raw) as {
      ok?: boolean;
      logs?: string;
      active?: boolean;
      message?: string;
    };
    return {
      ok: Boolean(parsed.ok),
      logs: typeof parsed.logs === "string" ? parsed.logs : "",
      active: Boolean(parsed.active),
      message: typeof parsed.message === "string" ? parsed.message : undefined,
    };
  } catch {
    return { ok: false, logs: "", active: false, message: "Invalid mobile bridge response" };
  }
}

export async function restartMobileServer(serverId: string): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest("POST", `/servers/${encodeURIComponent(serverId)}/restart`);
    await loadNativeAppConfig();
    if (payload.ok) {
      reloadDesktopWindow();
    }
    return { ok: Boolean(payload.ok), message: payload.message };
  }
  const raw = window.OpenChatMobileBridge?.restartServer?.(serverId);
  return parseBridgeResult(raw);
}

export async function resetMobileServerData(serverId: string): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest("POST", `/servers/${encodeURIComponent(serverId)}/reset`);
    await loadNativeAppConfig();
    if (payload.ok) {
      reloadDesktopWindow();
    }
    return { ok: Boolean(payload.ok), message: payload.message };
  }
  const raw = window.OpenChatMobileBridge?.resetServerData?.(serverId);
  return parseBridgeResult(raw);
}

export async function backupMobileServerData(serverId: string): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest("POST", `/servers/${encodeURIComponent(serverId)}/backup`);
    return { ok: Boolean(payload.ok), message: payload.message };
  }
  const raw = window.OpenChatMobileBridge?.backupServerData?.(serverId);
  return parseBridgeResult(raw);
}

export async function readMobileServerOpencodeConfig(
  serverId: string,
  maxChars = 200000,
): Promise<{ ok: boolean; content?: string; fileName?: string; truncated?: boolean; message?: string }> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest<{ content?: string; fileName?: string; truncated?: boolean }>(
      "GET",
      `/servers/${encodeURIComponent(serverId)}/opencode-config?maxChars=${maxChars}`,
    );
    return {
      ok: Boolean(payload.ok),
      content: typeof payload.content === "string" ? payload.content : undefined,
      fileName: typeof payload.fileName === "string" ? payload.fileName : undefined,
      truncated: typeof payload.truncated === "boolean" ? payload.truncated : undefined,
      message: payload.message,
    };
  }
  const raw = window.OpenChatMobileBridge?.getServerOpencodeConfig?.(serverId, maxChars);
  if (!raw) {
    return { ok: false, message: "Mobile bridge unavailable" };
  }

  try {
    const parsed = JSON.parse(raw) as {
      ok?: boolean;
      content?: string;
      fileName?: string;
      truncated?: boolean;
      message?: string;
    };
    return {
      ok: Boolean(parsed.ok),
      content: typeof parsed.content === "string" ? parsed.content : undefined,
      fileName: typeof parsed.fileName === "string" ? parsed.fileName : undefined,
      truncated: typeof parsed.truncated === "boolean" ? parsed.truncated : undefined,
      message: typeof parsed.message === "string" ? parsed.message : undefined,
    };
  } catch {
    return { ok: false, message: "Invalid mobile bridge response" };
  }
}

export function readPendingMobileJsonImports(): {
  ok: boolean;
  items: PendingMobileJsonImport[];
  message?: string;
} {
  if (typeof window === "undefined") {
    return { ok: false, items: [], message: "Unavailable in SSR" };
  }
  const raw = window.OpenChatMobileBridge?.getPendingJsonImports?.();
  if (!raw) {
    return { ok: false, items: [], message: "Mobile bridge unavailable" };
  }

  try {
    const parsed = JSON.parse(raw) as {
      ok?: boolean;
      message?: string;
      items?: Array<{
        index?: unknown;
        fileName?: unknown;
        previewContent?: unknown;
        hostUrl?: unknown;
        parseError?: unknown;
        wasPreviewTruncated?: unknown;
        canSetAsDefault?: unknown;
        canApply?: unknown;
      }>;
    };

    const items = Array.isArray(parsed.items)
      ? parsed.items
          .map((item) => {
            if (!item || typeof item !== "object") {
              return null;
            }
            const index = typeof item.index === "number" ? item.index : -1;
            const fileName = typeof item.fileName === "string" ? item.fileName.trim() : "";
            if (index < 0 || !fileName) {
              return null;
            }

            return {
              index,
              fileName,
              previewContent: typeof item.previewContent === "string" ? item.previewContent : "",
              hostUrl: typeof item.hostUrl === "string" ? item.hostUrl.trim() : "",
              parseError:
                typeof item.parseError === "string" && item.parseError.trim()
                  ? item.parseError.trim()
                  : undefined,
              wasPreviewTruncated: Boolean(item.wasPreviewTruncated),
              canSetAsDefault: Boolean(item.canSetAsDefault),
              canApply: Boolean(item.canApply),
            } satisfies PendingMobileJsonImport;
          })
          .filter((item): item is PendingMobileJsonImport => Boolean(item))
      : [];

    return {
      ok: Boolean(parsed.ok),
      items,
      message: typeof parsed.message === "string" ? parsed.message : undefined,
    };
  } catch {
    return { ok: false, items: [], message: "Invalid mobile bridge response" };
  }
}

export function applyPendingMobileJsonImportAsDefault(index: number): BridgeResult {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  const raw = window.OpenChatMobileBridge?.applyPendingJsonImportAsDefault?.(index);
  return parseBridgeResult(raw);
}

export function registerPendingMobileJsonImportAsServer(index: number): BridgeResult {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  const raw = window.OpenChatMobileBridge?.registerPendingJsonImportAsServer?.(index);
  return parseBridgeResult(raw);
}

export function clearPendingMobileJsonImports(): BridgeResult {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  const raw = window.OpenChatMobileBridge?.clearPendingJsonImports?.();
  return parseBridgeResult(raw);
}

export async function readMobileRuntimeErrorState(): Promise<{
  ok: boolean;
  hasError: boolean;
  state: MobileRuntimeErrorState | null;
  message?: string;
}> {
  if (typeof window === "undefined") {
    return { ok: false, hasError: false, state: null, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest<{ error?: Record<string, unknown> | null }>(
      "GET",
      "/runtime-error",
    );
    const error = payload.error ?? null;
    return parseRuntimeErrorState(
      error ? { ...error, hasError: true } : null,
      Boolean(payload.ok),
      payload.message,
    );
  }
  const raw = window.OpenChatMobileBridge?.getRuntimeErrorState?.();
  if (!raw) {
    return { ok: false, hasError: false, state: null, message: "Mobile bridge unavailable" };
  }

  try {
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    return parseRuntimeErrorState(parsed, Boolean(parsed.ok));
  } catch {
    return { ok: false, hasError: false, state: null, message: "Invalid mobile bridge response" };
  }
}

function parseRuntimeErrorState(
  parsed: Record<string, unknown> | null,
  ok: boolean,
  fallbackMessage?: string,
): {
  ok: boolean;
  hasError: boolean;
  state: MobileRuntimeErrorState | null;
  message?: string;
} {
  if (!parsed || !parsed.hasError) {
    return { ok, hasError: false, state: null, message: fallbackMessage };
  }

  const source = typeof parsed.source === "string" ? parsed.source.trim() : "unknown";
  const message = typeof parsed.message === "string" ? parsed.message.trim() : "Runtime failed";
  const serverId = typeof parsed.serverId === "string" ? parsed.serverId.trim() : "";
  const serverLabel = typeof parsed.serverLabel === "string" ? parsed.serverLabel.trim() : "";
  const upstreamUrl = typeof parsed.upstreamUrl === "string" ? parsed.upstreamUrl.trim() : "";
  const failingUrl = typeof parsed.failingUrl === "string" ? parsed.failingUrl.trim() : "";
  const happenedAtUnixMs =
    typeof parsed.happenedAtUnixMs === "number" ? parsed.happenedAtUnixMs : Date.now();

  if (!serverId || !upstreamUrl) {
    return { ok: false, hasError: false, state: null, message: "Invalid runtime error state" };
  }

  return {
    ok,
    hasError: true,
    state: {
      source,
      message,
      serverId,
      serverLabel: serverLabel || upstreamUrl,
      upstreamUrl,
      failingUrl,
      webErrorCode: typeof parsed.webErrorCode === "number" ? parsed.webErrorCode : undefined,
      happenedAtUnixMs,
    },
  };
}

export async function clearMobileRuntimeErrorState(): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest("POST", "/runtime-error/clear");
    return { ok: Boolean(payload.ok), message: payload.message };
  }
  const raw = window.OpenChatMobileBridge?.clearRuntimeErrorState?.();
  return parseBridgeResult(raw);
}

export async function retryActiveMobileServerStart(): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest("POST", "/retry");
    await loadNativeAppConfig();
    if (payload.ok) {
      reloadDesktopWindow();
    }
    return { ok: Boolean(payload.ok), message: payload.message };
  }
  const raw = window.OpenChatMobileBridge?.retryActiveServerStart?.();
  return parseBridgeResult(raw);
}

export async function readPendingMobileSharedItems(): Promise<{
  ok: boolean;
  items: PendingMobileSharedItem[];
  message?: string;
}> {
  if (typeof window === "undefined") {
    return { ok: false, items: [], message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest<{ items?: unknown[] }>("GET", "/pending-items");
    return {
      ok: Boolean(payload.ok),
      items: parsePendingSharedItems(payload.items),
      message: payload.message,
    };
  }
  const raw = window.OpenChatMobileBridge?.getPendingSharedItems?.();
  if (!raw) {
    return { ok: false, items: [], message: "Mobile bridge unavailable" };
  }

  try {
    const parsed = JSON.parse(raw) as { ok?: unknown; message?: unknown; items?: unknown[] };
    return {
      ok: Boolean(parsed.ok),
      items: parsePendingSharedItems(parsed.items),
      message: typeof parsed.message === "string" ? parsed.message : undefined,
    };
  } catch {
    return { ok: false, items: [], message: "Invalid mobile bridge response" };
  }
}

function parsePendingSharedItems(raw: unknown): PendingMobileSharedItem[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  return raw
    .map((item) => {
      if (!item || typeof item !== "object") {
        return null;
      }
      const candidate = item as Record<string, unknown>;
      const index = typeof candidate.index === "number" ? candidate.index : -1;
      const name = typeof candidate.name === "string" ? candidate.name.trim() : "";
      if (index < 0 || !name) {
        return null;
      }
      const rawKind = typeof candidate.kind === "string" ? candidate.kind.trim() : "file";
      const kind: PendingMobileSharedItemKind =
        rawKind === "link" || rawKind === "text" ? rawKind : "file";
      return {
        index,
        name,
        mimeType: typeof candidate.mimeType === "string" ? candidate.mimeType.trim() : "",
        size: typeof candidate.size === "number" && candidate.size > 0 ? candidate.size : 0,
        kind,
        text: typeof candidate.text === "string" ? candidate.text : "",
        isImage: Boolean(candidate.isImage),
      } satisfies PendingMobileSharedItem;
    })
    .filter((item): item is PendingMobileSharedItem => Boolean(item));
}

export async function readPendingMobileSharedFileBase64(
  index: number,
  maxBytes = 5 * 1024 * 1024,
): Promise<MobileSharedFileContent> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest<{
      data?: string;
      name?: string;
      mimeType?: string;
      size?: number;
    }>("GET", `/pending-items/${index}/content?maxBytes=${maxBytes}`);
    return {
      ok: Boolean(payload.ok),
      data: typeof payload.data === "string" ? payload.data : undefined,
      name: typeof payload.name === "string" ? payload.name : undefined,
      mimeType: typeof payload.mimeType === "string" ? payload.mimeType : undefined,
      size: typeof payload.size === "number" ? payload.size : undefined,
      message: payload.message,
    };
  }
  const raw = window.OpenChatMobileBridge?.readPendingSharedFileBase64?.(index, maxBytes);
  if (!raw) {
    return { ok: false, message: "Mobile bridge unavailable" };
  }

  try {
    const parsed = JSON.parse(raw) as {
      ok?: unknown;
      data?: unknown;
      name?: unknown;
      mimeType?: unknown;
      size?: unknown;
      message?: unknown;
    };
    return {
      ok: Boolean(parsed.ok),
      data: typeof parsed.data === "string" ? parsed.data : undefined,
      name: typeof parsed.name === "string" ? parsed.name : undefined,
      mimeType: typeof parsed.mimeType === "string" ? parsed.mimeType : undefined,
      size: typeof parsed.size === "number" ? parsed.size : undefined,
      message: typeof parsed.message === "string" ? parsed.message : undefined,
    };
  } catch {
    return { ok: false, message: "Invalid mobile bridge response" };
  }
}

export async function clearPendingMobileSharedItems(): Promise<BridgeResult> {
  if (typeof window === "undefined") {
    return { ok: false, message: "Unavailable in SSR" };
  }
  if (isDesktopAppRuntime()) {
    const payload = await hostRequest("DELETE", "/pending-items");
    return { ok: Boolean(payload.ok), message: payload.message };
  }
  const raw = window.OpenChatMobileBridge?.clearPendingSharedItems?.();
  return parseBridgeResult(raw);
}
