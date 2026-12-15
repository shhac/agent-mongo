# agent-mongo

Read-only MongoDB CLI for AI agents.

- **NDJSON output** — one JSON record per line to stdout, errors to stderr
- **LLM-optimized** — `agent-mongo usage` prints concise docs for agent consumption
- **Read-only by design** — no write operations, aggregation rejects `$out`/`$merge`
- **Schema inference** — sample documents to discover collection structure
- **MCP server** — expose the read-only data commands as MCP tools (`agent-mongo mcp`)
- **Zero runtime deps** — single compiled Go binary

**Website:** [agent-mongo.paulie.app](https://agent-mongo.paulie.app/)

![Demo](assets/demo.gif)

## Installation

```bash
brew install shhac/tap/agent-mongo
```

### Build from source

Requires Go 1.26+.

```bash
make build                       # builds ./agent-mongo (version stamped from git tags)
# or
go build ./cmd/agent-mongo
```

### Claude Code / AI agent skill

```bash
npx skills add shhac/agent-skills --skill agent-mongo --global
```

Installs the `agent-mongo` skill globally so Claude Code (and other AI agents) can discover and use it automatically. It ships from [`shhac/agent-skills`](https://github.com/shhac/agent-skills) — the whole family's skills in one repo, so `npx skills update` checks a single source no matter how many you use. Want several at once? Run `npx skills add shhac/agent-skills --global` and pick from the list.

## Quick start

### 1. Add a connection

```bash
agent-mongo connection add local "mongodb://localhost:27017/myapp"
agent-mongo connection test
```

### 2. Discover structure

```bash
agent-mongo database list
agent-mongo collection list myapp
agent-mongo collection schema myapp users
agent-mongo collection indexes myapp users
```

### 3. Query data

```bash
agent-mongo query find myapp users --filter '{"age":{"$gte":21}}' --limit 10
agent-mongo query get myapp users 665a1b2c3d4e5f6a7b8c9d0e
agent-mongo query count myapp orders --filter '{"status":"pending"}'
agent-mongo query sample myapp users --size 5
agent-mongo query distinct myapp orders status
agent-mongo query count myapp orders --filter '{"status":"pending"}' --echo-query   # echo what ran
```

### Extended JSON (EJSON)

All JSON arguments (`--filter`, `--sort`, `--projection`, `--pipeline`) accept MongoDB Extended JSON for BSON types:

```bash
agent-mongo query find myapp events --filter '{"createdAt":{"$gt":{"$date":"2026-01-01T00:00:00Z"}}}'
agent-mongo query find myapp users --filter '{"_id":{"$oid":"665a1b2c3d4e5f6a7b8c9d0e"}}'
```

## Output

Default output is **NDJSON** — one JSON record per line on stdout.

- List commands emit one record per item, followed by `@`-prefixed metadata lines: `{"@meta": {...}}` carries command context (database, collection, sample size, totals) and `{"@pagination": {...}}` carries `has_more`, `total_items`, and a `next_cursor` when applicable.
- Single results (stats, `query get`, `count`, `distinct`, write receipts) print as one JSON line.
- Empty/null fields are pruned automatically and object keys are sorted — a missing key means no value, not `null`. Two outputs are exempt, because for them the shape *is* the data: `collection indexes` specs, and the `--echo-query` echo. Both are emitted verbatim — real field order, nulls kept (see below).
- Errors go to stderr as one JSON line with exit code 1: `{"error": "...", "fixable_by": "agent"|"human"|"retry", "hint": "..."}`. `fixable_by` tells the caller who can resolve it — `agent` (fix the input and retry), `human` (needs the user, e.g. auth or a GUI dialog), or `retry` (transient).

Use `-f/--format` to change the shape:

```bash
agent-mongo database list -f json     # pretty envelope: lists become {"data": [...], ...meta}
agent-mongo query count myapp users -f yaml
```

`-f json` prints a pretty envelope (`{"data": [...]}` for lists, bare pretty object for single results); `-f yaml` prints YAML; `-f jsonl` (the default) is NDJSON.

## Truncation

Any string field exceeding `truncation.maxLength` (default 200) is truncated with a `…` suffix. A companion `{field}Length` key shows the full character count.

```bash
agent-mongo --full query find myapp users                        # expand all fields
agent-mongo --expand name,bio query find myapp users             # expand specific fields
agent-mongo config set truncation.maxLength 500                  # change default
```

## Command map

```text
agent-mongo [-c <alias>] [-f <fmt>] [-F/--full] [-e/--expand <fields>] [-t/--timeout <ms>]
├── connection
│   ├── add <alias> <uri> [--database <db>] [--credential <name>] [--default]
│   ├── update <alias> [--credential <name>] [--clear-credential] [--database <db>]
│   ├── remove <alias>
│   ├── list
│   ├── test [alias]
│   ├── set-default <alias>
│   └── usage
├── credential
│   ├── add <name> [--username <user>] [--password <pass>] [--form]
│   ├── add <name> --oidc --environment k8s|azure|gcp [--token-resource <aud>]
│   │                    [--client-id <id>] [--allowed-hosts <a>,<b>]
│   ├── add <name> --oidc --token-file <path> [--allowed-hosts <a>,<b>]
│   ├── add <name> --oidc --device
│   ├── add <name> --oidc --browser [--redirect-uri <uri>]
│   ├── add <name> --aws --aws-vault <profile> [--duration <d>] [--allowed-hosts <a>,<b>]
│   ├── add <name> --aws [--allowed-hosts <a>,<b>]
│   ├── login <name> [-c <alias>] [--no-browser]
│   ├── logout <name>
│   ├── remove <name> [--force]
│   ├── list
│   └── usage
├── config
│   ├── get <key>
│   ├── set <key> <value>
│   ├── reset
│   ├── list-keys
│   └── usage
├── database
│   ├── list
│   ├── stats <database>
│   └── usage
├── collection
│   ├── list <database>
│   ├── schema <database> <collection> [--sample-size <n>] [--depth <n>] [--limit <n>] [--skip <n>]
│   ├── indexes <database> <collection>
│   ├── stats <database> <collection>
│   └── usage
├── query   [--echo-query]                      # echo the executed query on an @query line
│   ├── find <database> <collection> [--filter] [--sort] [--projection] [--limit] [--skip]
│   ├── get <database> <collection> <id> [--type objectid|string|number] [--projection <json>]
│   ├── count <database> <collection> [--filter]
│   ├── sample <database> <collection> [--size <n>] [--filter <json>]
│   ├── distinct <database> <collection> <field> [--filter]
│   ├── aggregate <database> <collection> [pipeline] [--pipeline <json>] [--limit <n>]
│   └── usage
├── mcp [--http <addr>] [--oauth local] ...    # run as an MCP server
└── usage                                       # LLM-optimized docs
```

Each top-level command has a `usage` subcommand for detailed, LLM-friendly documentation (e.g., `agent-mongo query usage`). The top-level `agent-mongo usage` gives a broad overview.

### Global flags

| Flag                         | Description                                                    |
| ---------------------------- | ------------------------------------------------------------- |
| `-c, --connection <alias>`   | Connection alias (overrides env/default)                      |
| `-f, --format <jsonl\|json\|yaml>` | Output format (default `jsonl` — NDJSON)                 |
| `-e, --expand <field,...>`   | Expand specific truncated fields                              |
| `-F, --full`                 | Expand all truncated fields                                   |
| `-t, --timeout <ms>`         | Request timeout in milliseconds (overrides `query.timeout`)   |
| `-d, --debug`                | Log debug diagnostics to stderr                               |
| `--color <auto\|always\|never>` | Colorize output (default `auto`)                          |

## Connection management

Save connection strings locally (stored in `~/.config/agent-mongo/config.json`):

```bash
agent-mongo connection add local "mongodb://localhost:27017/myapp"
agent-mongo connection add staging "mongodb+srv://user:pass@cluster.mongodb.net/staging"
agent-mongo connection set-default staging
agent-mongo connection list
agent-mongo connection test            # pings default connection
agent-mongo connection test staging    # pings specific connection
agent-mongo connection test -c local   # also works with -c flag
```

A `user:pass` embedded in the URI is automatically moved into a stored
credential named after the connection alias (here: `staging`), so the password
lands in the OS keychain instead of sitting in the connection string in
config.json. Embedding credentials and passing `--credential` at the same time
is an error, and if a credential with that alias already exists with different
values the add is refused rather than silently overwriting it (the error's
hint explains whether to rotate via `credential add --form` or reference the
existing credential with `--credential`). `connection list` always redacts
passwords in connection strings, including connections saved before this
extraction existed.

Or set an environment variable:

```bash
export AGENT_MONGO_CONNECTION="local"  # use a saved alias
```

Connection resolution order: `-c` flag > `AGENT_MONGO_CONNECTION` env > config default.

## Credential management

Store credentials separately from connections. Useful when the same username/password is shared across multiple environments (staging, prod) within an organization:

```bash
# Store a credential once — --form prompts via a native OS dialog, keeping
# the secret out of shell history and agent context (recommended). For a
# non-interactive machine path, pipe the password on stdin instead (below).
agent-mongo credential add acme --form

# Reference it from multiple connections
agent-mongo connection add acme-staging "mongodb+srv://staging.acme.net/app" --credential acme
agent-mongo connection add acme-prod "mongodb+srv://prod.acme.net/app" --credential acme

# Rotate a password — all connections pick up the change
agent-mongo credential add acme --form

# List credentials (passwords always redacted)
agent-mongo credential list

# Attach/detach credentials from existing connections
agent-mongo connection update prod --credential acme
agent-mongo connection update legacy --clear-credential
```

Connections without a `--credential` use the connection string as-is (backward compatible).

## Identity-provider authentication (MONGODB-OIDC)

Rather than handing out database passwords, authenticate against your identity
provider. A credential of kind `oidc` holds a *flow* — how it obtains a token —
instead of a secret. Requires MongoDB 7.0+ Enterprise or Atlas M10+, and the
connection must use TLS.

```bash
# A person logs in; agent-mongo keeps and renews the session (workforce)
agent-mongo credential add corp --oidc --device
agent-mongo connection add prod "mongodb+srv://c0.abc.mongodb.net/app" --credential corp
agent-mongo credential login corp
# -> {"notice":"To finish signing in, open https://idp/activate?user_code=WDJB-MJHT ..."}

# The same, for an IdP with no device grant (JumpCloud, for one): log in in a
# browser on this machine, redirected back to a loopback listener
agent-mongo credential add jc --oidc --browser
agent-mongo credential login jc
# -> {"notice":"A browser was opened to sign in. If it did not appear, open https://..."}

# The platform's own identity, no login and nothing stored (workload)
agent-mongo credential add ci --oidc --environment k8s
agent-mongo credential add azfn --oidc --environment azure --token-resource api://mongodb-atlas

# A token some other tool already wrote to disk
agent-mongo credential add eks --oidc --token-file /var/run/secrets/token

# End the access window without unpicking the configuration
agent-mongo credential logout corp
```

| Flow | Obtains a token by | Needs a person | Stores |
| --- | --- | --- | --- |
| `--device` | RFC 8628 device code against the deployment's IdP | at login, then roughly weekly | session in the OS keychain |
| `--browser` | authorization code + PKCE in a browser, redirected to `http://localhost:27097/redirect` (MongoDB's documented registration; `--redirect-uri` to change) | at login, then roughly weekly | session in the OS keychain |
| `--environment` | the driver reads the platform identity (`k8s`, `azure`, `gcp`) | never | nothing |
| `--token-file` | reads a JWT another tool issued | never | nothing |

After `credential login`, ordinary commands renew the session silently. A person
is needed again only when the refresh token expires or is revoked — weeks, not
invocations. `credential list` reports whether a credential is logged in, the
host its session is bound to, and when it expires; `connection test` adds the
expiry to its receipt.

Why this is worth the setup for an agent-driven CLI: the token dies in about an
hour, a new one cannot be minted without a person completing a login, the agent
inherits exactly the database roles that person's IdP groups map to, and Atlas
audit logs name a real human instead of a shared service account.

**Where a token may be sent.** An OIDC credential refuses a plaintext
connection or one with certificate verification turned off (`tlsInsecure`), and
only sends a token when every host in the seed list is on its allowlist — by default
MongoDB-owned domains and loopback. A connection string that names
`MONGODB-OIDC` without an `oidc` credential attached is refused, so the
mechanism cannot be used around that policy. The driver applies its own list to the
interactive flow alone, so without this a workload flow would hand a live
platform token to whatever host the connection string named, and agent-mongo
lets an agent add connections. `--allowed-hosts` widens it for a self-hosted
deployment. A device or browser session is additionally bound to the
deployment it was obtained for and is never presented elsewhere; that binding is deliberately not
overridable, because its refresh token is the one thing in the keychain an agent
cannot otherwise reach.

`credential login` and `logout` are excluded from the MCP server, so opening an
access window stays a deliberate act at a terminal.

## AWS IAM authentication (MONGODB-AWS)

On Atlas, a database user can be an IAM role or user instead of a password.
A credential of kind `aws` holds a *source* — where the signing keys come from
— rather than a password.

```bash
# A person logs in through aws-vault; agent-mongo keeps the temporary keys
agent-mongo credential add corp --aws --aws-vault prod-readonly
agent-mongo connection add prod "mongodb+srv://c0.abc.mongodb.net/app" --credential corp
agent-mongo credential login corp
agent-mongo collection list -c prod          # no wrapper, no aws-vault run

# The identity the process already has (EC2, ECS, EKS/IRSA, or AWS_* variables)
agent-mongo credential add workload --aws
```

In Atlas, add the database user with the **AWS IAM** authentication method and
the role or user ARN. The connection string needs no `authMechanism` or
`authSource`; the credential supplies both.

| Source | Obtains keys by | Needs a person | Stores |
| --- | --- | --- | --- |
| `--aws --aws-vault <profile>` | `aws-vault export` at `credential login` | at login, then each time the session expires (1h by default; `--duration` up to 12h, capped by the role) | temporary keys in the OS keychain |
| `--aws` | the driver's own lookup: `AWS_*` variables, web identity token file, ECS, EC2 | never | nothing |

`credential login` runs aws-vault at your terminal, so its MFA, SSO or keychain
prompt works. Queries after that use the stored keys and never run aws-vault,
which is also why there is no silent renewal: aws-vault cannot be asked for
credentials on condition that it does not prompt, and a query must not open a
prompt. When the session expires the next command fails with
`fixable_by: human` and the login command to run.

**What is stored.** Temporary AWS credentials for that role — usable against
AWS generally, not only MongoDB — so give the role nothing beyond what it
needs. They are kept in the OS keychain or not at all: with no usable keychain
(or `AGENT_MONGO_NO_KEYCHAIN=1`) the login is refused, and the `--aws` source
with `aws-vault exec <profile> -- agent-mongo ...` is the alternative.
`credential logout` erases agent-mongo's copy; it does not revoke the keys or
touch aws-vault's own cache.

**Where it may authenticate.** Only over TLS with certificate verification on,
and only to hosts on the credential's allowlist — by default `*.mongodb.net`
and `*.mongodbgov.net`. MONGODB-AWS hands the server a signed STS request that
names neither the MongoDB host nor the TLS session, so a hostile server could
relay it to a real cluster. `--allowed-hosts` replaces the list; a stored
session records the profile and list it was obtained under and is dropped when
either changes. For the same reason a connection string that names
`MONGODB-AWS` (or `MONGODB-OIDC`) without a credential of that kind is refused.

Credentials are stored in the OS secret store when available (macOS Keychain, Linux Secret Service, Windows Credential Manager) and fall back to plaintext config otherwise. `credential list` shows the `storage` source (`keychain` or `config`) per credential. Set `AGENT_MONGO_NO_KEYCHAIN=1` to force plaintext config storage. Plaintext credentials (from older versions or keychain-less hosts) are upgraded to the keychain automatically the first time they are used on a host with a usable keychain. The exception is an AWS session, which is kept in the keychain or not at all.

### Secure credential entry — never paste a secret into `--password`

A literal secret on the command line lands in shell history, `ps`/`/proc`, and — when an agent is driving the CLI — the agent's context and transcripts. Do not put a pasted password into `--password`. Two paths supply the secret without ever placing it on argv:

**`--form` — preferred interactive path.** Prompts for any missing `--username` / `--password` via a native OS dialog (osascript on macOS, zenity/kdialog on Linux, PowerShell on Windows). The value is typed directly into the OS popup — agent-mongo only receives the result, and the agent never sees the keystrokes.

```bash
# Both fields prompted via OS dialog
agent-mongo credential add acme --form

# Username on the command line (not a secret), password prompted
agent-mongo credential add acme --username deploy --form
```

**Piped stdin — non-interactive machine path.** For scripts, CI, or a headless host with no GUI, pipe the password on stdin. It is read off the stream, never placed on the command line:

```bash
printf '%s' "$PW" | agent-mongo credential add acme --username deploy
```

Password resolution precedence: `--password` flag > piped stdin > `--form` dialog. Reserve `--password` for values that are already non-secret; use `--form` or stdin for anything sensitive.

If no GUI session is available (SSH, headless host), `--form` exits with a structured error: `fixable_by: "human"` and a hint to run on the user's local machine or use the piped-stdin path. If the user cancels the dialog, the result is `fixable_by: "retry"`.

## MCP server

`agent-mongo mcp` runs the read-only commands (`database`, `collection`, `query`, and `connection list`/`test`) as [Model Context Protocol](https://modelcontextprotocol.io) tools, all annotated read-only. Commands that write config are not exposed: credential and config management, and `connection add`/`update`/`remove`/`set-default` — repointing a connection that keeps its stored credential would let an agent send that password to a host of its choosing.

```bash
# stdio transport (launched by an MCP client)
agent-mongo mcp

# register with Claude Code
claude mcp add agent-mongo -- agent-mongo mcp

# Streamable HTTP transport
agent-mongo mcp --http :8000
```

The HTTP transport is unauthenticated unless `--oauth local` is set (self-contained OAuth 2.1) — bind to loopback or front it with an auth proxy. Run `agent-mongo mcp usage` for the full transport, registration, OAuth, and Tailscale details.

With `--oauth local`, each person can get their own pairing, bound to one connection:

```bash
agent-mongo mcp pair add alice --bind connection=staging
```

Every call alice makes then runs against `staging` only: a `-c` naming any other connection is refused, `connection list` shows only `staging`, and a principal paired without a `connection` binding is refused outright rather than given the operator's default. The binding travels in the tool process's environment (`AGENT_MONGO_REQUIRE_IDENTITY=1`, `AGENT_MONGO_BOUND_CONNECTION=<alias>`), not its arguments, so nothing a caller passes can move it; setting both yourself pins a shell the same way.

## Safety

agent-mongo is strictly read-only:

- No insert, update, or delete operations
- Aggregation pipelines reject `$out` and `$merge` stages
- Results capped at `query.maxDocuments` (default 100), including aggregation pipelines with their own `$limit`
- Timeout applies to both connections and queries (default 30s), override per-command with `-t/--timeout <ms>`. The server gets the same limit as `maxTimeMS`, so a query the CLI gives up on stops on the server too
- Commands are tagged for DBAs: `comment: "agent-mongo <command>"` on each command, and `appName: "agent-mongo/<version>"` on the connection (unless the connection string sets its own)

## Configuration

Persistent settings via `agent-mongo config`:

| Key                         | Default | Range       | Description                                  |
| --------------------------- | ------- | ----------- | -------------------------------------------- |
| `defaults.limit`            | 20      | 1-1000      | Default result limit for list/query commands |
| `defaults.sampleSize`       | 5       | 1-100       | Default sample size for query sample         |
| `defaults.schemaSampleSize` | 100     | 1-1000      | Default sample size for schema inference     |
| `query.timeout`             | 30000   | 1000-300000 | Query timeout in milliseconds                |
| `query.maxDocuments`        | 100     | 1-10000     | Maximum documents returned per query         |
| `truncation.maxLength`      | 200     | 50-100000   | Max string length before truncation          |

```bash
agent-mongo config set defaults.limit 50
agent-mongo config get query.timeout
agent-mongo config list-keys           # all keys with defaults and ranges
agent-mongo config reset               # reset all to defaults
```

## Environment variables

| Variable                  | Description                                              |
| ------------------------- | ------------------------------------------------------- |
| `AGENT_MONGO_CONNECTION`  | Default connection alias                                |
| `AGENT_MONGO_NO_KEYCHAIN` | Set to `1` to store credentials in plaintext config     |
| `XDG_CONFIG_HOME`         | Override config directory (default: `~/.config`)        |

## Development

```bash
make dev ARGS="database list"    # go run ./cmd/agent-mongo database list
make test                         # go test ./...
make test-integration             # integration tests against a dockerised mongod
make lint                         # golangci-lint
make build                        # build the binary
```

The version string is stamped at build time from git tags via `-ldflags` (`git describe --tags`), so a built binary reports its release; a plain `go build` reports `dev`.

## License

MIT
