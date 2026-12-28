# Automatic agent startup

Import this package for its side effects to let [Telltale](https://github.com/flanksource/telltale) look inside a Go program:

```go
import _ "github.com/flanksource/telltale/sdk/auto"
```

It does nothing unless the program starts with `TELLTALE_AGENT=1`, or with `TELLTALE_URL` and `TELLTALE_TOKEN` for a Telltale server. It then starts the SDK's agent and lets it record the requests of `http.DefaultClient`. If the agent can't start, the reason is logged and the program goes on.

[Instrument a Go application](https://github.com/flanksource/telltale/blob/main/docs/go-sdk.md) covers tokens, other HTTP clients, logs, spans, SQL, and starting the agent in code.
