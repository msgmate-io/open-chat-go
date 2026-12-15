/**
 * Example documents for the Open-Chat configuration guide.
 *
 * One object per example, rendered by `<ConfigExample />` as both YAML and
 * JSON. Keeping the data (not the rendered text) in one place means the two
 * views can never drift apart, and the same objects can be copied into the
 * sandbox config-simulation tests.
 *
 * Every entry is a **complete** document: it satisfies the schema on its own
 * (`env` / `integrations` / `bootstrap` / `anchors` / `providers`) and boots a
 * usable deployment for its use case. Structured values (`integrations.*`,
 * `bootstrap.mcp.servers`, ...) are real nested YAML/JSON lists and maps - the
 * loader JSON-encodes them for the integration's runtime env var
 * (`stringifyConfigValue` in backend/main.go), so there is never a reason to
 * embed a JSON string inside YAML.
 */
export type ConfigExample = {
  id: string
  title: string
  summary?: string
  value: Record<string, unknown>
  /** What the server does with this document, rendered under the block. */
  outcome?: string[]
}

const providerEnv = {
  OPENROUTER_API_KEY: "sk-or-v1-...",
}

const adminUser = {
  username: "admin",
  email: "admin@example.com",
  is_admin: true,
  password: "change-me-before-you-deploy1!",
}

const minimal: ConfigExample = {
  id: "minimal",
  title: "Minimal deployment",
  summary:
    "The smallest complete document: SQLite, one admin, the OpenRouter credential and one bot wired to a model. This is the document rendered first on the guide page.",
  value: {
    env: {
      ...providerEnv,
      DB_BACKEND: "sqlite",
      DB_PATH: "/data/open-chat.db",
      HOST: "0.0.0.0",
      PORT: "1984",
    },
    bootstrap: {
      users: [adminUser],
      bots: [
        {
          primary_owner: "admin",
          overwrite_if_exists: true,
          bot: {
            username: "assistant",
            name: "Assistant",
            email: "assistant@example.com",
            password: "generated-by-the-platform1!",
          },
          default_shared_config: {
            backend: "openrouter",
            model: "deepseek/deepseek-v4.1-flash-1017",
            endpoint: "https://openrouter.ai/api/v1",
            system_prompt: "You are a concise, helpful assistant.",
          },
        },
      ],
    },
  },
  outcome: [
    "`admin` is seeded idempotently and can sign in at `/login`.",
    "`assistant` appears in the admin's bot list and every new chat inherits the OpenRouter backend.",
  ],
}

const defaultUser: ConfigExample = {
  id: "default-user",
  title: "Users and service accounts",
  summary:
    "`bootstrap.users` is idempotent: on every start the server ensures each listed account exists, reconciles its attributes and preserves an existing password hash unless the entry explicitly replaces it. `is_automated` marks a human-created service identity that cannot sign in interactively.",
  value: {
    env: {
      ...providerEnv,
      DB_BACKEND: "postgres",
      DB_HOST: "postgres",
      DB_PORT: "5432",
      DB_USER: "openchat",
      DB_PASSWORD: "openchat",
      DB_NAME: "openchat",
    },
    bootstrap: {
      users: [
        adminUser,
        {
          username: "deploy-service",
          email: "deploy-service@example.com",
          is_automated: true,
          password: "generated-by-the-platform1!",
        },
      ],
    },
  },
  outcome: [
    "`admin` can sign in and reaches the admin surfaces.",
    "`deploy-service` is marked automated, so it can own bots without a human identity.",
    "Re-running the same document is safe: attributes reconcile, the stored password hash is kept.",
  ],
}

