---
description: Look up VaultPolicy fields by task, the settings files of each vault service, and every vault command.
---

# Vault policy and CLI reference

Use this page to write a `VaultPolicy`, configure a vault service, or find a command. For the full list of fields and flags, see the generated [VaultPolicy](/reference/resources/vaultpolicy) and [command line](/reference/cli) pages. For the ideas behind them, see [Vault concepts](/vault/concepts).

## VaultPolicy

Start from [an example](https://github.com/flanksource/telltale/blob/main/examples/vault/partner-deploy.yaml), and check your changes:

```sh
telltale vault policy validate partner-deploy.yaml
```

`validate` reads only the file. `apply` also checks the members: that they are enrolled, and that no person, organization, or cloud provider could act alone.

### Say who shares which secrets

| Field | Meaning |
| --- | --- |
| `metadata.name` | Name of the policy. A secret belongs to one policy, and can't move to one of another name |
| `spec.description` | What it is for |
| `spec.revision` | Starts at 1. A change needs a higher number |
| `spec.organizations` | Those that share the secrets. Administrators of each sign the policy |
| `spec.secrets` | Names of the secrets |

### Say who has to agree

| Field | Meaning |
| --- | --- |
| `spec.groups` | Every group is required |
| `groups[].need` | How many of its members have to agree |
| `groups[].members` | Names of enrolled devices or vaults, without the organization. A member can be in one group only, and no two organizations can use the same name |
| `spec.threshold` | Set to `true` to have holders sign with their shares, so that [nobody rebuilds the key](/vault#sign-without-rebuilding-the-key). Only for the RSA key of a GitHub App, with operations of the kind `issue` and one group, whose `need` is 2 or more |
| `spec.acceptSingleProvider` | Set to `true` if all cloud vaults are with one provider. Only AWS and Kubernetes work today, and all clusters count as one provider, so a policy with cloud holders needs it |
| `spec.requireAttestedDevices` | Set to `true` to refuse devices without Apple's proof that their keys are in the genuine app. Macs have none today, so no Mac can then hold a share or approve |

### Say which vault acts

| Field | Meaning |
| --- | --- |
| `spec.executors.members` | Cloud vaults that may use the secret. A request goes to the first one, unless it names another |
| `spec.executors.trust` | Name of the trust that they need |
| `spec.vaults` | Name of the trust that cloud holders need. Required if a cloud vault holds a share |

### Say what a cloud vault has to prove

Each entry of `spec.trust` is a set of requirements with a name.

| Field | Meaning |
| --- | --- |
| `platform` | `aws-nitro` or `kubernetes`. Left out, it is `aws-nitro`. With `kubernetes`, whoever administers the cluster could use the vault's shares: see [choose where a vault runs](/vault#choose-where-a-vault-runs) |
| `checks` | [What an observer checks](/vault#what-an-observer-checks): `identity`, `measurements`, `key-policy`, `worm`, `log-integrity`, and `canaries`. The first two are required, and the only ones for `kubernetes` |
| `measurements` | The releases that a vault may run. Each has a `release` name, and its `pcrs` or, for `kubernetes`, its `image` |
| `measurements[].image` | Digest of the container image, as `sha256:` and 64 hexadecimal digits. Only for `kubernetes` |
| `measurements[].pcrs` | Platform configuration registers (PCRs) by number, each 48 bytes in hexadecimal. Give 4 and 12, or 7, for an EC2 instance, or 0 for an enclave. PCR 4 always needs 12. A register of only zeros is refused |
| `minRetention` | How long nobody can delete the logs, such as `8760h` for a year. Required with `worm`, and refused for `kubernetes`. `vault aws init` makes the bucket's lock from it, rounded up to whole days |
| `observers.need` | How many observers must have seen the vault pass |
| `observers.independent` | How many of those must be of another organization than the vault. At least 1 if several organizations share the secret, and 0 if there is one |
| `maxAge` | How old an observation may be, such as `10m`. Keep it longer than the observers need for a round, or requests wait |

Durations use `s`, `m`, and `h`. There is no unit for days.

### Have vaults witness the ledgers

| Field | Meaning |
| --- | --- |
| `spec.witnesses.members` | Cloud vaults that cosign each ledger. Leave `witnesses` out to need none |
| `spec.witnesses.need` | How many have to. It must be more than half of those that count for each ledger |

A vault doesn't count for its own organization's ledger, unless there is only one organization. See [have vaults witness the ledgers](/vault#have-vaults-witness-the-ledgers).

### Say what the secret can do

Each entry of `spec.operations` has a `name` and a `kind`.

| Kind | The secret is | Settings | Input of a request |
| --- | --- | --- | --- |
| `sign` | An RSA or elliptic curve private key in PEM, as PKCS #1 or #8 | None | `sha256`: the digest in hexadecimal |
| `sign-batch` | The same | None | `digests`: up to 256 lines, as `shasum -a 256` prints them |
| `issue` | The private key of a GitHub App in PEM | `github` | `repository`: its name, without the owner |
| `call` | Any text that goes in a header | `http` | `method`, `path`, and optionally `body` |
| `reshare` | Any | None, and no `policy` | None. Only an administrator can ask |

A policy can't have `issue` beside `sign` or `sign-batch`. A signature could be the one that a token is made with.

#### Sign several digests with one approval

Each `sign` is a request of its own, which people approve one by one. With `sign-batch`, they approve a whole list, such as every file of a release:

```sh
shasum -a 256 telltale-darwin-arm64 telltale-darwin-amd64 > digests.txt
telltale vault request release-key sign-files --input-file digests=digests.txt --reason "release v1.4.0"
```

The result has a signature for each name, in the same order, and the public key:

```json
{"signatures": [{"name": "telltale-darwin-arm64", "sha256": "…", "signature": "…"}, …], "publicKey": "…"}
```

- **All or nothing.** If a line isn't a digest in small letters, two spaces and a name, or if two names are the same, every holder and the vault refuse the request before anybody can approve it.
- **The names are only what the requester says.** Nothing proves that a digest is of the file with that name. Compare the digests with your own build before you approve.
- **A rule reads the list as one text**, `context.digests`. It can't look at one line at a time, so limit who may ask rather than what is in the list.
- **Update every member first.** Older versions of `telltale`, `telltale-vault` and the apps don't know this kind, and ignore a policy that has it.

#### Sign a Mac app

A Mac app has a signature for each program in it and each architecture. `telltale vault app` finds what they are over, so that one approval signs the whole app with a Developer ID key that no build machine ever has:

```sh
codesign --force --sign - --options runtime Example.app
telltale vault app prepare Example.app --certificates developer-id.pem --request request.json > digests.txt
telltale vault request developer-id sign-files --input-file digests=digests.txt --reason "Example v1.4.0" > signatures.json
telltale vault app finish Example.app --request request.json --signatures signatures.json
```

- **The app needs an ad hoc signature first**, of each program and then of the app, with the hardened runtime. The new signatures keep its identifiers and entitlements.
- **`developer-id.pem` has three certificates, and no key**: the Developer ID Application certificate, the one that issued it and Apple's root.
- **`prepare` doesn't change the app.** Keep the app and `request.json` as they are until `finish`. It changes nothing if a signature is missing or by another key, or if the app changed since.
- **`finish` asks Apple's server for the time of each signature**, which Apple needs to notarize the app. The server gets a digest of the signature. The app isn't notarized yet: use `notarytool` and `stapler` as before.
- **Approve only a build that you trust.** The digests are of the signatures' contents, so they aren't what `shasum` prints for the programs, and they don't show what a program does.
- **Not yet:** frameworks, plug-ins and apps inside the app, and disk images.

| Field | Meaning |
| --- | --- |
| `settle` | How long a request waits before anybody acts, such as `20m`. It then also needs observations whose logs cover the time of the request, so it is refused with a trust for `kubernetes` |
| `policy` | Cedar rules. Required, except for `reshare` |
| `github.appId` | ID of the GitHub App, from its settings page |
| `github.installationId` | ID of the app's installation in your GitHub organization. It is the number at the end of the installation's address |
| `github.permissions` | What each token can do, such as `contents: read` |
| `github.api` | Another GitHub API address. The default is `https://api.github.com` |
| `http.url` | The `https` address that requests go below |
| `http.header`, `http.prefix` | The header that gets the secret, and what comes before it, such as `Bearer ` with its space |

Put numbers such as `appId` in quotes, since they are strings.

A `call` doesn't follow redirects. Its answer can have up to 1 MiB, and it fails if the answer has the secret in it.

### Write the rules

Without a rule that permits a request, nobody can approve it. A `forbid` always wins.

| In Cedar | Is |
| --- | --- |
| `principal` | `Workload::"organization/name"` of whoever asks. Its tags are `role` and, for a device, `person` |
| `action` | `Action::"vault:<operation>"`. You can leave it open, since the rules are only for this operation |
| `resource` | `Secret::"<secret>"` |
| `context` | The input of the request, all as strings |

This operation lets one job publish incidents, and nothing else:

```yaml
operations:
  - name: publish-incident
    kind: call
    http: {url: "https://status.example.com/api", header: Authorization, prefix: "Bearer "}
    policy: |
      @id("incidents-only")
      permit (principal == Workload::"acme/deploy-job", action, resource) when { context.method == "POST" && context.path == "/v1/incidents" };
```

### Use a broker signing key instead

Each entry needs exactly one of `kms` or `valueFrom`. Inline keys and other sources are refused.

| Field | Meaning |
| --- | --- |
| `spec.keys[].secret` | A name from `spec.secrets`. Every secret needs its key |
| `spec.keys[].kms` | A version of a Google Cloud Key Management Service (KMS) key, as `gcpkms://projects/…/cryptoKeyVersions/1` |
| `spec.keys[].valueFrom.secretKeyRef` | `name` and `key` of an RSA PEM in a [Secret in the broker namespace](/access-proxy/broker-kubernetes#sign-with-a-kubernetes-secret). This exposes the private key to the broker |

Such a policy is for the access broker and not for a vault. It has no `groups`, `trust`, `witnesses`, `vaults`, `executors`, `acceptSingleProvider`, or `threshold`, and exactly one operation, of the kind `issue`. That one can't have `settle` or `github.api`. `validate` still prints that the policy needs no witnesses, which doesn't matter here. See [keep a key in a cloud key service](/vault#keep-a-key-in-a-cloud-key-service).

## Settings files

Each file is YAML. An unknown field is an error. Relative paths are relative to the folder that you start the command in.

### Who you are

`telltale vault` reads `~/.config/telltale/vault-identity.yaml`, or the file in `--identity`.

| Field | Meaning |
| --- | --- |
| `name` | Who you are, as `organization/name` |
| `key.enclave.file` | File with keys that only this Mac's Secure Enclave can use |
| `key.keychain.item` | Item with your keys in the keychain of your Mac or Linux desktop |
| `key.awsKMS` | `keyID` and `region` of a key in AWS KMS, for a service or job. It takes its credentials from the usual AWS settings |
| `key.gcpKMS` | `keyID` of a key in Google Cloud KMS with its version, as `projects/…/cryptoKeyVersions/1`, for a service or job. It uses Application Default Credentials |
| `key.insecure.file`, `key.insecure.share` | Plain PEM files with the P-256 key that signs, and with the one that opens a device's shares. For tests: a production network refuses them |
| `member` | File with the statement that enrolled you. Administrators need none |
| `network` | The `network.yaml` with every organization's ledger |
| `directory` | Where copies of the ledgers and your open requests are kept. Keep it: the copies show if a ledger goes back |

`key` has exactly one of these places. `telltale vault keys` prints it. Versions before this had `key`, `share` and `enclave` as paths, which `telltale` refuses with what to write in place of them.

`member` is the signed statement alone. `sign` and `enrol` print it inside `signed`, so take it out:

```sh
jq .signed signed.json > member.json
```

### telltale-vault serve

| Field | Default | Meaning |
| --- | --- | --- |
| `name`, `key`, `member`, `network`, `directory` | | As above. `witnessed.jsonl` in `directory` stops the vault from signing two versions of a ledger |
| `listen` | | Address to answer on, such as `127.0.0.1:8443` |
| `certificate`, `certificateKey` | | PEM files, to answer with HTTPS. Give both or neither |
| `interval` | `5s` | How often it looks for something to do |
| `attest` | `/usr/bin/nitro-tpm-attest` | Program that gets the machine's attestation document |

It takes its AWS region and credentials from the usual AWS settings, such as the instance profile.

For a vault in a pod, give `kubernetes` in place of `attest`. Its `key` is in `awsKMS` or `gcpKMS`, or left out in a test network. It then reads nothing of AWS, and needs no `member`: it finds its enrolment in the ledger. It isn't a witness.

| Field | Meaning |
| --- | --- |
| `kubernetes.url` | Address that others reach it at, for its enrolment |
| `kubernetes.keys` | Directory on the pod's volume. On its first start the vault makes the key that opens its shares there, and one to sign with if it has no `key`, for itself alone to read. If only one of the two is there, it doesn't start |
| `kubernetes.storage` | The key that encrypts the one that opens its shares: `awsKMS`, `gcpKMS` or `azureKeyVault` with its `keyID`. Required in a production network |
| `kubernetes.api` | `server`, `certificateAuthority` and `token` of another API server. Leave it out in a pod |

Its service account needs the right to `create` `serviceaccounts/token` for its own name, and Kubernetes has to mount its token.

### telltale-vault observe

| Field | Default | Meaning |
| --- | --- | --- |
| `name`, `key`, `member`, `network`, `directory` | | As above. What it already verified is in `directory` |
| `interval` | `2m` | Pause between rounds |
| `probeWait` | `15m` | How long it waits for its probe to show up in the log |
| `delivery` | `15m` | How late an event may reach CloudTrail's log files. Observations cover the log only until this long before the end of its last digest |

| `clusters` | | Where it may read the pods of vaults on Kubernetes, by the vault's `organization/name`. Each has `server`, `certificateAuthority` and `token`, the last two as files, or is `{}` for the cluster that the observer runs in. Without an entry, `measurements` fails for that vault |

An observer doesn't listen. It gets AWS credentials for its role from each vault on AWS that it checks. For a vault in a pod it uses its own right to `get` pods in the vault's namespace.

### telltale-vault ledger

| Field | Default | Meaning |
| --- | --- | --- |
| `organization` | | Whose ledger it is |
| `network` | | The `network.yaml`, which has to list this ledger |
| `seed` | | File with the seed of the ledger's key, which `telltale vault init` makes. Whoever has it can sign as the ledger |
| `seedKey` | | The key that encrypts `seed`: `awsKMS`, `gcpKMS` or `azureKeyVault` with its `keyID`. Required in a production network. `telltale vault seal` encrypts a seed with it |
| `directory` | | Where the entries are kept |
| `listen`, `certificate`, `certificateKey` | | As for `serve` |
| `refresh` | `30s` | How old its latest signed state may get before it signs again and asks its witnesses |

For example:

```yaml
organization: acme
network: /etc/telltale-vault/network.yaml
seed: /etc/telltale-vault/ledger.sealed
seedKey: {awsKMS: {keyID: "arn:aws:kms:eu-west-1:123456789012:key/…", region: eu-west-1}}
directory: /var/lib/telltale-vault/ledger
listen: 127.0.0.1:8181
```

### genesis.yaml

`telltale vault init` begins a ledger from this file. The file is of no use later: `telltale vault admins` [changes who administers](/vault#change-who-administers).

| Field | Meaning |
| --- | --- |
| `organization` | Name of the organization |
| `admins` | Each administrator's `name`, and `key`: the `signKey` that `telltale vault keys` prints |
| `need` | How many of them have to sign a member, policy, or secret |

### member.yaml

`telltale vault enrol` drafts a member from this file.

| Field | For | Meaning |
| --- | --- | --- |
| `organization`, `name` | All | Who it is. It can't be the name of an administrator, also of one who left |
| `role` | All | `device`, `vault`, `observer`, or `requester` |
| `signKey` | All | Public key that it signs with |
| `shareKey` | Devices and vaults | Public key that its shares are sealed to |
| `person` | Devices | Whose it is. All devices of a person count once |
| `device` | Devices | `platform`, `appId`, and Apple's `attestation`, which the [iPhone app](/vault/apps) writes. A Mac has only `platform: macos` |
| `url` | Vaults | Address that others reach it at |
| `aws` | Vaults on AWS | What observers look at, which `telltale vault aws init` prints |
| `kubernetes` | Vaults in a pod | `issuer`, `keys`, `namespace` and `serviceAccount`, which `telltale-vault member` prints. `keys` are the cluster's public ones, by which every holder checks the vault. A vault has `aws` or `kubernetes`, and never both |

## Commands for people and jobs

Every command takes `--identity`. The global output flags also apply: `show` and `log` print JSON with `--json`.

### Make drafts and record them

`enrol`, `policy apply`, `put`, and `clear` print a draft that **has your signature already**. Send it to the other administrators who have to sign, each of whom runs `sign`. If you alone are enough, go straight to `record`. A draft that one person signed twice is refused.

| Command | Result |
| --- | --- |
| `telltale vault enrol <member.yaml>` | Drafts a member |
| `telltale vault policy apply <policy.yaml>` | Drafts a policy with its members as they are now |
| `telltale vault put <secret>` | Reads a secret from stdin, splits it for the policy in force, and drafts that. The secret itself is not sent |
| `telltale vault clear <trip>` | Drafts the end of a tripped canary. `--reason` says what you found |
| `telltale vault admins add <name>` | Lets an administrator join by three words, and drafts that. `--person` says who it is. Without a hub, `--from` has what `admins prepare` printed |
| `telltale vault admins remove <name>` | Drafts that somebody no longer administers. `--need` changes how many have to sign, for `add` too |
| `telltale vault sign <draft.json>` | Shows what a draft says, and prints it with your signature added |
| `telltale vault record <draft.json>` | Records a draft that enough administrators signed. Fails and says why if it doesn't count |

### Set up

In a terminal, `keys`, `init`, `aws init` and `azure init` ask for what you leave out, and so do `enrol`, `put`, `invite` and `join`. The last question of the two for a cloud takes the place of `--apply`.

| Command | Result |
| --- | --- |
| `telltale vault keys [directory]` | Makes your keys to sign and to open shares with, and prints their public halves and the `key` setting. The directory is `keys` next to your settings unless you give one. It never replaces a key |
| `telltale vault keys --in aws-kms`, or `gcp-kms` | Shows what a key for a service or job takes. `--apply` makes it, and prints its public half and the `key` setting. See [keys for services and jobs](/vault#keys-for-services-and-jobs) |
| `telltale vault seal <file>` | Encrypts the seed of a ledger with the key in `--key-id`, and prints what its `seed` file has to have |
| `telltale vault init <genesis.yaml>` | Begins an organization's ledger, and prints what every `network.yaml` needs of it |
| `telltale vault admins prepare <network.yaml>` | Makes your keys to administer an organization that has no hub, and prints what its administrators add |
| `telltale vault network show` | Prints your network with everybody who administers it now, for a partner or a new administrator |
| `telltale vault policy validate <policy.yaml>` | Checks a policy, and prints the groups that have to agree. Needs no identity |
| `telltale vault policy crd` | Prints the Kubernetes CustomResourceDefinition |
| `telltale vault aws init <policy.yaml>...` | Shows what a vault needs in an AWS account. `--apply` makes it. See [prepare an AWS account](/vault#prepare-an-aws-account) |
| `telltale vault azure init <policy.yaml>...` | The same for an Azure subscription. No vault runs there yet. See [prepare an Azure subscription](/vault#prepare-an-azure-subscription) |

| Command | Flag | Meaning |
| --- | --- | --- |
| `keys`, `init`, `join` | `--in` | Where your keys are kept: `enclave` for this Mac's Secure Enclave, or `keychain`. A script needs it for `keys` and `join`. For a service or job, `keys` also has `aws-kms` and `gcp-kms` |
| `keys` | `--touch-id` | Have keys in the Secure Enclave need Touch ID: once to read for an hour, and once for each approval. On by default |
| | `--from <directory>` | Move the `sign.pem` and `share.pem` of an earlier version into the keychain. The files stay, so delete them after that |
| `keys --in aws-kms`, `gcp-kms` | `--name`, `--allow` | Whose key it is, as `organization/name`, and who may use it. The same name finds the same key |
| | `--for` | `signing`, the default, or `storage` |
| | `--key-id` | A key that is there, in place of `--name` and `--allow` |
| | `--region`, `--key-ring` | Where the key is, in AWS and in Google Cloud |
| | `--apply` | Make the key |
| `seal` | `--in`, `--key-id`, `--region` | The key that encrypts the file |
| `init` | `--environment` | `test` or `production`, for good. The default is `test` |
| | `--seed <file>` | Seed of the ledger's key, made if it isn't there. The default is `ledger.seed` |
| | `--url` | Address of the ledger |
| `aws init` | `--vault`, `--organization` | Required. The vault's name in the policy, and its organization |
| | `--region`, `--stack` | AWS region, and name of the stack. By default `telltale-vault-<vault>` |
| | `--apply`, `--account` | Make the changes, in the account that you mean. `--apply` needs `--account` |
| `azure init` | `--vault`, `--subscription`, `--location`, `--release-policy` | Required |
| | `--resource-group`, `--endpoint` | Resource group, by default `telltale-vault-<vault>`, and the address of another Azure cloud |
| | `--apply`, `--lock` | Make the changes, and lock the logs' retention for good |

### Use a secret

| Command | Result |
| --- | --- |
| `telltale vault request <secret> <operation>` | Asks for an operation, waits, and prints the result |
| `telltale vault result <request>` | Prints the result of a request that you made on this computer. You can read it once |
| `telltale vault show <request>` | Shows a request, who agreed or refused, and as `problem` why you can't approve it now. `cautions` says which vaults are pods, whose cluster's administrators could get at the secret |
| `telltale vault approve <request>` | Checks a request, and gives your share for it |
| `telltale vault lock` | Ends the hour in which your vault is read without another touch |
| `telltale vault refuse <request>` | Records that you don't agree. `--reason` is for everybody who takes part |

| Flag of `request` | Meaning |
| --- | --- |
| `--input name=value` | What the operation needs. Repeat it for more |
| `--input-file name=path` | The same, from a file. Use it for text with several lines or commas |
| `--reason` | Why, for those who have to agree |
| `--executor` | The vault that should do it, as `organization/name` |
| `--wait` | How long to wait for the result, such as `10m`. By default, until the request is over |

### Watch and react

| Command | Result |
| --- | --- |
| `telltale vault admins` | Shows who administers your organization, and how many of them have to sign |
| `telltale vault log` | Checks every ledger, and shows secrets, open requests, tripped canaries, and statements that were ignored. `waiting` has the open requests that lack your answer. With `--no-touch`, it never asks for Touch ID, and exits with code 77 once the hour of reading is over |
| `telltale vault suspend <organization/member>` | Takes a member of your organization out at once. Needs one administrator. `--reason` says why |

## Commands for services

`telltale-vault` is a program of its own. It isn't in the releases: build it from the source with `make binary`, which puts it in `.bin/`. Each command takes one [settings file](#settings-files), and all but `member` run until you stop them.

| Command | Runs |
| --- | --- |
| `telltale-vault serve <settings.yaml>` | A cloud vault, which holds shares, does operations, and witnesses ledgers |
| `telltale-vault member <settings.yaml>` | Nothing. It prints the `member.yaml` of a vault in a pod, once that has made its keys |
| `telltale-vault observe <settings.yaml>` | An observer |
| `telltale-vault ledger <settings.yaml>` | An organization's ledger |
