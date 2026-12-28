---
description: Run telltale serve for a long time with launchd, systemd, or a container, and check, upgrade, and stop it.
---

# Run Telltale as a service

`telltale serve` is the web workspace, the HTTP API, the hub that agents connect to, and, if you want, a receiver for OpenTelemetry traces. This page keeps it running after you close your terminal.

First decide who needs it:

| You want to | Run it | Bind address |
| --- | --- | --- |
| Record and inspect your own processes | As yourself, on your computer | `localhost`, the default |
| Collect from agents and exporters on other machines | As its own user, on a server | Another address, with [tokens](/server/security#tokens) and a [proxy that adds encryption](/server/security#encryption-and-people-who-use-a-browser) |

A server reads the processes that its user may read, and starts recorded commands as that user. A server with its own user can't see into your processes.

## Choose the options

```sh
telltale serve --data-dir /srv/telltale --otlp
```

| Option | Default | Effect |
| --- | --- | --- |
| `--host`, `--port` | `localhost`, `8080` | Where the workspace and API listen. Port `0` chooses a free one |
| `--data-dir` | The [cache folder](/reference/configuration#folders) | Where [recordings](/server/storage) are kept |
| `--otlp` | Off | Receive OpenTelemetry traces, over HTTP on the same port and over gRPC |
| `--allowed-host` | None | [Another name](/server/security#names-that-a-local-server-answers-to) that a server on `localhost` answers to |
| `--otlp-grpc-listen` | `localhost:4317` | Where the gRPC receiver listens. `--host` doesn't change it |
| `--otlp-retention` | `720h` | How long received spans stay |
| `--rules` | None | Watch [resource rules](/rules) from this file. Add `--enforce-rules` to run their hooks |
| `--prometheus` | Off | Keep VictoriaMetrics running between [`prometheus`](/traces/prometheus) captures |
| `--session-store` | None | Share [session state](/server/storage#share-session-state) in Redis or Valkey |
| `--json-logs` | Off | Write logs as JSON, to stderr |

[The command reference](/reference/cli) has the rest. At startup, the server prints every folder that it reads and writes, and then `Telltale API:` with its address. It reads its flags and configuration once, so restart it after a change. Trace definitions, connections, and tokens are the exception: it reads those when it needs them.

## macOS

This runs the server while you are logged in. Save it as `~/Library/LaunchAgents/com.example.telltale.plist`, and replace `/Users/ada` with your home folder. launchd doesn't expand `~`.

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.example.telltale</string>
  <key>ProgramArguments</key>
  <array>
    <string>/usr/local/bin/telltale</string>
    <string>serve</string>
  </array>
  <key>WorkingDirectory</key>
  <string>/Users/ada</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ExitTimeOut</key>
  <integer>40</integer>
  <key>StandardOutPath</key>
  <string>/Users/ada/Library/Logs/telltale.log</string>
  <key>StandardErrorPath</key>
  <string>/Users/ada/Library/Logs/telltale.log</string>
</dict>
</plist>
```

`PATH` is what recorded commands get, and where Telltale looks for tools such as `op` and `py-spy`. The variables of your shell's profile don't apply here.

Start it, and check that it answers:

```sh
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.example.telltale.plist
curl -fsS http://localhost:8080/health
```

Restart it with `launchctl kickstart -k gui/$(id -u)/com.example.telltale`. To remove it, run `launchctl bootout gui/$(id -u)/com.example.telltale` and delete the file.

## Linux

This runs the server as its own user, with everything under `/var/lib/telltale`. Make the user:

```sh
sudo useradd --system --home-dir /var/lib/telltale --shell /usr/sbin/nologin telltale
```

Save this as `/etc/systemd/system/telltale.service`:

```ini
[Unit]
Description=Telltale
After=network-online.target
Wants=network-online.target

[Service]
User=telltale
StateDirectory=telltale
StateDirectoryMode=0700
UMask=0077
WorkingDirectory=/var/lib/telltale
Environment=HOME=/var/lib/telltale
Environment=XDG_CONFIG_HOME=/var/lib/telltale/config
ExecStart=/usr/local/bin/telltale serve --data-dir /var/lib/telltale/data
Restart=on-failure
TimeoutStopSec=40

[Install]
WantedBy=multi-user.target
```

Start it, and look at its log:

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now telltale
journalctl -u telltale -n 50
curl -fsS http://localhost:8080/health
```

Run other `telltale` commands that belong to the server, such as the one that makes a token, as its user and with its folders:

```sh
sudo -u telltale env HOME=/var/lib/telltale XDG_CONFIG_HOME=/var/lib/telltale/config telltale agents token create checkout
```

To watch your own processes instead, use a user unit: leave out `User`, `StateDirectory`, `StateDirectoryMode`, `WorkingDirectory`, both `Environment` lines, and `--data-dir`, set `WantedBy=default.target`, save it as `~/.config/systemd/user/telltale.service`, and use `systemctl --user`.

## Container

The image starts `telltale` with the arguments that you give, as the user 65532, in `/home/nonroot`. Without arguments, it prints the help.

- **Give it an address.** The default is `localhost`, which nothing outside the container can reach, also not a published port. With `--host 0.0.0.0`, the API needs a [token](/server/security#tokens).
- **Keep `/home/nonroot`** in a volume. It holds the recordings, in `.cache/telltale`, and the settings and token hashes, in `.config/telltale`. The server doesn't start if it can't write to its configuration folder.
- **Use it as a hub for agents, and as a receiver.** The image has no shell and no `ps`, so [Top](/top) for local processes and recording a command don't work in it. Install Telltale on the machine itself for those. Captures through agents and connections work.

```sh
docker run -d --name telltale --restart unless-stopped \
  -p 127.0.0.1:8080:8080 -p 127.0.0.1:4317:4317 \
  -v telltale:/home/nonroot \
  ghcr.io/flanksource/telltale:v0.0.47 \
  serve --host 0.0.0.0 --otlp --otlp-grpc-listen 0.0.0.0:4317
```

Make a token for the API, and use it:

```sh
export TELLTALE_API_TOKEN=$(docker exec telltale telltale agents token create ops --scope api)
curl -fsS -H "Authorization: Bearer $TELLTALE_API_TOKEN" http://localhost:8080/api/traces
```

To end a token, see [In a container](/server/security#in-a-container).

The page at `http://localhost:8080` opens, but it can't send a token, so it shows errors. See [how people use a browser](/server/security#encryption-and-people-who-use-a-browser).

| Port | Carries |
| --- | --- |
| 8080 | The workspace, the API, agents, and OpenTelemetry over HTTP |
| 4317 | OpenTelemetry over gRPC, with `--otlp` |

For a cluster, see [Run on Kubernetes](/server/kubernetes).

## Check its health

`GET /health` answers 200 when the server is up, without a token:

```json
{
  "status": "healthy",
  "timestamp": "2026-12-28T06:52:02+02:00",
  "server": "OpenAPI Documentation Server",
  "version": "v0.0.47"
}
```

It doesn't check the disk, connections, or agents. For the state of the stores, use `telltale storage` or [`GET /api/v1/storage`](/reference/http-api#endpoints).

To see the server's own requests as traces, start it with `--self-trace`. The server also contains a Telltale agent that describes itself, so it's in your list of agents. Turn that off with `TELLTALE_AGENT=0` in its environment.

## Stop

SIGTERM and Ctrl+C stop the server cleanly, and it exits with 0. Runs that it started stop with it. A second signal, or 30 seconds, ends it at once.

## Upgrade

1. [Back up](/server/storage#back-up) the data and configuration folders if you need what is in them.
2. Install the new version [as you did the first time](/install#upgrade), or change the tag of the image.
3. Restart the service.
4. Check the `version` in `/health`.

Agents on other machines reconnect by themselves. Finished runs stay. Runs that the server was recording end at the restart.

## Next steps

- [Secure a server](/server/security) before others can reach it.
- [Decide what it keeps](/server/storage).
- [Connect agents to it](/concepts/agents#through-a-hub), or [send it OpenTelemetry traces](/otlp-receiver).
