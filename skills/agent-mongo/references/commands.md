# `agent-mongo` command map (reference)

Run `agent-mongo usage` for concise LLM-optimized docs.
Run `agent-mongo <command> usage` for detailed per-command docs.

## Connection

- `agent-mongo connection add <alias> <uri> [--database <db>] [--credential <name>] [--default]` — save a MongoDB connection; a user:pass embedded in the URI is auto-extracted into a credential named after the alias (mutually exclusive with --credential)
- `agent-mongo connection update <alias> [--credential <name>] [--clear-credential] [--database <db>]` — update saved connection
- `agent-mongo connection remove <alias>` — remove a saved connection
- `agent-mongo connection list` — one record per saved connection (alias, connection_string with password redacted, credential, default)
- `agent-mongo connection test [alias] [-c <alias>]` — ping MongoDB to verify connectivity
- `agent-mongo connection set-default <alias>` — set default connection

## Credential

- `agent-mongo credential add <name> [--username <user>] --form` — store named credential, prompting for missing fields via native OS dialog (recommended: the agent never sees the secret; overwrites if exists)
- `agent-mongo credential add <name> --username <user> --password <pass>` — fully non-interactive variant; prefer `--form` (flag values land in shell history and agent context)
- `agent-mongo credential add <name> --oidc --device` — identity-provider credential a person logs in to; keeps a renewable session in the OS keychain
- `agent-mongo credential add <name> --oidc --browser [--redirect-uri <uri>]` — the same, logging in in a browser on this machine (auth code + PKCE) for IdPs with no device grant, such as JumpCloud; redirect defaults to http://localhost:27097/redirect
- `agent-mongo credential add <name> --oidc --environment k8s|azure|gcp [--token-resource <aud>] [--client-id <id>]` — use the platform's own identity; nothing stored, no login
- `agent-mongo credential add <name> --oidc --token-file <absolute path>` — use a JWT another tool wrote to disk; re-read on every authentication
- `agent-mongo credential add <name> --aws --aws-vault <profile> [--duration <d>]` — AWS IAM credential a person logs in to through aws-vault; temporary keys are kept in the OS keychain until they expire (no silent renewal)
- `agent-mongo credential add <name> --aws` — AWS IAM on the identity the process already has (AWS_* variables, EKS/IRSA, ECS, EC2); nothing stored, no login
- `agent-mongo credential add <name> --aws ... [--allowed-hosts <a>,<b>]` — replace where an AWS credential may authenticate (default: `*.mongodb.net`, `*.mongodbgov.net`)
- `agent-mongo credential add <name> --oidc ... [--allowed-hosts <a>,<b>]` — widen where a token may be sent (default: MongoDB-owned domains and loopback); refused for --device and --browser, whose binding is fixed
- `agent-mongo credential login <name> [-c <alias>] [--no-browser]` — complete a --device or --browser login; prints the code/URL as a {"notice": ...} on stderr (--browser also opens a browser unless --no-browser). -c only needed when several connections use the credential
- `agent-mongo credential logout <name>` — end the session, keep the credential
- `agent-mongo credential remove <name> [--force]` — remove credential (--force: remove even if referenced)
- `agent-mongo credential list` — list credentials (passwords redacted) with kind, storage source and referencing connections; --device and --browser credentials also report loggedIn, boundTo and expiresAt

## Config

- `agent-mongo config get <key>` — get a config value
- `agent-mongo config set <key> <value>` — set a config value
- `agent-mongo config reset` — reset all settings to defaults
- `agent-mongo config list-keys` — list all valid keys with defaults and ranges

## Database

- `agent-mongo database list [-c <alias>]` — list all databases with sizes (one record per database; totalSize on the `@meta` line)
- `agent-mongo database stats <database> [-c <alias>]` — database statistics (collection count, document count, sizes)

## Collection

- `agent-mongo collection list <database> [-c <alias>]` — list collections (one record per collection: name, type)
- `agent-mongo collection schema <database> <collection> [--sample-size <n>] [--depth <n>] [--limit <n>] [--skip <n>] [-c <alias>]` — infer schema from samples (default: 100, configurable via defaults.schemaSampleSize). One record per field; sampleSize/totalDocuments/totalFields on the `@meta` line. Errors if collection does not exist. Use --depth to limit nesting, --limit/--skip for field pagination.
- `agent-mongo collection indexes <database> <collection> [-c <alias>]` — list indexes with key patterns. Specs are verbatim: compound key order is the real index order (not sorted), null clauses in `partialFilterExpression` are kept, nothing is truncated
- `agent-mongo collection stats <database> <collection> [-c <alias>]` — collection statistics (document count, sizes, capped)

