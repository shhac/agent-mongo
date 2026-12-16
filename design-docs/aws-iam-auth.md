# AWS IAM authentication (MONGODB-AWS)

How the `aws` credential kind works and why it is shaped the way it is. The
companion to `oidc-auth.md`; the kinds table, the keychain sentinel and the
endpoint policy it builds on are described there.

## What it is for

On Atlas a database user can be an IAM role or user ARN. Before this kind, using
one meant writing `authMechanism=MONGODB-AWS&authSource=$external` into the
connection string and wrapping every invocation in `aws-vault exec`, which does
not work at all for the MCP server.

```bash
agent-mongo credential add corp --aws --aws-vault prod-readonly
agent-mongo connection add prod "mongodb+srv://c0.abc.mongodb.net/app" --credential corp
agent-mongo credential login corp      # a person, once per session lifetime
agent-mongo collection list -c prod
```

## Shape

A third entry in the `kinds` table, which is the whole of how it plugs in: the
entry declares the keychain field (the session), `validateAWS`, the allowlist
(`awsAllowedHosts`), the mechanism it owns (`MONGODB-AWS`), and its session
hooks (`awsKeepsSession`, `requireAWSSession`, `describeAWSSession`). Nothing
outside `internal/credential/aws.go` and `awssession.go` branches on the kind
except the driver mapping (`internal/mongo/aws.go`) and the two CLI entry points
that differ by nature (`credential add`, `credential login`).

Like OIDC's flows, it has a table one level down — `awsSources` — saying how the
signing keys are obtained.

| Source | Keys come from | Stores |
| --- | --- | --- |
| `aws-vault` | `aws-vault export --format=json [--duration=<d>] -- <profile>`, run by `credential login` | the temporary keys, in the keychain |
| `environment` | the driver's own chain: `AWS_*` variables, web identity file, ECS, EC2 | nothing |

There is no AWS SDK dependency. The SDK would not have served the case this was
built for — aws-vault keeps its base credentials in its own keychain, so the
SDK's profile loader finds nothing there — and its credential cache is
in-process, which does nothing for a CLI that exits after every command. An
SDK-backed source remains possible as one more table entry.

A generic "run this command" source was rejected: it would put arbitrary command
execution into a config file an agent can write. The argv here is fixed
(`awsVaultArgs`); config supplies a profile name and a duration, both validated,
and the profile is passed after `--` so it cannot be read as a flag. The AWS
profile itself remains trusted configuration: aws-vault will run a
`credential_process` a profile names.

## A session, and no renewal

The requirement was that a person must not log in for every query. aws-vault has
a session cache of its own, but relying on it means running aws-vault on every
invocation, and aws-vault has no way to be asked for credentials on condition
that it does not prompt: with stdout piped it may choose a GUI prompt, its
terminal prompt opens the controlling terminal directly, and an SSO profile can
start a browser sign-in and wait. A query, particularly one made through MCP,
must never do any of that.

So `credential login` is the only thing that runs aws-vault. It does so with the
terminal attached, parses the `credential_process` document from stdout, and
stores the temporary keys. Queries read them from the keychain and never start a
process. When they expire the next command fails with `fixable_by: human` naming
the login; nothing is attempted on the person's behalf.

Only temporary credentials are accepted. A document with no session token or no
expiry is a long-lived access key, and copying one of those out of aws-vault's
keychain into this one is not what the feature is for.

## Three rules the code depends on

**Keys reach the driver as static credentials.** `options.Credential` offers an
`AWSCredentialsProvider`, and it is the wrong tool: the driver appends a custom
provider to a chain ahead of its environment, web identity, ECS and EC2
providers, and `ChainProvider.Retrieve` moves on whenever a link errors or
returns expired keys (`x/mongo/driver/auth/mongodbaws.go`,
`creds/awscreds.go`, `internal/aws/credentials/chain_provider.go` in v2.9.1). A
provider that fails would therefore authenticate as whatever identity the host
happens to have. The stored keys are passed as username, password and
`AWS_SESSION_TOKEN` instead — the first link, and the only one consulted once it
has keys — and everything that can go wrong obtaining them is decided in
`Resolution.AWSKeys` before a connection exists.

