// Google (GSI redirect mode) login endpoint selection for the native clients.
//
// `google.accounts.id.initialize({ ux_mode: "redirect", login_uri })` makes the
// browser POST the Google credential to `login_uri`. The account-management
// integration advertises that URL from the server's point of view, so it always
// names the upstream origin (`https://ci.msgmate.io/...`, `https://msgmate.io/...`).
//
// The native clients (desktop and Android) serve the frontend from a loopback
// origin and proxy `/api` to the configured server. Posting the credential to
// the advertised upstream URL therefore mints the session cookie *on the
// upstream origin*: the flow looks successful (the window lands on the upstream
// chat) but the app's own origin never receives the cookie, so the next app
// start is logged out again.
//
// Posting to the page's own (loopback) origin instead keeps the callback inside
// the app: the local proxy forwards the POST, the integration mints a normal
// session, and the proxy rewrites `Set-Cookie: session_id` into the namespaced
// cookie the app reads. That is the same persistent session a password login
// creates.
//
// Google requires `login_uri` to be an authorized redirect URI of the OAuth
// client, so the loopback callback
// (`http://127.0.0.1:1984/api/v1/integrations/account_management/google/signup/callback`)
// has to be registered once in the Google Cloud console for this to work.

export const GOOGLE_CALLBACK_PATH =
  "/api/v1/integrations/account_management/google/signup/callback"

// isLoopbackHostname reports whether a hostname is a loopback address. Google
// treats loopback redirect URIs specially (http is allowed there), and those
// are exactly the origins the native clients serve the frontend from.
export function isLoopbackHostname(hostname: string | undefined | null): boolean {
  const host = (hostname || "").trim().toLowerCase()
  if (host === "localhost" || host === "127.0.0.1" || host === "::1" || host === "[::1]") {
    return true
  }
  // 127.0.0.0/8 is loopback (RFC 5735); keep the check explicit and IPv4-only.
  return /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(host)
}

// isLoopbackOrigin reports whether an origin string (`scheme://host[:port]`) is
// an http(s) loopback origin.
export function isLoopbackOrigin(origin: string | undefined | null): boolean {
  const raw = (origin || "").trim()
  if (!raw) {
    return false
  }
  try {
    const parsed = new URL(raw)
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
      return false
    }
    return isLoopbackHostname(parsed.hostname)
  } catch {
    return false
  }
}

// resolveGoogleLoginURI picks the URI Google posts the credential to.
//
//   - Web (a public origin): the server-advertised absolute URL, unchanged.
//   - Native app (a loopback origin): the same path on the page's own origin,
//     so the session is minted for the origin the app actually reads.
export function resolveGoogleLoginURI(
  serverLoginURI: string | undefined | null,
  pageOrigin: string | undefined | null,
): string | undefined {
  const serverURI = (serverLoginURI || "").trim()
  if (!serverURI) {
    return undefined
  }
  const origin = (pageOrigin || "").trim()
  if (!isLoopbackOrigin(origin)) {
    return serverURI
  }
  let path = GOOGLE_CALLBACK_PATH
  try {
    // Resolve relative advertisements against the page origin so a relative
    // `google_signup_redirect_url` keeps working too.
    path = new URL(serverURI, `${origin}/`).pathname
  } catch {
    path = GOOGLE_CALLBACK_PATH
  }
  try {
    return new URL(path, `${origin}/`).toString()
  } catch {
    return serverURI
  }
}
