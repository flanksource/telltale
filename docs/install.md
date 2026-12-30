---
description: Install, verify, upgrade, and remove Telltale on macOS, Linux, and in containers.
---

# Install Telltale

Telltale is one program, `telltale`, with its server and web workspace inside. This page shows every way to get it, how to keep it up to date, and how to remove it with everything that it stored.

| You have | Use |
| --- | --- |
| macOS or Linux | [Homebrew](#install-with-homebrew) |
| macOS without Homebrew | [The installer](#install-the-macos-package) |
| macOS or Linux, on amd64 or arm64 | [An archive](#install-a-release) |
| Go | [`go install`](#install-with-go) |
| A container platform on Linux amd64 | [The container image](#use-the-container-image) |
| Kubernetes | [The Helm chart](/server/helm) |
| Another commit than a release | [The source](#build-from-source) |

There is no package for Linux distributions, and no Windows build.

:::info
Telltale is under the [Business Source License 1.1](https://github.com/flanksource/telltale/blob/main/LICENSE). Production use needs a commercial license from Flanksource. The software development kits (SDKs) in `sdk/` are under Apache 2.0.
:::

## Install with Homebrew

```sh
brew install flanksource/tap/telltale
telltale --version
```

On a Mac this also installs `telltale-enclave`, which keeps [vault keys in the Secure Enclave](/vault#set-up-an-organization). Homebrew sets up completion in your shell too.

## Install the macOS package

`telltale_macos.pkg` installs [Telltale vault](/vault/apps) into Applications, for Apple silicon and Intel. The commands `telltale` and `telltale-enclave` in `/usr/local/bin` are links to those inside the app. So `telltale --version` is the version of the app, which has numbers of its own, and a newer package updates both.

Get it from the newest [release](https://github.com/flanksource/telltale/releases) with a tag that starts with `apple-v`, and open it. It is signed by Flanksource. A release without this file has no signed installer. Use Homebrew instead.

**If you have a `telltale` in `/usr/local/bin` from elsewhere, such as Homebrew, the installer leaves it there.** It replaces only what an earlier package of ours installed. `which -a telltale` shows which one your terminal uses: the first.

The installer asks whether to open the app when you log in. You can change that later in the app's menu.

### Install it without a window

```sh
sudo installer -pkg telltale_macos.pkg -target /
```

This does not open the app at login. To choose that, save this as `choices.xml`, and add `-applyChoiceChangesXML choices.xml`. Somebody has to be logged in at the Mac, since macOS keeps the setting for each person.

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<array>
  <dict>
    <key>choiceIdentifier</key>
    <string>login</string>
    <key>choiceAttribute</key>
    <string>selected</string>
    <key>attributeSetting</key>
    <integer>1</integer>
  </dict>
</array>
</plist>
```

### Remove it

1. In the app's menu, turn off **Open when you log in**, and quit the app.
2. Remove the app, and the links if they are to it:

   ```sh
   for name in telltale telltale-enclave; do
     case "$(readlink "/usr/local/bin/$name")" in
       "/Applications/Telltale vault.app/"*) sudo rm "/usr/local/bin/$name" ;;
     esac
   done
   sudo rm -rf "/Applications/Telltale vault.app"
   sudo pkgutil --forget com.flanksource.telltale.vault.app
   sudo pkgutil --forget com.flanksource.telltale.vault.login
   ```

The last command fails if you didn't choose to open the app at login. Your keys and settings in `~/.config/telltale` stay.

## Install a release

Each [release](https://github.com/flanksource/telltale/releases/latest) has one archive for each platform, and `checksums.txt`:

| Platform | Archive |
| --- | --- |
| macOS, Apple silicon | `telltale_darwin_arm64.tar.gz` |
| macOS, Intel | `telltale_darwin_amd64.tar.gz` |
| Linux, x86-64 | `telltale_linux_amd64.tar.gz` |
| Linux, Arm 64-bit | `telltale_linux_arm64.tar.gz` |

1. Download the archive of your platform and the checksums:

   ```sh
   ARCHIVE=telltale_darwin_arm64.tar.gz
   curl -fsSLO "https://github.com/flanksource/telltale/releases/latest/download/$ARCHIVE"
   curl -fsSLO https://github.com/flanksource/telltale/releases/latest/download/checksums.txt
   ```

2. Verify it. The command prints the name of the archive and `OK`:

   ```sh
   grep "$ARCHIVE" checksums.txt | shasum -a 256 -c -
   ```

   On a Linux system without `shasum`, use `sha256sum -c -`.

3. Unpack it in an empty folder, and put it on your `PATH`. The archives for macOS also have `telltale-enclave`, for vault keys in the Secure Enclave:

   ```sh
   tar -xzf "$ARCHIVE"
   rm "$ARCHIVE"
   sudo mv telltale* /usr/local/bin/
   ```

4. Check that it runs:

   ```sh
   telltale --version
   ```

For a specific release, replace `latest/download` with `download/` and its tag, such as `download/v0.0.47`.

If you downloaded the archive with a browser, macOS may refuse to open the program. Remove the mark that the browser put on it:

```sh
xattr -d com.apple.quarantine /usr/local/bin/telltale
```

## Install with Go

With Go 1.27.5 or later:

```sh
go install github.com/flanksource/telltale/cmd/telltale@latest
```

This puts `telltale` in `$(go env GOBIN)`, or in `$(go env GOPATH)/bin` if that is empty. Use a release tag in place of `latest` for a specific version. It has the same web workspace and Java agent as the release archives, but not `telltale-enclave`. For vault keys in a Mac's Secure Enclave, install with Homebrew.

## Use the container image

`ghcr.io/flanksource/telltale` is built for Linux on amd64. Each release has its own tag, and there is no `latest`:

```sh
docker run --rm ghcr.io/flanksource/telltale:v0.0.47 --version
```

The image runs `telltale` as the user 65532, and has no shell. Its arguments are those of the command. [Run Telltale as a service](/server/) shows the volume and ports that a server needs.

## Build from source

You need Go 1.27.5 or later, a Java Development Kit (17 or 21), Node.js 24, pnpm 11.22.0, and [Task](https://taskfile.dev/installation/).

```sh
git clone https://github.com/flanksource/telltale
cd telltale
make setup
make build
.bin/telltale --version
```

`make install` builds it too, and puts it where `go install` would. The version is `dev`, unless you set it: `VERSION=v0.0.0-local make build`.

`make binary` compiles only the Go program, with the web workspace and Java agent that an earlier `make build` made. Without them, the program runs, but `telltale serve` stops with `web assets unavailable; run make build or serve --dev`.

## Complete commands in your shell

`telltale completion` prints a script for Bash, Zsh, fish, or PowerShell. It completes commands and flags, and for `telltale trace attach`, your processes.

For Zsh:

```sh
telltale completion zsh > "${fpath[1]}/_telltale"
```

For fish:

```sh
telltale completion fish > ~/.config/fish/completions/telltale.fish
```

For Bash on Linux, with the `bash-completion` package:

```sh
telltale completion bash | sudo tee /etc/bash_completion.d/telltale > /dev/null
```

Then start a new shell. `telltale completion <shell> --help` has the paths for Homebrew's shells, and how to load the script for one session.

## Upgrade

With Homebrew, run `brew upgrade telltale`. Otherwise install the new version over the old one in the same way. If a server is running, restart it: see [Upgrade a server](/server/#upgrade). Telltale has no command that upgrades itself.

Data and configuration stay where they are. When a new version uses a new format for its SQLite files, it copies the old file when it first opens a store to write to it, and keeps the original. `telltale storage` lists that one as `Archived copy`. An older version can't read the new file.

Java agents that you attached keep running at their own version. See [Upgrade an attached runtime](/jvm-diagnostics-port#upgrade-an-attached-runtime).

## Remove

Stop any server first, and remove its [service](/server/). Then delete the program, with `brew uninstall telltale` if Homebrew installed it, or else:

```sh
sudo rm /usr/local/bin/telltale /usr/local/bin/telltale-enclave
```

Your recordings and settings are in these folders. Look through them before you delete them:

| Contents | macOS | Linux |
| --- | --- | --- |
| Recordings, received spans, metrics, and downloaded tools | `~/Library/Caches/telltale` | `~/.cache/telltale` |
| Settings, connections, definitions, policies, token hashes, deployers, and your [vault identity](/vault/reference) in `vault-identity.yaml` | `~/.config/telltale` | `~/.config/telltale` |
| Addresses of running agents | `~/Library/Application Support/telltale` | `~/.config/telltale/agents` |
| Sign-in to an access broker | The keychain item `telltale-access` | `~/.config/telltale/access-session.json` |

If you set `XDG_CACHE_HOME` or `XDG_CONFIG_HOME`, or gave `--data-dir`, look there instead: see [Configuration and environment](/reference/configuration#folders). The vault identity is always in `~/.config/telltale`.

:::warning
If you belong to a vault, copy `~/.config/telltale/vault-identity.yaml` to a safe place first. It says who you are and where your keys are, and `telltale vault` can't work without it. Copy `deployers` too if you still need the list of agents that you deployed.
:::

```sh
rm -r ~/Library/Caches/telltale ~/.config/telltale ~/Library/Application\ Support/telltale
security delete-generic-password -s telltale-access
```

On Linux, delete the two folders `~/.cache/telltale` and `~/.config/telltale`.

These also stay:

- `.telltale` and `.connections` folders in your projects, which you may share with others in Git.
- `~/.config/flanksource/connections`, which other Flanksource tools use.
- Keys that you made with `telltale vault keys`: the `keys` folder next to your vault settings, or the items named `telltale vault` in your keychain. **Without them, your shares of a vault's secrets are lost.**
- Java agents, until their applications restart.

## Next steps

- [Make your first recording](/getting-started).
- [Run a server for a long time](/server/).
