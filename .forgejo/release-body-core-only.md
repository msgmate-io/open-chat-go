Core-only Open Chat build `__TAG__` (version `__VERSION__`).

This is the **core-only** distribution. The public `core-only` integrations
(`mcp`, `rest_api_tool`, `go_client`, `community_coder`, `community_sandboxes`,
`community_ssh`) are compiled into the
binary. Private/paid integrations are **not** included — use the full private
release if you need those.

This Forgejo release on `git.msgmate.io` is the canonical download; the GitHub
repository is a read-only mirror.

### Downloads

Stable, versioned asset names (`<version>` matches the tag, e.g. `__VERSION__`):

| Platform | Asset |
| --- | --- |
| Linux amd64 | `open-chat-<version>-linux-amd64` |
| Linux arm64 | `open-chat-<version>-linux-arm64` |
| macOS amd64 | `open-chat-<version>-darwin-amd64` |
| macOS arm64 | `open-chat-<version>-darwin-arm64` |
| Windows amd64 | `open-chat-<version>-windows-amd64.exe` |
| Windows arm64 | `open-chat-<version>-windows-arm64.exe` |
| Debian amd64 | `open-chat_<version>_amd64.deb` |
| Debian arm64 | `open-chat_<version>_arm64.deb` |
| AppImage x86_64 | `open-chat-<version>-x86_64.AppImage` |
| AppImage aarch64 | `open-chat-<version>-aarch64.AppImage` |

### Verify your download

Every binary and package below is listed in `SHA256SUMS` (the manifest and the
`code.zip` source archive are not checksummed):

```sh
sha256sum --check --ignore-missing SHA256SUMS   # Linux
shasum -a 256 -c SHA256SUMS                     # macOS
```

### Tag scheme

| Kind | Tag |
| --- | --- |
| Production | `open-chat-<version>` |
| Prerelease / staging | `open-chat-staging-<version>` |
| One-off manual build | `build-<run>` |
