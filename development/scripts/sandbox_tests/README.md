# Sandbox test fragments (private tier)

Sandbox test *definitions* (one directory per test with `tags`, `priority`,
`description`, `prompt.txt`, `setup.sh`, `verify.sh`, `config.json`) live in the
private catalogue `development/ci/sandbox_tests/` (repository
`msgmate-io/open-chat-go-ci`) and are discovered by
`.forgejo/workflows/private-sandbox-tests.yaml`.

Because that catalogue is private, the *reusable logic* a test needs lives here
in the public repository, next to its unit tests, and the private definition is
kept to a three-line wrapper that sources it. That keeps the gate reviewable and
tested in the open while the test only ever runs in the private suite.

Current fragments:

| fragment | private test | purpose |
| --- | --- | --- |
| `prompt_cache_gate.sh` (in `../`) | `msgmate_coder_prompt_cache` (tags `msgmate_coder,coder,private`) | fails when two identical coder runs stop hitting the provider prompt cache (ci#1365) |
| `prompt_cache_pair.sh` (in `../`) | `msgmate_coder_prompt_cache` (same tags) | runs the same coder task twice, writes the `run1/run2` reply + rendered-prefix artefacts the gate and the report need, publishes the observed `cached_tokens / prompt_tokens` ratio and names the likely cause with the prefix diff on failure (ci#1365) |
| `recording_grid_preview.py` (in `../`) | private recording-grid publisher (tag `private`) | renders the marker-delimited private preview comment for the stitched interaction-recording grid and resolves the carrier to update in place: the automatic `[Dev promotion]` PR while one is open, otherwise the recording-preview tracker issue (ci#1476) |
| `lw_host_port.sh` (in `../`) | every `lw_rest_api_*` test (tags `lw,little-world,private`) | allocates a per-run free 127.0.0.1 host port for the Little World stack (the compose file interpolates `${LW_HOST_PORT}`), persists it in a per-scenario state file so the `setup.sh`/`verify.sh` hook processes agree, resolves the published port back via `docker compose port`, and turns a `Bind for 127.0.0.1:18000 failed: port is already allocated` collision into one bounded retry that prunes the project's orphans and re-picks the port (ci#1605) |

Adding a fragment: put the logic in `development/scripts/<name>.sh`, pin it with
`development/scripts/tests/test_<name>.sh`, then have the private `verify.sh`
do `source "$REPO_ROOT/development/scripts/<name>.sh"` and call into it.

The definition is always private: it ships in the private catalogue only. The
ci#1365 definition that used to ship here at
`development/sandbox_tests/msgmate_coder_prompt_cache/` (the only sandbox test in
this repository) now lives at
`sandbox_tests/msgmate_coder_prompt_cache/` in `msgmate-io/open-chat-go-ci`
(ci#1396), with the same test name and tags; its `verify.sh` still only sources
`development/scripts/prompt_cache_gate.sh` and calls `prompt_cache_gate`. This
repository keeps no sandbox-test definitions at all: public sandbox tests only
cover public integrations.
