---
description: Use the secrets of an offline hub as connections in programs that use commons-db.
---

# Use a hub's secrets as connections

`connection-telltale-vault` gives programs that use commons-db the secrets of an [offline hub](/vault#keep-a-programs-secrets-in-an-offline-hub), as `connection://telltale-vault/<name>`. The program finds it by its name, runs it, and asks it for one connection at a time.

The hub's rules decide on each request, and its log has each one. The plugin stores nothing on a disk.

## Set it up

The plugin isn't in the releases: build it from the source with `make binary`, which puts it in `.bin/`. The container image has it in `/usr/local/lib/telltale/plugins`. Put it in a folder of the program's `PATH`, or in the one that `CONNECTION_PLUGINS_DIR` names.

Its settings are environment variables of the program:

| Variable | Contents |
| --- | --- |
| `TELLTALE_VAULT_HUB` | Required. The hub's address: `http://telltale-offline` on a tailnet, or `https://hub.example.com` with a broker |
| `TELLTALE_VAULT_BROKER` | The address of an access broker, for a program that isn't on the hub's tailnet |
| `TELLTALE_VAULT_ROLE` | The role to ask the broker for |
| `TELLTALE_VAULT_TOKEN_FILE` | The file with this workload's own token for the broker, such as a projected token of Kubernetes. It is read again for each exchange |
| `TELLTALE_VAULT_CA` | A PEM file with the authority of a private certificate, for the hub and the broker. The system's own authorities count too |
| `TELLTALE_VAULT_TOKENS` | [Connections that are a token](#get-a-token-in-place-of-a-secret), as JSON |

The broker, the role and the token file go together. Without them, the machine's own Tailscale says who calls. With them, the hub has to [take the broker's tokens](/vault#let-workloads-in-without-a-tailnet).

## Use a secret

A connection has the secret's value as its `password`:

```yaml
valueFrom:
  connection: connection://telltale-vault/acme/database
```

If a name has more than one `/`, write the others as `%2F`, as in `connection://telltale-vault/acme%2Fshop%2Fdatabase`.

The value has to be text. One that looks like a reference to another secret, such as `secret://…` or `op://…`, is refused: the program would follow it with its own rights.

## Get a token in place of a secret

The hub can make a short-lived token with a secret, and keep the secret. Give each such token a name:

```sh
export TELLTALE_VAULT_TOKENS='{"deploy-token": {"secret": "acme/github", "input": {"repository": "deploy"}}}'
```

`connection://telltale-vault/deploy-token` is then a token with when it ends, so the program knows when to ask again. The hub needs an operation `github`, `apns` or [`oauth`](/vault#keep-the-login-of-an-account) for the secret, and a rule that permits `issue`. Only `github` needs an `input`. A secret with the same name as a token can't be reached.

## What the hub's rules have to permit

| To | Action |
| --- | --- |
| Use a secret | `get` |
| Use a token | `issue` |
| Show the connections in a list | `list` |

The plugin never signs, makes requests with a secret, or changes one.

## How long things are kept

The plugin keeps the broker's token in memory until a minute before it ends, and gets one for all requests that wait. If the hub doesn't accept it, the plugin gets another one once. Programs stop a plugin that they haven't used for five minutes, and the token is gone with it. It keeps no secret: the program decides how long it keeps a value that has no end.

## When something fails

| Reason | What it means |
| --- | --- |
| `denied` | A rule of the hub, or the broker, refuses. The hub also says this for a secret that isn't there, if no rule lets you use that name |
| `not_found` | There is no such secret |
| `unavailable` | The hub, the broker or the token file can't be reached now |
| `unsupported` | The value is empty, isn't text, or is a reference |

If a setting is missing or wrong, the plugin doesn't start, and says which.

## Secrets that need approval

This is for an offline hub alone. A secret that is [shared between organizations](/vault#use-a-secret) needs people to agree to each use, and its answer can be read once, with a key that stays on the machine that asked. A program asks for a connection again and again, without such a key. Use [`telltale vault`](/vault#use-a-secret) for those.
