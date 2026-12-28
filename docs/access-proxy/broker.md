---
description: What an access broker is, where to run it, what every deployment needs and how to look after it.
---

# Run a broker

An access broker decides who gets access, and for how long. This page is for whoever runs one. It helps you choose where to run it, lists what to prepare, and covers upgrades, backups, keys and the record. To use a broker that somebody else runs, [set up your computer](/access-proxy/setup).

A broker does three things:

- **It signs people in** with an OpenID Connect (OIDC) provider, such as Google, and accepts the tokens that platforms such as GitHub Actions sign for their jobs.
- **It decides.** It checks each request against your [access policies](/access-policies), and records every step.
- **It signs.** It is an OpenID Connect issuer itself. AWS, Google Cloud, Kubernetes and others trust its signature, so it stores no cloud keys.

Secrets that upstreams need, such as an API key, are in a separate [access gateway](/access-proxy/gateway).

:::warning
Whoever can deploy the broker, change its settings or read its signing key can give themselves any role. The same goes for whoever can change its policies. Run it in a Cloudflare account or a Kubernetes namespace of its own, with few administrators and an alert on every deployment.
:::

## Choose where to run it

Both ways run the same broker, with the same policies and the same commands for the people who use it.

| | [Cloudflare](/access-proxy/broker-cloudflare) | [Kubernetes](/access-proxy/broker-kubernetes) |
| --- | --- | --- |
| Runs as | A Worker | One pod, which an operator can manage |
| Policies | In the deployment, as `policies.yaml`. A change is a deployment | `AccessPolicy` resources of its namespace. A change counts at once |
| One policy that doesn't hold | The broker answers nothing until you fix it | That policy grants nothing. The others go on |
| Grants and their record | A D1 database | A SQLite file on a volume |
| Certificate (TLS) | From Cloudflare | From your ingress or Gateway |
| Secrets | Secrets Store, the Worker's own secrets or 1Password | A Kubernetes Secret |
| Key of a GitHub App | A secret, in `GITHUB_APPS` | [Google Cloud KMS or a mounted Secret](/access-proxy/broker-kubernetes#use-a-github-app) |
| [Access gateway](/access-proxy/gateway) | A second Worker | Pods that the [operator runs](/access-proxy/gateway-kubernetes), or the Worker |

Choose Cloudflare for the least to look after. Choose Kubernetes if policies should follow your cluster's deployment tool, or if a GitHub App's key must never leave a KMS.

For your first broker, follow the [tutorial](/tutorials/first-broker).

## What every broker needs

| What | Why |
| --- | --- |
| An `https` address without a path, such as `https://access.example.com` | People, workloads and every upstream know the broker by it. An `http` address is refused. Choose one to keep: if it changes, every upstream has to trust the new one |
| A [sign-in client](#make-a-sign-in-client) | Who people sign in with |
| A [signing key](#make-a-signing-key) | What upstreams check the broker's tokens with |
| Administrators | Who can [see and end](#see-and-end-what-people-have) the grants of others |
| [Policies](/access-policies) | Who can have which role |
| A database or volume | The sign-ins, the grants and their record |

The broker has to reach the internet: the sign-in provider, and the token services of AWS, Google Cloud and GitHub if roles use them. In return, each cloud and cluster that trusts it has to reach the broker's address, to read its keys. The broker makes no connection to your clusters.

`telltale` can make the sign-in client and the signing key for you, and put them into a Kubernetes Secret in a file that [SOPS](https://getsops.io) encrypts. That suits a broker on Kubernetes whose files are in Git. For a broker on Cloudflare, making them by hand is simpler. The commands need v0.0.48 or later.

### Prepare a SOPS file

You need this only for the two commands below. They run `sops` on your own computer, v3.11.0 or later. A `.sops.yaml` in the folder of the file, or in one above it, has to say who can decrypt it, and encrypt `stringData`:

```yaml
creation_rules:
  - path_regex: \.enc\.yaml$
    encrypted_regex: ^(data|stringData)$
    gcp_kms: projects/acme-prod/locations/europe-west1/keyRings/sops/cryptoKeys/broker
```

SOPS takes other keys in place of `gcp_kms`, such as `age` or `kms` for AWS. The first command makes the file, with the `--secret-name` and `--secret-namespace` that you give. After that, a command sets one key in it and leaves the others, and you must be able to decrypt it. The secret itself is never on your disk or a command line in the clear.

If no rule covers the file, or the rule leaves `stringData` readable, the command stops before it makes anything.

### Make a sign-in client

For Google, open **Clients** in the [Google Cloud console](https://console.cloud.google.com/auth/clients) and create a client of the type **Web application**. Its only redirect URI is the broker's address and `/callback`, such as `https://access.example.com/callback`. Keep the client ID and the client secret.

Or have `telltale` fill in that form. It needs Chrome. In a terminal, `telltale access oauth-client create google` asks for what it needs. With flags, it doesn't ask:

```sh
telltale access oauth-client create google --project acme-prod --name "Access broker" \
  --redirect https://access.example.com/callback --secret-file secrets.enc.yaml \
  --secret-name telltale-access --secret-namespace telltale-access
```

It opens a new Chrome window, where you sign in to Google yourself. Then it creates the client, prints the client ID, and puts the client secret into the file as `GOOGLE_CLIENT_SECRET`. The window and its sign-in are gone afterwards. Google has no API for this, so two things can go wrong:

- **The page isn't as expected.** The command prints what to enter. Fill in the form in the same window, choose **Create**, and leave the window open: the command still takes the result.
- **Google refuses to let you sign in**, because a tool controls the window. Create the client by hand, and add its secret with `sops edit secrets.enc.yaml`.

If the client was made but its secret couldn't be kept, the command says so. Delete that client, and make a new one.

`telltale access oauth-client create github` is not for a broker, which needs OpenID Connect. GitHub doesn't have that for people.

Any other provider that speaks OpenID Connect works too, if its tokens have `email` and `email_verified`. The broker refuses whoever has no verified email.

You also say whose people may sign in, as claims that their token must have. For a Google Workspace that is `{"hd": "example.com"}`. A broker doesn't start without this, since anybody can have an account with a public provider.

Policies can name Google groups only if the broker can [look them up](/access-proxy/gcp#look-up-peoples-groups). Without that, a group in a policy matches nobody from Google. Name an email in `claims` to begin with.

### Make a signing key

The key is RSA, of at least 2048 bits, in the format PKCS #8:

```sh
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out signing-key.pem
```

Store it as `SIGNING_KEY` where your broker keeps its secrets, and delete the file.

With a [SOPS file](#prepare-a-sops-file), this makes the key and puts it there as `SIGNING_KEY`. In a terminal, it asks for the flags that you leave out:

```sh
telltale access signing-key create --secret-file secrets.enc.yaml \
  --secret-name telltale-access --secret-namespace telltale-access
```

:::warning
The command replaces a key that is there already. In a terminal it shows that and asks first, unless you add `--yes`. A script is not asked. To [replace the key](#replace-the-signing-key) of a broker that runs, add `--secret-key OTHER_SIGNING_KEY`.
:::

### Say who signs for workloads

A job brings a token that its platform signed. For each platform, the broker needs a `name`, the `issuer`, the `audience`, which is the broker's address, and claims to `require`. The policies know the platform by that name:

```json
[{
  "name": "github-actions",
  "issuer": "https://token.actions.githubusercontent.com",
  "audience": "https://access.example.com",
  "require": {"repository_owner_id": "1234567"}
}]
```

Anybody can get a GitHub token for any audience, so always require your own organization. You can write `"repository_owner": "acme"`, and [have its ID added](/access-policies#name-github-repositories). If the broker can't reach an issuer, such as a private cluster's, put the issuer's key set into `jwks` as text.

A job uses `telltale access`, or [exchanges its token](/access-proxy/exchange) at `/token` as any OAuth client would.

## Have upstreams trust it

Each upstream has to accept what the broker signs, or give it something to work with.

| Upstream | What to set up |
| --- | --- |
| [AWS](/access-proxy/aws#trust-the-broker) | An OpenID Connect provider for the broker, and roles that trust it |
| [Kubernetes](/access-proxy/kubernetes#trust-the-broker) | The broker as an issuer, and bindings for the group of each role |
| [GitHub](/access-proxy/github#trust-the-broker) | A GitHub App |
| [Google Cloud](/access-proxy/gcp#trust-the-broker) | Workload identity federation |
| [Anything else](/access-proxy/oidc#trust-the-broker) that takes OpenID Connect tokens | The broker as an issuer, with a condition on the subject |
| Anthropic, OpenAI, Cloudflare, MCP and HTTP | The secret, stored in the [access gateway](/access-proxy/gateway) under the name in `credential` |

The broker's keys are at `/.well-known/openid-configuration` and `/.well-known/jwks.json`.

## Check its health

`GET /health` answers `{"ok":true}` with status 200 once the policies are read, the tables are there and the sign-in provider can be reached. Otherwise it answers with an error, and the log says what is missing. It doesn't try the client secret, so sign in once yourself after you set up a broker.

Use `/health` to see whether a new broker can start. Don't restart a broker because of it: while the sign-in provider is down, `/health` fails, but jobs still get their access.

The log has a line for each sign-in and each request, with the caller and the outcome, and never a token.

## See and end what people have

Administrators can see and end the grants of others. They are whoever the broker's settings name, in the form of `spec.principals` in a policy. The broker refuses everybody else.

```sh
telltale access status --person ada@example.com
telltale access revoke --person ada@example.com
```

| Command | Route | Result |
| --- | --- | --- |
| `telltale access status --person`, `--device` or `--all` | `GET /access/admin/grants` with `person`, `device`, both or neither in the query | The open grants and requests, with whose they are and the ID of each device |
| `telltale access revoke --grant <id>` | `POST /access/grants/{id}/revoke` | Ends one grant or request |
| `telltale access revoke --person`, `--device` or both | `POST /access/admin/revoke` with `person` and `device` in JSON | Ends the sign-ins, and then the grants and requests |

- A person is an email or a subject. An email is that of when they signed in or asked.
- To find a device, look at the grants of its owner. If your terminal cuts the IDs off, add `--json`. When a lost device has no grant to find it by, revoke the person.
- A credential that was given out before lasts up to 15 minutes more. A GitHub App's token lasts up to an hour, and a service that swaps an `oidc` token decides for itself.
- Whoever can still sign in can sign in again. When somebody leaves or an account is stolen, suspend the account with the provider first.

Administrators can't confirm a privileged role for themselves.

## Read the record

The broker writes each step of a grant into its database as part of the step itself. A step that can't be recorded doesn't happen. Triggers in the database refuse to change or delete a row of `access_events` and `access_revocations`, and to delete one of `access_grants`. A grant's own row changes with each step.

Whoever can write to the database can also remove those triggers. Copy the record regularly to a place that they can't change.

| Table | Contents |
| --- | --- |
| `access_grants` | One row for each grant: who asked, their claims, the device, the policy and role, the delivery mode, the reason, the duration, and the state now |
| `access_events` | One row for each step: the grant, the event, when, who did it, and the IDs of the policy rules that allowed it. Events are `requested`, `redeemed` for the first credential, `renewed` for each one after that, `revoked` and `expired`. `expired` is written only when somebody next asks for a role, so take the time that a grant was over from `ends` |
| `access_revocations` | Each use of `revoke --person` and `--device`, with the administrator |

Times are Unix seconds. This lists the steps of every grant:

```sql
SELECT datetime(e.at, 'unixepoch') AS time, e.event, e.subject, g.role, g.reason
FROM access_events e JOIN access_grants g ON g.id = e.grant_id
ORDER BY e.id;
```

The pages for [Cloudflare](/access-proxy/broker-cloudflare#read-the-record) and [Kubernetes](/access-proxy/broker-kubernetes#read-the-record) say how to run it. No command of `telltale` shows the whole record: `telltale access status --all` has only what is open.

The record has what the broker did, and not what people did with a credential. For that, look in the upstream's own log. AWS names each session after the person's email, and Kubernetes and Google Cloud see a subject with the role and the email.

## Back it up

The database holds the only copy of the record. Everything else can be made again from your settings and your secrets.

If the database is lost, people sign in and ask again. Credentials that were given out go on for up to 15 minutes. If you restore an older copy, grants and sign-ins that were ended since then are back until their own time is up, which is at most 12 hours. End them again.

Keep a copy of the signing key only if you can protect it as well as the broker does. Without a copy, you make a new one, and no credential works until every upstream has read it.

## Upgrade

Read the notes of the [release](https://github.com/flanksource/telltale/releases), then follow [Cloudflare](/access-proxy/broker-cloudflare#upgrade) or [Kubernetes](/access-proxy/broker-kubernetes#upgrade). Grants and sign-ins survive an upgrade.

If you change what a role opens or who has to approve it, grants of the old role give no more credentials. Their holders have to ask again.

## Replace the signing key

Upstreams keep the keys that they have read for a while, so publish a new key before you sign with it. The broker publishes two if there is a secret named `OTHER_SIGNING_KEY`, and signs with `SIGNING_KEY` alone.

1. Store the new key as `OTHER_SIGNING_KEY`, and deploy or restart the broker. The new key is published, and signs nothing.
2. Wait until every upstream has read it. How long each keeps what it has read is up to it.
3. Swap the two keys, and deploy or restart again.
4. An hour later, no token of the old key is left. Remove `OTHER_SIGNING_KEY`, and deploy or restart.

If a key may have leaked, act at once. An upstream goes on accepting what the thief signs until it drops the old key, and how long that takes is up to it.

1. Replace `SIGNING_KEY` with a new key, leave the old one out, and deploy or restart the broker.
2. Remove the broker from each upstream that trusts it, and add it again. The upstream then has only the new key. Until you have done this, credentials can fail there.
3. Look in the upstreams' own logs for sessions that [the record](#read-the-record) doesn't have, and end them.

A new client secret needs none of this. It ends only the sign-ins that are under way.

## What it relies on

- **A sign-in belongs to a device.** Each request brings a proof made with the device's key ([DPoP](https://datatracker.ietf.org/doc/html/rfc9449)), and each proof works once. A copied token opens nothing.
- **Only Telltale's command line can sign in**, for up to 12 hours.
- **Groups are looked up each time** that a person's token is used, so leaving one counts at once.
- **If it can't find out who somebody is, nobody gets in.** If Google, the database or the keys of an issuer can't be read, the answer is 503. It is 401 only where the token itself isn't good.
- **The broker asks AWS itself**, so that nobody can leave out the limits of their role.

## Next steps

- [Give access with your first broker](/tutorials/first-broker), from nothing to a working grant.
- [Run it on Cloudflare](/access-proxy/broker-cloudflare) or [on Kubernetes](/access-proxy/broker-kubernetes).
- [Run the access gateway](/access-proxy/gateway) for roles with `remote-proxy`.
