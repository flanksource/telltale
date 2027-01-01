---
description: How a Telltale vault splits a secret between people, clouds, and organizations, and what has to happen before it is used.
---

# Vault concepts

Consider a GitHub App key that two companies use to deploy together. If either of them stores it, that company can use it alone, and so can anyone who breaks in there. A Telltale vault removes that place. This page explains the parts, how a request gets approved, and what each person can do alone.

:::warning
Don't put real secrets in a vault yet. It has not run on real AWS Nitro hardware, and nobody outside has reviewed it. See [what is not proven](/vault#what-is-not-proven).
:::

## What it protects against

| Threat | What stops it |
| --- | --- |
| One person, server, or organization uses the secret alone | The secret is split. A policy needs a share from every group that it lists |
| Somebody reads the secret after an approval | A vault returns the result of one operation, never the secret. No operation reveals it |
| Somebody approves one thing and gets another | Holders approve a signed request with its operation, input, and reason. Each device checks it by itself |
| A cloud vault runs changed code | Its machine must prove which release it runs, and [observers](/vault#what-an-observer-checks) must have seen it recently |
| Somebody changes the record afterwards | Statements are signed and kept in append-only ledgers, which every member checks |
| A device is lost | An administrator suspends it. The other groups still have to agree, so the device alone opens nothing |

It doesn't protect against everything:

- **Enough holders who agree to something harmful.** The policy's rules limit what they can ask for, not why.
- **Somebody who had the secret before.** Whoever puts it in sees it, and its source may keep a copy. If it leaks, replace it at its source.
- **What happens to a result.** A token that the vault gets for a job works until it expires, wherever it goes.
- **Whoever runs a ledger, without witnesses.** They could show different versions to different people. Even with witnesses there are [limits](/vault#have-vaults-witness-the-ledgers).
- **Loss.** If a group has too few holders left, nobody can use the secret again.

## The parts

| Part | What it is |
| --- | --- |
| Organization | One of those that share secrets. It has administrators and a ledger of its own |
| Administrator | A key that signs who is a member, what a policy says, and which secret is stored. An organization decides how many of them have to sign, and can [change who they are](/vault#change-who-administers) |
| Member | A device, cloud vault, observer, or job that administrators enrolled, with a key to sign with. Its name is `organization/name` |
| Holder | A device or cloud vault with a share |
| Share | One part of a secret, sealed to its holder's key. On its own, it opens nothing |
| Policy | The `VaultPolicy` that says who holds shares, who has to agree, and what a secret can be used for |
| Ledger | An organization's append-only log of signed statements |
| Executor | A cloud vault that does the operation once enough holders agreed |
| Observer | A service that checks cloud vaults and signs what it saw. It holds no share |
| Witness | A cloud vault that signs each new state of a ledger, only if it continues the last one that it signed |

A **network** is the organizations that take part. Everyone has a `network.yaml` with each ledger's address, key, and first entry. Get it from somebody you trust, since it decides whose statements you believe.

## Shares and thresholds

A policy puts holders in groups. **Every group has to agree**, each with `need` of its members:

```text
acme-people       1 of 3   alice-iphone, alice-mac, bob-iphone
partner-people    1 of 2   carol-iphone, dan-mac
clouds            2 of 3   acme-aws-1, acme-aws-2, partner-aws
```

Here a use takes somebody from Acme, somebody from the partner, and two cloud vaults. Three people from Acme are not enough. The secret is encrypted, and its key can only be rebuilt from enough shares of each group, so changed software can't skip a group.

For the key of a GitHub App, a policy can go further with [`threshold`](/vault#sign-without-rebuilding-the-key). Holders then sign with their shares, and the key isn't rebuilt at all. Such a policy has one group.

The devices of one person count once. A policy is refused if one person or one cloud provider could satisfy every group, or one organization where several share the secret.

## Ledgers, witnesses, and observers

Each organization keeps its own ledger. A request, an approval, a refusal, and the use of a secret are all entries in one. Members copy every ledger, check the signatures, and work out for themselves who is enrolled and which policy is in force. No central server decides.

These two roles answer different questions:

- **A witness answers "does everyone see the same ledger?"** It learns nothing of what the entries say.
- **An observer answers "is that cloud vault still what it should be?"** It asks the vault for proof, reads its cloud account, and records which checks passed. A policy says how many observers it needs, and how many must be from another organization than the vault.

An observer also watches **canaries**: secrets that nobody should ever read. If somebody does, the vault is blocked until every affected organization signs that it is cleared.

## Policies and revisions

A policy counts once enough administrators of each of its organizations signed it. To change it, raise `revision` and have it signed again, also by the organizations that share the secret until now. Nobody can be removed without the organization that they belong to.

A policy means its members as they were when it was signed. A device that is enrolled again with new keys needs a new revision.

A new revision doesn't move the shares. The secret stays split for the older one until somebody asks for the `reshare` operation and enough of the *current* holders agree. Until then, other operations wait.

## From a request to a result

1. **Ask.** A job, person, or administrator records a request: the secret, the operation, its input, and a reason. The result will be encrypted to a key that only they have.
2. **Check the rules.** The policy's Cedar rules decide whether this member may ask for this. A request that no rule permits can't be approved.
3. **Wait, if the operation has a `settle` time.** Dangerous operations wait for the cloud's logs to catch up.
4. **Offer.** The executor records a new key for this request, with proof of the release that its machine runs.
5. **Approve.** Each holder checks the request, the policy, the offer, and the observations on its own device. It then opens its share, seals it to the executor's key, records that it did, and sends it.
6. **Use.** The executor checks every share. When each group has enough, it records the use, rebuilds the secret, does the operation once, and clears the secret.
7. **Return.** It records the result, encrypted for whoever asked.

What a holder gives is good for one request only. A request stays open for an hour, or for three hours after its `settle` time. If too few agree by then, nothing happens.

A holder can refuse, and everyone who takes part sees the reason. That doesn't stop the request if others in the group can make up for it. A refusal by the executor ends it.

## What the secret can do

| Operation | The requester gets |
| --- | --- |
| `sign` | A signature over a SHA-256 digest |
| `sign-batch` | A signature over each SHA-256 digest of a list, for one approval |
| `issue` | A GitHub App token for one repository, with the permissions in the policy |
| `call` | The status and body of one HTTPS request that had the secret in a header |
| `reshare` | The number of the new version. The secret is split again for the policy in force |

## Who can do what alone

| Who | Alone | Not alone |
| --- | --- | --- |
| Holder | Approve or refuse for their own share | Use the secret, or approve a request from the same device |
| Any enrolled member | Ask for what the rules permit, and read the entries that are for their organization | Enrol anyone |
| One administrator | Suspend a member of their own organization at once, and ask for a `reshare` | Bring in a member, a policy, or a secret, or change who administers, where the organization needs more signatures |
| One organization | Enrol its own members, and store a new version of a shared secret | Change a policy that it shares, or clear a canary that affects others |
| Whoever runs a ledger | Refuse to record something, or go offline | Forge a statement, or change an entry that others have already read |
| Observer | Say that a vault passed or failed | Use a secret, or satisfy a policy that needs more observers |

**Any organization in a policy can replace the stored secret** with only its own administrators' signatures. It can't read the old one that way.

## Next steps

- [Share your first secret](/tutorials/first-vault) on one computer.
- [Set up a network](/vault), with the exact limits of each part.
- [Look up a policy field, setting, or command](/vault/reference).
- [Approve on a Mac or iPhone](/vault/apps).
