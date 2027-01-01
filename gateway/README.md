# Cloudflare gateway

A Worker that stands in for Cloudflare's API, so GitHub Actions jobs can deploy without a stored Cloudflare token. To deploy and use it, read the [Cloudflare gateway guide](../docs/cloudflare-gateway.md), which also has every action, attachment, and setting. This page is for people who change it.

This folder also builds the [MCP gateway](MCP.md), and the [access broker and access gateway](ACCESS.md).

## How it runs

It is Telltale's egress proxy, compiled from Go: `pkg/proxy/identity` checks the token, `pkg/proxy/egress` decides, `pkg/proxy/cloudflare` reads the request, and `pkg/proxy/gateway` serves it. `src/worker.mjs` starts it for each request, after turning away tokens that say themselves that they are for someone else. What `src/worker.mjs` turns away is not logged.

## What it knows

The table of requests and Cloudflare's permissions come from [Cloudflare's description of its API](https://github.com/cloudflare/api-schemas). `src/gateway.cedarschema` lists every action, resource, and context that a policy can use. See [What policies can name](../docs/cloudflare-gateway.md#what-policies-can-name).

## Deploying

See [Deploy the gateway](../docs/cloudflare-gateway.md#deploy-the-gateway), and [Settings](../docs/cloudflare-gateway.md#settings) for every binding. A release holds `gateway.js`, `gateway.wasm`, and `SHA256SUMS`, and `check.js` with the files it needs.

## Development

`task generate` writes the table of requests and the schema. To take a newer description from Cloudflare, change `commit` in `hack/cloudflareops/main.go` first. It prints which permissions now cover more, for the pull request: a policy that names one allows that from the next release on. A request keeps its name.

`task gateway:build` builds everything into `dist`, which the specs in `test` run against. `test/runtime.test.ts`, `test/transform.test.ts`, `test/mcp.test.ts`, `test/signin.test.ts` and `test/onepassword.test.ts` run it in Cloudflare's own runtime, and `test/worker.test.ts` in Node, where more can be made to go wrong. `test/deploy.test.ts` deploys an app with the real `wrangler` and `cf` through the built gateway, because it refuses whatever a newer version of them sends that it does not know. Raise their versions in `test/app/*/package.json` before an app that deploys through the gateway does. The gateway itself has its specs in Go.