const botBackend: ConfigExample = {
  id: "bot-backend",
  title: "Bot preconfigured for a backend",
  summary:
    "A bot is a user plus a shared configuration. `primary_owner` ties it to a human account, `bot` is the account itself, and `default_shared_config` is the backend every chat started with the bot inherits.",
  value: {
    env: {
      ...providerEnv,
      DB_BACKEND: "sqlite",
      DB_PATH: "/data/open-chat.db",
    },
    bootstrap: {
      users: [adminUser],
      bots: [
        {
          primary_owner: "admin",
          overwrite_if_exists: true,
          bot: {
            username: "support-bot",
            name: "Support Bot",
            email: "support-bot@example.com",
            password: "generated-by-the-platform1!",
          },
          default_shared_config: {
            backend: "openrouter",
            model: "deepseek/deepseek-v4.1-flash-1017",
            endpoint: "https://openrouter.ai/api/v1",
            system_prompt:
              "You are the first-line support assistant. Be concise and cite the docs.",
            tools: ["web_search"],
          },
        },
      ],
    },
  },
  outcome: [
    "The bot appears in the owner's bot list as `support-bot`.",
    "Every new chat starts with the `openrouter` / `deepseek/deepseek-v4.1-flash-1017` config and the given system prompt.",
    "`overwrite_if_exists: true` makes the document authoritative on restart; omit it to let admins edit the bot in the UI without the boot overwriting them.",
  ],
}

const anchorsAndFiles: ConfigExample = {
  id: "anchors-and-files",
  title: "Anchors and file references",
  summary:
    "`anchors` keeps long or secret values in one place; `$anchors.<name>` substitutes them as a whole value or embedded in a larger string. `$file.<path>` reads a text file next to the config, so prompts and kubeconfigs stay reviewable files instead of inlined strings.",
  value: {
    env: {
      OPENROUTER_API_KEY: "$anchors.openrouter-key",
      DB_BACKEND: "sqlite",
      DB_PATH: "/data/open-chat.db",
    },
    bootstrap: {
      users: [adminUser],
      bots: [
        {
          primary_owner: "admin",
          overwrite_if_exists: true,
          bot: {
            username: "support-bot",
            name: "Support Bot",
            email: "support-bot@example.com",
            password: "generated-by-the-platform1!",
          },
          default_shared_config: {
            backend: "openrouter",
            model: "deepseek/deepseek-v4.1-flash-1017",
            system_prompt: "$anchors.support-prompt",
          },
        },
      ],
    },
    anchors: {
      "openrouter-key": "sk-or-v1-...",
      "support-prompt": "$file.prompts/support-system-prompt.md",
    },
  },
  outcome: [
    "`$anchors` and `$file` are resolved before the document is validated.",
    "A missing anchor, an unreadable file, a path escaping the config directory or a reference cycle fails the boot with the offending name.",
    "The provider credential lives once in `anchors` and feeds `env` and every bot.",
  ],
}

const integrationSettings: ConfigExample = {
  id: "integration-settings",
  title: "Integration settings (MCP)",
  summary:
    "`integrations.<name>.<key>` maps to a runtime variable the integration declares. `mcp` declares `bootstrap_servers` (alias of `OCI_MCP_BOOTSTRAP_SERVERS`) plus `bootstrap_default_owners`; structured values are written as real YAML lists and the loader JSON-encodes them for the env var.",
  value: {
    env: {
      ...providerEnv,
      DB_BACKEND: "sqlite",
      DB_PATH: "/data/open-chat.db",
    },
    integrations: {
      mcp: {
        bootstrap_servers: [
          {
            name: "files",
            transport: "stdio",
            command: ["mcp-files"],
          },
        ],
        bootstrap_default_owners: "admin",
      },
    },
    bootstrap: {
      users: [adminUser],
      bots: [
        {
          primary_owner: "admin",
          overwrite_if_exists: true,
          bot: {
            username: "assistant",
            name: "Assistant",
            email: "assistant@example.com",
            password: "generated-by-the-platform1!",
          },
          default_shared_config: {
            backend: "openrouter",
            model: "deepseek/deepseek-v4.1-flash-1017",
          },
        },
      ],
    },
  },
  outcome: [
    "The MCP integration boots with the `files` server registered for `admin`.",
    "The value is exported as `OCI_MCP_BOOTSTRAP_SERVERS` as a JSON document built from the nested list, not from a hand-written string.",
    "An unknown integration, an unknown key or a key that maps to no declared variable is rejected at boot.",
  ],
}

