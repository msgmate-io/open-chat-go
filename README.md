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

### Releases

All builds are published on the Forgejo releases page
[`git.msgmate.io/open-chat/open-chat-go/releases`](https://git.msgmate.io/open-chat/open-chat-go/releases).
That page is the single canonical download source: the GitHub mirror is
read-only and hosts neither artifacts nor a separate download matrix.

- PR branches are tagged `open-chat-pr-alpha-release-<version-number>-<commit>`
- Staging (`main`) is tagged `open-chat-staging-<version-number>` and published as `open-chat-pre-release:latest`
- Production (`production`) is released as `open-chat-<version-number>` and published as `open-chat:latest`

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
