# Vault apps for Mac and iPhone

| Folder | What it is |
| --- | --- |
| `Sources/VaultUI`, `Sources/VaultKeys` | Screens and Secure Enclave keys |
| `Sources/telltale-vault-app` | The Mac app. It runs the `telltale` and `telltale-enclave` inside its bundle, so neither has to be installed |
| `iphone/` | The iPhone app, which has the vault's Go code compiled in |
| `release/` | Scripts that build, sign and publish both |

## Release

On GitHub, open **Actions › Apple apps › Run workflow**, and choose what to publish. The two releases need the branch to be `main`:

- **check only** builds and tests the apps of the chosen branch, without any secret. Run it before merging a change to the apps, because pull requests don't.
- **pre-release** (`apple-v1.2.3-rc.1`) publishes whatever can be signed. Without the Mac secrets the Mac app is unsigned, and macOS blocks it at first. Without the iPhone secrets there is no iPhone app.
- **full release** (`apple-v1.2.3`) stops unless both apps can be signed.

The Mac app goes to a GitHub release, which never becomes the repository's latest one. Two more files go there:

- **`telltale-enclave_darwin.tar.gz`** is the helper for keys in the Secure Enclave. Each later release of `telltale` puts the newest one into its Mac archives, which Homebrew installs. So after a change to `Sources/telltale-enclave` or `Sources/VaultKeys`, publish a release here.
- **`telltale_macos.pkg`** installs `telltale`, as its latest release has it, and the helper. There is none without a Developer ID Installer certificate, because macOS would block it.

The iPhone app goes to TestFlight.

**A production ledger refuses phones that have the app from TestFlight.** It accepts only the App Store's evidence. For production, submit the TestFlight build to the App Store in App Store Connect.

## Secrets

Set these as repository secrets for Actions:

| Secret | For | Value |
| --- | --- | --- |
| `MACOS_CERTIFICATES` | Mac | Base64 of a `.p12` with the Developer ID Application certificate and its key. Add the Developer ID Installer certificate and its key for `telltale_macos.pkg` |
| `MACOS_CERTIFICATES_PASSWORD` | Mac | Its password |
| `IOS_CERTIFICATES` | iPhone | Base64 of a `.p12` with the Apple Distribution certificate and its key |
| `IOS_CERTIFICATES_PASSWORD` | iPhone | Its password |
| `IOS_PROFILE` | iPhone | Base64 of an App Store provisioning profile for `com.flanksource.telltale.vault`, made with that certificate |
| `NOTARY_KEY` | Both | The text of an App Store Connect team API key (`.p8`) with the App Manager role |
| `NOTARY_KEY_ID`, `NOTARY_ISSUER_ID` | Both | Its key ID and issuer ID |

The release of `telltale` itself needs `HOMEBREW_TAP_TOKEN` to update the formula: a fine-grained token that can write the contents of `flanksource/homebrew-tap`, and nothing else.

Before the first iPhone release, in Apple's developer account:

1. Register `com.flanksource.telltale.vault` with the **App Attest** capability, before making the profile.
2. Create the app in App Store Connect.
3. Answer the question about encryption after the first upload. TestFlight waits for it.

## Build it here

The iPhone app needs Xcode with its iOS platform, and XcodeGen.

```sh
task vault-app                                     # the Mac app, in .bin
task vault-app:test
clients/apple/release/iphone.sh check .tmp/iphone  # compiles for an iPhone, unsigned
clients/apple/iphone/test.sh .tmp/simulator        # joins a network in a simulator
swift clients/apple/release/icon.swift clients/apple/iphone/Assets.xcassets/AppIcon.appiconset/icon.png
```