const mcpServers: ConfigExample = {
  id: "mcp-servers",
  title: "MCP servers via bootstrap",
  summary:
    "Bootstrap data (servers, keys, repositories) lives under `bootstrap`, not under `integrations`. `bootstrap.mcp.owners` grants access and `bootstrap.mcp.servers` registers servers; anchors keep the OAuth client secrets out of the body of the document.",
  value: {
    env: {
      ...providerEnv,
      DB_BACKEND: "sqlite",
      DB_PATH: "/data/open-chat.db",
    },
    bootstrap: {
      users: [adminUser],
      mcp: {
        owners: ["admin"],
        servers: [
          {
            name: "google-drive",
            template: "google_workspace_drive",
            config: {
              auth: {
                client_id: "$anchors.google_client_id",
                client_secret: "$anchors.google_client_secret",
                redirect_uri: "https://chat.example.com/callback",
              },
            },
          },
          {
            name: "google-sheets",
            template: "google_workspace_sheets",
            config: {
              auth: {
                client_id: "$anchors.google_client_id",
                client_secret: "$anchors.google_client_secret",
                redirect_uri: "https://chat.example.com/callback",
              },
            },
          },
        ],
      },
    },
    anchors: {
      google_client_id: "123-abc.apps.googleusercontent.com",
      google_client_secret: "GOCSPX-secret",
    },
  },
  outcome: [
    "Both servers are registered and granted to `admin` on every boot (idempotent).",
    "The OAuth credentials are resolved from `anchors` before the document is validated.",
    "This is the same shape the `bootstrap.mcp` schema test in `backend/open_chat_config_test.go` exercises.",
  ],
}

const customProvider: ConfigExample = {
  id: "custom-provider",
  title: "Custom provider registration",
  summary:
    "`providers` registers a backend id the bots can use. Only `api_key`, `api_key_env`, `api_host_env`, `host_env`, `base_url` and `requires_host` are accepted; inline keys are redacted when the document is read back.",
  value: {
    env: {
      OPENROUTER_API_KEY: "sk-or-v1-...",
      DB_BACKEND: "sqlite",
      DB_PATH: "/data/open-chat.db",
    },
    providers: {
      "internal-gateway": {
        base_url: "https://gateway.internal/v1",
        api_key: "$anchors.gateway-key",
        api_key_env: "INTERNAL_GATEWAY_API_KEY",
        requires_host: true,
      },
    },
    anchors: {
      "gateway-key": "sk-internal-...",
    },
    bootstrap: {
      users: [adminUser],
      bots: [
        {
          primary_owner: "admin",
          overwrite_if_exists: true,
          bot: {
            username: "gateway-bot",
            name: "Gateway Bot",
            email: "gateway-bot@example.com",
            password: "generated-by-the-platform1!",
          },
          default_shared_config: {
            backend: "internal-gateway",
            model: "internal/assistant",
            endpoint: "https://gateway.internal/v1",
          },
        },
      ],
    },
  },
  outcome: [
    "Bots can select `internal-gateway` as their `backend` without a code change.",
    "`requires_host: true` forces an explicit `endpoint`/host per bot.",
    "The inline `api_key` appears as `<redacted>` when admins read the document back.",
  ],
}

const serverCliDeployment: ConfigExample = {
  id: "server-cli-deployment",
  title: "Deployment document for open-chat server",
  summary:
    "A complete YAML/JSON document for `open-chat server`: SQLite, the public origin, an admin and a 2FA-enabled user, and one bot. Point `OPEN_CHAT_CONFIG` at the file (or pass it with `--config`) instead of repeating the flags in the process environment.",
  value: {
    env: {
      OPENROUTER_API_KEY: "sk-or-v1-...",
      DB_BACKEND: "sqlite",
      DB_PATH: "/var/lib/open-chat/data.db",
      HOST: "0.0.0.0",
      PORT: "1984",
      PUBLIC_BASE_URL: "https://chat.example.com",
      DEBUG: "false",
    },
    bootstrap: {
      users: [
        adminUser,
        {
          username: "mfa-user",
          password: "$anchors.mfa_user_password",
          email: "mfa-user@example.com",
          two_factor_secret: "JBSWY3DPEHPK3PXP",
          two_factor_recovery_codes: ["11111111", "22222222"],
        },
      ],
      bots: [
        {
          primary_owner: "admin",
          overwrite_if_exists: true,
          bot: {
            username: "assistant",
            name: "Assistant",
            email: "assistant@example.com",
            password: "generated-by-the-platform1!",
          },
          default_shared_config: {
            backend: "openrouter",
            model: "deepseek/deepseek-v4.1-flash-1017",
            endpoint: "https://openrouter.ai/api/v1",
            system_prompt: "You are a helpful assistant.",
          },
        },
      ],
    },
    anchors: {
      mfa_user_password: "change-me-before-you-deploy1!",
    },
  },
  outcome: [
    "`open-chat server --config open-chat.yaml` seeds the admin, the 2FA user and the assistant bot.",
    "The document is validated before the server starts; unknown top-level keys or integration settings fail fast.",
    "Provider credentials stay in `env`/`anchors`, so the same document can be promoted between environments.",
  ],
}

