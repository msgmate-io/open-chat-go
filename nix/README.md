# Nix

First-class Nix packaging for [open-chat](https://git.msgmate.io/open-chat/open-chat-go):
a flake exposing `packages.<system>.open-chat` (and `default`), `apps`, an
overlay and a hardened NixOS module.

Supported systems: `x86_64-linux`, `aarch64-linux`, `x86_64-darwin`,
`aarch64-darwin`.

## Run without installing

```bash
nix run git+https://git.msgmate.io/open-chat/open-chat-go
```

The server then answers on `http://127.0.0.1:1984`. On first start you must
provide admin credentials, e.g.:

```bash
ROOT_CREDENTIALS='admin:Str0ng!Pass' nix run git+https://git.msgmate.io/open-chat/open-chat-go
```

The database defaults to `data.db` in the current directory; Redis runs
embedded by default (`REDIS_MODE=auto` falls back to the embedded instance when
no external Redis is reachable).

## Install

```bash
nix profile install git+https://git.msgmate.io/open-chat/open-chat-go#open-chat
# or from a local checkout
nix build .#open-chat
./result/bin/open-chat --help
```

With the overlay:

```nix
{
  inputs.open-chat.url = "git+https://git.msgmate.io/open-chat/open-chat-go";
  outputs = { nixpkgs, open-chat, ... }: {
    nixpkgs.overlays = [ open-chat.overlays.default ];
    # pkgs.open-chat is now available
  };
}
```

## NixOS

```nix
{
  inputs.open-chat.url = "git+https://git.msgmate.io/open-chat/open-chat-go";

  outputs = { nixpkgs, open-chat, ... }: {
    nixosConfigurations.my-host = nixpkgs.lib.nixosSystem {
      system = "x86_64-linux";
      modules = [
        open-chat.nixosModules.default
        {
          services.open-chat = {
            enable = true;
            host = "0.0.0.0";
            openFirewall = true;
            rootCredentialsFile = "/run/secrets/open-chat-root";
          };
        }
      ];
    };
  };
}
```

`rootCredentialsFile` must be an environment file that the `open-chat` system
user can read and that contains:

```
ROOT_CREDENTIALS=admin:Str0ng!Pass
```

Keep it out of the Nix store (sops-nix, agenix, `systemd.services.*.serviceConfig.LoadCredential`, …).

State is persisted in `/var/lib/open-chat` via systemd's `StateDirectory`; the
unit is hardened (`ProtectSystem=strict`, `NoNewPrivileges`, a restrictive
`SystemCallFilter`, empty capability set, …). The service only needs its state
directory and outbound network access.

### Module options

| Option | Default | Description |
| --- | --- | --- |
| `enable` | `false` | Enable the service. |
| `package` | flake package | open-chat package to use. |
| `host` | `127.0.0.1` | Bind address. |
| `port` | `1984` | Bind port. |
| `dbPath` | `/var/lib/open-chat/data.db` | SQLite database path. |
| `redisMode` | `auto` | `auto`, `embedded` or `external`. |
| `redisUrl` / `redisAddr` / `redisPassword` / `redisDb` | Redis defaults | External Redis connection. |
| `rootCredentialsFile` | `null` | Environment file with `ROOT_CREDENTIALS`. |
| `configFile` | `null` | Optional open-chat JSON/YAML config passed via `--config`. |
| `environment` | `{}` | Extra environment variables (prefer files for secrets). |
| `environmentFiles` | `[]` | Additional `EnvironmentFile`s. |
| `extraArgs` | `[]` | Extra `open-chat server` arguments. |
| `openFirewall` | `false` | Open `port` in the firewall. |

## Why a prebuilt release binary?

The flake packages the official core release asset published on
`https://git.msgmate.io/open-chat/open-chat-go/releases` rather than building Go
from source. The reason is structural:

- `backend/go.mod` no longer hardcodes integrations; they resolve through the
  generated `backend/go.work` workspace. A flake ref such as
  `git+https://git.msgmate.io/open-chat/open-chat-go` fetches a plain source
  tarball **without** submodules or the fetched integration checkouts, so a
  source build would fail to resolve those modules.
- The canonical build (`backend/full_build.sh`) additionally runs the Vike/npm
  frontend build, `swag init`, and the integration manager
  (`openchat-integrations` from `open-chat-go-build-tools`), and some
  integration repositories are private.

The released binary is self-contained: the frontend, `routes.json`, the
swagger spec and integration assets are embedded via `//go:embed`
(`backend/server/routing.go`). On Linux it is dynamically linked against glibc,
which `autoPatchelfHook` rewrites for NixOS.

If you want a from-source build with Nix, do it from a full checkout (with the
public submodules initialised and the integrations fetched via
`openchat-integrations prepare`) and adapt `backend/full_build.sh` into a
`buildGoModule` derivation.

## Updating the pinned release

`nix/update.sh` bumps `nix/package.nix` to a newer release published on
`git.msgmate.io` and refreshes the per-system SRI hashes. It talks to the
Forgejo API only — no `gh` and no GitHub access is required:

```bash
./nix/update.sh                                 # newest published release
./nix/update.sh open-chat-staging-0.0.846       # explicit release tag
./nix/update.sh open-chat-staging-0.0.846 0.0.847   # tag + asset version
```

Authentication (only needed for private repositories / rate limits):

```bash
export FORGEJO_TOKEN=...   # git.msgmate.io token with repository read access
```

Without a token, an API request that requires authentication aborts with an
explicit `unauthenticated:` error instead of silently keeping a stale pin.

`nix/verify-pin.sh` checks that the pinned tag actually has assets on
`git.msgmate.io` and that the pinned hashes match them (the Nix workflow runs it
as the "Verify pinned release assets" step). While the core release job
(ci#1620) has not produced assets yet, the script reports
`published=false` and the workflow skips `nix build .#open-chat`; use
`./nix/verify-pin.sh --strict` to make an unpublished pin a hard failure.

Then rebuild:

```bash
nix build .#open-chat
```