# agent-mongo

Read-only MongoDB CLI for AI agents. Go + cobra on the `lib-agent-*` family
libraries, compiled to standalone binaries.

## Architecture

```
cmd/agent-mongo/main.go        # entry point; version injected via -ldflags
internal/
├── cli/
│   ├── root.go                # lib-agent-cli NewRoot + domain flags -c/--expand/--full
│   ├── usage.go               # top-level LLM reference card
│   ├── mcp.go                 # `mcp` server via lib-agent-mcp (registered last)
│   ├── shared/                # GlobalFlags DTO, WithSession, defaults, RegisterUsage
│   ├── connection/            # connection add/remove/update/list/test/set-default
│   ├── credential/            # credential add (--form dialog)/remove/list/login/logout
│   ├── configcmd/             # config get/set/reset/list-keys — keyDef table
│   ├── database/              # database list/stats
│   ├── collection/            # collection list/schema/indexes/stats
│   └── query/                 # find/get/count/sample/distinct/aggregate, one
│                              #   file each + echo.go (--echo-query)
├── config/                    # ~/.config/agent-mongo/config.json I/O, settings,
│                              #   connection resolution, MCP identity pin
├── credential/                # kinds table (scram, oidc, aws) + __KEYCHAIN__ sentinel
│                              #   store via lib-agent-keyring; AWS sources and
│                              #   aws-vault session; OIDC flows,
│                              #   allowed-hosts policy, device-flow session;
│                              #   protocol client is lib-agent-oauth-client
├── mongo/                     # client factory, databases, collections, indexes,
│                              #   schema inference, query, aggregate; command.go
│                              #   sends find/aggregate as raw commands (maxTimeMS)
├── mongouri/                  # driver-free connection-string parsing: db name,
│                              #   credential split, redaction, host, TLS, options
├── serialize/                 # BSON → JSON-safe (ObjectId→hex, Date→ISO, …)
├── truncation/                # any-string truncation + {field}Length companion
├── ejson/                     # Extended JSON parsing for --filter/--sort/--pipeline
├── errors/                    # fixable_by classification + timeout hints
├── output/                    # lib-agent-output adapters (PrintResult/PrintRaw/PrintList)
└── integration/               # end-to-end tests against a dockerised mongod
```

## Key patterns

- **Family libraries**: `lib-agent-cli` (root scaffolding, XDG paths, creds
  store, secret dialog), `lib-agent-output` (NDJSON wire contract, errors,
  pruning), `lib-agent-keyring` (OS secret store), `lib-agent-mcp` (`mcp`
  command). Prefer these over hand-rolling; agent-sql and lin are the sibling
  reference implementations.
- **Command registration**: each group package exports
  `Register(root, globals)`; leaves read live global flags through the
  `func() *shared.GlobalFlags` closure — never by walking the cobra parent
  chain. The MCP command is registered last so it reflects the full tree.
- **Output contract**: NDJSON records on stdout; list metadata rides on
  `@`-prefixed lines (`@meta`, `@pagination`); `-f json`/`-f yaml` produce a
  `{"data": [...]}` envelope. Data-bearing output goes through
  `output.PrintResult`/`PrintList` (prune + truncate); admin receipts through
  `output.PrintRaw` (prune only). Records whose encoded shape *is* the data are
  built as `serialize.Ordered` (an alias for `lib-agent-output`'s type, so the
  library's walkers recognize it) and printed with `output.PrintListVerbatim` /
  `PrintResultWithMeta` — no prune, no truncate, field order kept. The
  normalizing printers reject an `Ordered` outright rather than half-mangling
  it: order now survives them, but dropped nulls and truncation would still
  turn a real spec into a plausible wrong one. Two such outputs exist — index
  specs, and the `--echo-query` echo built in `internal/cli/query/echo.go`.
  Errors: return them from `RunE` — libcli.Run
  renders `{error, fixable_by, hint}` on stderr once, exit 1. Never pre-print
  errors in commands.
- **Truncation**: any string over `truncation.maxLength` is cut with `…` plus a
  `{field}Length` companion key. Configured process-wide from the root
  pre-run (`--expand`, `--full`, config), applied inside the output helpers.
- **Connection resolution**: `-c` flag > `AGENT_MONGO_CONNECTION` env > config
  default > error listing available aliases. Connections reference named
  credentials; `__KEYCHAIN__` sentinel in config.json means the real values
  live in the OS keychain (service `app.paulie.agent-mongo`, accounts
  `username:<alias>` / `password:<alias>` / `session:<alias>`).
- **Credential kinds**: a credential declares a `kind` (absent reads as
  `scram`). One entry in `internal/credential`'s `kinds` table registers a kind:
  the fields it keeps in the keychain, its validation, the hosts it may
  authenticate to (`allowedHosts`), the driver mechanism only it may drive, and
  its session hooks (`keeps` / `require` / `describe`). `KeepsSession`,
  `RequireSession` and `DescribeSession` are lookups in that table. Code reached
  from a table entry must call the kind's own predicate (`oidcKeepsSession`,
  `awsKeepsSession`) rather than the generic one, or it is an initialization
  cycle.
  Storage, resolution, migration, removal cleanup and the storage-type report
  are all generic over the declared fields, so a kind holding no secret gets
  them for free. `SupportedKinds` derives from the table so it cannot advertise
  a kind nothing drives.
