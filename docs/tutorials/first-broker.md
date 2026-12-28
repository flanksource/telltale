---
description: Deploy an access broker, have an AWS account trust it, and use a role that ends by itself.
---

# Give access with your first broker

In this tutorial you deploy an access broker and use it to get into an AWS account for a few minutes, with no AWS key stored anywhere. You write the policy, have AWS trust the broker, sign in, ask for the role, use it and read the record. At the end you remove everything.

The broker runs as a Cloudflare Worker. That is the shortest way, because it comes with what a broker can't do without: an `https` address that AWS can read. A broker on your own computer or behind a port forward doesn't work, since the broker refuses an `http` address.

## What you need

- A Cloudflare account with the Workers Paid plan, and a `workers.dev` subdomain. The dashboard shows it under **Workers & Pages**.
- A Google Workspace account, and a Google Cloud project where you can create an OAuth client.
- An AWS account for tests, where you can create an identity provider and a role.
- `telltale` ([install it](/install)), Node.js, the AWS command line and `openssl`.

This tutorial uses these values. Put yours in their place everywhere:

| Example | Yours |
| --- | --- |
| `access-broker.acme.workers.dev` | `access-broker`, your `workers.dev` subdomain and `workers.dev` |
| `ada@example.com` | Your email in Google, in lowercase |
| `example.com` | Your Google Workspace domain |
| `123456789012` | Your AWS account ID |

:::warning
Whoever can deploy this Worker can give themselves its roles. The role in this tutorial can do nothing in AWS but say who it is. Keep it that way until the broker has an account of its own.
:::

## 1. Download the broker

