---
description: Build the Telltale vault apps for Mac and iPhone, join a network, and approve or refuse a request.
---

# Approve on a Mac or iPhone

The vault apps show what is waiting for you, check it on your device, and let you approve or refuse it. This page says what each app does today and how to build it.

Releases of the Mac app are on the [releases page](https://github.com/flanksource/telltale/releases), with tags that start with `apple-v`. `telltale_macos.pkg` [installs it with its commands](/install#install-the-macos-package), and `telltale-vault-macos.zip` has the app alone. A pre-release for the Mac can be unsigned, and macOS blocks an unsigned app at first.

| | Mac | iPhone |
| --- | --- | --- |
| Needs | macOS 13 | iOS 17, with Face ID or Touch ID |
| Built with | `task vault-app` | Xcode, XcodeGen, and Go |
| Checks and signs with | The `telltale` command inside the app | The same Go code, built into the app |
| Approve, refuse, suspend | Yes | Yes |
| Joins a network in the app | No. It only makes keys | Yes |
| Can be enrolled today | Yes, without Apple's proof of what it runs | In a test network |

**A Mac has no proof from Apple that it runs the genuine app.** It can still approve, unless the policy has `requireAttestedDevices`. A production ledger accepts an iPhone only if its app came from the App Store. An app from Xcode or TestFlight has other evidence, and there is no App Store version yet. For production, the iPhone also needs iOS 27 or later: before that, Apple's evidence doesn't say where an app came from.

## Install the iPhone app

Open [telltale-hub.flanksource.com/app](https://telltale-hub.flanksource.com/app) on your iPhone, or scan the code there with its camera. It has each way that works now:

| Way | For | Then |
| --- | --- | --- |
| **TestFlight**, Apple's app for test versions | Any iPhone, once the page has a link for it | Accept the invitation. A version works for 90 days |
| **Install** on the page, a development build | iPhones that Flanksource registered with Apple | Turn on **Settings › Privacy & Security › Developer Mode**, and restart |
| **The `.ipa` file**, the same build | The same iPhones, over a cable from a Mac with Xcode | The same |

For the last one, get `telltale-vault-iphone-development.ipa` from a [release](https://github.com/flanksource/telltale/releases?q=apple-v) that has it:

```sh
xcrun devicectl device install app --device <name> telltale-vault-iphone-development.ipa
```

With any other iPhone, [build the app yourself](#build-the-iphone-app) until TestFlight has it.

## Look around with sample data

Demo mode needs no network and no keys. Everything in it is made up, and a yellow bar says so on every screen.

- **Mac**: start the app with `--demo`, as [below](#build-the-mac-app).
- **iPhone**: on the first screen, choose **Look around with sample data**.

The demo also fills in screens that have no real source yet. See [what isn't there yet](#what-isnt-there-yet).

## Build the Mac app

You need Go, Swift, and [Task](https://taskfile.dev/). From the source folder, run:

```sh
task vault-app
open ".bin/Telltale vault.app" --args --demo
```

The task builds the app with its own copies of `telltale` and `telltale-enclave`, and signs it for this Mac only. Without `--demo`, the app reads `~/.config/telltale/vault-identity.yaml`, which is the [same file](/vault/reference#who-you-are) that `telltale vault` uses.

| Option | Use |
| --- | --- |
| `--demo` | Show sample data |
| `--identity <file>` | Be somebody else |
| `--telltale <file>` | Use another `telltale`, with the `telltale-enclave` next to it |

### Make keys on a Mac

In **Devices**, choose **Add a device**, and then **Make keys**. The app makes two keys in the Secure Enclave and prints their public halves. They need Touch ID: once to read for an hour, and once for each approval. If the fingerprints on the Mac change, the keys stop working.

To join with them, use `telltale vault join` in a terminal, with [the words of an administrator](/vault#let-a-device-join). The app can't join by itself yet. Once the Mac is enrolled, the app shows what waits, and you approve with Touch ID.

## See what waits in the menu bar

The Mac app stays in the menu bar when you close its window. The number beside its symbol is how many requests wait for you: your group still needs a share, and you haven't answered. The menu has what is asked, by whom and why. **Choose a request to review it.** You can't approve in the menu or in a notification.

| The menu says | Meaning |
| --- | --- |
| No request waits for you | It read every ledger, and found none |
| Unlock to see what waits | Reading needs Touch ID again. **Unlock with Touch ID** starts the next hour |
| No vault is set up on this Mac | There is no identity file yet |
| telltale couldn't read your vault | The reason is below it. It tries again after 2 minutes, and later after up to 15 |

- **It looks every 2 minutes, and never asks for Touch ID by itself.** With keys in the Secure Enclave, it can look for about 55 minutes after you last used your finger to read. Then it stops until you unlock it. **You get no notification of a request that comes in between.**
- **Notifications** say who asks for what, and not the reason, since a locked screen can show them. Each request has one, which goes away once the request no longer waits for you. The app asks whether it may show them when you first read a vault.
- **Open when you log in** is off until you choose it, here or in the installer. It is the app's entry in **System Settings › General › Login Items**. The app then starts without a window.

### Set up access or a vault from the menu

**Set up an access broker** and **Set up a vault's ledger** open those pages of the [web workspace](/web-ui) in your browser. The app starts `telltale serve --setup` for them, which only this Mac can reach. It gives you the code that the page asks for, and ends the server when you quit.

:::warning
While that server runs, every program and every person on this Mac can use Telltale's API as you, without a password. Websites can't. Choose **Stop serving these pages** when you are done.
:::

## Build the iPhone app

You need a Mac with Xcode, [XcodeGen](https://github.com/yonaskolb/XcodeGen), and Go. From the source folder, build the Go part and the Xcode project:

```sh
cd clients/apple/iphone
./build-core.sh device
xcodegen generate
```

Open `TelltaleVault.xcodeproj` in Xcode, choose your team, and run the app on your iPhone. For a simulator, use `./build-core.sh simulator`. A simulator has no App Attest, so only a test network with stand-ins for Apple takes it.

:::note
The app's own test runs in a simulator. It has no test on a real iPhone.
:::

`test.sh <empty folder>` runs that test: it joins a sample network, approves a request, and saves a picture of each screen. It also needs `jq`.

### Join with an iPhone

1. Set up Face ID or Touch ID on the iPhone.
2. Ask an administrator for the names of your organization, this iPhone, and yourself. Enter them, and choose **Make keys**. All of your devices have the same person, and count as one approval.
3. Choose **Send**, and give the file to an administrator. It has your public keys and Apple's evidence, and nothing secret.
4. The administrator adds the app's ID to `apps` in `network.yaml`, if it isn't there. The ID is your team's ID, a dot, and the app's bundle ID, which is `com.flanksource.telltale.vault` unless you change it. Everyone in the network needs the same list. They then [enrol the file](/vault#set-up-an-organization), have it signed, and record it.
5. Add the `network.yaml` and `signed.json` that they send back, and choose **Join**.

Take `network.yaml` only from an administrator you trust. It says whose ledgers your iPhone believes.

The keys can't leave the iPhone, and no backup has them. Choose **Start again** before you join to delete them.

## Approve or refuse a request

1. Open **Requests**. Choose **Read again** for the latest state. The window reads only when it opens and when you ask.
2. Choose **Review request**. The device reads the ledgers again and checks the policy, the vault, and the observers' evidence.
3. Read what is asked, by whom, why, and which vault will do it.
4. Choose **Approve**, or on an iPhone **Approve with Face ID**. The device checks everything once more, records your approval, and sends your share to the vault.

To refuse, choose **Refuse** and give a reason. Everyone who takes part sees it.

**Approve** works only after a check that found no problem. Otherwise the screen says why:

| You see | Meaning |
| --- | --- |
| A countdown | The operation has a `settle` time. Check again when it ends |
| It can't be approved yet | Something can still arrive, such as a new observation or the vault's offer |
| It can't be approved here | The policy or your device rules it out, for example because this device made the request |
| Your device won't approve this | Somebody used a canary of the vault. It stays blocked until administrators clear it |
| The request is closed | It ran out of time. Whoever asked has to ask again |
| telltale stopped | Something went wrong while you answered. Check again before you try again |

**Your share is given** means that your part is done. The vault acts once every group has agreed, and only the requester gets the result.

### When your device asks for you

- **Mac**: with keys in the Secure Enclave, one touch opens reading for an hour, and each approval, refusal or suspension needs one more. The request says which it is. See [when your Mac asks for Touch ID](/vault#when-your-mac-asks-for-touch-id).
- **iPhone**: the same, with Face ID or Touch ID. Somebody who holds your iPhone unlocked can read requests until that hour ends, and can't approve or refuse one. If you set up another face or fingerprint, the keys end for good. The app then says so, and the iPhone has to [join again](#join-with-an-iphone).
- **An iPhone that joined with an earlier version of the app** has to join again too, because its old keys didn't need Face ID to refuse.

## Report a lost device

In **Devices**, choose **Report a lost device**, and enter its name as `organization/device` with a reason. Only an administrator's identity can do this. Otherwise, ask an administrator to run `telltale vault suspend`. See [when something goes wrong](/vault#when-something-goes-wrong).

## What isn't there yet

Some screens say "not available yet", since telltale has no source for them:

- Notifications on an iPhone. Open the app to see whether something waits.
- Earlier requests, your list of devices, and your own sign-ins.
- Who holds the other shares, how many each group needs, and each separate check of a vault.
- Comparing words with an administrator when you enrol.
