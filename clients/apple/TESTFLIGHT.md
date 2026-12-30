# Bring the iPhone app to TestFlight

The app is `com.flanksource.telltale.vault`, of team `B62QT2N563`. Do the steps in order. The roles are those of [App Store Connect](https://appstoreconnect.apple.com).

On December 30, 2026, Apple had the bundle ID with App Attest and push, a distribution certificate and an App Store profile, both until December 29, 2027. It had no app record, so no builds or groups.

## Before you start: two decisions

### 1. Encryption

This is a legal statement by the company. Nobody has made it yet, so the app has no `ITSAppUsesNonExemptEncryption`, and Apple asks after the first upload.

What the code does:

- It encrypts shares of secrets with HPKE (RFC 9180) and AES-256-GCM, and invites with AES. That is more than signing in or signing, and it is done in Go, not by Apple's system.
- Its other algorithms are ECDSA and ECDH on P-256, Ed25519, HKDF, HMAC, SHA-2, TLS, and Ristretto255 (RFC 9496) with Shamir's and Feldman's secret sharing.
- The three words of an invite use CPace. That is a published draft of the IETF's research group (`draft-irtf-cfrg-cpace`), not a finished standard. None of the algorithms are our own.

| Answer | What Apple asks for | Fits? |
| --- | --- | --- |
| Only Apple's encryption, or none | [Nothing](https://developer.apple.com/help/app-store-connect/reference/app-information/export-compliance-documentation-for-encryption) | No. The app brings its own |
| **Standard algorithms, instead of or in addition to Apple's** | The French encryption declaration, "only required if you’re distributing your app on the App Store in France" | **Recommended** |
| Proprietary or non-standard algorithms | A US classification (CCATS), and the French declaration for France | Only if a lawyer says that CPace makes it so |

For CPace, Apple quotes the US definition: non-standard is what has "not been adopted or approved by a duly recognized international standards body" **and** ["haven’t otherwise been published"](https://developer.apple.com/help/app-store-connect/manage-app-information/overview-of-export-compliance). CPace is published, which speaks for the recommended answer. Ask a lawyer to confirm three things:

- the answer itself, given CPace
- whether the company owes the US government a [year-end self-classification report](https://developer.apple.com/documentation/security/complying-with-encryption-export-regulations), and whether the public source code changes that
- France: leave it out at first, or file the declaration

If no documentation is needed, `ITSAppUsesNonExemptEncryption` can then be `NO`, and Apple stops asking for each build. If Apple approves documents, it is `YES`, with the code that Apple gives as `ITSEncryptionExportComplianceCode`. Both go into `iphone/project.yml`.

### 2. The app's name

Apple allows each name once. **Telltale vault** is the plan. Have a second one ready, such as **Telltale vault approvals**.

## Stage 1: internal testers

Up to 100 people who are users of our App Store Connect. Apple doesn't review these builds.

**Has to be true:** the encryption is decided. The hub doesn't have to run: testers can look at the sample data, and join a test network by its files.

1. **Account Holder:** open **Business**, and accept any agreement that waits. Without it nobody can add an app.
2. **Account Holder, Admin or App Manager:** open **Apps › + › New App**, and enter:

   | Field | Value |
   | --- | --- |
   | Platforms | iOS |
   | Name | `Telltale vault` |
   | Primary Language | English (U.S.) |
   | Bundle ID | `com.flanksource.telltale.vault` |
   | SKU | `telltale-vault-iphone` |
   | User Access | Full Access |

3. **Same person:** open **TestFlight › Test Information**, and enter the [beta description](#beta-app-description) and an address for feedback. Testers see that address.
4. **Admin of the GitHub repository:** set the six iPhone secrets of the [README](README.md#secrets). `NOTARY_KEY` needs the line breaks of the `.p8` file. From then on, **each pre-release and full release goes to TestFlight**, and has no development `.ipa` any more. Whoever can start the workflow on a branch can then use that key.
5. **Whoever may start workflows:** once this is on `main`, open **Actions › Apple apps › Run workflow**, and choose **pre-release**. It asks Apple first, and stops early if the app is missing or the build's number is taken. If Apple refuses the build later, it writes to whoever may upload.
6. **Account Holder, Admin or App Manager:** wait until **TestFlight › iOS** shows the build, which can take an hour. Beside **Missing Compliance**, choose **Manage**, and give the answer that was decided.
7. **Admin:** add testers who aren't users yet under **Users and Access**, with access to this app. The Developer or Marketing role is enough.
8. **Account Holder, Admin, App Manager, Developer or Marketing:** beside **Internal Testing**, choose **+**, and create the group `Internal`. Add the testers and the build, and enter [what to test](#what-to-test).
9. **Each tester:** install Apple's TestFlight app, and accept the invitation in the email.

A build works for 90 days. Each run of the workflow makes a new one with a higher number.

**Then try on real iPhones**, since nobody has: the camera with a code, Face ID and Touch ID, App Attest from a TestFlight build, and the upgrade of an iPhone that has the development app.

## Stage 2: a group outside

Up to 10,000 people, by email or a public link. Apple reviews the first build of the group, and [the review guidelines](https://developer.apple.com/app-store/review/guidelines/#beta-testing) apply.

**Has to be true:**

- [ ] The internal testers found no crash on a real iPhone.
- [ ] The hub runs at `telltale-hub.flanksource.com`, and somebody can sign up there. The first screen of the app sends people to it, and Apple [rejects](https://developer.apple.com/app-store/review/guidelines/#app-completeness) an app whose service is off.
- [ ] A reviewer can sign in to the hub: see [below](#how-the-reviewer-can-try-it).
- [ ] The privacy policy at `flanksource.com/privacy` says what a vault's record has, how long it is kept, and how somebody has it deleted. Today it doesn't mention vaults. The app links to it on its first screen.

1. **Account Holder, Admin or App Manager:** under **TestFlight › Test Information**, fill in **Beta App Review Information**: a contact, the account for the reviewer, and the [notes](#notes-for-apples-reviewer).
2. **Same person:** beside **External Testing**, choose **+**, and create the group `Early testers`. Add the build, and submit it for review.
3. **Same person:** once Apple approves, add testers by email. Make a public link only after that went well.

## After that

**A production ledger refuses phones that have the app from TestFlight.** People can only use test vaults until the app is in the App Store. The App Store also needs screenshots, the [privacy answers](#privacy-answers), an age rating, and a way to delete an account, if Apple counts a vault as one. Apple also wants the privacy policy easy to find in the app: once an iPhone has joined, no screen has it. Turn off **iPhone and iPad Apps on Apple Silicon Macs** and **Apple Vision Pro** under **Pricing and Availability**, since nobody tried the app there.

## Texts

### Name and subtitle

Name:

> Telltale vault

Subtitle:

> Approve use of shared secrets

### Description

> Telltale vault lets a team share the use of a secret, without any one person holding the whole of it.
>
> When a job wants to use a secret, the app shows what it asks for, who asks, and why. Your iPhone checks the request itself. You then approve or refuse it with Face ID or Touch ID.
>
> • Your keys are made in the Secure Enclave of your iPhone, and can't leave it.
> • A request goes through only once enough people and vaults of each group agree.
> • Create a vault with your iPhone, and choose who else administers it.
> • Look around with sample data, without an account.
>
> Telltale can't open or use your secrets, or approve anything for you. It can read your vault's record: names, rules, requests and their reasons.
>
> You need iOS 17, and Face ID or Touch ID.

### Beta app description

> Telltale vault lets a team approve each use of a shared secret from an iPhone. This is a test version. Use it only for tests, and not for real secrets. It doesn't send notifications yet, so open it to see what waits for you. To see how it works without an account, choose “Look around with sample data” on the first screen.

Leave out the last bullet but one of the description, and don't invite people to create a vault, while the hub isn't live.

### What to test

> 1. Choose “Look around with sample data”. Open a request, look at its evidence, and approve or refuse it. Is it clear what you agree to?
> 2. Close the app, and open it again to leave the sample data.
> 3. If somebody gave you a test network: choose “Join with this iPhone”, make your keys, and send the file. Add the two files that you get back, and approve a request.
> 4. If you had this app before TestFlight: is your vault still there?
>
> Tell us about anything that is slow, unclear or wrong. Don't use real secrets.

Once the hub runs, add these to the end:

> 1. Sign up at telltale-hub.flanksource.com, and create a vault by scanning the code with the camera. Do the app and the page show the same words?
> 2. Invite a second administrator with the three words.

### Feedback address

`<feedback address>`: a shared mailbox, since testers see it.

### Privacy answers

These are the answers for **App Privacy**, which the App Store needs and TestFlight doesn't. `iphone/PrivacyInfo.xcprivacy` says the same, so change both. "Collected" is what [our hub keeps](https://developer.apple.com/app-store/app-privacy-details/#data-collection). A vault whose ledger isn't at our hub sends us nothing.

| Data | What it is here |
| --- | --- |
| Name | The name that people enter for themselves |
| User ID | The names of the person, the organization and the administrator in the vault |
| Device ID | The name that people enter for the iPhone, its public keys, and Apple's App Attest evidence. This is the careful answer |
| Other User Content | Reasons to refuse, suspend or change something |

For each: **linked to the user: yes. Used to track: no. Purpose: App Functionality only.**

Not collected: faces and fingerprints, which the app never gets; the camera's picture, which stays on the iPhone; location, contacts, usage and crash data. The app has no analytics or advertising. Before you send these answers, check whether whatever runs the hub keeps IP addresses.

### Notes for Apple's reviewer

> Telltale vault is for teams that share secrets, such as a signing key. Several people have to approve each use of a secret.
>
> WITHOUT AN ACCOUNT: on the first screen, choose “Look around with sample data”. All of it is made up, and a yellow bar says so.
>
> 1. Under Requests, open “Review request”, look at the evidence, and approve it. Sample data doesn't ask for Face ID.
> 2. Open Shares and Devices. Under Devices, open Administrators.
> 3. To leave the sample data, close the app and open it again.
>
> WITH AN ACCOUNT: on a computer, open telltale-hub.flanksource.com, and sign in with the account that we gave you. Name a vault, and the page shows a code. In the app, choose “Create a vault”, and scan the code. The iPhone needs Face ID or Touch ID, since each approval uses a key in the Secure Enclave. Compare the words in the app with those on the page.
>
> The camera is used only to scan these codes. Each code can also be pasted as a link. The app sends no notifications. The names of other companies in the sample data only say which service a request is for.
>
> Encryption: the app uses published algorithms in addition to Apple's. We answered the export questions for this build.

## How the reviewer can try it

The sample data already shows how to review, approve and refuse, without a hub. It doesn't show how to create or join a vault. That is enough for stage 1, which has no review. It is a risk for stage 2: Apple takes a demo mode instead of an account only ["with prior approval"](https://developer.apple.com/app-store/review/guidelines/#app-completeness), and only if it shows all of the app's functions.

**Proposal, not built:** an account for the reviewer at the hub, with a password and no second factor, which can only make test vaults and works for the whole review. The code for a vault lasts ten minutes, so it can't be put into the notes: the reviewer has to make it on the page. If the hub can't have such an account, a sample hub inside the demo could go through **Create a vault** with made-up words.
