# MCP gateway

A Worker that stands between agents and Model Context Protocol (MCP) servers, and adds the credentials that agents never see. To deploy and use it, read the [MCP gateway guide](../docs/mcp-gateway.md). This page is for people who change it.

## How it runs

It is `pkg/proxy/mcp`, compiled from Go through `cmd/mcp-worker`. `src/mcp.mjs` starts it for each request, after turning away tokens that say themselves that they are for someone else, and addresses that ask too often. What it turns away is not logged. `pkg/proxy/signin` signs people in, and `pkg/proxy/transform` evaluates the expressions in a Worker of its own, `cmd/transform-worker` with `src/transform.mjs`.

`task gateway:build` builds `mcp.js`, `mcp.wasm`, and `mcp.sql` into `dist`, with `transform.js`, `transform.wasm`, `onepassword.js`, and `onepassword.wasm`. `mcp.sql` is `src/mcp.sql` followed by `pkg/proxy/signin/schema.sql`. See [Development](README.md#development) for the specs.

## Deploying

See [Deploy the gateway](../docs/mcp-gateway.md#deploy-the-gateway), and [Settings](../docs/mcp-gateway.md#settings) for every binding. The access broker and its gateway read `SIGN_IN`, `ISSUERS`, and `CREDENTIALS` in the same form.

### Secrets from 1Password

`src/onepassword.mjs` runs 1Password's own library. The library is made for Node, so a new version of it can need changes here. See [Secrets from 1Password](../docs/mcp-gateway.md#secrets-from-1password) for how to deploy it, and how long it keeps a value.