- **OIDC flows**: an `oidc` credential holds a flow, not a secret. `flows` in
  `internal/credential` registers each one (validation, whether its
  allowed-hosts may be widened, how it obtains a token). `environment` leaves
  the driver to read a platform identity; `file` reads a JWT another tool wrote;
  `device` and `browser` log a person in (device code, or auth code + PKCE on
  a loopback redirect) and keep a keychain-backed session that agent-mongo
  refreshes itself, under a per-credential lock — the driver never hands a
  per-process CLI its refresh token and never checks expiry.
- **OIDC safety**: an OIDC connection must use TLS and every host in its seed
  list must be on the credential's allowlist (the driver authenticates to each
  seed, not only the first), checked when a connection is wired up and again
  at connect. The driver applies its own list only to the human flow, so a
  machine flow would otherwise send a platform token wherever the connection
  string named. A device or browser session is additionally bound to the whole seed list
  it was obtained for (`mongouri.HostKey`) and fails closed when either side is
  unknown; its binding is not overridable, unlike the other flows'
  `--allowed-hosts`.
- **AWS IAM**: an `aws` credential holds a source, not a secret. `awsSources`
  in `internal/credential` registers each one. `environment` leaves the driver
  to find the host's own identity; `aws-vault` keeps the temporary keys of a
  `credential login` (which runs `aws-vault export`, fixed argv) in the keychain
  and uses them until they expire. There is no renewal — aws-vault cannot be
  asked not to prompt, so a query never runs it. Three rules hold this together:
  the keys go to the driver as *static* credentials, never as an
  `AWSCredentialsProvider` (the driver chains a provider ahead of its
  environment lookups and falls through on failure, so a failing provider
  authenticates as whoever the host is); an AWS session is keychain-or-nothing,
  written by `saveAWSSession` and never by `storeCredential`'s plaintext
  fallback; and a session records the profile and allowlist it was obtained
  under and is refused once either changes.
- **Mechanism needs its kind**: `MONGODB-AWS` and `MONGODB-OIDC` in a connection
  string are refused unless the connection's credential is of the matching kind
  (`credential.checkMechanism`), because the driver would otherwise run either
  from the URI alone, past the endpoint policy. The policy itself
  (`requireTrustedEndpoint`) is shared: verified TLS — `tlsInsecure` is refused — and
  every seed host on the allowlist. AWS's default list is Atlas only.
- **MCP exposure** (`internal/cli/mcp.go`): only read-only leaves are
  reachable. A named principal's pairing binding `connection=<alias>` becomes
  `AGENT_MONGO_REQUIRE_IDENTITY=1` + `AGENT_MONGO_BOUND_CONNECTION=<alias>` in
  the tool process's environment — never argv, which the caller shapes (a
  trailing `--` turns appended flags positional). Under that gate
  `config.PinnedConnection` resolves to the bound alias, refuses any other
  requested one, and refuses outright when unbound. Any command that picks a
  connection must go through `config.ResolveConnection` (or `ResolveAlias`).
