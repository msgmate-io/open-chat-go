# Coding interaction memory (ci#1668)

Hive-mind tools exist on supervising development bots, but coding lanes re-discovered
architecture, conventions, sandbox quirks and prior decisions on every ticket.
`backend/codermemory` is the host-side half of the fix: the private `hive_mind`
integration keeps storage and semantic search (see `AGENTS.md`), while the host
owns the record schema, reference lookup, digest rendering, privacy scoping,
context-packet wiring and telemetry.

## What a completed coding interaction records

| field | meaning |
| --- | --- |
| `id` | citable record id, e.g. `ci#1668@open-chat-go` |
| `ticket_ref` | tracker reference, e.g. `msgmate-io/open-chat-go-ci#1668` |
| `pr_ref` | pull request reference, e.g. `open-chat/open-chat-go#2103` |
| `repo` | `owner/name` of the workspace remote |
| `area` | coarse area key used for area lookups, e.g. `backend/codercontext` |
| `summary` | one-line outcome (≤ 400 bytes) |
| `touched_files` | paths the interaction changed |
| `decisions` | decisions a successor must not re-litigate |
| `test_commands` | verification commands that actually worked |
| `pitfalls` | known traps (setup quirks, untracked checkouts, flaky suites) |
| `follow_ups` | deferred items |
| `outcome` | `merged` / `closed` / `abandoned` |
| `visibility`, `org` | privacy scope (`public` or `internal` + owning org) |
| `tokens_before`, `tokens_after` | optional run measurement for the before/after sample |

Records are normalised and redacted before they are stored or published: a field
that contains credential material is dropped wholesale (`[redacted]`), so no
digest can ever carry a token, a kubeconfig or a password.

## Read surface

* `hive_mind_coding_search` — one lookup answering both reference lookups
  (`ticket`, `pr`, bare `#42`/`1668`) and semantic/keyword lookups (`text`), plus
  `area`, `repo` and `files` filters. The local index answers offline; the hive
  mind contributes semantic hits. Results are scored, deduplicated and capped.
* `hive_mind_coding_digest` — compact, cited digest (id, summary, PR, files,
  decisions, pitfalls, tests) instead of a full transcript, bounded by
  `DefaultMaxDigestBytes` and `DefaultMaxDigestRecords`.
* `hive_mind_coding_record` — writes a completion record and observes it to the
  hive mind.

A lookup miss is not an error: it renders `prior coding interactions: none
recorded for this area yet.`, telling the lane to explore normally.

## Context packet

`codermemory.PacketContext(base, digest, maxBytes)` appends the digest to the
coder workspace context block. The digest — never the workspace/git state —
absorbs the overflow, so the packet stays inside its byte budget and a truncated
digest keeps its citation header.

## Telemetry

`Index.Stats()` counts `records_written`, `records_rejected`, `lookups`,
`hits`, `misses`, `digests`, `digest_bytes` and `remote_errors`. A lane that
records 0 interactions or looks up 0 times is visible as such, and the
`tokens_before`/`tokens_after` fields carry the before/after overhead sample.