Set `VERSION` to the [latest release](https://github.com/flanksource/telltale/releases/latest), such as `v0.0.47`:

```sh
mkdir -p first-broker/dist
cd first-broker/dist
for file in access.js access.wasm access.sql SHA256SUMS; do
  curl -fsSLO "https://github.com/flanksource/telltale/releases/download/$VERSION/$file"
done
grep -E ' access\.(js|wasm|sql)$' SHA256SUMS | shasum -a 256 -c -
cd ..
```

You see `OK` after each of the three files. Run everything that follows in the folder `first-broker`.

## 2. Write a policy

Save this as `dist/policies.yaml`. It lets one person have one role for up to 30 minutes. They have to give a reason, and nobody else has to agree:

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata:
  name: first-broker
spec:
  principals:
    - provider: google
      claims:
        email: ada@example.com
  roles:
    - name: aws-visitor
      aws:
        role: arn:aws:iam::123456789012:role/telltale-first-broker
        region: eu-west-1
      approval: self
      maxDuration: 30m
      access: [install]
```

Check it:

```sh
telltale access policies validate dist/policies.yaml
telltale access policies explain dist/policies.yaml
```

The second command prints one row, for the role `aws-visitor` with the target `aws`, the approval `self`, the access `install` and `30m` under **Longest**.

## 3. Create a sign-in client

In the [Google Cloud console](https://console.cloud.google.com/auth/clients), create a client of the type **Web application**. If Google asks for a consent screen first, choose the audience **Internal**. Add one redirect URI:

```text
https://access-broker.acme.workers.dev/callback
```

Keep the client ID and the client secret for the next steps.

## 4. Deploy the broker

Create the database, and note the ID that this prints:

```sh
npx wrangler login
npx wrangler d1 create access-broker
```

Save this as `wrangler.toml`, with your address, client ID, domain, email and database ID:

```toml
name = "access-broker"
main = "dist/access.js"
compatibility_date = "2026-07-01"
no_bundle = true
workers_dev = true
preview_urls = false

[[rules]]
type = "CompiledWasm"
globs = ["access.wasm"]
fallthrough = false

[[rules]]
type = "Text"
globs = ["policies.yaml"]
fallthrough = false

[[d1_databases]]
binding = "DB"
database_name = "access-broker"
database_id = "11111111-2222-4333-8444-555555555555"

[vars]
SIGN_IN = '''
{
  "address": "https://access-broker.acme.workers.dev",
  "provider": {
    "name": "google",
    "issuer": "https://accounts.google.com",
    "client_id": "1234.apps.googleusercontent.com",
    "secret": "GOOGLE_CLIENT_SECRET",
    "require": {"hd": "example.com"}
  }
}
'''
ADMINISTRATORS = '[{"provider": "google", "claims": {"email": "ada@example.com"}}]'

[observability]
enabled = true
```

`GOOGLE_CLIENT_SECRET` is the name of a secret, and not the secret itself. Leave it as it is.

Make the tables, deploy, and then store the two secrets. The first one is the key that the broker signs with. The second command asks for the client secret from Google:

```sh
npx wrangler d1 execute access-broker --remote --file dist/access.sql
npx wrangler deploy
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out signing-key.pem
npx wrangler secret put SIGNING_KEY < signing-key.pem
npx wrangler secret put GOOGLE_CLIENT_SECRET
```

Delete `signing-key.pem`. The Worker has it now, and nothing else needs it.

Ask the broker how it is:

```sh
curl https://access-broker.acme.workers.dev/health
```

You see `{"ok":true}`. If not, run `npx wrangler tail` in another terminal and ask again. The log says what is missing.

## 5. Have AWS trust it

Sign in to the AWS account as an administrator. First, add the broker as an identity provider:

```sh
aws iam create-open-id-connect-provider \
  --url https://access-broker.acme.workers.dev \
  --client-id-list sts.amazonaws.com
```

Then say who may have the role. Save this as `trust.json`:

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Principal": {
      "Federated": "arn:aws:iam::123456789012:oidc-provider/access-broker.acme.workers.dev"
    },
    "Action": "sts:AssumeRoleWithWebIdentity",
    "Condition": {
      "StringEquals": {
        "access-broker.acme.workers.dev:aud": "sts.amazonaws.com",
        "access-broker.acme.workers.dev:sub": "role:aws-visitor:ada@example.com"
      }
    }
  }]
}
```

The broker signs the subject `role:aws-visitor:ada@example.com` only for a person with that email who has a grant of that role. Create the role:

```sh
aws iam create-role --role-name telltale-first-broker --assume-role-policy-document file://trust.json
```

The role has no permissions. AWS still answers whoever has it about who they are, which is all that this tutorial needs.

## 6. Sign in

Your computer has one sign-in at a time. If you use another broker already, this replaces the sign-in to it. Clean-up says how to go back.

```sh
telltale access login --broker https://access-broker.acme.workers.dev
```

Your browser opens a page that asks whether to let the Telltale command line use the broker as you. Choose **Continue with Google**, and then your work account. The browser says to go back to your terminal, which says:

```text
Signed in to https://access-broker.acme.workers.dev
```

See what you can have:

```sh
telltale access list
```

You see the role `aws-visitor`. An empty list means that the email in the policy isn't yours.

## 7. Ask for the role and use it

Without a grant, there is nothing to use. Try it:

```sh
telltale access exec aws-visitor -- aws sts get-caller-identity
```

```text
Error: you do not have the role aws-visitor now; ask for it first: telltale access request aws-visitor --duration 15m
```

Ask for it for ten minutes, and say why:

```sh
telltale access request aws-visitor --duration 10m --reason "Try the first broker"
```

You see your grant with the state `approved`, and when it ends. Now run the command again:

```sh
telltale access exec aws-visitor -- aws sts get-caller-identity
```

AWS answers with the role, and with your email as the name of the session. If it refuses a role that you made just now, wait a few seconds and try again:

```json
{
    "UserId": "AROAEXAMPLEID:ada@example.com",
    "Account": "123456789012",
    "Arn": "arn:aws:sts::123456789012:assumed-role/telltale-first-broker/ada@example.com"
}
```

Only that one command had the credential. Your own AWS configuration hasn't changed.

If you ask for more than the policy allows, you get nothing:

```sh
telltale access request aws-visitor --duration 1h --reason "Try too long"
```

```text
Error: the role aws-visitor can last up to 30m, not 1h0m0s
```

## 8. Give it back

Access would end by itself after ten minutes. End it now:

```sh
telltale access revoke aws-visitor
telltale access exec aws-visitor -- aws sts get-caller-identity
```

The second command fails as it did before you had a grant.

## 9. Read the record

The broker wrote down each step. Look at them in its database:

```sh
npx wrangler d1 execute access-broker --remote --command "SELECT datetime(e.at, 'unixepoch') AS time, e.event, g.role, g.reason FROM access_events e JOIN access_grants g ON g.id = e.grant_id ORDER BY e.id"
```

You see three rows with your reason: `requested`, `redeemed` when the command got its credential, and `revoked`. If you ran the command more than once, there is a `renewed` for each time after the first. The request for an hour isn't there, because the command line stopped it before it reached the broker.

## Clean up

Remove what you made in AWS:

```sh
aws iam delete-role --role-name telltale-first-broker
aws iam delete-open-id-connect-provider \
  --open-id-connect-provider-arn arn:aws:iam::123456789012:oidc-provider/access-broker.acme.workers.dev
```

Then remove the broker, and its database with the record:

```sh
npx wrangler delete
npx wrangler d1 delete access-broker
```

Delete the client in the Google Cloud console, and the folder `first-broker`.

If you used another broker before, sign in to it again. Name it, or `telltale` asks the one that you deleted:

```sh
telltale access login --broker https://access.example.com
```

## Next steps

- [Run a broker](/access-proxy/broker) that you keep: whose account it is in, its keys, backups and upgrades.
- [Choose an upstream](/access-proxy/) for a role that does something, or give this one [permissions in AWS](/access-proxy/aws).
- [Review a policy](/access-policies) before you merge it.
- [Run the access gateway](/access-proxy/gateway) for services that need an API key.