**An AWS session is keychain or nothing.** These are general AWS credentials for
the role, not something scoped to MongoDB. `storeCredential` falls back to
plaintext in `config.json` when a keychain write fails, so the session is not
written through it: `saveAWSSession` writes the keychain itself and refuses when
there is none, and `validateAWS` refuses a session found in `config.json` on
every read. The write itself goes through `lib-agent-keyring`, which since
v0.2.1 hands the secret to macOS `security` on stdin; earlier versions put it on
the command line. v0.2.1 itself cut a secret over about 2 KB short, which a
session can be; v0.2.2 (agent-mongo v0.15.2) stores it whole, in parts.

**A session belongs to the recipe it was obtained under.** It records the
profile and the effective allowlist, and `AWSSession.matches` refuses it when
either differs from the credential as it now stands. This is what makes
`--allowed-hosts` safe to offer on a source that keeps a session, where the OIDC
device flow refuses it outright: widening the list strands the session until a
person logs in again. Re-adding a credential also deletes its predecessor's
keychain entry.

## Where it may authenticate

In the MONGODB-AWS handshake the client sends the server a SigV4-signed STS
`GetCallerIdentity` request and the session token. The signature covers the STS
host, the date, the server's nonce and the session token — not the MongoDB host
and not the TLS channel. The secret key never leaves the client, and the nonce
prevents replay against a later challenge, but a server that receives the
handshake can relay it live to a real cluster on which that identity is a
database user.

agent-mongo lets an agent add connections, so the endpoint policy OIDC already
had applies here too (`requireTrustedEndpoint`): TLS, with certificate verification on,
and every seed host on the allowlist, checked when a connection is wired up and
again at connect. The default list is narrower than OIDC's — `*.mongodb.net` and
`*.mongodbgov.net` — because loopback and MongoDB's development domains have no
business receiving that handshake by default.

Two things were tightened for both kinds while this was built:

- `tlsInsecure`/`sslInsecure` are refused. The policy used to ask only whether
  TLS was on, and an unverified certificate is a connection to whoever answered.
- A connection string naming `MONGODB-AWS` or `MONGODB-OIDC` is refused unless
  its credential is of the matching kind. The driver runs both from the URI
  alone on the host's ambient identity, and a connection with no credential
  skipped the endpoint check entirely.

Not covered: the check is on the seed list. Hosts a replica set reports after
the first connection are not re-checked.

## Failure modes

| Situation | Outcome |
| --- | --- |
| Never logged in, expired, or recipe changed | `fixable_by: human`, hint names `credential login` |
| No keychain, or `AGENT_MONGO_NO_KEYCHAIN` | login refused before aws-vault runs |
| Keychain locked | login and use refused with the unlock hint |
| Login run inside `aws-vault exec` (`AWS_VAULT` set) | refused before aws-vault runs, which would refuse anyway in its own terms |
| aws-vault missing or exits non-zero | curated error; its stderr went to the terminal and is not repeated |
| Credential edited while aws-vault waited on a person | the result is discarded |
| Logout cannot erase the keychain entry | logout fails rather than reporting success |

`credential logout` erases agent-mongo's copy. It does not revoke the keys, which
stay valid until they expire, and does not touch aws-vault's own cache.

## Verification status

Unit tests cover source validation, the endpoint policy, the mechanism guard,
parsing and refusing aws-vault output, expiry and recipe binding, keychain-only
storage, the driver mapping (including failing closed with an ambient identity
present), and the exec seam against a stand-in binary. A stand-in `aws-vault`
with the real macOS keychain exercised login, listing, logout and removal.

Not yet done: a login against a real aws-vault profile, and the handshake
against an Atlas cluster with an IAM database user. The exact document
`aws-vault export --format=json` prints is taken from its documented
`credential_process` shape, not from a captured run.

## Not done

- **Silent renewal.** Possible only if aws-vault grows a no-prompt mode, or for
  a source that can be proven non-interactive.
- **AWS CLI / SDK profile source**, for people with AWS profiles and no
  aws-vault, and for EKS Pod Identity (which the driver's chain does not read).
- **End-to-end test.** Community `mongod` does not offer MONGODB-AWS, so the
  dockerised integration suite cannot cover the real handshake.
