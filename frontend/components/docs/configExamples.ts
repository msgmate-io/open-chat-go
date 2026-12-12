/**
 * Example documents for the Open-Chat configuration guide.
 *
 * One object per example, rendered by `<ConfigExample />` as both YAML and
 * JSON. Keeping the data (not the rendered text) in one place means the two
 * views can never drift apart, and the same objects can be copied into the
 * sandbox config-simulation tests.
 */
export type ConfigExample = {
  id: string
  title: string
  summary?: string
  value: Record<string, unknown>
  /** What the server does with this document, rendered under the block. */
  outcome?: string[]
}

const providerOnly: ConfigExample = {
  id: "provider-env",
  title: "1 · Environment first: the LLM provider",
  summary:
    "The provider credential is an environment variable, not part of the artifact. Everything the server reads from the environment can be supplied by the deployment.",
  value: {
    env: {
      OPENROUTER_API_KEY: "sk-or-v1-...",
      DB_BACKEND: "postgres",
      DB_HOST: "postgres",
      DB_PORT: "5432",
      DB_USER: "openchat",
      DB_PASSWORD: "...",
      DB_NAME: "openchat",
    },
  },
  outcome: [
    "`OPENROUTER_API_KEY` becomes the runtime credential every `openrouter` bot uses.",
    "`DB_*` selects the database; the server fails at boot when they do not resolve.",
  ],
}

const defaultUser: ConfigExample = {
  id: "default-user",
  title: "2 · A default user",
  summary:
    "`bootstrap.users` is idempotent: on every start the server ensures each listed account exists, keeps the password in sync and applies the admin flag. Existing password hashes are not replaced unless `overwrite_if_exists` is set.",
  value: {
    bootstrap: {
      users: [
        {
          username: "admin",
          email: "admin@example.com",
          is_admin: true,
          password: "change-me-before-you-deploy",
        },
        {
          username: "assistant",
          is_automated: true,
          password: "generated-by-the-platform",
        },
      ],
    },
  },
  outcome: [
    "`admin` can sign in at `/login` and reaches the admin surfaces.",
    "`assistant` is marked automated, so it can own bots without a human identity.",
  ],
}

const defaultBot: ConfigExample = {
  id: "default-bot",
  title: "3 · A bot pre-configured for that backend",
  summary:
    "A bot is a user plus a shared configuration: `primary_owner` ties it to a human account, `bot` is the account itself and `default_shared_config` is the backend every chat started with the bot inherits.",
  value: {
    bootstrap: {
      users: [{ username: "admin", email: "admin@example.com", is_admin: true, password: "..." }],
      bots: [
        {
          primary_owner: "admin",
          overwrite_if_exists: true,
          bot: {
            username: "support-bot",
            name: "Support Bot",
            email: "support-bot@example.com",
            is_automated: true,
            password: "generated-by-the-platform",
          },
          default_shared_config: {
            backend: "openrouter",
            model: "deepseek/deepseek-v4.1-flash-1017",
            endpoint: "https://openrouter.ai/api/v1",
            system_prompt: "You are the first-line support assistant. Be concise and cite the docs.",
            tools: ["web_search"],
          },
        },
      ],
    },
  },
  outcome: [
    "The bot appears in the owner's bot list as `support-bot`.",
    "Every new chat with it starts with the `openrouter` / `deepseek/deepseek-v4.1-flash-1017` config and the given system prompt.",
    "`overwrite_if_exists: true` makes the config authoritative on restart; omit it to let admins edit the bot in the UI without the boot overwriting them.",
  ],
}

