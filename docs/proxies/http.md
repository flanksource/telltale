---
description: Record the HTTP and HTTPS requests that a command makes, and get it to trust the proxy's certificate.
---

# Record HTTP with a proxy

This records the HTTP requests that a command makes, through a [proxy](/concepts/proxies) that Telltale starts for it.

```sh
telltale run http_proxy --mode mitm -- curl -sS https://example.com
```

## Choose a mode

| | `connect` (default) | `mitm` |
| --- | --- | --- |
| `http://` requests | Recorded in full | Recorded in full |
| `https://` requests | Server, duration, and bytes only | Recorded in full |
| Encryption | From the command to the server | Ends at Telltale, which opens its own encrypted connection to the server |
| The command must trust | Nothing new | A certificate authority that Telltale makes for the run |

Start with `connect` to see which servers a command contacts. Use `mitm` to see the requests themselves, or to decode calls to [AI services](/proxies/ai), [Kubernetes](/proxies/kubernetes), [AWS](/proxies/aws), and [GitHub](/traces/http#protocol-metadata).

## Limit what is recorded

```sh
telltale run http_proxy --mode mitm --hosts 'api.example.com,*.partner.example' --paths '/v1/*' -- ./server
```

| Option | Effect |
| --- | --- |
| `--hosts` | Records only these servers. In `mitm` mode the others also stay encrypted. `*.partner.example` doesn't include `partner.example` itself |
| `--paths` | Records only these paths. `*` doesn't match a `/` |
| `--bodies` | How much of each body to keep. The default is `256KiB`, the most is `4MiB`, and `0` keeps none |
| `--redact` | More headers to blank. Credential headers are always blanked |
| `--no-proxy` | Servers that the command reaches directly |

These options only change what is recorded. All other requests still go through. To change the requests and responses themselves, use a [transform](/proxies/credentials#change-requests-and-responses).

## Trust the certificate

In `mitm` mode, Telltale makes a certificate authority for the run and points the command at its public certificate. The private key is never written to disk, and the certificate is deleted when the run ends. It isn't added to your system.

| Client | Uses the certificate through |
| --- | --- |
| curl | `CURL_CA_BUNDLE` |
| Go on Linux, OpenSSL, Python's `ssl` | `SSL_CERT_FILE` |
| Python's requests | `REQUESTS_CA_BUNDLE` |
| Node.js | `NODE_EXTRA_CA_CERTS` |
| Git | `GIT_SSL_CAINFO` |
| AWS CLI and SDKs | `AWS_CA_BUNDLE` |

Some programs need more:

| Program | What to do |
| --- | --- |
| Java | It reads neither set of variables. Use the [`agent` seam](/traces/http) instead |
| Go on macOS | It takes certificates only from the system keychain. Use `connect`, or run it on Linux |
| Node.js `fetch` | It ignores the proxy variables unless you set `NODE_USE_ENV_PROXY=1`, in Node.js 24 or later |
| An application that accepts only its server's own certificate | Leave that server out of `--hosts`, so it stays encrypted |

If your server's certificate comes from a private authority, pass that authority with `--upstream-ca`. Telltale checks the server's certificate as strictly as your command would.

### Keep the same certificate authority

For a proxy that keeps running, use your own certificate authority, so that its clients only need to trust it once:

```yaml
spec:
  proxy:
    http:
      - mode: mitm
        listen: 127.0.0.1:18080
        ca: {cert: ./ca.pem, key: ./ca-key.pem}
```

Anyone with that key can impersonate any website to those clients. Use an authority made only for this, and protect the key.

## Problems

| You see | Cause |
| --- | --- |
| No records | The command ignores the proxy variables, or `--hosts` or `--paths` doesn't match. [Check what it gets](/concepts/proxies#how-the-command-finds-the-proxy) |
| No records for `localhost` | Some clients, including Go's, never use a proxy for local addresses. Use another name for your machine |
| Certificate errors in the command | It doesn't use any of the certificate variables. See [Trust the certificate](#trust-the-certificate) |
| `502` that starts with `http proxy:` | Telltale couldn't reach the server, or doesn't trust its certificate |
| A server, but no requests | The mode is `connect` |
| `407` | The proxy [identifies its callers](/proxies/credentials#identify-callers), and the token is missing, wrong, or expired |

If Telltale itself needs a proxy to reach the internet, set `HTTPS_PROXY` before you start it. It uses that one for its own connections.

## Next steps

- [Give a command access without its credentials](/proxies/credentials).
- See every option and field of [http](/traces/http).