export const configExamples: Record<string, ConfigExample> = {
  [minimal.id]: minimal,
  [defaultUser.id]: defaultUser,
  [botBackend.id]: botBackend,
  [anchorsAndFiles.id]: anchorsAndFiles,
  [integrationSettings.id]: integrationSettings,
  [mcpServers.id]: mcpServers,
  [customProvider.id]: customProvider,
  [serverCliDeployment.id]: serverCliDeployment,
}

export const configExampleList = Object.values(configExamples)

/**
 * Config fragments used by the guide pages. They render through the same
 * YAML/JSON widget as the complete examples, but are intentionally not listed on
 * the examples page because they are not complete documents.
 */
export const configSnippets: Record<string, ConfigExample> = {
  "mfa-bootstrap-users": {
    id: "mfa-bootstrap-users",
    title: "Bootstrap users with 2FA",
    summary:
      "`bootstrap.users` accepts a TOTP secret and recovery codes; the bootstrap definition is authoritative and re-enables 2FA on restart.",
    value: {
      bootstrap: {
        users: [
          {
            username: "mfa-user",
            password: "$anchors.mfa_user_password",
            email: "mfa-user@example.com",
            two_factor_secret: "JBSWY3DPEHPK3PXP",
            two_factor_recovery_codes: ["11111111", "22222222"],
          },
        ],
      },
    },
  },
  "bot-shared-config": {
    id: "bot-shared-config",
    title: "Bot shared generation config",
    summary:
      "The same object is accepted as JSON or YAML by `PUT /api/v1/bots/{identifier}/config`; `temperature` and `max_tokens` are optional generation limits.",
    value: {
      temperature: 0.7,
      max_tokens: 4096,
      model: "deepseek/deepseek-v4.1-flash-1017",
      endpoint: "https://api.deepinfra.com/v1/openai",
      backend: "deepinfra",
      context: 10,
      system_prompt: "You are a helpful assistant.",
    },
  },
  "file-reference": {
    id: "file-reference",
    title: "Referencing a text file",
    summary:
      "`$file.<path>` reads a text file next to the config document. The marker must be the entire value; absolute paths, `../` escapes and missing or binary files fail the boot.",
    value: {
      env: {
        SYSTEM_PROMPT: "$file.prompts/system.md",
      },
    },
  },
  "mcp-bootstrap-servers": {
    id: "mcp-bootstrap-servers",
    title: "MCP integration settings",
    summary:
      "`integrations.<name>.<key>` maps to a runtime variable the integration declares. Structured values stay nested; the loader JSON-encodes them for the integration.",
    value: {
      integrations: {
        mcp: {
          bootstrap_servers: [
            {
              name: "files",
              transport: "stdio",
              command: ["mcp-files"],
            },
          ],
          bootstrap_default_owners: "admin",
        },
      },
    },
  },
  "custom-provider-registration": {
    id: "custom-provider-registration",
    title: "Custom provider registration",
    summary:
      "Register a provider id without a code change. `api_key_env` and `api_host_env` are resolved at runtime; `requires_host` refuses an implicit local fallback.",
    value: {
      providers: {
        "internal-gateway": {
          base_url: "https://gateway.internal/v1",
          api_key: "$anchors.gateway-key",
          api_key_env: "INTERNAL_GATEWAY_API_KEY",
          requires_host: true,
        },
      },
    },
  },
  "self-hosting-providers": {
    id: "self-hosting-providers",
    title: "Self-hosted provider endpoints",
    summary:
      "Built-in and custom providers can be repointed or renamed from the document. Config entries win over built-ins of the same name.",
    value: {
      providers: {
        custom1: {
          api_key_env: "CUSTOM1_API_KEY",
          api_host_env: "CUSTOM1_API_HOST",
          base_url: "https://custom1.internal/v1",
          requires_host: true,
        },
        openai: {
          base_url: "https://openai-gateway.internal/v1",
        },
      },
    },
  },
}