## Query

All `query` commands accept `--echo-query`, which adds an `{"@query": ...}` line reporting the query as sent to the server — verbatim, so field order and null clauses are intact. Off by default.

- `agent-mongo query find <database> <collection> [--filter <json>] [--sort <json>] [--projection <json>] [--limit <n>] [--skip <n>] [-c <alias>]` — find documents (default sort: `{_id:-1}`, default limit: 20). One record per document; `@pagination` line carries has_more and total_items.
- `agent-mongo query get <database> <collection> <id> [--type objectid|string|number] [--projection <json>] [-c <alias>]` — get document by \_id (auto-detects ObjectId). Returns { database, collection, fieldCount, document }.
- `agent-mongo query count <database> <collection> [--filter <json>] [-c <alias>]` — count documents (omit filter for total)
- `agent-mongo query sample <database> <collection> [--size <n>] [--filter <json>] [-c <alias>]` — random documents (default: 5, configurable via defaults.sampleSize). Use --filter to sample from a subset.
- `agent-mongo query distinct <database> <collection> <field> [--filter <json>] [-c <alias>]` — distinct values (supports dot notation)
- `agent-mongo query aggregate <database> <collection> [pipeline] [--pipeline <json>] [--limit <n>] [-c <alias>]` — run aggregation ($out/$merge rejected; pipeline as positional arg, --pipeline flag, or stdin). `--limit` applies when the pipeline has no `$limit`; a pipeline's own `$limit` is capped at `query.maxDocuments`, with `@pagination.has_more` when cut short

## MCP

- `agent-mongo mcp [--http <addr>] [--oauth local] [--public-url <url>] [--tailscale funnel|serve]` — run the read-only commands (database, collection, query, connection list/test) as MCP tools; stdio by default. Credential/config and connection add/update/remove/set-default are not exposed.
- `agent-mongo mcp pair add <name> --bind connection=<alias>` — a named principal whose calls are pinned to that connection (carried in the environment; a principal with no binding is refused)
- `agent-mongo mcp pair list|show|rotate|remove|reset` — manage pairing codes, named principals and stored secrets
- `agent-mongo mcp schema` — print the MCP tool manifest as JSON (no server started)

## Usage

- `agent-mongo usage` — LLM-optimized top-level docs
- `agent-mongo <command> usage` — detailed per-command docs:
  - `agent-mongo connection usage`
  - `agent-mongo credential usage`
  - `agent-mongo database usage`
  - `agent-mongo collection usage`
  - `agent-mongo query usage`
  - `agent-mongo config usage`
  - `agent-mongo mcp usage`

## Global flags

| Flag                               | Description                                                  |
| ---------------------------------- | ----------------------------------------------------------- |
| `-c, --connection <alias>`         | Connection alias (overrides env/default)                    |
| `-f, --format <jsonl\|json\|yaml>` | Output format (default `jsonl` — NDJSON)                    |
| `-e, --expand <field,...>`         | Expand specific truncated fields                            |
| `-F, --full`                       | Expand all truncated fields                                 |
| `-t, --timeout <ms>`               | Request timeout in milliseconds (overrides `query.timeout`) |
| `-d, --debug`                      | Log debug diagnostics to stderr                             |
| `--color <auto\|always\|never>`    | Colorize output (default `auto`)                            |

## Config keys

| Key                         | Default | Range       | Description                              |
| --------------------------- | ------- | ----------- | ---------------------------------------- |
| `defaults.limit`            | 20      | 1-1000      | Default result limit for list/query      |
| `defaults.sampleSize`       | 5       | 1-100       | Default sample size for query sample     |
| `defaults.schemaSampleSize` | 100     | 1-1000      | Default sample size for schema inference |
| `query.timeout`             | 30000   | 1000-300000 | Query timeout in ms                      |
| `query.maxDocuments`        | 100     | 1-10000     | Max documents per query                  |
| `truncation.maxLength`      | 200     | 50-100000   | Max string length before truncation      |
