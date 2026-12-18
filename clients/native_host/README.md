# native_host

The shared native host core used by the bundled client shells
(`open-chat-go-mobile` today, `open-chat-go-desktop` next).

The package owns everything that is identical on every platform:

- the persisted **server list** (`servers.json`): add/update/remove, built-ins,
  URL normalisation and legacy migration (`config.go`);
- the **supervisor**: starts/stops/restarts the active embedded runtime, one
  SQLite database per server, `MOBILE_SESSION_NAMESPACE` per server, runtime
  env, `opencode` config injection and per-server log buffers (`supervisor.go`);
- **backup/reset** of a server's data (`backup.go`);
- the **host control API** the bundled frontend talks to at
  `/__openchat_host/v1` (`host_api.go`), including auth, server CRUD, native
  file/save dialogs and the OS hand-off buffer (`sharing.go`-style pending
  items in `imports.go`);
- **config import** parsing for `open-chat.json`-style documents (`imports.go`).

The platform shell supplies a `Platform` implementation for native dialogs and
notifications and renders the webview. Nothing in this package knows about
Android, Wails, cookies or windowing.

## Runtime model

Each configured server is either local or proxied:

| `routeApiWsToUpstream` | Behaviour |
| --- | --- |
| `false` | The embedded runtime owns a local SQLite database for that server. |
| `true` | The embedded runtime serves the bundled frontend and reverse-proxies `/api` and `/ws` to `upstreamUrl`, namespacing the session cookie with the server id. |

Only the **active** server runs at a time; switching servers stops the previous
runtime and starts the next on the same loopback port. This matches the mobile
client and keeps the desktop v1 simple.

## Host API

The frontend is served from the same loopback origin as the API, so every call
is a same-origin `fetch` with the `X-OpenChat-Host-Token` header:

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/config` | Server list and active id |
| `POST` | `/servers` | Add a server |
| `PATCH` | `/servers/{id}` | Update a server |
| `DELETE` | `/servers/{id}` | Remove a user server |
| `POST` | `/servers/{id}/activate` | Switch the active runtime |
| `POST` | `/servers/{id}/restart` | Restart (activates first) |
| `GET` | `/servers/{id}/logs?maxLines=` | Per-server log tail |
| `PUT` | `/servers/{id}/runtime-env` | Replace the runtime env |
| `GET/PUT/DELETE` | `/servers/{id}/opencode-config` | Read/attach/clear the config file |
| `POST` | `/servers/{id}/opencode-config/pick` | Open the native file picker |
| `POST` | `/servers/{id}/backup` | Zip the database (native save dialog) |
| `POST` | `/servers/{id}/reset` | Delete local data |
| `GET/POST` | `/runtime-error`, `/runtime-error/clear`, `/retry` | Failure state |
| `GET/POST/DELETE` | `/pending-items` | OS hand-off buffer (share/open-with) |
| `POST` | `/imports/parse` | Validate an imported config document |

## Build and test

This is a standalone Go module (like the mobile client) so it can be linked by
a client repository:

```bash
GOWORK=off go build ./...
GOWORK=off go test ./...
```

It requires the repository's integration checkouts (or the generated
`backend/go.work`) for the backend packages it bootstraps, exactly like
`clients/gomobile` does.
