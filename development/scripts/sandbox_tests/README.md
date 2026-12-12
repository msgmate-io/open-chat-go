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

Adding a fragment: put the logic in `development/scripts/<name>.sh`, pin it with
`development/scripts/tests/test_<name>.sh`, then have the private `verify.sh`
do `source "$REPO_ROOT/development/scripts/<name>.sh"` and call into it.

The catalogue-side definition for ci#1365 ships with this repository at
`development/sandbox_tests/msgmate_coder_prompt_cache/` and is vendored into the
private catalogue by copying that directory; its `verify.sh` only sources
`development/scripts/prompt_cache_gate.sh` and calls `prompt_cache_gate`.