- **Error messages include valid values** so LLMs can self-correct (e.g.
  `Connection "x" not found. Available: local, staging`).
- **BSON serialization** (`internal/serialize`): ObjectId → hex, Date →
  ISO-8601, Binary → base64 (UUID subtype → uuid string), int64 → number when
  ≤2^53-1 else string, Decimal128 → string, Regex → `/pattern/flags`.
- **Read-only safety**: no write operations; `$out`/`$merge` rejected in
  pipelines; results capped at `query.maxDocuments`.
- **Timeouts**: `-t/--timeout` (ms) > config `query.timeout` > 30s, once for
  connecting and once for the command. `shared.WithSession` pings under its own
  budget first (so DNS/TLS/auth never spend the query's time, and connect
  failures are classified as such), then starts a context carrying exactly the
  timeout (no grace: a ctx deadline overrides the client `SetTimeout`, so grace
  would lengthen the server's limit too). The driver derives each command's
  `maxTimeMS` from it. The driver
  never sends `maxTimeMS` on `Collection.Find`/`Aggregate`, so find and
  aggregate go through `Session.runCursor` (`RunCommandCursor`, which forwards
  the URI's read preference/concern). Never use the collection cursor helpers
  for queries. Every data command carries `comment` = the command path;
  connections carry `appName` = `agent-mongo/<version>`.
- **Usage subcommands**: every group has an LLM-optimized `usage` leaf. When
  changing a command's behavior, options, or output shape, update its
  usageText and the top-level card in `internal/cli/usage.go`.
- **LLM-safe secret entry**: `credential add --form` uses
  `lib-agent-cli/dialog`; tests swap the prompter via
  `dialog.SetDefault(&dialogtest.Recorder{...})`.

## Commands

Run `make dev ARGS=usage` for the full command reference. Each command group
also supports `<group> usage` for detailed per-command docs.

## Development

```bash
make build                   # build ./agent-mongo (version from git describe)
make dev ARGS="usage"        # go run
make test                    # unit tests
make test-integration        # end-to-end vs throwaway docker mongo:8
make lint                    # golangci-lint
```

Tests are table-driven stdlib `testing`, no mocking libraries. Config-touching
tests isolate with `t.Setenv("XDG_CONFIG_HOME", t.TempDir())` and
`t.Setenv("AGENT_MONGO_NO_KEYCHAIN", "1")`. Integration tests seed and drop
their own database — never point them at real data.

## Release

Two tag series, and they are not the same thing.

```bash
# Binary release: cross-build, GitHub Release, Homebrew formula, and skill sync
git tag vX.Y.Z && git push origin main vX.Y.Z

# Skill-only republish: no binary release
git tag "skill-v$(git tag --list 'v*' --sort=-v:refname | head -1 | tr -d v)-$(date -u +%Y%m%dT%H%M%SZ)"
```

`v*` triggers `.github/workflows/release.yml` (shared `shhac/homebrew-tap`
go-release workflow) *and* `publish-skill.yml`. `skill-v*` triggers only
`publish-skill.yml` — it does not start with `v`, so the release workflow
ignores it. No version file — `main.version` comes from ldflags.

A skill tag names the binary version it was cut against plus a UTC timestamp
(`skill-v0.13.0-20260903T091622Z`). It is not a version of its own: the skill
has none, and the older `skill-vX.Y.Z` form read as though the skill were a
release ahead of the binary when the numbers were unrelated.

**Finding the current binary version:** `git tag --list 'v*' --sort=-v:refname |
head -1`. Not `git describe --tags --abbrev=0`, which returns whichever tag is
nearest in history regardless of series and will hand back a `skill-v*` one.

## Keeping docs in sync

- **Skill** (`skills/agent-mongo/SKILL.md` + `references/`): what agents use to
  operate the CLI. Update when commands, flags, or output shapes change.
- **README** (`README.md`): public docs — command map, config table, examples.
- **Design docs** (`design-docs/`): tracked; stale/internal notes go to
  `design-docs/archive/` (gitignored).

## Conventions

- Go 1.26, gofmt (pre-commit hook), `go vet` clean
- Errors bubble; only the top-level renders them
- Package names: domain packages are nouns (`serialize`, `truncation`);
  `internal/cli/*` mirrors the command tree
