---
description: What a Telltale server lets its callers do, and how to protect it with tokens, encryption, and a proxy that signs people in.
---

# Secure a server

Whoever can use the API of a Telltale server can run commands as the server's user. This page shows who can reach it, how tokens work, and how to put a proxy in front for a team.

## Who can reach it

The address that the server listens on decides whether it asks for a token:

| `--host` | Who can reach it | API |
| --- | --- | --- |
| `localhost`, the default, or another loopback address | Every program and user on this computer | **Open.** No token |
| Any other address, such as `0.0.0.0` | Your network | Needs a token with the scope `api` |

The gRPC receiver has its own address, and follows the same rule by itself. With `--host 0.0.0.0` and the default `--otlp-grpc-listen`, only the HTTP port is open to your network.

On a loopback address, don't rely on being alone: on a computer that several people share, any of them can use your server. A proxy or tunnel that forwards to it opens it to whoever can reach the proxy.

Two things never need a token: `/health`, and the files of the web workspace, which hold no data. An agent that connects always needs one, also on `localhost`.

## What a caller can do

| With the API, a caller can | Limited by |
| --- | --- |
| Start a run, which runs a shell command | The rights of the server's user |
| Read every recording, with request and response bodies and SQL | |
| See the processes of the host with their environment, files, and sockets, and end or renice them | The rights of the server's user |
| Query the systems behind saved connections, and add connections in `./.connections` | The rights of each connection's credentials |
| Attach the Java agent, on the host, over SSH, or in Kubernetes | The server's SSH configuration and kubeconfig |
| Read and change a Java application that has an agent, including its environment variables | [Consent to changes](#consent-to-changes) |
| Read names in the clusters of the server's kubeconfig, for the connection editor | The rights of that kubeconfig |

So:

- **Treat an API token like a login to the machine.** There is no token that can only read.
- **Run a shared server as its own user**, with no rights that it doesn't need.
- **Don't give it a kubeconfig or cloud credentials** unless you want every caller to use them.

Reading a connection through the API leaves out its password. The server's command routes refuse commands that act as a person, such as `telltale access exec`. **That doesn't stop a caller who starts a run:** its shell command can be any program, including `telltale access exec` with the sign-in of the server's user. So never sign in to an access broker, or to a cloud, as that user.

The container image has no shell, so starting a run with a command fails there. The rest of the table still applies.

Requests that change something are refused if a web page of another site sends them.

### Names that a local server answers to

A server on `localhost` asks for no token, so it answers only to your computer's own names: `localhost`, names that end in `.localhost`, and loopback addresses such as `127.0.0.1`. Any other name gets a 403. Without this, a website could point a name of its own at your computer, and its pages could then use the server as if they came from it. This attack is called DNS rebinding.

If you reach your server by another name, allow it with `--allowed-host`. For example, a container on Docker Desktop reaches your computer as `host.docker.internal`:

```sh
telltale serve --otlp --allowed-host host.docker.internal
```

Give the flag again for each name, without a port. Allow only names that you or somebody you trust controls. A server on another address answers to every name, because it asks for a token.

## Tokens

Make a token as the user that runs the server, with the same `XDG_CONFIG_HOME`. It is printed once:

```sh
telltale agents token create ops --scope api
telltale agents token create checkout
```

| Scope | Allows |
| --- | --- |
| `agent`, the default | Connecting as an agent. Nothing else: the API answers 403 |
| `api` | The whole API, sending OpenTelemetry traces, and connecting as an agent |

A name has lowercase letters, digits, and hyphens. Use one token for each application or person, so that you can end one alone.

Send it as a bearer token. The command line takes it from `TELLTALE_API_TOKEN`:

```sh
curl -H "Authorization: Bearer $TELLTALE_API_TOKEN" https://telltale.example.com/api/traces
telltale agents list --server https://telltale.example.com
```

### Where they are kept

The server keeps one file for each token, `agent-tokens/<id>.json` in the [global configuration folder](/reference/configuration#folders). It has the token's name, scope, and an Argon2id hash. The token itself isn't stored, so if you lose it, make another. Only the user that made the file can read it.

The server also accepts the tokens in `./.telltale/agent-tokens` of the folder that it runs in. **Whoever can write to either folder can give themselves a token.**

### End a token

Tokens don't expire, and there is no command that ends one. Delete its file. The ID is the part of the token between `tt_` and the dot, and the file has the name that you gave it:

```sh
grep -l '"Name":"checkout"' ~/.config/telltale/agent-tokens/*.json
rm ~/.config/telltale/agent-tokens/<id>.json
```

The next request with it gets a 401, without a restart. An agent that is connected stays connected until its connection ends, so restart the server to end that too.

#### In a container

The Telltale image has no shell, `grep`, or `rm`. Use another image on the same volume. For the [Docker example](/server/#container):

```sh
docker run --rm -v telltale:/data busybox grep -rl '"Name":"checkout"' /data/.config/telltale/agent-tokens
docker run --rm -v telltale:/data busybox rm /data/.config/telltale/agent-tokens/<id>.json
```

For a cluster, see [End a token on Kubernetes](/server/kubernetes#end-a-token).

## Encryption, and people who use a browser

The server speaks only plain HTTP and gRPC. Tokens and recordings cross the network readable, so put a proxy with a certificate in front of it if others use it.

The web workspace has no sign-in, and doesn't ask for a token. On an address that needs one, the page opens but its requests get a 401. The proxy solves this too: it signs people in, and adds the API token.

This [Caddy](https://caddyserver.com) configuration does both. It asks people for a password, and lets agents and exporters through with their own tokens:

```txt
telltale.example.com {
    @machines path /api/agents/connect /v1/traces /v1/profiles
    handle @machines {
        reverse_proxy 127.0.0.1:8080
    }
    handle {
        basic_auth {
            ada {$ADA_HASH}
        }
        reverse_proxy 127.0.0.1:8080 {
            header_up Authorization "Bearer {$TELLTALE_API_TOKEN}"
        }
    }
}
```

Make `ADA_HASH` with `caddy hash-password`. For it to work:

1. **Start Telltale with an address that asks for tokens**, such as `--host 0.0.0.0`, and close its port to everybody but the proxy with a firewall. On `localhost`, `/v1/traces` would be open to all who reach the proxy.
2. **Leave the `Host` header as it is.** The server compares it with the page's origin, and refuses to start a run if they differ. Caddy keeps it. For nginx, set `proxy_set_header Host $http_host`.
3. **Don't buffer responses, and allow WebSockets.** Live views are [event streams](/reference/http-api#streams), and agents connect with a WebSocket. Caddy does both. For nginx, set `proxy_buffering off`, `proxy_http_version 1.1`, and the `Upgrade` and `Connection` headers.

Everybody who signs in this way has the same rights, and the server doesn't know who did what. Use your own sign-in proxy in place of the passwords if you have one.

With `curl`, a person who has a password no longer needs a token: `curl -u ada https://telltale.example.com/api/traces`. The proxy replaces any `Authorization` header, so for `telltale agents list --server`, which sends a token, use another name or port that goes straight to the server.

gRPC on port 4317 needs a proxy of its own. If you can choose, send traces over HTTP instead.

## Consent to changes

Some captures and commands change the application, such as tracing or replacing a Java method, setting a log level, or evaluating an expression. A change needs consent twice:

1. **From the application, when its agent starts.** Set `TELLTALE_ALLOW_MUTATION=1` for a Go application, or install the Java agent with `--allow-mutation`. Without it, the agent refuses with `agent mutation disabled`, whoever asks.
2. **From the caller, each time.** Use `--allow-mutation` on the command, or `allowMutation` in the API. Without it, the answer is `caller mutation disabled`.

Leave the first one off in production, unless you need it. `telltale jvm status` shows whether a Java agent allows changes. To change it:

- **A Go application** has to start again.
- **A Java application** keeps running. Stop its captures, restore its patches, and install the agent again with `--allow-mutation --upgrade`, or with only `--upgrade` to turn changes off.

This consent doesn't hold back everything:

- **Reading needs none.** Without it, a caller can still record a Java application's HTTP, SQL, and messages, with their content.
- **Whoever can attach can give it.** The API can install the agent too, so a caller can turn changes on for each Java application that the server can attach to.

So it guards against mistakes, not against a caller of the API who means harm.

## Sensitive data in recordings

A recording can hold what your application sent and received. Telltale always blanks credential headers and masks values that look like secrets, but it can't recognize personal data in a request body or an SQL statement.

- **Don't put secrets in a command's arguments.** The command line isn't masked. It is in `run.json`, in the record store, and in every list of runs. The output of a command that a server runs isn't masked either, in `stdout.log` and `stderr.log`. Pass secrets in an environment variable or a file.
- **Record less.** Choose servers with `--hosts`, and leave out bodies with `--bodies 0`. See [Limit what is recorded](/proxies/http#limit-what-is-recorded).
- **Close the data directory.** Telltale makes run folders and databases that other users of the computer can read, unless your umask or the folder above stops it:

  ```sh
  chmod 700 /srv/telltale
  ```

- **Keep it for less time.** See [Storage and retention](/server/storage).

## Checklist

- [ ] The server listens on `localhost`, or its port is only open to a proxy with a certificate.
- [ ] It has a user of its own, if others use it, and that user isn't signed in to a broker or a cloud.
- [ ] Each agent and exporter has its own token, and nobody has an API token who only needs an agent token.
- [ ] Other users can't read the data and configuration folders.
- [ ] Agents in production don't allow changes.
