# Access broker and access gateway

Two Workers, built beside the [Cloudflare gateway](README.md) and the [MCP gateway](MCP.md):

- **The access broker** decides who gets access, and for how long. It signs people in, checks each request against the [access policies](../docs/access-policies.md), records every step, and signs short-lived tokens that clouds and clusters trust.
- **The access gateway** opens roles with the access `remote-proxy`. It trusts the broker's tokens alone, and holds the secrets that the broker must not have.

The same broker also runs on Kubernetes, as `telltale access serve`.

:warning: Whoever can deploy the broker, or change its settings, secrets or policies, can give themselves any role.

## Where the documentation is

| To | Read |
| --- | --- |
| Know what a broker is, and look after one: keys, health, the record, backups, upgrades, and ending what somebody has | [docs/access-proxy/broker.md](../docs/access-proxy/broker.md) |
| Try one, from nothing to a working grant | [docs/tutorials/first-broker.md](../docs/tutorials/first-broker.md) |
| Use a role | [docs/access-proxy/setup.md](../docs/access-proxy/setup.md) |
| See what is available today | [docs/access-proxy/concepts.md](../docs/access-proxy/concepts.md#what-works-today) |

## Deploying

[docs/access-proxy/broker-cloudflare.md](../docs/access-proxy/broker-cloudflare.md) has the release files, the configuration and every binding.

## Run it on Kubernetes

[docs/access-proxy/broker-kubernetes.md](../docs/access-proxy/broker-kubernetes.md) has the operator, a Deployment of your own, and what is different from the Worker.

### Use the operator

See [Use the operator](../docs/access-proxy/broker-kubernetes.md#use-the-operator). Its examples are in [`examples/access-operator`](../examples/access-operator).

## The access gateway

[docs/access-proxy/gateway.md](../docs/access-proxy/gateway.md) has its configuration and how to run it with a broker.

## Development

| Part | Code |
| --- | --- |
| What both kinds of broker share | `internal/accessbroker`, `pkg/access` |
| The broker as a Worker | `cmd/access-worker`, `src/access.mjs` |
| The broker on Kubernetes | `internal/accessserver`, `internal/cli/access_serve.go` |
| The operator | `internal/accessoperator`, `internal/cli/access_operator.go` |
| The access gateway | `cmd/access-gateway-worker`, `src/access-gateway.mjs`, `pkg/access/gateway` |

- `src/*.mjs` turns away what Go would certainly refuse, because each request starts the program anew. What it turns away is not logged.
- `policies.yaml` stays an import of the script, so that a deployment supplies it beside the program.
- `access.sql` is `pkg/access/broker/schema.sql` and `pkg/proxy/signin/schema.sql` together. Both only add what is not there. Triggers write the record in the same statement as the change, since D1 has no transactions that a program could use for that.
- `task gateway:build` builds everything into `dist`, which the specs in `test` run against. `test/access-worker.test.ts` runs both Workers in Cloudflare's own runtime, and `test/access.test.ts` tries the tables in its database.
- `task generate` writes the CustomResourceDefinitions in `crds`.
