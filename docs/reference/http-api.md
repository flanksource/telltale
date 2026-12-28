---
description: Reach the HTTP API of a Telltale server, sign requests with a token, start and read a run, and find each endpoint.
---

# HTTP API

`telltale serve` has an HTTP API, which its own web workspace uses. This page shows how to reach it, a worked example, and what each endpoint is for. The server describes the full parameters and answers in OpenAPI:

```sh
curl -fsS http://localhost:8080/api/openapi.json
```

`/api/openapi.yaml` is the same in YAML. The API has no version of its own, and can change with a release. Use the document of the server that you call.

:::info
The OpenAPI document also lists a `/api/v1/` path for every command, such as `POST /api/v1/trace/run`. **Most of them answer 404.** Only those under `/api/v1/jvm/` and `/api/v1/agents/install/java` run through a server. Everything else that works is under [Endpoints](#endpoints).
:::

## Authentication

A server on `localhost` needs no token. On any other address, everything under `/api/`, including the OpenAPI document, needs one with the scope `api`:

```sh
export TELLTALE_API_TOKEN=$(telltale agents token create ops --scope api)
curl -fsS -H "Authorization: Bearer $TELLTALE_API_TOKEN" https://telltale.example.com/api/traces
```

Make the token as the user that runs the server. `/health` never needs one. **An API token can run commands on the server:** see [Secure a server](/server/security).

| Status | Meaning |
| --- | --- |
| 401 | The token is missing, wrong, or deleted |
| 403 | The token has the scope `agent`, a server on `localhost` was asked by [another name](/server/security#names-that-a-local-server-answers-to), a browser sent a change from another site, or the body of a request that starts a run isn't `application/json` |

## Record a command and read it

1. Start a run. `command` is one line for `sh -c`, which runs in the folder where the server was started. `traces` has an object for each [trace kind](/traces/), with its options. **A kind is only recorded with `"enabled": true`:**

   ```sh
   curl -fsS http://localhost:8080/api/traces --json '{
     "command": "curl -sS -o /dev/null http://example.com",
     "traces": {"http": {"enabled": true, "target": {"seam": "proxy"}}}
   }' | jq '{runId, status, mount}'
   ```

   ```json
   {
     "runId": "laptop20261228T045239Z",
     "status": "running",
     "mount": "/api/traces/laptop20261228T045239Z"
   }
   ```

2. Wait until it ends. The list has the newest run first:

   ```sh
   curl -fsS 'http://localhost:8080/api/traces?kind=http&limit=1' | jq '.runs[0] | {runId, status, exitCode}'
   ```

3. Read its records, under `mount`:

   ```sh
   RUN=laptop20261228T045239Z
   curl -fsS "http://localhost:8080/api/traces/$RUN/traces/http/records?limit=10" | jq '.rows[] | {method, url, status, durationMs}'
   ```

   ```json
   {
     "method": "GET",
     "url": "http://example.com/",
     "status": 200,
     "durationMs": 32.4
   }
   ```

To record a process instead, give `pid` in place of `command`. Add `"duration": "30s"` to stop by itself. `DELETE /api/traces/<run id>` stops a run that this server started, and answers 202. For one that isn't running here, it answers 409.

`GET /api/traces/start` has the JSON Schema of the whole request, with its defaults. A request that doesn't fit gets a 400 with `errors`, each with an `instancePath` and a `message`.

## Endpoints

### Server

| Request | Purpose |
| --- | --- |
| `GET /health` | [Whether the server is up](/server/#check-its-health), and its version |
| `GET /api/openapi.json`, `GET /api/openapi.yaml` | The OpenAPI document |
| `GET /api/v1/storage` | Every [store](/server/storage#see-what-uses-space), with its size, records, and rates |
| `GET /api/v1/storage/{storeId}/history` | Rows and queries of a store by the minute. `from` and `until` in RFC 3339. The default is the last hour of an active store, or the last one that was seen |

### Runs

| Request | Purpose |
| --- | --- |
| `GET /api/traces` | List runs. Filter with `q`, `status`, `kind`, `since`, and `limit` |
| `POST /api/traces` | Start a run |
| `GET /api/traces/start` | Schema and defaults for starting one |
| `DELETE /api/traces/{run}` | Stop a run that this server started |
| `GET /api/traces/connections` | Connections that a run can name, of one `type` or all. Without addresses or credentials |
| `GET /api/traces/{run}/traces/{kind}/records` | The records of one kind |
| `GET /api/traces/{run}/records` | The records of all kinds, in the order in which they were stored. `sort=timestamp` orders them by time |
| `GET /api/traces/{run}/processes` | The last measurements of each recorded process |
| `GET /api/traces/{run}/process/groups` | Process groups at each sample |
| `GET /api/traces/{run}/api/v1/sessions` | The state of each capture |

The run `receiver` holds the spans that the [OpenTelemetry receiver](/otlp-receiver) got.

### Agents and the JVM

| Request | Purpose |
| --- | --- |
| `GET /api/agents` | Connected and deployed agents |
| `GET /api/agents/connect` | Where agents connect, with a WebSocket. Needs a token with the scope `agent`, also on `localhost` |
| `GET /api/agents/{agent}/catalog` | What a Java agent can do, with the schema of each operation |
| `POST /api/agents/{agent}/call` | Do one operation, with `operation`, `params`, and `allowMutation` |
| `POST /api/v1/jvm/...` | The [`telltale jvm` commands](/jvm-diagnostics-port#command-line), such as `/api/v1/jvm/status`. The flags are fields of the body |
| `GET /api/v1/jvm/top` | Follow [JVM Top](/jvm-top) |
| `POST /api/v1/jvm/snapshot` | Download a [support snapshot](/jvm-snapshot) |
| `POST /api/v1/agents/install/java` | [Attach the Java agent](/java-agent), with the server's files, SSH configuration, and kubeconfig |

### The host

| Request | Purpose |
| --- | --- |
| `GET /api/top` | [Process groups](/top) of the server's host now |
| `GET /api/top/processes` | Processes that match one filter |
| `GET /api/top/facets` | The environment, files, sockets, and connections of a process |
| `POST /api/top/action` | End or renice a process. The body has its `key`, from the other answers, and an `action`: `terminate`, `signal` with a `signal` such as `SIGKILL`, or `renice` with `nice` |
| `GET /api/rules`, and `/preview`, `/status`, `/events` below it | [Resource rules](/rules#api-and-history). 503 without `--rules` |

### Connections and queries

| Request | Purpose |
| --- | --- |
| `GET`, `POST /api/v1/connection` | List [connections](/concepts/connections), and add one to `./.connections` |
| `GET`, `PUT`, `DELETE /api/v1/connection/{id}` | Read, change, and delete one |
| `GET /api/v1/connections/dashboard` | All connections with where each is from |
| `POST /api/v1/connections/health` | Test one |
| `GET /api/v1/connection/{id}/browser` | What can be queried through it |
| `POST /api/v1/connection/{id}/browser/query` | Run a query |
| `GET /api/v1/connections/{name}/proxy/{path}` | Send a `GET` through an `http` connection |

Ask for `Accept: application/schema+json` at `/api/v1/connection` for the schema of the editor's form.

### OpenTelemetry

| Request | Purpose |
| --- | --- |
| `POST /v1/traces` | [Receive traces](/otlp-receiver), with `serve --otlp` |
| `POST /v1/profiles` | Receive [active requests and statements](/otlp-profiles), with `serve --otlp` |
| `GET /api/otel` | [Search traces](#search-traces) |
| `GET /api/otel/trace/{id}` | One whole trace |
| `GET /api/otel/sources`, `GET /api/otel/form` | Where to search, and the schema of the search |

## Read records

`GET /api/traces/<run id>/traces/<kind>/records` returns `rows`, and a `nextCursor`, which is empty on the last page. Give it back as `cursor` for the next page.

| Parameter | Effect |
| --- | --- |
| `limit`, `cursor`, `sort`, `desc` | Page and order |
| `q` | Search the text |
| `filter` | Match a field, such as `status=500` |
| `where` | A Common Expression Language (CEL) condition on the row |
| `from`, `until`, `afterSeq`, `toSeq` | A window of time or sequence numbers |
| `stats`, `groupBy` | Totals in place of rows |
| `format` | Export in a format of the kind |
| `follow=1` | [Keep going](#streams) |

Ask for the same address with `Accept: application/schema+json` to get the kind's options and columns. `telltale explain <kind>` describes them too.

## Streams

Add `follow=1` to these to receive changes as server-sent events: `/api/traces`, both kinds of a run's `records`, `/api/top`, `/api/top/facets`, and `/api/rules/preview`, `/status`, and `/events`. `GET /api/v1/jvm/top` always streams.

```sh
curl -fsSN "http://localhost:8080/api/traces/$RUN/traces/http/records?follow=1"
```

```text
id: 1
data: {"method":"GET","url":"http://example.com/","status":200}
```

A line that starts with `:` only keeps the connection open. Turn off buffering in a proxy between you and the server.

To follow a sampled capture, open its records URL with `view=top&follow=1`. The first message supplies the current frame list and latest complete result. Subsequent messages carry new frames and any updated result. For run events and captured logs, request a bounded history page with `tail=1&limit=100` on the run's combined `/records` endpoint. Pass the returned `resume` value to `follow=1` on that endpoint with the same filters. Reconnecting clients can send the last delivered SSE ID in `Last-Event-ID`. A `409` means the saved position has expired and the client needs a fresh history page.

## Trace definitions

Trace definitions are served under `/api/traces/definitions`; a write takes only a same-origin request:

- `GET /api/traces/definitions` lists each definition in effect as `{name, layer, path, resourceVersion, description, counts: {proxy, instrument, collect}, problem?}`, `layer` one of `cwd`, `global` or `builtin`, `problem` the load error of an unreadable file.
- `GET /api/traces/definitions/schema` is `{schema, lists, layers}`: the CRD's `openAPIV3Schema` for the editor's form, every typed list (`{path: "collect.prometheus.scrape", section, group, type, kind, title, description}`) for its "add capture" menus, and the layers (`{name, writable, dir}`) it can save to.
- `GET /api/traces/definitions/<name>` is `{name, layer, path, resourceVersion, definition, yaml, entries}`: the definition as JSON, its file's text, and each entry as `{pointer, path, kind, name, defaultName, connection}`, `connection` being the one it names or the default it takes. An unknown name is a 404, an unreadable file a 422.
- `POST /api/traces/definitions/validate` takes `{definition}` (JSON, or the YAML as a string) and answers 200 `{errors: [{instancePath, message}], entries}` from static validation, so the editor shows default names and errors as it is edited; a body that does not decode is a 400.
- `PUT /api/traces/definitions/<name>` takes `{layer, resourceVersion, definition}`, with `resourceVersion: ""` to create and `definition.metadata.name` equal to `<name>`. It answers as the `GET`; 409 `{error, resourceVersion}` with the file's current version when it exists or changed since read; 400 `{name, errors}` for an invalid definition or the read-only `builtin` layer.
- `DELETE /api/traces/definitions/<name>?layer=&resourceVersion=` answers 204, 409 when the file changed since read, and 404 when the layer does not have it.
- `POST /api/traces` with `{definition: "<name>", command?, pid?, duration?, every?}` starts a run of a stored definition and answers as an ad-hoc start; naming `traces` too is a 400. The run's `definition` (`{name, resourceVersion, spec}`, the spec as resolved) is in its listing and `run.json`.

## Search traces

OpenTelemetry search uses `GET /api/otel`, with `/sources`, `/form`, and `/trace/<id>` for its catalog, schema, and full trace. Set `source=records` and optionally `run=<run-id>` (`run=receiver` for received spans), or use a connection ID from `/sources`. A search finds the traces with **one span that starts in the window and meets all of its filters**, and returns them whole. `services`, `operations`, `statuses` (`error` or `ok`) and `attributes` (`key`, `key=value` or `key=prefix*`) are each a JSON object of value to `include` or `exclude`, encoded as a query parameter; includes are any-of (attributes: any-of per key, all-of across keys) and excludes reject. `minDuration` and `maxDuration` are of that span. `and` is a JSON array of up to three more such filters, each met by a span of the trace: use it when the conditions are on different spans, such as `operations={"POST /orders":"include"}&and=[{"statuses":{"error":"include"}}]` for orders in which anything failed. `minSpans` keeps traces of at least that many spans. `__lookup=filters` answers with the values that `__lookup_filter` offers (`services`, `operations`, `attributes` or `attribute:<key>`) instead of searching, among spans that meet the other filters. Search defaults to the last hour, 100 traces (maximum 1,000) and, from the `/form` defaults the page uses, `minSpans=2`. Reads exceeding 100,000 spans fail: select a recorded run, or narrow the OpenSearch window or index.

For OpenSearch, set the saved connection's `index`, `format` (`flat` or `jaeger`), and field mappings, or override the index/format in the form. OpenTelemetry connections reference an underlying OpenSearch connection. Jaeger documents use `startTimeMillis`, `traceID`, `spanID`, `process.serviceName`, `operationName`, and `CHILD_OF` references by default. OpenSearch imports are the `spans` kind's host seam (`run spans --seam host --opensearch-connection <name>`); `--opensearch-follow-index` keeps reading newly indexed spans, `--follow` prints captured rows, and `--opensearch-search` accepts a structured search JSON object.

## Next steps

- [Secure a server](/server/security) before others can reach its API.
- [Learn the fields of each trace kind](/traces/).
- Use the [command line](/reference/cli), which has the same data with `--json`.
