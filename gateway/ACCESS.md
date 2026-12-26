# Access broker

A Worker that decides who gets access, and for how long. People sign in with Google from [`telltale access login`](../docs/access-proxy/setup.md), and workloads send the token that their platform signed. The broker checks each request against its [access policies](../docs/access-policies.md) and records every step.

It has no passkeys and signs no credentials yet. A role with the approval `self-2fa` or `two-man` stays requested until it expires after 30 minutes. A role with `auto` or `self` is granted, but nothing can be opened with the grant.

:warning: Whoever can deploy this Worker, or change its variables and secrets, can give themselves any role. Run it in a Cloudflare account of its own, with few administrators and an alert on every deployment. It should share nothing with the other gateways.

## Deploying

A release holds `access.js`, `access.wasm` and `access.sql`, and for transforms `transform.js` and `transform.wasm`. Deploy `access.js` without bundling, with `access.wasm` and your `policies.yaml` beside it as modules. Run `access.sql` in the database first. It adds the tables that are not there yet.

`policies.yaml` has every `AccessPolicy`, separated by `---`. It is part of the deployment and not in the database, so that a policy changes only with a reviewed deployment. The broker does not start with a policy that `telltale access policies validate` refuses.

| Binding | Contents |
| --- | --- |
| `DB` | The D1 database with the grants, their record and the sign-ins |
| `SIGN_IN` | Who people sign in with, as for the [MCP gateway](MCP.md#deploying). Here `require` must say whose people, such as `{"hd": "example.com"}` |
| `ADMINISTRATORS` | A JSON list of who can change the policies or deploy the Worker, each as in `spec.principals` of a policy. They can revoke anybody's grant, and cannot confirm a privileged role for themselves without an approver |
| `ISSUERS` | Optional. Who signs the tokens of workloads, as for the MCP gateway. The `audience` is the broker's address |
| `TRANSFORMS` | Needed by policies with transforms. A service binding to the Worker with `transform.js`, with the entrypoint `Transforms` |
| `RATE_LIMIT` | Optional. A [rate limit](https://developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit/) for each address |

```json
{
  "SIGN_IN": {
    "address": "https://access.example.com",
    "provider": {
      "name": "google",
      "issuer": "https://accounts.google.com",
      "client_id": "1234.apps.googleusercontent.com",
      "secret": "GOOGLE_CLIENT_SECRET",
      "require": {"hd": "example.com"}
    }
  },
  "ADMINISTRATORS": [{"provider": "google", "claims": {"email": "ada@example.com"}}]
}
```

The redirect URI of the Google client is `https://access.example.com/callback`.

`GET /health` answers 200 once the policies hold, their transforms compile, the tables are there and the sign-in provider can be reached.

## What it relies on

- **A sign-in belongs to a device.** Each request brings a proof made with the device's key ([DPoP](https://datatracker.ietf.org/doc/html/rfc9449)), and each proof works once. A copied token opens nothing.
- **Only telltale's command line can sign in**, for 12 hours, with an email that the provider has verified.
- **No step happens without a record of it.** The database refuses to change or delete a row of `access_events`.
- **Groups** in a policy match nobody yet: the lookup of Google groups needs the broker's signature.

The log has a line for each sign-in and each request, with the caller and the outcome, and never a token.
