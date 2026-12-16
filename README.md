> Development has moved to [`git.msgmate.io`](https://git.msgmate.io/open-chat/open-chat-go) — this is a mirror.

## Open Chat Go

> 17th Generation of Open Chat, written in Go. Without [federation](https://git.msgmate.io/open-chat/open-chat-go) for now; [would love to add it again though](https://blog.t1m.me/blog/designing-a-decentral-vpn-protocol-w-libp2p).

The source of truth is the Forgejo repository
[`open-chat/open-chat-go`](https://git.msgmate.io/open-chat/open-chat-go); the
GitHub mirror is read-only.

- Production: [`msgmate.io`](https://msgmate.io) ( branch [`production`](https://git.msgmate.io/open-chat/open-chat-go/src/branch/production) )
- Staging: [`stage.msgmate.io`](https://stage.msgmate.io) ( branch [`main`](https://git.msgmate.io/open-chat/open-chat-go/src/branch/main) )
- Docs: [`msgmate.io/docs`](https://msgmate.io/docs)
- Getting started: [`msgmate.io/docs#getting-started`](https://msgmate.io/docs#getting-started)
- Development: [`msgmate.io/docs#development`](https://msgmate.io/docs#development)
- API Docs: [`msgmate.io/reference`](https://msgmate.io/reference)
- Design System: [`frontend/packages/ui`](https://git.msgmate.io/open-chat/open-chat-go/src/branch/dev/frontend/packages/ui)

### Integrations & tools

Open-Chat is extended through integrations and tools that live in their own
repositories. See the documentation for how to build, register and grow an
integration, and how to add a custom one:

- [Integration development guide](https://msgmate.io/docs#integration-development)
- [Integrations & Tools reference](https://msgmate.io/docs#integrations)

### Core build binaries

Prebuilt core binaries, `.deb` packages and portable AppImages are published on
the Forgejo release page:
[`git.msgmate.io/open-chat/open-chat-go/releases`](https://git.msgmate.io/open-chat/open-chat-go/releases).

All binaries are built from the public `core-only` integration profile (see
`profiles.core-only` in [`integrations.yaml`](integrations.yaml)). Assets follow
`open-chat-<version>-<os>-<arch>` (`.exe` on Windows) plus
`open-chat-<version>-x86_64.AppImage`, `open-chat-<version>-aarch64.AppImage`
and `open-chat_<version>_{amd64,arm64}.deb`.

Installation, AppImage usage and the Nix flake are documented in
[`docs#install`](https://msgmate.io/docs#install) and
[`nix/README.md`](nix/README.md). GitHub is a read-only mirror: use
`git.msgmate.io` for downloads, issues and pull requests.

### Releases

We release all versions always ( after admin confirmation ):

- PR branches: `open-chat-pr-alpha-release-<version-number>-<commit>`
- Staging `main` are tagged as `open-chat-staging-<version-number>` ( `open-chat-pre-release:latest` )
- Production `production` are released as `open-chat-<version-number>` ( `open-chat:latest` )

#### Core-only downloads

Canonical downloads live on the Forgejo releases page:
[`git.msgmate.io/open-chat/open-chat-go/releases`](https://git.msgmate.io/open-chat/open-chat-go/releases)
(the GitHub mirror is read-only and is not a download source).

Each core-only release contains the public core integrations (`mcp`,
`rest_api_tool`, `go_client`, `community_coder`) compiled into a single binary,
plus a `SHA256SUMS` manifest. Asset names are stable and versioned:

| Platform | Asset |
| --- | --- |
| Linux amd64 / arm64 | `open-chat-<version>-linux-{amd64,arm64}` |
| macOS amd64 / arm64 | `open-chat-<version>-darwin-{amd64,arm64}` |
| Windows amd64 / arm64 | `open-chat-<version>-windows-{amd64,arm64}.exe` |
| Debian amd64 / arm64 | `open-chat_<version>_{amd64,arm64}.deb` |
| AppImage x86_64 / aarch64 | `open-chat-<version>-{x86_64,aarch64}.AppImage` |

`<version>` is the release tag without the `open-chat-` (or
`open-chat-staging-`) prefix. Verify a download with
`sha256sum --check --ignore-missing SHA256SUMS`.

### License

Licensed under the [GNU Affero General Public License v3.0 or later](./LICENSE)
(`AGPL-3.0-or-later`).

See [`SECURITY.md`](./SECURITY.md) for the security policy and how to report
vulnerabilities.

See [`NOTICE`](./NOTICE) and [`COPYRIGHT`](./COPYRIGHT) for the intellectual
property owner, the current licensing draft status, special-licensing
requests, and the copyright-owner exemption covering the proprietary
(private) components. Alternative or commercial licensing can be
investigated on request.
