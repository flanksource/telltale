# Vault apps for Mac and iPhone

| Folder | What it is |
| --- | --- |
| `Sources/VaultUI`, `Sources/VaultKeys` | Screens and Secure Enclave keys |
| `Sources/telltale-vault-app` | The Mac app and its menu bar item. It runs the `telltale` and `telltale-enclave` inside its bundle, so neither has to be installed |
| `iphone/` | The iPhone app, which has the vault's Go code compiled in |
| `release/` | Scripts that build, sign and publish both |

## Release

On GitHub, open **Actions › Apple apps › Run workflow**, and choose what to publish. The two releases need the branch to be `main`:

- **check only** builds the apps of the chosen branch, without any secret, and starts the programs inside the Mac app.
- **pre-release** (`apple-v1.2.3-rc.1`) needs no secrets. It sends the Mac app to Apple to notarize, but doesn't wait, since that can take days for a new Developer ID. Until Apple is done, macOS blocks the app at first. Without the iPhone secrets, the iPhone app is signed with the development certificate of `mac-builder`, and runs only on the iPhones that are registered in our developer account.
- **full release** (`apple-v1.2.3`) waits until Apple has notarized the Mac app, and stops if `mac-builder` can't ask for that. Without the iPhone secrets, it has the same iPhone app as a pre-release.

**The tests are in another workflow, Actions › Apple Testing.** It tries the signed files of a release, and builds none of its own. Leave its field empty for the newest release, or fill in a tag such as `apple-v0.1.1-rc.2`. It checks that the Mac app, its installer and the iPhone app are signed, and that macOS accepts the first two. Then it runs the tests of that version, and the iPhone app in a simulator. A release doesn't wait for it, so publish a pre-release and test that before a full release.

The Mac app goes to a GitHub release, which never becomes the repository's latest one. Two more files go there:

- **`telltale-enclave_darwin.tar.gz`** is the helper for keys in the Secure Enclave. Each later release of `telltale` puts the newest one into its Mac archives, which Homebrew installs. So after a change to `Sources/telltale-enclave` or `Sources/VaultKeys`, publish a release here.
- **`telltale_macos.pkg`** installs the app, and links `telltale` and `telltale-enclave` in `/usr/local/bin` to those inside it. It asks whether to open the app at login. There is none without a Developer ID Installer certificate, because macOS would block it.

**The commands of the package are the app's own.** `telltale --version` says the version of the app, such as `0.2.0`, and not that of a `telltale` release. They have what `main` had when the app was built, and only a newer package updates them.

The iPhone app goes to TestFlight. Without the iPhone secrets, the release has it as `telltale-vault-iphone-development.ipa`. With such an iPhone on a cable and Developer Mode on, install it with `xcrun devicectl device install app --device <name> <file>`.

:warning: That file has the device IDs of those iPhones, and the name on the certificate. Everybody can download it from a public release.

## mac-builder

The apps are built, signed and packed on `mac-builder`, a self-hosted runner. No workflow uses a Mac of GitHub's. Nobody is signed in to the desktop of `mac-builder`, so the workflow starts the programs inside the Mac app, but can't open the app itself. **Open it once by hand before a full release.** That Mac is kept between jobs, and has:

- Xcode with an iPhone simulator, and XcodeGen
- the development certificate in `~/Library/Keychains/ios-signing.keychain-db`, whose password is in `~/.config/apple-signing/keychain-password`
- the profile `~/apple-certs/com.flanksource.telltale.vault.mobileprovision`

For the Mac app that macOS doesn't block, and `telltale_macos.pkg`, it also needs two Developer ID certificates and a key for Apple's notary service. Then a pre-release needs no secrets for them:

1. On `mac-builder`, run `clients/apple/release/developer-id.sh request`. It makes both keys there, and two requests in `~/.config/apple-signing`.
2. As the **Account Holder**, open [Certificates](https://developer.apple.com/account/resources/certificates/add), and create a **Developer ID Application** and a **Developer ID Installer** certificate, each from its own request. Choose the G2 intermediate.
3. On `mac-builder`, run `clients/apple/release/developer-id.sh install <application.cer> <installer.cer>`. It uses `sudo` to put Apple's intermediate certificate into the system keychain, since the runner can't use one in a user's keychain.
4. In App Store Connect, under **Users and Access › Integrations**, create a team key with the **Developer** role. Put it on `mac-builder` as `~/.config/apple-signing/notary.p8`, with its IDs in `notary-key-id` and `notary-issuer-id` beside it. Only the owner may read these files.

**Whoever can start this workflow on a branch can run code on that Mac.** Keep its runner group closed to workflows of pull requests.

**A production ledger refuses phones that have the app from TestFlight.** It accepts only the App Store's evidence. For production, submit the TestFlight build to the App Store in App Store Connect.

## Secrets

None is needed. With these as repository secrets for Actions, the workflow uses them in place of what `mac-builder` has, and the iPhone app goes to TestFlight:

| Secret | For | Value |
| --- | --- | --- |
| `MACOS_CERTIFICATES` | Mac | Base64 of a `.p12` with the Developer ID Application certificate and its key. Add the Developer ID Installer certificate and its key for `telltale_macos.pkg` |
| `MACOS_CERTIFICATES_PASSWORD` | Mac | Its password |
| `IOS_CERTIFICATES` | iPhone | Base64 of a `.p12` with the Apple Distribution certificate and its key |
| `IOS_CERTIFICATES_PASSWORD` | iPhone | Its password |
| `IOS_PROFILE` | iPhone | Base64 of an App Store provisioning profile for `com.flanksource.telltale.vault`, made with that certificate |
| `NOTARY_KEY` | Both | The text of an App Store Connect team API key (`.p8`) with the App Manager role |
| `NOTARY_KEY_ID`, `NOTARY_ISSUER_ID` | Both | Its key ID and issuer ID |

The release of `telltale` itself updates the formula with the organization secret `FLANKBOT`, which has to be able to write to `flanksource/homebrew-tap`.

[TESTFLIGHT.md](TESTFLIGHT.md) has the steps for the first iPhone release, and the texts for App Store Connect. The app has to exist there before you set the iPhone secrets. Otherwise a release stops before it builds the iPhone app.

## Build it here

The iPhone app needs Xcode with its iOS platform, and XcodeGen.

```sh
task vault-app                                     # the Mac app, in .bin
task vault-app:test
clients/apple/release/iphone.sh check .tmp/iphone  # compiles for an iPhone, unsigned
clients/apple/iphone/test.sh .tmp/simulator        # joins and creates a vault in a simulator
swift clients/apple/release/icon.swift clients/apple/iphone/Assets.xcassets/AppIcon.appiconset/icon.png
```
