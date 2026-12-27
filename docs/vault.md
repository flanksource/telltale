# Share secrets that nobody can open alone

A Telltale vault splits a secret between phones, Macs and cloud vaults of several organizations. Enough of them must agree before it is used, and it is only ever *used*: a vault does one approved operation, returns the result and forgets the secret.

> **Don't put real secrets in it yet.** Everything here is tested against an imitation of AWS. It has not run on real Nitro hardware, and nobody outside has reviewed it. See [what is not proven](#what-is-not-proven).

## Who does what

| Part | Command | Does |
| --- | --- | --- |
| Vault | `telltale-vault serve` | Holds shares in the cloud, and does approved operations |
| Observer | `telltale-vault observe` | Checks vaults against AWS's own answers, and signs what it saw |
| Ledger | `telltale-vault ledger` | Keeps one organization's signed statements, in an append-only log |
| Witness | `telltale-vault witness` | Cosigns another organization's ledger. More than half of a ledger's witnesses have to, so that it can't show two versions |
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
- **`operations`** are `sign`, `issue`, `call` and `reshare`. There is none that reveals a secret. Each has Cedar rules. A policy can't have both `sign` and `issue`: a signature can be the one that a token is made with. Give a key that signs a policy of its own, like [this one](https://github.com/flanksource/telltale/blob/main/examples/vault/partner-release.yaml).
- **A canary is a whole secret ARN**, with the six characters at its end.
- **`settle`** is the least time that a dangerous operation waits, because cloud logs arrive late. It runs only after a check that covers the time of the request. CloudTrail signs its logs once an hour, so expect more than an hour on AWS.

`telltale vault policy crd` prints the CustomResourceDefinition.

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
4. **Enrol members** and apply the policy. Both print a draft. Administrators check and sign it, and one records it:

   ```sh
   telltale vault enrol alice-mac.yaml > draft.json
   telltale vault sign draft.json > signed.json
   telltale vault record signed.json
   ```

   `record` fails if the statement doesn't count, and says why.

5. **Put the secret in** from stdin, so that it is in no shell history. That prints a draft too, for as many administrators as your organization needs: `telltale vault put github-app-key < key.pem > draft.json`.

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

## When something goes wrong

| Problem | Do |
| --- | --- |
| Lost phone or Mac | `telltale vault suspend acme/alice-iphone --reason lost`. One administrator is enough, for members of their own organization. From then on it can't read a ledger or approve anything, until it is enrolled again. Then change the policy, and ask for the `reshare` operation |
| Canary used | Find out why. Then `telltale vault clear <trip>`, signed by every affected organization |
| Secret may have leaked | Replace it at its source, and `put` the new one. Resharing doesn't undo a leak |
| A ledger of another organization is away | Its members can't read yours after five minutes, since nobody knows who is suspended. Yours still can |
| Too few holders left in a group | The secret is lost. Keep spare members in every group |
| Anything else | `telltale vault log` checks every ledger, and shows open requests, tripped canaries and statements that were ignored |

## Use a device as the access broker's second factor

`pkg/vault/accessgrants` has the broker's two hooks. `Verify` accepts an answer that an enrolled device signed for exactly this action and grant, at most five minutes ago. Tell it the organization of a caller as well as the name. `Alert` tells a push service the grant's ID, and nothing else.

## What is not proven

| Not proven | Why |
| --- | --- |
| Nitro attestation and KMS enforcement | The tests imitate both, from AWS's documentation |
| How late CloudTrail is | The imitation has the delay that a test chooses |
| iPhones | There is no app yet. Tests simulate one with the same protocol |
| Macs in production | Their keys are real, but App Attest needs macOS 27. A production ledger accepts only iPhones for now, so it refuses every Mac |
| GCP and Azure | Not built |

## Run the whole network

```sh
gavel test --framework ginkgo --recursive=false ./cmd/telltale-vault
```

This starts two organizations with their ledgers, witnesses, observers and three vaults as separate processes, against [MiniStack](https://github.com/ministackorg/ministack) in Docker. It then goes through a normal deployment and the attacks. Docker is required. On a Mac it also uses a key in the Secure Enclave, without Touch ID, so the screen has to be unlocked. Set `TELLTALE_VAULT_SOFTWARE_KEYS=1` to leave the Secure Enclave out.
