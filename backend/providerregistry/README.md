# providerregistry

One clean abstraction for "which AI provider is this and how do I reach it".

Historically every provider was hard-coded in a handful of `switch` statements
and env lookups (`OPENAI_API_KEY`, `OPENAI_HOST_URL`, `LITELLM_API_HOST`, ...),
so adding a new OpenAI-compatible backend meant editing several packages. The
registry describes providers declaratively and resolves their endpoint and API
key, so a new provider can be added **without a code change**.

## Registering a custom provider

### 1. From the environment (zero config)

Any `<NAME>_API_KEY` (or `<NAME>_API_HOST` / `<NAME>_API_URL` /
`<NAME>_HOST_URL` / `<NAME>_ENDPOINT`) variable registers provider `<name>`:

```bash
CUSTOM1_API_KEY=sk-...            # provider "custom1"
CUSTOM1_API_HOST=https://llm.example.com/v1
CUSTOM1_API_STYLE=openai          # "openai" (default) or "anthropic"

CUSTOM2_API_KEY=sk-...
CUSTOM2_API_HOST=https://other.example.com/v1
```

Names of built-in providers (`openai`, `openrouter`, `ionos`, `anthropic`,
`litellm`, `msgmate_cluster`) are never treated as custom, so `OPENAI_API_KEY`
keeps configuring the built-in `openai` provider. Names are matched
case-insensitively and `-`, `.` and spaces fold into `_`
(`Custom-1` == `custom_1` == `custom1`).

### 2. From `open-chat.yaml`

Declare the provider up front (name, endpoint, api style, optional
`require_endpoint`) and keep the secret in the environment:

```yaml
providers:
  - name: custom1
    endpoint: https://llm.example.com/v1
    api_style: openai
    require_endpoint: true
    # api_key: ...            # literal keys are supported but discouraged
    api_key_env: [CUSTOM1_API_KEY]
  - name: custom2
    endpoint: https://other.example.com/v1
```

Yaml declarations win over env discovery for the same name. Never commit a
literal `api_key` - reference an env var (or a `$tvault` sealed block) instead.

### 3. Programmatically

```go
reg := providerregistry.New()
_ = reg.Register(providerregistry.Config{
    Name:     "custom1",
    Endpoint: "https://llm.example.com/v1",
    APIKeyEnv: []string{"CUSTOM1_API_KEY"},
})
providerregistry.SetDefault(reg)
```

## Resolution order

Endpoint (first hit wins):

1. `<NAME>_API_HOST`, `<NAME>_HOST_URL`, `<NAME>_API_URL`, `<NAME>_ENDPOINT`
2. the provider's `endpoint_env` list (`OPENAI_HOST_URL`, `LITELLM_API_HOST`, ...)
3. the endpoint from the chat/model config
4. the provider's declared default endpoint

API key (first hit wins):

1. `<NAME>_API_KEY`
2. the provider's `api_key_env` list
3. the key from the model config
4. the provider's literal `api_key`

Custom providers are consulted first by callers, so they always win over a
built-in provider that would otherwise claim the name. `Provider.String()`
redacts the key, so descriptors are safe to log.

## Wiring

`Main()` installs the process-wide registry at startup
(`applyProviderRegistryConfig`): built-ins, then env discovery, then the
`providers:` block of `open-chat.yaml`. `providerregistry.Default()` lazily
hydrates from the environment for hosts and tests that never call it
explicitly.
