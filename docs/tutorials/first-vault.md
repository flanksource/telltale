---
description: Approve the use of a shared secret on one computer, with a sample network that plays the other holders.
---

# Share your first secret

In this tutorial, two organizations share a GitHub App key. You play Alice, who holds one share for Acme. You join the network, read a request, and approve it. You then see that the secret opened only with your share. It takes about 10 minutes.

:::warning
This setup is for learning only. One program plays the partner, the cloud vaults, and the observers, and has all of their keys. The secret is a sample text, and no token is made. A real network runs each part on a machine of its own.
:::

A network that also does the operation needs cloud vaults on AWS, and real devices whose app Apple vouches for. That is why a sample program stands in for them here. The checks and the shares are real.

## Before you begin

You need:

- `telltale`: see [Install](/install).
- [Go](https://go.dev/dl/) 1.27.5 or later, `git`, and [`jq`](https://jqlang.org/).
- The source of Telltale, which has the sample network:

```sh
git clone https://github.com/flanksource/telltale
cd telltale
mkdir vault-tutorial
```

Run every command from this folder.

## Read the policy

Check the policy that the two organizations share:

```sh
telltale vault policy validate examples/vault/partner-deploy.yaml
```

It prints the groups that have to agree:

```text
╭──────────────┬────┬────────────╮
│name          │need│members     │
├──────────────┼────┼────────────┤
│acme-people   │1   │alice-iphone│
│              │    │alice-mac   │
│              │    │bob-iphone  │
│partner-people│1   │carol-iphone│
│              │    │dan-mac     │
│clouds        │2   │acme-aws-1  │
│              │    │acme-aws-2  │
│              │    │partner-aws │
╰──────────────┴────┴────────────╯
```

Two people have to approve: one from Acme and one from the partner. Two cloud vaults have to agree as well. You are `alice-iphone`.

## Make your keys

```sh
telltale vault keys vault-tutorial/keys
```

It asks where to keep your keys. Choose the keychain, which works on a Mac and on a Linux desktop. It then prints the public halves of two keys, and where they are. Yours differ:

```text
key:
  keychain:
    item: /home/alice/telltale/vault-tutorial/keys
shareKey: BFjmpjpN...
signKey: BNDfm0rf...
```

One key signs what you say. The other opens your share. On a real device, neither can leave its Secure Enclave. Any program that runs as you can read them in the keychain, which is enough for this tutorial.

## Ask to join

Create `vault-tutorial/member.json` with your own two public keys. The sample needs the names as they are here:

```json
{
  "organization": "acme",
  "name": "alice-iphone",
  "role": "device",
  "person": "alice",
  "signKey": "<your signKey>",
  "shareKey": "<your shareKey>"
}
```

Create `vault-tutorial/identity.yaml`, which tells `telltale` who you are:

```yaml
name: acme/alice-iphone
key:
  keychain:
    item: <the item that telltale vault keys printed>
member: vault-tutorial/enrolled.json
network: vault-tutorial/network.yaml
directory: vault-tutorial/ledgers
```

## Start the network

In a second terminal, in the same folder, run:

```sh
go run ./pkg/vault/vaulttest/sample/serve examples/vault/partner-deploy.yaml vault-tutorial
```

It starts a ledger for each organization, enrols you and the others, signs the policy, and splits the secret between the holders. Then a deploy job asks for a token:

```text
waiting for member.json
asked 2da6f25b46fbeec8ac1322b529e43cc289d319b09567a4e840150bb9c536852a
```

The second line has the ID of the request. Leave this running. **It stops by itself after 10 minutes**, and by then the evidence about its vaults is too old to approve anything.

## Join

Go back to the first terminal. The administrators' answer is in `signed.json`. Take the signed statement out of it:

```sh
jq .signed vault-tutorial/signed.json > vault-tutorial/enrolled.json
```

Read the ledgers as Alice:

```sh
telltale vault log --identity vault-tutorial/identity.yaml
```

It checks every entry of both ledgers, and then prints the open request and the secret's version:

```text
ledgers:
- origin: telltale-vault/test/acme
  root: 2oxmSG3ApmIZJz1WhtxLjPWVX820YPeGs/Q6NPPMsM4=
  size: 13
- origin: telltale-vault/test/partner
  root: Ygf9jvCL5Djn8DSKJ7a0rmONfbDERwAasRHdZaLMasQ=
  size: 6
open:
- by: acme/deploy-job
  ...
  id: 2da6f25b46fbeec8ac1322b529e43cc289d319b09567a4e840150bb9c536852a
  ...
secrets:
  github-app-key: 1
```

`test` in the origin means that these ledgers accept stand-ins for Apple and AWS. A production ledger doesn't.

## Look at the request

Use the ID from your own output:

```sh
telltale vault show <request> --identity vault-tutorial/identity.yaml
```

```text
by: acme/deploy-job
done: false
executor: acme/acme-aws-1
expires: "2026-12-28T05:53:24Z"
github:
  api: https://api.github.com
  appId: "1234"
  installationId: "5678"
  permissions:
    contents: read
id: 2da6f25b46fbeec8ac1322b529e43cc289d319b09567a4e840150bb9c536852a
input:
  repository: deploy
kind: issue
operation: github-token
organizations:
- acme
- partner
policy: partner-deploy, revision 1
reason: deploy v1.4.0
secret: github-app-key
```

The job wants a token that can read the repository `deploy`. There is no `problem`, so you can approve it. If there is one, it says why you can't.

## Approve it

```sh
telltale vault approve <request> --identity vault-tutorial/identity.yaml
```

It prints nothing when it works. The second terminal shows a new line:

```text
opened with the share of alice-iphone
```

Before it prints that line, the sample tries to open the secret with the shares of Carol and two cloud vaults. It has to fail. Then it adds yours, and the secret opens. So the two people who agreed are you and Carol, whose approval the sample gives by itself.

Run `show` again. It now starts with your approval:

```text
agreed:
  acme-people:
  - alice-iphone
```

`done` stays `false`, because the sample has no vault that makes the token.

## Try something that the policy forbids

The policy only permits the repository `deploy`. Ask for another one:

```sh
telltale vault request github-app-key github-token --input repository=payroll --reason "a try" --wait 1s --identity vault-tutorial/identity.yaml
```

The request is recorded, but gets no result:

```text
request b028a5d1615290b1ae45a64be7ebbc2bda9f8cc2ddc2d81ae1d5a1e17c56bb80 waits for approval
Error: there is no result yet: ask again with telltale vault result b028a5d1615290b1ae45a64be7ebbc2bda9f8cc2ddc2d81ae1d5a1e17c56bb80
```

Now `show` or `approve` that request. Every holder's `telltale` comes to the same answer:

```text
Error: no rule of operation github-token permits it
```

Refuse it, so that everyone sees why:

```sh
telltale vault refuse <request> --reason "not a deployment" --identity vault-tutorial/identity.yaml
```

## Clean up

Press Ctrl+C in the second terminal, if the network still runs. Then delete the `vault-tutorial` folder, with the ledgers in it, and your keys in the keychain:

```sh
# On a Mac
security delete-generic-password -s "telltale vault" -a "$PWD/vault-tutorial/keys"

# On Linux
secret-tool clear service "telltale vault" username "$PWD/vault-tutorial/keys"
```

To start again, begin with a new, empty folder.

## Next steps

- [Understand the parts](/vault/concepts), and who can do what alone.
- [Set up a network](/vault) with ledgers, observers, and vaults of its own.
- [Run the whole network in a test](/vault#run-the-whole-network), with two people's devices and cloud vaults that do the operation. It needs Docker.
- [See the Mac and iPhone apps](/vault/apps).
