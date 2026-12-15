# Authentication

Most connections use a username and password; see SKILL.md. This file covers
identity-provider auth (MONGODB-OIDC) and AWS IAM auth (MONGODB-AWS), which a
minority of deployments use. AWS IAM is [at the end](#aws-iam-mongodb-aws).

# Identity provider (MONGODB-OIDC)

## When this applies

The deployment is configured for MONGODB-OIDC — Atlas workforce or workload
identity federation, or a self-managed MongoDB 7.0+ Enterprise cluster. If it
is not, `credential login` reports that the deployment never asked for a
login, and a username and password is what you want instead.

An OIDC credential holds a *flow* — how it obtains a token — rather than a
secret. The connection must use TLS (`mongodb+srv://`, or `tls=true`).

## Which flow

| Flow | Use when | Needs a person | Stores |
| --- | --- | --- | --- |
| `--environment k8s\|azure\|gcp` | the process already has a platform identity: a pod, an Azure VM or Function, a GCE instance | never | nothing |
| `--token-file <path>` | something else already writes a JWT to disk (`az`, `gcloud`, a sidecar) | never | nothing |
| `--device` | a person is authenticating as themselves, on any device | at login, then roughly weekly | session in the OS keychain |
| `--browser [--redirect-uri <uri>]` | the same, but the IdP has no device grant (JumpCloud) — the login opens a browser on this machine | at login, then roughly weekly | session in the OS keychain |

```bash
# Platform identity. k8s also covers EKS/IRSA, AKS and GKE.
agent-mongo credential add ci --oidc --environment k8s
agent-mongo credential add azfn --oidc --environment azure --token-resource api://mongodb-atlas

# A token another tool issued. Absolute path; re-read on every authentication,
# so a rotated token is picked up without re-adding anything.
agent-mongo credential add eks --oidc --token-file /var/run/secrets/token

# A person logs in.
agent-mongo credential add corp --oidc --device
agent-mongo connection add prod "mongodb+srv://c0.abc.mongodb.net/app" --credential corp
agent-mongo credential login corp -c prod

# A person logs in in a browser, for an IdP without the device grant. The
# redirect defaults to http://localhost:27097/redirect (what MongoDB's guide
# registers); --redirect-uri must match the IdP app's registration exactly.
agent-mongo credential add jc --oidc --browser
agent-mongo credential login jc            # --no-browser prints the URL only
```

`credential login` needs a connection because the deployment is what says which
identity provider guards it. `-c` is only needed when several connections use
the credential.

## Driving a device login as an agent

`credential login` prints the code and URL as a `{"notice": ...}` on **stderr**
while it waits. Relay it to the person — they can complete it on any device,
which is why this works over SSH and in containers.

After that, ordinary commands renew the session silently. A person is needed
again only when the refresh token expires or is revoked: weeks, not
invocations.

Check before it bites:

```bash
agent-mongo credential list          # loggedIn, boundTo, expiresAt, expired
agent-mongo connection test prod     # adds sessionExpiresAt to the receipt
agent-mongo credential logout corp   # end the session, keep the credential
```

## Errors and what they mean

All of these are `fixable_by: human` — a person must act, and retrying will not
help.

| Error mentions | Meaning | Fix |
| --- | --- | --- |
| `has no session: nobody has logged in` | never logged in | `agent-mongo credential login <name>` |
| `session ... has expired and cannot be renewed` | refresh token dead or revoked | log in again |
| `was obtained for X and will not be sent to Y` | the session is bound to another deployment | point at X, or log in again for Y |
| `requires TLS` | plaintext connection | use `mongodb+srv://` or add `tls=true` |
| `requires a verified TLS connection` | the connection string sets `tlsInsecure` | remove it |
| `is not in this credential's allowed hosts` | the host is not one this credential may talk to | point at an allowed host, or widen deliberately |
| `asks for MONGODB-OIDC, which is only used through a credential` (`agent`) | the connection string names the mechanism but has no oidc credential | add one, attach it with `--credential`, drop `authMechanism` from the URI |

`Could not renew the session` is `fixable_by: retry` instead — the provider was
unreachable, not the session dead.

## Where a token may be sent

An OIDC credential only sends a token to hosts on its allowlist — every host in
the connection string's seed list, since the driver authenticates to each one:
by default MongoDB-owned domains and loopback. The driver applies its own list to the
interactive flow alone, so without this a workload flow would hand a live
platform token to whatever host the connection string named.

`--allowed-hosts 'db-*.corp.example.com,mongo.corp.example.com'` widens it for a
self-hosted deployment; patterns are globs and matching ignores case. It is
refused for `--device` and `--browser`, whose session is bound to the deployment (its whole
seed list) it was obtained for and is never presented elsewhere.

## Why a team might want this

No database passwords are handed out. The token expires in about an hour, a new
one cannot be minted without a person completing a login, access follows the
person's IdP group membership, and Atlas audit logs name a real human rather
than a shared service account.

# AWS IAM (MONGODB-AWS)

## When this applies

The Atlas database user is an IAM role or user ARN (authentication method
"AWS IAM"), not a username and password. Atlas or MongoDB Enterprise only.

An AWS credential holds a *source* — where the signing keys come from — rather
than a secret. The connection string needs no `authMechanism` or `authSource`,
and must use TLS.

## Which source

| Source | Use when | Needs a person | Stores |
| --- | --- | --- | --- |
| `--aws --aws-vault <profile>` | a person authenticates with an aws-vault profile | at login, then whenever the session expires (1h default) | temporary keys in the OS keychain |
| `--aws` | the process already has an AWS identity: EC2, ECS, EKS/IRSA, or `AWS_*` variables | never | nothing |

```bash
# A person logs in through aws-vault.
agent-mongo credential add corp --aws --aws-vault prod-readonly
agent-mongo connection add prod "mongodb+srv://c0.abc.mongodb.net/app" --credential corp
agent-mongo credential login corp          # a person runs this, at a terminal

# Longer sessions, if the role allows it (15m to 12h).
agent-mongo credential add corp --aws --aws-vault prod-readonly --duration 8h

# The identity the process already has.
agent-mongo credential add workload --aws
```

`credential login` runs `aws-vault export` and may put an MFA, SSO or keychain
prompt in front of the person, so **do not run it yourself — ask them to**.
It needs no connection. Afterwards commands use the stored keys and never run
aws-vault. There is no silent renewal: when the session expires, the next
command fails with `fixable_by: human` and a person logs in again.

```bash
agent-mongo credential list          # source, profile, loggedIn, expiresAt, expired
agent-mongo connection test prod     # adds sessionExpiresAt to the receipt
agent-mongo credential logout corp   # erase the stored keys, keep the credential
```

## Errors and what they mean

`fixable_by: human` unless noted.

| Error mentions | Meaning | Fix |
| --- | --- | --- |
| `has no session: nobody has logged in` | never logged in | ask the person to run `agent-mongo credential login <name>` |
| `has expired and cannot be renewed` | the temporary keys ran out | log in again |
| `was changed after its last login` | the profile or allowed hosts were edited since | log in again |
| `needs the OS keychain` | no keychain on this host; AWS keys are never written to config | use `--aws` and wrap: `aws-vault exec <profile> -- agent-mongo ...` |
| `aws-vault is not installed` / `could not export credentials` | aws-vault missing, or it failed (its own message was printed) | fix aws-vault: `aws-vault exec <profile> -- aws sts get-caller-identity` |
| `already inside an aws-vault session` | login run from an `aws-vault exec` subshell | run it from a plain shell |
| `did not accept this AWS identity` | the ARN is not a database user on this cluster | compare with `aws sts get-caller-identity`; an assumed role is registered as `arn:aws:iam::<account>:role/<name>` |
| `No AWS identity was found` | `--aws` source on a host with no AWS credentials | wrap with aws-vault, or use the aws-vault source |
| `asks for MONGODB-AWS, which is only used through a credential` (`agent`) | the connection string names the mechanism but has no aws credential | add one, attach it with `--credential`, drop `authMechanism` from the URI |
| `requires TLS` / `requires a verified TLS connection` | plaintext, or `tlsInsecure` | use `mongodb+srv://`, drop `tlsInsecure` |
| `is not in this credential's allowed hosts` | host outside the allowlist | point at an allowed host, or re-add with `--allowed-hosts` |

## Where it may authenticate

By default only `*.mongodb.net` and `*.mongodbgov.net`, every seed host
checked. MONGODB-AWS gives the server a signed AWS request that a hostile
server could relay to a real cluster, so the list is narrower than OIDC's.
`--allowed-hosts` replaces it; a stored session is tied to the profile and list
it was obtained under, so changing either means logging in again.
