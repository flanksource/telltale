---
description: Set up a Telltale vault, which splits a secret between people and clouds of several organizations.
---

# Share secrets that nobody can open alone

A Telltale vault splits a secret between phones, Macs and cloud vaults of several organizations. Enough of them must agree before it is used, and it is only ever *used*: a vault does one approved operation, returns the result and forgets the secret.

> **Don't put real secrets in it yet.** Everything here is tested against an imitation of AWS. It has not run on real Nitro hardware, and nobody outside has reviewed it. See [what is not proven](#what-is-not-proven).

New to this? Read the [concepts](/vault/concepts), or [share your first secret](/tutorials/first-vault) on one computer. There are also pages on the [Mac and iPhone apps](/vault/apps) and a [reference](/vault/reference).

## Who does what

| Part | Command | Does |
| --- | --- | --- |
| Vault | `telltale-vault serve` | Holds shares in the cloud, does approved operations, and [witnesses](#have-vaults-witness-the-ledgers) ledgers for the policies that name it |
| Observer | `telltale-vault observe` | Checks vaults against AWS's own answers, and signs what it saw |
| Ledger | `telltale-vault ledger` | Keeps one organization's signed statements, in an append-only log |
| Person or job | `telltale vault` | Enrols, asks, approves and refuses |

Each holder reads the ledgers and decides for itself. No server can approve on its behalf.

## Write a policy

A `VaultPolicy` says who holds shares, what proof is needed and which operations exist. [The example](https://github.com/flanksource/telltale/blob/main/examples/vault/partner-deploy.yaml) lets two organizations deploy together.

```sh
telltale vault policy validate examples/vault/partner-deploy.yaml
```

`validate` prints the groups that have to agree.

- **Every group in `groups` is required**, with `need` of its members. The mathematics enforces this, not only the software.
- **A policy is refused if one person could satisfy every group**, or one organization where several share the secret. The devices of a person count once. If all its vaults are on one cloud provider, it must say `acceptSingleProvider: true`.
- **Whoever shares a secret now has to agree to a change.** A new revision needs the administrators of the organizations that it lists, and of those that the revision in force lists.
- **`trust`** lists the checks that a vault must pass, how many observers must agree and how old their word may be.
- **`witnesses`** are the vaults that must have seen the ledgers, and how many of them. [They are optional](#have-vaults-witness-the-ledgers).
- **`operations`** are `sign`, `issue`, `call` and `reshare`. There is none that reveals a secret. Each has Cedar rules. A policy can't have both `sign` and `issue`: a signature can be the one that a token is made with. Give a key that signs a policy of its own, like [this one](https://github.com/flanksource/telltale/blob/main/examples/vault/partner-release.yaml).
- **A canary is a whole secret ARN**, with the six characters at its end.
- **`settle`** is the least time that a dangerous operation waits, because cloud logs arrive late. It runs only after a check that covers the time of the request. CloudTrail signs its logs once an hour, so expect more than an hour on AWS.

`telltale vault policy crd` prints the CustomResourceDefinition.

### Have vaults witness the ledgers

Whoever runs a ledger could show one version of it to some and another to the rest. A witness prevents that: it signs each new state of a ledger, and only if it continues the last state that it signed. It learns nothing of what the entries say.

Every vault can be a witness, with no key or service of its own. A policy says which are, and how many it needs:

```yaml
witnesses: {need: 1, members: [acme-aws-1, partner-aws]}
```

- **A vault doesn't count for its own organization's ledger**, since whoever runs that ledger may have the vault's key too. Here Acme's ledger needs `partner-aws`, and the partner's needs `acme-aws-1`. It counts where one organization uses a policy alone, and then protects only from a ledger that somebody else got into.
- **`need` is more than half of those that count, for every ledger.** Otherwise a ledger could show one version to some of them and another to the rest. A policy where that can't be is refused.
- **The count is per policy, and for the ledger of each of its organizations.** Every holder checks it before it gives its share, so whoever runs a ledger can't lower it.
- **If too few answer, requests of that policy wait.** Nothing is lost, and other policies go on. A new revision, or a new version of the secret, also waits, and until its witnesses see it the older one can't be used either. If they saw it more than five minutes from the time that the ledger gives it, it doesn't count: record it again. In the example every witness has to be there. For one of them to be away, each organization needs three, and `need: 2`.
- **If they are gone for good**, the organizations that share the secret sign a revision with other witnesses, or with none.

**Without `witnesses`, everybody relies on whoever runs each ledger** to show all of them the same. `validate` says so. That is also so for everything that no such policy covers, such as who is enrolled before the first policy, and who may read a ledger.

Witnesses don't prevent everything yet:

- **One organization acting alone can't show two versions, but two together can**, unless `need` is all of those that count.
- **Whoever runs a ledger can still refuse to record something, or close it to an organization that it was meant for.** A statement says who it is for, and whoever records it checks that the ledger shows it to all of them. The organization that was left out can't see that. So if a command says that something was not recorded as it should be, tell the others yourself, above all when it is the suspension of a lost phone.
- **It can date an entry up to five minutes wrong**, since clocks differ. Everybody gets the same time for it, and a copy that saw the ledger without the entry refuses one that is dated before that.

Vaults need to be reachable at their `url` from every organization's ledger. Keep a vault's `directory`: `witnessed.jsonl` in it is what stops it from signing a second version.

### Keep a key in a cloud key service

A key that one organization uses alone needs no shares. With `spec.keys`, a policy says which Google Cloud KMS key a secret is, and the [access broker on Kubernetes](/access-proxy/broker-kubernetes#use-a-github-app) uses it. No vault does. [This example](https://github.com/flanksource/telltale/blob/main/examples/vault/github-app-in-kms.yaml) is the key of a GitHub App.

- `keys` is in place of `groups`, `trust`, `witnesses`, `vaults` and `executors`. Nobody has to agree to a use, and there is no ledger. Turn on the Data Access logs of Cloud KMS for a record of each signature.
- There is one operation, of the kind `issue`. Its `policy` decides on each `context.repository`, and `permissions` is the most that any role can have.
- Whoever may use the key in Google Cloud can sign with it without this policy.

## What an observer checks

| Check | Passes when |
| --- | --- |
| `identity` | AWS's identity token and the attestation document name the same account, role and machine, for this challenge |
| `measurements` | The machine runs a release that the policy lists |
| `key-policy` | KMS uses the vault's key only for those measurements |
| `worm` | The log bucket has Object Lock in compliance mode for long enough |
| `log-integrity` | The trail runs, covers all regions, leaves nothing out and has an unbroken chain of digests |
| `canaries` | No canary was used, and a deliberate probe did show up in the log |

An answer of "access denied" fails the check. A change to the key policy, trail or bucket fails its check even after somebody changes it back, until administrators enrol the vault again. A used canary blocks its vault until every affected organization signs that it is cleared.

An observer verifies each hourly digest of CloudTrail, with every log file that it lists, from the vault's enrolment on. What it verified is in its `directory`, so keep that. A trail needs a digest from before the vault is enrolled, so start it at least an hour or two earlier. AWS doesn't guarantee when an event reaches the logs: an observer relies on a digest only up to `delivery` before its end, which is `15m` unless its settings say otherwise.

The observer's role needs these permissions:

| Service | Actions | On |
| --- | --- | --- |
| CloudTrail | `GetTrail`, `GetTrailStatus`, `GetEventSelectors`, `LookupEvents`, `ListPublicKeys` | The trail. The last two also in `us-east-1`, where AWS logs changes to roles |
| S3 | `ListBucket`, `GetBucketObjectLockConfiguration` | The log bucket |
| S3 | `GetObject` | `AWSLogs/<account>/*` in it |
| KMS | `DescribeKey`, `GetKeyPolicy`, `ListGrants`, `GetPublicKey` | The vault's key, which can't be a multi-Region one |
| EC2 | `DescribeInstances`, `DescribeInstanceAttribute` | The vault's instance |
| Secrets Manager | `GetSecretValue` | The probe only |

## Set up an organization

Settings are in `~/.config/telltale/vault-identity.yaml`, or the file given with `--identity`:

```yaml
name: acme/alice-mac
enclave: /Users/alice/.config/telltale/keys/enclave.json
member: /Users/alice/.config/telltale/member.json
network: /Users/alice/.config/telltale/network.yaml
directory: /Users/alice/.config/telltale/ledgers
```

Use `key` and `share` with PEM files in place of `enclave` for a job or an administrator without a Mac.

1. **Make keys.** On a Mac, build the helper with `swift build --package-path clients/apple -c release`, then run `telltale vault keys <directory> --enclave <path of telltale-enclave>`. The keys can't leave the Secure Enclave, and each use needs Touch ID.
2. **Begin the ledger** with `telltale vault init genesis.yaml`. It prints what the other organizations add to their `network.yaml`. A ledger is `test` or `production` for good. In `network.yaml`, list the IDs of your devices' app under `apps`: a device with its keys in any other app isn't enrolled. Every organization needs the same list.
3. **Start** the ledger, the witnesses, the observers and the vaults, each with its own settings file. A production network needs HTTPS addresses: give a service `certificate` and `certificateKey`, or put something in front of it that answers with HTTPS.
4. **Enrol members** and apply the policy. Both print a draft with your signature on it. Each other administrator checks and signs it, and one of you records it. Don't sign your own draft again: `record` refuses a statement that somebody signed twice.

   ```sh
   telltale vault enrol alice-mac.yaml > draft.json
   telltale vault sign draft.json > signed.json
   telltale vault record signed.json
   ```

   `record` fails if the statement doesn't count, and says why.

5. **Put the secret in** from stdin, so that it is in no shell history. That prints a draft too, for as many administrators as your organization needs: `telltale vault put github-app-key < key.pem > draft.json`.

## Prepare an AWS account

Sign in to the account as you would for the `aws` command, and see what a vault needs there:

```sh
telltale vault aws init partner-deploy.yaml --vault acme-aws-1 --organization acme --region eu-west-1
```

Nothing changes until you add `--apply` and the `--account` that you mean. Give it every policy that names the vault, or the others stop accepting it. It makes one CloudFormation stack:

| Makes | So that |
| --- | --- |
| A P-256 key in KMS | Only the releases in the policy can use it. Nobody else in the account can, unless they change the key's policy, which observers see |
| A bucket with Object Lock in compliance mode | **Nobody can delete a log for as long as the policy says, not even the account's owner.** You pay for that storage until then |
| A trail for every region | Every use and change is in the log |
| Two roles | The vault can prove who it is, and observers can read what they check. They also see the list of the account's instances and its log of events |
| A canary and a probe | A break-in shows, and so does a log that stopped |

It also lets the account's roles get identity tokens, if that is off. This is a setting of the whole account, so it is not in the stack.

`--apply` ends with the vault's `member.yaml`. Add its `signKey` and `url`, and [enrol it](#set-up-an-organization) an hour or two after `--apply`: observers need a digest of the log from before that, and AWS writes one an hour. Start its machine with the instance profile that the command prints, IMDSv2, no SSH key and no user data. There is no image for that machine yet.

Run without `--apply` later, it compares the template and not what is really there. Observers find what somebody changed.

Deleting the stack leaves the key and the bucket.

### Move to a new release

The order matters. The key may only be open to releases that every policy in use accepts, and a secret stays under its older policy until it is shared again.

1. Add the release to the policy, and apply it.
2. Ask for the `reshare` operation, for every secret of the policy.
3. Run `telltale vault aws init` with the new policy, for each vault, and enrol the vault again.
4. Start the machines with the new release.

To take the old release away, begin with the accounts: run `init` with a policy that lacks it and enrol the vaults again. Then apply that policy, and reshare.

## Prepare an Azure subscription

A vault can't run in Azure yet, and nothing here can be enrolled. This makes what one will need, so that you can try it in a subscription for tests:

```sh
telltale vault azure init partner-deploy.yaml --vault partner-azure --subscription <id> --location westeurope --release-policy release.json
```

It signs in with `az login`, or with the variables of a service principal. `release.json` is a [Secure Key Release policy](https://learn.microsoft.com/en-us/azure/confidential-computing/skr-policy-examples): what a machine has to prove before it gets the key.

Azure never changes a key that is there. To use another release policy, use another resource group, which the command says too.

With `--apply` it makes a resource group with a Key Vault, two identities, a canary, a probe and storage for the logs. Azure can't lock how long logs are kept until that is set up, so run it a second time with `--lock`. **Nobody can undo the lock.** From then on, always use `--lock`.

## Use a secret

```sh
telltale vault request github-app-key github-token --input repository=deploy --reason "deploy v1.4.0"
```

It prints the request's ID, and then waits for the result. It stops at once if the vault that should do it refuses. If you stop it, read the result later with `telltale vault result <request>`, on the same computer. Holders look at it and decide:

```sh
telltale vault show <request>
telltale vault approve <request>
telltale vault refuse <request> --reason "not during the freeze"
```

`show` says what will be done, under which policy, where the secret goes, who gets new shares and why it can't be approved yet, if so. A device can't approve a request that it made. That person's other device can, and counts as the same person.

## Approve in the Mac app

The app shows open requests, says why one can't be approved, and approves, refuses and suspends. It runs `telltale vault` for all of it, so the checks and the keys are the same. `show` and `log` print JSON with `--json`.

```sh
task vault-app
open ".bin/Telltale vault.app"
```

It uses `~/.config/telltale/vault-identity.yaml`. For another one, or to look around with sample data:

```sh
open ".bin/Telltale vault.app" --args --identity ~/acme/vault-identity.yaml
open ".bin/Telltale vault.app" --args --demo
```

- **It reads only when you ask**, with **Read again** or ⌘R. With keys in the Secure Enclave, each read of a ledger needs Touch ID.
- **Approve works only after a check without a problem**, and until the request closes. If telltale stops with an error, check again first.
- **Text size** changes with ⌘+ and ⌘-.
- **Some screens say "not available yet"**, since telltale has no source for them: your own sign-ins, earlier requests, your devices, who holds the shares, each separate check, notifications and the comparison of words when you enrol. Only the demo fills them in.

`task vault-app:test` tests it without Xcode. With `TELLTALE_VAULT_APP=1`, the tests of `cmd/telltale-vault` also run it against [a whole network](#run-the-whole-network).

## When something goes wrong

| Problem | Do |
| --- | --- |
| Lost phone or Mac | `telltale vault suspend acme/alice-iphone --reason lost`. One administrator is enough, for members of their own organization. From then on it can't read a ledger or approve anything, until it is enrolled again. Then change the policy, and ask for the `reshare` operation |
| Canary used | Find out why. Then `telltale vault clear <trip>`, signed by every affected organization |
| Secret may have leaked | Replace it at its source, and `put` the new one. Resharing doesn't undo a leak |
| A ledger of another organization is away | Its members can't read yours after five minutes, since nobody knows who is suspended. Yours still can |
| A request waits for witnesses | Its policy names vaults that are away or suspended. Bring them back, or sign a revision with others |
| Too few holders left in a group | The secret is lost. Keep spare members in every group |
| Anything else | `telltale vault log` checks every ledger, and shows open requests, tripped canaries and statements that were ignored |

## Use a device as the access broker's second factor

`pkg/vault/accessgrants` has the broker's two hooks. `Verify` accepts an answer that an enrolled device signed for exactly this action and grant, at most five minutes ago. Tell it the organization of a caller as well as the name. `Alert` tells a push service the grant's ID, and nothing else.

## Keep a program's secrets in an offline hub

Some secrets belong to one organization and are used all day, such as the key that push notifications are signed with. An offline hub keeps those. It is a machine of its own on your [Tailscale](https://tailscale.com) network, with no address that the internet can reach, and it rather uses a secret for a program than give it out.

Whoever has root on that machine has every secret in it. Where that is too much, use a vault, which splits a secret between organizations.

```yaml
tailnet:
  hostname: telltale-offline
  tags: [tag:telltale-hub]
  directory: /var/lib/telltale/tailnet
  authKey: /etc/telltale/auth-key # For the first start only
secrets:
  file: /var/lib/telltale/secrets
  log: /var/lib/telltale/secrets.log
  rules: /etc/telltale/secrets.cedar
  key: {enclave: {file: /var/lib/telltale/enclave.json}}
  recovery:
    need: 2
    keys: {alice: <public key>, bob: <public key>, carol: <public key>}
  operations:
    telltale/apns: {apns: {keyId: ABC123DEFG, teamId: TEAM123456}}
```

- **`key`** protects the file. It is in the Secure Enclave of a Mac (`enclave`), or in a cloud's key service (`awsKMS`, `gcpKMS` or `azureKeyVault`). For a Mac, make it with `telltale-vault-hub key hub <file>`. After that Mac starts, somebody has to log in once before the hub can use it.
- **`operations`** are what the hub does with a secret: `apns` and `github` make tokens for an hour at most, `sign` signs a digest, and `http` makes a request with the secret in a header.
- **`rules`** are Cedar policies. Without one that permits it, everything is refused. A person's `subject` is their login, and a machine with tags has them as its `groups`:

```cedar
@id("push")
permit (principal, action == Action::"issue", resource == Secret::"telltale/apns")
when { principal.groups.contains("tag:telltale-public-hub") };

@id("administrators")
permit (principal, action in [Action::"list", Action::"info", Action::"put", Action::"activate", Action::"delete"], resource)
when { principal.subject == "alice@acme.com" };
```

An administrator of your tailnet can give a machine any tag, so name logins in the rules for people. The hub reads its settings and rules when it starts, so restart it after a change.

Run the hub with `telltale-vault-hub serve <settings.yaml>`. It is no part of a release yet: build it with `go build .` in `cmd/telltale-vault-hub`. Then use it from any machine on the tailnet:

```sh
telltale-vault-hub secrets --hub http://telltale-offline put telltale/apns < AuthKey_ABC123DEFG.p8
telltale-vault-hub secrets --hub http://telltale-offline issue telltale/apns
```

The first version of a secret is active at once. A later one waits for `activate <name> <version>`, so that you can go back in the same way. The log has every attempt, allowed or not, before it is answered, with the secret's name and never its value. If the log can't be written, nothing is done.

### Move it to another machine

Copy `file` somewhere else after each change. Nobody can read a copy without the hub's key or enough administrators. For a key in a Mac, `recovery` is required, because that key is lost with the Mac.

1. **Before you need it,** each administrator runs `telltale-vault-hub key administrator <file>` on their own Mac, and gives you the public key that it prints.
2. **On the new machine,** put the copy in place, make a new `key`, and run `telltale-vault-hub recover start <settings.yaml>`. It prints a request and a code.
3. **Send the request** to the administrators, and tell each of them the code yourself, by voice. Whoever has a copy of the file could send a request too, but not with your code.
4. **Each administrator** runs `telltale-vault-hub recover give --as alice --key <file> --code <code> < request`, and sends back the answer. Paste those where step 2 waits.

A new list of administrators applies from the next start. Copies from before then still open for the old ones.

## What is not proven

| Not proven | Why |
| --- | --- |
| Nitro attestation and KMS enforcement | The tests imitate both, from AWS's documentation |
| How late CloudTrail is | The imitation has the delay that a test chooses |
| iPhones | There is an [iPhone app](/vault/apps), which you build yourself, since it isn't distributed. Its test runs in a simulator, which has no App Attest. On an iPhone it uses App Attest's development environment, which only a test ledger accepts |
| Macs in production | Their keys are real, but App Attest needs macOS 27. A production ledger accepts only iPhones for now, so it refuses every Mac. A test ledger needs App Attest too, which the Mac app doesn't provide yet, so no real Mac can be enrolled |
| The CloudFormation stack | MiniStack makes all of it but the trail and the bucket's lock, and observers accept the result. It has not run on AWS |
| The offline hub | It ran on an imitation of Tailscale, with a key in a file. No real tailnet, cloud key or push to Apple has been tried |
| GCP and Azure | Not built. `telltale vault azure init` only prepares a subscription, and was tested against an imitation of its API |

## Run the whole network

```sh
gavel test --framework ginkgo --recursive=false ./cmd/telltale-vault
```

This starts two organizations with their ledgers, observers and three vaults as separate processes, against [MiniStack](https://github.com/ministackorg/ministack) in Docker. It then goes through a normal deployment and the attacks. Docker is required. On a Mac it also uses a key in the Secure Enclave, without Touch ID, so the screen has to be unlocked. Set `TELLTALE_VAULT_SOFTWARE_KEYS=1` to leave the Secure Enclave out.
