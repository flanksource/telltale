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
| Hub | `telltale-vault-hub serve` | Introduces devices, passes drafts on and tells people what waits. [It is optional](#use-a-hub), and can approve nothing |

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
- **`operations`** are `sign`, `sign-batch`, `issue`, `call` and `reshare`. There is none that reveals a secret. Each has Cedar rules. A policy can't have `issue` beside `sign` or `sign-batch`: a signature can be the one that a token is made with. Give a key that signs a policy of its own, like [this one](https://github.com/flanksource/telltale/blob/main/examples/vault/partner-release.yaml).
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

### Sign without rebuilding the key

Without this, a vault rebuilds the whole secret in its memory for each use. With `spec.threshold: true`, each holder signs with its own share, and the vault combines what they signed. **Nobody has the key again after you put it in.** [This example](https://github.com/flanksource/telltale/blob/main/examples/vault/github-app-threshold.yaml) is a GitHub App that any two of three people can use.

> **Nobody outside has reviewed this.** Don't use it for real keys. The signing is that of Cloudflare's library [CIRCL](https://github.com/cloudflare/circl/tree/main/tss/rsa), which says itself that it isn't constant-time and that parts of it are experimental.

You put the key in, ask and approve as with any other policy. What is different:

- **There is one group**, of 2 to 20 devices and vaults, and any `need` of them can sign. `need` is 2 or more, since otherwise each holder would have the whole key. To need somebody from each of several organizations, set `need` higher than the number of holders that any of them has.
- **It is only for the RSA key of a GitHub App**, and for operations of the kind `issue`. A policy with any other kind is refused.
- **Each holder makes what it signs itself**, from the App in the policy. It is a note that says "I am this App" and that GitHub takes for 10 minutes. Holders may agree at different times, so each signs one for every five minutes until the request expires.
- **The vault that does the operation still has to be trusted.** Such a note names no repository. Whoever reads that vault's memory can use the notes until the request expires, for anything that the App may do. They can't make another one, and don't have the key.
- **Whoever puts the key in has all of it**, and so does the file that GitHub gave you. Delete that afterwards.
- **There is no `reshare`**, since nobody has the key to split it again. To change the holders, apply a new revision, make a new key for the App at GitHub, `put` it in, and delete the old one at GitHub. Until then the App has no tokens from the vault.
- **If a holder signs wrongly, the request fails.** The result names those who signed, and can't say which of them it was. Ask again with others.
- **Every vault, device and ledger needs a release that knows `threshold`** before you apply such a policy. Older ones don't accept it.

The [access broker](/access-proxy/broker-kubernetes#use-a-github-app) can't use such a key yet.

### Keep a key in a cloud key service

A key that one organization uses alone needs no shares. With `spec.keys`, a policy says which Google Cloud KMS key a secret is, and the [access broker on Kubernetes](/access-proxy/broker-kubernetes#use-a-github-app) uses it. No vault does. [This example](https://github.com/flanksource/telltale/blob/main/examples/vault/github-app-in-kms.yaml) is the key of a GitHub App.

For local use, you can replace `kms` with [a Kubernetes Secret reference](/access-proxy/broker-kubernetes#sign-with-a-kubernetes-secret). The broker then reads the raw private key and signs locally.

- `keys` is in place of `groups`, `trust`, `witnesses`, `vaults` and `executors`. Nobody has to agree to a use, and there is no ledger. Turn on the Data Access logs of Cloud KMS for a record of each signature.
- There is one operation, of the kind `issue`. Its `policy` decides on each `context.repository`, and `permissions` is the most that any role can have.
- Whoever may use the key in Google Cloud can sign with it without this policy.

## Choose where a vault runs

A trust in the policy names its `platform`. Evidence of one platform never meets a trust for the other.

| | `aws-nitro`, also when it is left out | `kubernetes` |
| --- | --- | --- |
| Runs on | An EC2 machine that you make for it | A pod in a cluster that you have |
| Who the vault is | AWS hardware signs the machine, and AWS signs its role | The cluster signs which pod and service account it is |
| Which release it runs | AWS hardware measures it | **The cluster says which image it runs, and nothing attests that.** An observer asks the cluster for that very pod |
| Its shares | KMS opens them only for a measured release | A key on the pod's volume opens them, which a key in a cloud encrypts |
| Its logs, canaries and changes by administrators | Observers see them, and nobody can delete the logs | Nobody proves them |
| Who could still get at its shares | Nobody without a change that observers see | **Whoever administers the cluster, its nodes or its volumes**, and nobody would notice |

A pod vault still has every use agreed to by the people in the policy, so its shares alone open nothing if a group of devices is required too. But a vault that does operations has the whole secret in its memory while it does one. Whoever can read the pod's memory then has the secret. Use AWS for executors where that matters.

What follows from that for a policy:

- **Checks** are `identity` and `measurements`, and no others. A `minRetention` or an operation with `settle` is refused, since both need logs that a cluster can't prove.
- **Measurements** name the digest of an image in place of PCRs. A tag could become another image.
- **`acceptSingleProvider: true` is required.** All clusters count as one provider, because nothing proves that different people run them.
- **A pod can't be a witness.** It could run beside the ledger, where one administrator has both keys.
- **All vaults that hold shares are on one platform**, since `vaults` names one trust. Executors can have another.

```yaml
trust:
  - name: cluster
    platform: kubernetes
    checks: [identity, measurements]
    measurements:
      - release: v1.0.0
        image: "sha256:<digest of the image>"
    observers: {need: 1, independent: 0}
    maxAge: 10m
```

`show` and drafts say in words which vaults are pods, and who could use their shares.

## Run a vault in a pod

The [Helm chart](/server/helm#vault) runs it. This works beside a ledger that you set up from the browser too, without any other setting for the network:

```sh
helm upgrade telltale oci://ghcr.io/flanksource/charts/telltale --namespace telltale --reset-then-reuse-values \
  --set vault.pod.enabled=true \
  --set vault.pod.name=acme/pod \
  --set vault.pod.url=https://vault.example.com
```

`vault.pod.url` is where people's devices, observers and other vaults reach it. A production network needs HTTPS there, with `vault.pod.ingress` or `vault.pod.tlsSecret`. Don't use `--wait`: the pod is ready only once it is enrolled.

A production network also needs [its two keys in a cloud](#keys-for-services-and-jobs), one to sign with as `vault.pod.key` and one for storage as `vault.pod.storage`. A test network does without, and the vault then keeps both of its keys on its volume.

1. **Get what to enrol.** On its first start the vault makes the keys that it has no setting for, and logs their public halves with those of its cluster. This prints the same, and nothing secret:

   ```sh
   kubectl exec -n telltale deploy/telltale-vault -- /usr/local/bin/telltale-vault member /etc/telltale-vault/settings.yaml > pod.yaml
   ```

2. **Check it.** `kubernetes.keys` has to be what `kubectl get --raw /openid/v1/jwks` prints. Every holder believes the cluster by these keys.
3. **Enrol it**, as an administrator on your own computer. If more of you have to sign, each runs `telltale vault sign` before one of you records it.

   ```sh
   telltale vault enrol pod.yaml > draft.json
   telltale vault record draft.json
   ```

   The vault finds that in the ledger within seconds, and becomes ready by itself.

4. **Have an observer.** Nobody accepts a pod vault that no observer saw in the last `maxAge`. Enrol a member with the role `observer`, put its `member.json` in a Secret, and turn it on with `vault.observer.enabled=true`, `vault.observer.name`, `vault.observer.secret`, and [its key](#keys-for-services-and-jobs) as `vault.observer.key`. In this release it may then read the pods of its namespace.
5. **Apply a policy** with a trust for `kubernetes`, and [put the secret in](#set-up-an-organization). This gives the digest for `measurements`:

   ```sh
   kubectl get pods -n telltale -l app.kubernetes.io/component=vault -o jsonpath='{.items[*].status.containerStatuses[*].imageID}'
   ```

**An observer in another cluster**, such as a partner's, needs an entry in `vault.observer.clusters` and a service account of your cluster that may `get` pods in the vault's namespace. Policies of several organizations need such an independent observer.

**Containers beside the vault** count too, since they could read its files. A mesh that adds a sidecar makes `measurements` fail, so leave this pod out of it.

**Keep the volume, and the keys in the cloud.** The key that opens the shares is nowhere else, and nobody can read it without the one that encrypts it.

### When the cluster changes its keys

A phone can't ask your cluster for its keys, and has no reason to believe the vault. So administrators sign the cluster's public keys with the vault's enrolment, and every holder checks each offer against those. This is what it costs:

- When the cluster signs with a new key, holders refuse the vault, and say so. The vault logs what to enrol when it starts.
- Enrol it again with the new keys. **To a policy that is another member, so the share that it had no longer counts.** Apply a new revision. If the other holders and another executor are enough without it, ask for `reshare`. Otherwise `put` the secret in again, so keep its source.
- **Don't use a cluster that changes its keys often.** Amazon EKS does so [every 7 days](https://docs.aws.amazon.com/eks/latest/userguide/irsa-fetch-keys.html). A cluster that you run yourself keeps its key until you change it.

## What an observer checks

These are the checks of a vault on AWS. Of a pod there are only the first two: `identity` passes when its cluster signed a token for this challenge, for the enrolled service account, and `measurements` when the cluster says that everything in that pod runs an accepted image. The observation records that this is the cluster's word.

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

`telltale vault init` in a terminal asks for what it needs: the organization, your name and key, the other administrators and how many of them have to sign. Nothing is written until you agree at the end. It then makes your keys, `network.yaml`, the ledger's seed and the settings below, so go on with step 3. Set `ACCESSIBLE=1` for plain questions, such as for a screen reader.

`keys`, `enrol`, `put`, `invite`, `join`, `aws init` and `azure init` also ask for what you leave out when you run them in a terminal. In a script they need it all, and ask nothing.

To do it by hand, or in a script:

Settings are in `~/.config/telltale/vault-identity.yaml`, or the file given with `--identity`:

```yaml
name: acme/alice-mac
key: {enclave: {file: /Users/alice/.config/telltale/keys/enclave.json}}
member: /Users/alice/.config/telltale/member.json
network: /Users/alice/.config/telltale/network.yaml
directory: /Users/alice/.config/telltale/ledgers
```

`key` says where your keys are. `telltale vault keys` prints it for you:

| Setting | Where the keys are |
| --- | --- |
| `key: {enclave: {file: …}}` | This Mac's Secure Enclave. Nobody can copy them, and they need [Touch ID](#when-your-mac-asks-for-touch-id) |
| `key: {keychain: {item: …}}` | The keychain of your Mac or Linux desktop. Any program that runs as you can read them |
| `key: {awsKMS: {keyID: …, region: …}}` | AWS KMS, for a [service or job](#keys-for-services-and-jobs). The key never leaves it |
| `key: {gcpKMS: {keyID: …}}` | Google Cloud KMS, for the same |
| `key: {insecure: {file: sign.pem}}` | A plain file, for a test. Whoever can read it can use it anywhere, so a production network refuses it |

:::warning
Adding or removing a fingerprint on a Mac ends its keys in the Secure Enclave for good. Have a second administrator before you rely on them.
:::

### When your Mac asks for Touch ID

With keys in the Secure Enclave, the request says what your touch is for:

| You do | Touches |
| --- | --- |
| Read, such as `log` and `show` | One, and then none for an hour |
| Approve or refuse a request, or suspend a member | One each. It covers both your share and your signature |
| Sign a draft that is a file | One |
| Sign a draft at your hub | Two: one to get the draft, and one after you have seen it |
| List the drafts at your hub | One each time |

The first command also needs the touch for reading. For that hour, another key in your Secure Enclave reads the ledgers for you. It works only while your Mac is unlocked, and can't approve, sign or open anything. **`telltale vault lock` ends the hour early.** A command that is still running, such as one that waits for a result, goes on until it ends.

Upgrade every ledger first, also those of your partners. An older one refuses to be read this way.

### Set up the network

1. **Make keys** with `telltale vault keys`, which asks where to keep them, or with `--in enclave` or `--in keychain` in a script. The Secure Enclave needs the helper `telltale-enclave`, which [Homebrew and the macOS package](/install#install-with-homebrew) install next to `telltale`. `go install` doesn't. A person's keys are never put in plain files. If an earlier version made yours as files, `telltale vault keys --in keychain --from <directory>` moves them.
2. **Begin the ledger** with `telltale vault init genesis.yaml`. It prints what the other organizations add to their `network.yaml`. A ledger is `test` or `production` for good. In `network.yaml`, list the IDs of your devices' app under `apps`: a device with its keys in any other app isn't enrolled. Every organization needs the same list.
3. **Start** the ledger, the witnesses, the observers and the vaults, each with its own settings file. A production network needs HTTPS addresses: give a service `certificate` and `certificateKey`, or put something in front of it that answers with HTTPS. The [Helm chart](/server/helm#vault) runs a ledger, an observer and a [vault in a pod](#run-a-vault-in-a-pod) on Kubernetes.
4. **Enrol members** and apply the policy. Both print a draft with your signature on it. Each other administrator checks and signs it, and one of you records it. Don't sign your own draft again: `record` refuses a statement that somebody signed twice.

   ```sh
   telltale vault enrol alice-mac.yaml > draft.json
   telltale vault sign draft.json > signed.json
   telltale vault record signed.json
   ```

   `record` fails if the statement doesn't count, and says why.

5. **Put the secret in** from stdin, so that it is in no shell history. That prints a draft too, for as many administrators as your organization needs: `telltale vault put github-app-key < key.pem > draft.json`. In a terminal without `< key.pem`, you type the secret, which isn't shown, or name its file.

### Keys for services and jobs

A vault, an observer, a ledger or a job has nobody to touch a sensor. Its key is in AWS KMS or Google Cloud KMS, and the service uses it with the identity that it has in the cloud: an instance role, IAM roles for service accounts, Workload Identity, or a GitHub job's OIDC login. **A production network refuses keys in plain files.**

Sign in to the cloud, and see what a key takes:

```sh
telltale vault keys --in aws-kms --name acme/deploy --allow arn:aws:iam::123456789012:role/deploy
telltale vault keys --in gcp-kms --name acme/deploy --allow serviceAccount:deploy@acme.iam.gserviceaccount.com \
  --key-ring projects/acme/locations/europe-west1/keyRings/telltale
```

Nothing changes until you agree, or add `--apply`. Only those in `--allow` can sign with the key: administrators of the AWS account can manage it, and would have to change its policy to use it. The command ends with the `signKey` to enrol the service with, and the `key` for its settings. Run it again with the same name to see both again. For a key that somebody else made, give `--key-id` in place of `--name` and `--allow`.

What each one needs:

| Service | Key to sign with | Key for storage |
| --- | --- | --- |
| Job, observer | `key` | |
| Vault on AWS | `key`, which `telltale vault aws init` makes | |
| Vault in a pod | `key` | `kubernetes.storage`, which encrypts the key that opens its shares |
| Ledger | | `seedKey`, which encrypts the seed that it signs with |

Make a key for storage with `--for storage`. It can have the same name as the one to sign with.

**A service signs with its key about once an hour** to read the ledgers, and once for each statement that it makes. In between, a key in its memory reads for it, which can do nothing else.

#### Move services that have key files

Upgrade every ledger before the other services, also those of your partners: an older ledger refuses to be read with a key for an hour. Then, for each service:

1. **A job, an observer or a vault.** Make its key as above. Put the new `signKey` into its `member.yaml`, [enrol it](#set-up-an-organization) again, and put the new `key` into its settings. To a policy a vault that is enrolled again is another member, so its share no longer counts: apply a new revision, and ask for `reshare`, as when [a cluster changes its keys](#when-the-cluster-changes-its-keys).
2. **A ledger keeps its seed**, so nobody has to change `network.yaml`. Make a key for storage that you and the ledger may use, and encrypt the seed with it:

   ```sh
   telltale vault keys --in aws-kms --name acme/ledger --for storage --allow <your role> --allow <the ledger's role> --apply
   telltale vault seal ledger.seed --in aws-kms --key-id alias/telltale/acme/ledger-storage > ledger.sealed
   ```

   Point `seed` to `ledger.sealed`, set `seedKey` to the `key` that the first command printed, and start the ledger. Once it runs, delete `ledger.seed` and every copy of it.

3. **A vault in a pod** encrypts the key on its volume itself, the first time that it starts with `kubernetes.storage`.

### Add another organization

Get the `network.yaml` that its `telltale vault init` wrote from it directly, since it says whose ledger you believe from now on:

```sh
telltale vault network add partner-network.yaml
```

Do this before you enrol anybody. A new organization can't read who was enrolled before it came, until they are enrolled again.

Once your administrators have changed, `telltale vault network show` prints a `network.yaml` that has the changes too. Give partners that one, who add it with `telltale vault network add`. A partner who came after a change can't read that change in your ledger.

### Change who administers

```sh
telltale vault admins
telltale vault admins add carla --person carla
telltale vault admins remove alice --reason "left the company"
```

`add` needs [a hub](#use-a-hub). It prints three words, which you say to Carla only. She runs `telltale vault join acme.com harbor violin copper --administrator`, which makes her key. You then confirm that it was her, and the change waits for as many of you to sign as your organization needs.

Without a hub, Carla gets your `network.yaml`, runs `telltale vault admins prepare network.yaml --name acme/carla --person carla > carla.yaml`, and sends you the file. It has nothing secret. You run `telltale vault admins add carla --person carla --from carla.yaml`, and pass the draft on as for a member.

- **It counts from then on.** What somebody signed before they left still counts if it was recorded by then, and not after. Drafts that wait need another signature in place of theirs.
- **`--need` changes how many have to sign.** With one, any administrator can remove all the others, also from a stolen Mac.
- **All keys of a person count as one.** Give your phone and your Mac the same `--person`.
- **Nobody can remove themselves.** Another administrator does it, since whoever leaves can't read whether it was recorded.
- **Their devices stay enrolled.** Suspend those too.
- **In a partner's ledger, only its time says what came first.** Whoever runs that ledger could date a policy back, to before somebody left. [Witnesses](#have-vaults-witness-the-ledgers) limit that to five minutes.

:::warning
If the only administrator loses their key, nobody can change anything in that vault again. Add a second one early, such as your own second Mac.
:::

Upgrade every ledger, vault, observer, hub and app first, also those of your partners. An older one doesn't know that administrators can change, and goes on believing those who left.

## Use a hub

Without a hub, people pass `network.yaml`, `member.json` and drafts around as files, and look for themselves whether something waits. A hub does that for them.

| A hub can | A hub can't |
| --- | --- |
| Read members, requests, inputs and reasons, as a member of your organization | Read a secret or a result |
| Hold back or delay drafts and notifications | Approve, refuse, enrol or sign: ledgers refuse whatever it states |
| Guess an invite once, with a chance of 1 in 60 million. The invite is over if it is wrong | Swap a device's keys or the network while it joins |
| See where devices and webhooks are reached | Read on after `telltale vault suspend <organization>/hub` |

Every organization, and every vault and observer, needs a release that knows the role `hub` before one is enrolled. Older ones refuse it.

### Run one

`cmd/telltale-vault-hub` is a program of its own. Each release has it as the image `ghcr.io/flanksource/telltale-vault-hub`, which reads `/etc/telltale/hub.yaml`. On Kubernetes, [the Helm chart](/server/helm#vault-hub) runs it.

```yaml
internet: {listen: ":8443", certificate: hub.crt, certificateKey: hub.key}
directory: /var/lib/telltale/hub
key: {gcpKMS: {keyID: projects/acme/locations/europe-west1/keyRings/hub/cryptoKeys/hub}}
organizations: [<genesis of each organization that may use it>]
apns: {topic: com.flanksource.telltale.vault, key: {file: AuthKey.p8, keyID: ABC123, teamID: TEAM123}}
```

- **`organizations`** are the digests that `telltale vault hub well-known` prints as `genesis`. Nobody else can connect.
- **`key`** protects the hub's own keys. It can be in `enclave`, `awsKMS`, `gcpKMS` or `azureKeyVault`, or `insecure` for tests.
- **The hub reaches only `https` addresses of the internet**, so that no organization can have it reach your private network. `privateAddresses: true` lifts that, for a hub that is only yours.
- Run one replica, and keep `directory`. A restart ends invites that are open, and nothing else.

### Connect your organization

```sh
telltale vault hub connect https://hub.example.com
```

This drafts the hub's membership. The other administrators run the same command, which tells them what to sign. Serve what `telltale vault hub well-known` prints at `https://<your domain>/.well-known/telltale-vault`, so that devices find your vault by its domain.

### Let a device join

```sh
telltale vault invite alice-iphone --person alice
```

It prints three words, and a link for a QR code, and waits for ten minutes. **Say the words only to that person:** whoever has them can join in their place, once. That is why it asks you whether Alice's device says that it joined, and signs nothing unless you say yes.

On the device, `telltale vault join acme.com harbor violin copper` makes its keys and waits until enough administrators signed. **A Mac joins without proof of what it runs,** since the Mac app can't get that from Apple yet. Any other device needs a program that gets it, given with `--attest`. The apps can't join by words yet.

**To accept only devices with that proof,** set `requireAttestedDevices: true` in the policy. It then fails if it names a Mac. Without it, whoever has the words could join with a program of their own that says it is a Mac, so enrol a Mac only if you see it. Upgrade every ledger, vault and app before you enrol the first Mac: older versions refuse it.

### Sign what others drafted

With `--share`, `enrol`, `put`, `clear` and `policy apply` leave their draft at the hub in place of printing it:

```sh
telltale vault drafts
telltale vault sign 3f9c21ab77e0
```

`sign` shows the draft first. The last signature also records it, from that person's own computer. Only the organization whose ledger it is for can do that, so if a partner signed last, one of yours runs `telltale vault record <ID>`.

Once you have a hub, `telltale vault network add` drafts the change too. When enough of you signed, everybody in your organization runs `telltale vault network update`. A changed network can never replace a ledger that is known, or take one away.

### Be told what waits

| Event | Who hears of it |
| --- | --- |
| A request needs you | Devices that can agree to it now, and gave no answer |
| A request settles | Those that will be able to agree, so that they can refuse early |
| Your request is done | The device that asked |
| A canary was used | Every device of the affected organizations |
| A draft needs a signature | The device that each administrator chose with `telltale vault hub watch acme/alice-iphone` |
| A grant of an [access broker](#use-a-device-as-the-access-brokers-second-factor) waits | The people that the broker names |

`telltale vault hub webhook <url>` tells a chat channel too, except of what concerns one person. A message says what kind of thing happened and its ID, and names nobody, since Apple and lock screens see it.

## Prepare an AWS account

Sign in to the account as you would for the `aws` command, and see what a vault needs there:

```sh
telltale vault aws init partner-deploy.yaml --vault acme-aws-1 --organization acme --region eu-west-1
```

In a terminal, it asks for what you leave out, and nothing changes until you type the ID of the account at the end. It shows the whole CloudFormation template and what AWS says will change first, and each call that it makes. In a script, nothing changes until you add `--apply` and the `--account` that you mean. Give it every policy that names the vault, or the others stop accepting it. It makes one CloudFormation stack:

| Makes | So that |
| --- | --- |
| A P-256 key in KMS | Only the releases in the policy can use it. Nobody else in the account can, unless they change the key's policy, which observers see |
| Another P-256 key in KMS | The vault signs with it what it states. Nobody else in the account can, unless they change its policy |
| A bucket with Object Lock in compliance mode | **Nobody can delete a log for as long as the policy says, not even the account's owner.** You pay for that storage until then |
| A trail for every region | Every use and change is in the log |
| Two roles | The vault can prove who it is, and observers can read what they check. They also see the list of the account's instances and its log of events |
| A canary and a probe | A break-in shows, and so does a log that stopped |

It also lets the account's roles get identity tokens, if that is off. This is a setting of the whole account, so it is not in the stack.

`--apply` ends with the vault's `member.yaml`, and with the `key` for its settings. Add its `url`, and [enrol it](#set-up-an-organization) an hour or two after `--apply`: observers need a digest of the log from before that, and AWS writes one an hour. Start its machine with the instance profile that the command prints, IMDSv2, no SSH key and no user data. There is no image for that machine yet.

Run without `--apply` later, it compares the template and not what is really there. Observers find what somebody changed.

Deleting the stack leaves both keys and the bucket.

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

It shows the Bicep template with its parameters, and what Azure says will change, before it makes anything.

Azure never changes a key that is there. To use another release policy, use another resource group, which the command says too.

With `--apply`, or once you agree in a terminal, it makes a resource group with a Key Vault, two identities, a canary, a probe and storage for the logs. Azure can't lock how long logs are kept until that is set up, so run it a second time with `--lock`. **Nobody can undo the lock.** From then on, always use `--lock`.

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

- **It stays in the [menu bar](/vault/apps#see-what-waits-in-the-menu-bar)**, which shows what waits for you and notifies you.
- **Its window reads only when it opens and when you ask**, with **Read again** or ⌘R. With keys in the Secure Enclave, the first read asks for Touch ID, and then none does [for an hour](#when-your-mac-asks-for-touch-id).
- **Approve works only after a check without a problem**, and until the request closes. If telltale stops with an error, check again first.
- **Text size** changes with ⌘+ and ⌘-.
- **Some screens say "not available yet"**, since telltale has no source for them: your own sign-ins, earlier requests, your devices, who holds the shares, each separate check and the comparison of words when you enrol. Only the demo fills them in.

`task vault-app:test` tests it without Xcode. With `TELLTALE_VAULT_APP=1`, the tests of `cmd/telltale-vault` also run it against [a whole network](#run-the-whole-network).

## When something goes wrong

| Problem | Do |
| --- | --- |
| Lost phone or Mac | `telltale vault suspend acme/alice-iphone --reason lost`. One administrator is enough, for members of their own organization. From then on it can't read a ledger or approve anything, until it is enrolled again. Then change the policy, and ask for the `reshare` operation |
| An administrator lost their key | Another one runs [`telltale vault admins`](#change-who-administers) `add` for the new key, and then `remove` for the old one. If there was only one, nobody can manage the vault any more |
| Canary used | Find out why. Then `telltale vault clear <trip>`, signed by every affected organization |
| Secret may have leaked | Replace it at its source, and `put` the new one. Resharing doesn't undo a leak |
| A ledger of another organization is away | Its members can't read yours after five minutes, since nobody knows who is suspended. Yours still can |
| A request waits for witnesses | Its policy names vaults that are away or suspended. Bring them back, or sign a revision with others |
| Too few holders left in a group | The secret is lost. Keep spare members in every group |
| Anything else | `telltale vault log` checks every ledger, and shows open requests, tripped canaries and statements that were ignored |

## Use a device as the access broker's second factor

`pkg/vault/accessgrants` has the broker's two hooks. `Verify` accepts an answer that an enrolled device signed for exactly this action and grant, at most five minutes ago. Tell it the organization of a caller as well as the name. `Alert` has your [hub](#use-a-hub) tell the people that you name. The broker needs to be a member of the role `requester` for that. `telltale access serve` uses neither yet.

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
- **`operations`** are what the hub does with a secret: `apns` and `github` make tokens for an hour at most, `sign` signs a digest and `sign-batch` a list of them, and `http` makes a request with the secret in a header.
- **`rules`** are Cedar policies. Without one that permits it, everything is refused. A person's `subject` is their login, and a machine with tags has them as its `groups`:

```text
@id("push")
permit (principal, action == Action::"issue", resource == Secret::"telltale/apns")
when { principal.groups.contains("tag:telltale-public-hub") };

@id("administrators")
permit (principal, action in [Action::"list", Action::"info", Action::"put", Action::"activate", Action::"delete"], resource)
when { principal.subject == "alice@acme.com" };
```

An administrator of your tailnet can give a machine any tag, so name logins in the rules for people. The hub reads its settings and rules when it starts, so restart it after a change.

Run the hub with `telltale-vault-hub serve <settings.yaml>`. It is in the image `ghcr.io/flanksource/telltale-vault-hub`. On a Mac, build it with `go build .` in `cmd/telltale-vault-hub`. Then use it from any machine on the tailnet:

```sh
telltale-vault-hub secrets --hub http://telltale-offline put telltale/apns < AuthKey_ABC123DEFG.p8
telltale-vault-hub secrets --hub http://telltale-offline issue telltale/apns
shasum -a 256 dist/* | telltale-vault-hub secrets --hub http://telltale-offline sign-batch acme/release
```

The first version of a secret is active at once. A later one waits for `activate <name> <version>`, so that you can go back in the same way. The log has every attempt, allowed or not, before it is answered, with the secret's name and never its value. If the log can't be written, nothing is done.

### Let workloads in without a tailnet

A workload that isn't on your tailnet can use the hub with a token of an [access broker](/access-proxy/broker). Add the hub to the broker's policies as a role with [`oidc`](/access-proxy/oidc), whose `audience` is the hub's own address, and `broker` to the hub's settings. It can be beside `tailnet` or in its place:

```yaml
broker:
  listen: :8443
  certificate: /etc/telltale/tls.crt
  certificateKey: /etc/telltale/tls.key
  address: https://hub.example.com # The audience of the role
  issuer: https://access.example.com # The broker
```

- **TLS is required.** The hub refuses a token that comes over plain HTTP, on every address that it has. It reads the certificate again for each connection, so a new one needs no restart.
- **Only tokens for this hub count.** The hub checks that the broker signed the token, that it is for `address`, that it hasn't ended, and that it is a workload's. A token of the same broker for another service is refused, and so is a person's.
- **`jwks`** is for a hub that can't reach the broker: its keys, as a file or as text. Without it, the hub reads them from `issuer` once a token comes.
- **Anybody who reaches this address can send requests**, although not without a token. Let only your workloads reach it. All its paths need a token, `/healthz` too, so have Kubernetes check the port alone.

Rules know these callers as `BrokerWorkload`, and those on the tailnet as `Workload`. A `BrokerWorkload` has the `role` that the broker gave it, and the `issuer` and `subject` that the broker knows it by:

```text
@id("reports")
permit (principal is BrokerWorkload, action == Action::"get", resource == Secret::"acme/database")
when { principal.role == "hub-reports" && principal.issuer == "production" && principal.subject == "system:serviceaccount:reports:nightly" };

@id("administrators")
permit (principal is Workload, action in [Action::"list", Action::"info", Action::"put", Action::"activate", Action::"delete"], resource)
when { principal.subject == "alice@acme.com" };
```

Each `permit` has to say which of the two it is for. Otherwise the hub doesn't start with `broker`. The log has these callers as `broker/workload:<role>:<issuer>/<subject>`, and the others as `tailnet/…`.

Whoever has the broker's signing key can be any of these workloads. A grant that you end at the broker counts here once the last token is over, which takes up to 15 minutes. A hub with `broker` has no `organizations`.

Programs that use commons-db can have the secrets as [connections](/vault/connections).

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
| Threshold signing | The mathematics is that of Cloudflare's CIRCL, and how we use it is our own. The scheme was proven for keys of safe primes, which CIRCL doesn't need and GitHub's keys may not have. The tests compare it to ordinary signatures, with an imitation of GitHub. Nobody outside has reviewed it, or tried it with a real App |
| Nitro attestation and KMS enforcement | The tests imitate both, from AWS's documentation |
| A vault in a pod | It ran against an imitation of the Kubernetes API, and not in a real cluster |
| How late CloudTrail is | The imitation has the delay that a test chooses |
| iPhones | There is an [iPhone app](/vault/apps), which isn't in the App Store yet. Its test runs in a simulator, which has no App Attest. Only a test ledger accepts the app from Xcode or TestFlight |
| Macs | Their keys are real, but nothing proves that they are in our app: that needs macOS 27, and the Mac app doesn't ask for it yet. A policy with `requireAttestedDevices` refuses them |
| Joining by words | Nobody outside has reviewed the key exchange |
| Pushes | Tests imitate Apple's service. None has gone to a real device |
| The CloudFormation stack | MiniStack makes all of it but the trail and the bucket's lock, and observers accept the result. It has not run on AWS |
| The offline hub | It ran on an imitation of Tailscale, with a key in a file. No real tailnet, cloud key or push to Apple has been tried |
| GCP and Azure | Not built. `telltale vault azure init` only prepares a subscription, and was tested against an imitation of its API |

## Run the whole network

```sh
gavel test --framework ginkgo --recursive=false ./cmd/telltale-vault
```

One part goes from `telltale vault init` in a terminal to two organizations with a hub and devices that joined by three words, through the commands above. It needs no Docker: add `--focus "from nothing"` to run only that.

The other part starts two organizations with their ledgers, observers and three vaults as separate processes, against [MiniStack](https://github.com/ministackorg/ministack) in Docker. It then goes through a normal deployment and the attacks. Docker is required. On a Mac it also uses a key in the Secure Enclave, without Touch ID, so the screen has to be unlocked. Set `TELLTALE_VAULT_SOFTWARE_KEYS=1` to leave the Secure Enclave out.