const anchorsAndFiles: ConfigExample = {
  id: "anchors-and-files",
  title: "4 · Anchors and file references",
  summary:
    "`anchors` keeps long or secret values in one place; `$anchors.<name>` (whole value or embedded) substitutes them. `$file.<path>` reads a text file next to the config, so long prompts and kubeconfigs stay reviewable files instead of inlined strings.",
  value: {
    anchors: {
      "openrouter-key": "sk-or-v1-...",
      "support-prompt": "$file.prompts/support-system-prompt.md",
      "kubeconfig": "$file.kubeconfigs/ci.yaml",
    },
    bootstrap: {
      bots: [
        {
          primary_owner: "admin",
          bot: { username: "support-bot", is_automated: true, password: "..." },
          default_shared_config: {
            backend: "openrouter",
            model: "deepseek/deepseek-v4.1-flash-1017",
            system_prompt: "$anchors.support-prompt",
          },
        },
      ],
    },
    integrations: {
      kubernetes: { kubeconfig: "$anchors.kubeconfig" },
    },
  },
  outcome: [
    "Both `$anchors` and `$file` are resolved before the document is validated.",
    "A missing anchor, an unreadable file, a path escaping the config directory or a cycle fails the boot with the offending name — never a literal marker in the runtime.",
  ],
}

const integrationSettings: ConfigExample = {
  id: "integration-settings",
  title: "5 · Integration settings (public integrations)",
  summary:
    "`integrations.<name>.<key>` maps to an environment variable the integration declares. `mcp` declares `bootstrap_servers` (alias of `OCI_MCP_BOOTSTRAP_SERVERS`) and `bootstrap_default_owners`; an unknown key or unknown integration is rejected at boot.",
  value: {
    integrations: {
      mcp: {
        bootstrap_servers: '[{"name":"files","transport":"stdio","command":["mcp-files"]}]',
        bootstrap_default_owners: "admin",
      },
    },
  },
  outcome: [
    "The MCP integration boots with those servers registered for `admin`.",
    "The same values are visible as `OCI_MCP_BOOTSTRAP_SERVERS` / `OCI_MCP_BOOTSTRAP_DEFAULT_OWNERS` in the effective environment.",
  ],
}

const completeConfig: ConfigExample = {
  id: "complete",
  title: "6 · The complete document",
  summary:
    "A deployable config for a single-node deployment: provider credential, database, one admin, one bot wired to the provider, anchor-managed secrets and a public integration setting.",
  value: {
    env: {
      OPENROUTER_API_KEY: "sk-or-v1-...",
      DB_BACKEND: "sqlite",
      DB_PATH: "/data/open-chat.db",
      HOST: "0.0.0.0",
      PORT: "1984",
    },
    anchors: {
      "support-prompt": "$file.prompts/support-system-prompt.md",
    },
    integrations: {
      mcp: { bootstrap_default_owners: "admin" },
    },
    bootstrap: {
      users: [
        {
          username: "admin",
          email: "admin@example.com",
          is_admin: true,
          password: "change-me-before-you-deploy",
        },
      ],
      bots: [
        {
          primary_owner: "admin",
          overwrite_if_exists: true,
          bot: {
            username: "support-bot",
            name: "Support Bot",
            email: "support-bot@example.com",
            is_automated: true,
            password: "generated-by-the-platform",
          },
          default_shared_config: {
            backend: "openrouter",
            model: "deepseek/deepseek-v4.1-flash-1017",
            endpoint: "https://openrouter.ai/api/v1",
            system_prompt: "$anchors.support-prompt",
            tools: ["web_search"],
          },
        },
      ],
    },
  },
  outcome: [
    "One artifact describes the whole deployment; secrets live behind anchors, long text behind `$file`.",
    "Boot seeds the admin and the bot idempotently, then starts serving with the same values every time.",
  ],
}

const customProvider: ConfigExample = {
  id: "custom-provider",
  title: "Appendix · custom provider registration",
  summary:
    "`providers` registers a backend id the bots can use. Only `api_key`, `api_key_env`, `api_host_env`, `host_env`, `base_url` and `requires_host` are accepted, and inline keys are redacted when the document is read back.",
  value: {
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
      bots: [
        {
          primary_owner: "admin",
          bot: { username: "gateway-bot", is_automated: true, password: "..." },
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

export const configExamples: Record<string, ConfigExample> = {
  [providerOnly.id]: providerOnly,
  [defaultUser.id]: defaultUser,
  [defaultBot.id]: defaultBot,
  [anchorsAndFiles.id]: anchorsAndFiles,
  [integrationSettings.id]: integrationSettings,
  [completeConfig.id]: completeConfig,
  [customProvider.id]: customProvider,
}

export const configExampleList = Object.values(configExamples)
