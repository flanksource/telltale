---
description: The terms that Telltale uses in its own way, and the acronyms in these pages, each in a sentence.
---

# Glossary

Each entry says what a word means in these pages, with a link to the page that explains it. Some words are used in more than one area, and say so.

## Recording

| Term | Meaning |
| --- | --- |
| Agent | Telltale's code inside your application, which records or inspects it from there. See [Agents](/concepts/agents) |
| Arm | To start a probe or a capture. It is *disarmed* when the capture ends. See [Agents](/concepts/agents) |
| Capture | One trace kind, started with its options, in a run. See [Runs and records](/concepts/runs) |
| Checkpoint | One reading of a capture that reads the process from time to time, such as `stacks`. See [Runs and records](/concepts/runs#live-and-checkpoint-captures) |
| Connection | A saved address with its credentials, which captures use by name. See [Connections](/concepts/connections) |
| Data directory | The folder where Telltale keeps what it recorded. See [Storage and retention](/server/storage) |
| Deployer | A document that puts the Java agent into chosen pods of a cluster. See [Deployers](/jvm-diagnostics-port#deployers) |
| `EgressPolicy` | A document that says which requests may leave through a proxy or gateway, and which credential each gets. See [Give access without credentials](/proxies/credentials) |
| Hub | A Telltale server that agents on other machines connect to. See [Agents](/concepts/agents#through-a-hub) |
| Kind | What a capture records, such as `http` or `sql`. See [Trace kinds](/traces/) |
| Mutation | A change to a running application. The agent and the caller must both allow it. See [What an agent can change](/concepts/agents#what-an-agent-can-change) |
| Patch | A class that was replaced in a running Java program, which can be put back. See [JVM diagnostics](/jvm-diagnostics-port) |
| Probe | The part of an agent that serves one trace kind. See [Agents](/concepts/agents) |
| Receiver | The part of a server that accepts OpenTelemetry data all the time, without a run. See [OpenTelemetry receiver](/otlp-receiver) |
| Record | One thing that a capture saw, such as a request or a statement. See [Runs and records](/concepts/runs) |
| Recording proxy | A proxy that Telltale starts beside a command to record its traffic. See [How proxies work](/concepts/proxies) |
| Run | One recording, with an ID, a status, and its own folder. See [Runs and records](/concepts/runs) |
| Seam | The place where a capture gets its data, such as a proxy or an agent. See [Seams](/concepts/seams) |
| Selector | Attributes that choose agents, such as `service.name=checkout`. See [Name an agent](/concepts/agents#name-an-agent) |
| Span | One timed piece of work in a program. The spans of one request form a trace. See [spans](/traces/spans) |
| Top view | What is active now, one sample at a time, in place of a list of finished records. See [Top views of captures](/top) |
| Trace definition | A document that says what to record, so that you can record it again. See [Trace definitions](/concepts/definitions) |

## Access Proxy

| Term | Meaning |
| --- | --- |
| Access gateway | A service that adds a stored secret to requests, for those with a grant. See [Run the access gateway](/access-proxy/gateway) |
| `AccessBroker` | A Kubernetes resource that describes a broker for the operator to run. See [Run a broker on Kubernetes](/access-proxy/broker-kubernetes) |
| `AccessPolicy` | A document that says who can ask for which roles, and who approves them. See [the reference](/reference/resources/accesspolicy) |
| Broker | The service that checks policies, records grants, and signs short-lived tokens. See [Run a broker](/access-proxy/broker) |
| Delivery | How access reaches a tool, such as `install` or `remote-proxy`. See [Approval and delivery modes](/access-proxy/modes) |
| Grant | The use of a role by one caller, for a limited time. See [Concepts](/access-proxy/concepts) |
| Operator | The program that runs brokers in a cluster from `AccessBroker` resources. See [Run a broker on Kubernetes](/access-proxy/broker-kubernetes) |
| Principal | A person or a workload that a policy names. See [AccessPolicy and CLI reference](/access-proxy/reference) |
| Role | A name for access to one system, with its limits and the approval it needs. See [Concepts](/access-proxy/concepts) |
| Transform | A small program in a policy that changes a request or a response on its way. See [Cedar and CEL reference](/access-proxy/rules) |
| Upstream | The system that a role opens, such as AWS or GitHub. See [Choose an upstream](/access-proxy/#choose-an-upstream) |
| Workload | A program that proves who it is with a token from its platform, such as a GitHub Actions job. See [Concepts](/access-proxy/concepts) |

## Vault

| Term | Meaning |
| --- | --- |
| Canary | A secret that nobody should ever use, so that its use shows a break-in. See [Share secrets](/vault) |
| Executor | The cloud vault that does an operation once enough holders agreed. See [Vault concepts](/vault/concepts) |
| Holder | A device or cloud vault that has a share of a secret. See [Vault concepts](/vault/concepts) |
| Ledger | The signed statements of one organization, which can only be added to. See [Vault concepts](/vault/concepts) |
| Observer | A service that checks cloud vaults from outside and signs what it saw. See [What an observer checks](/vault#what-an-observer-checks) |
| Share | One part of a secret. On its own, it opens nothing. See [Vault concepts](/vault/concepts#shares-and-thresholds) |
| `VaultPolicy` | A document that says who holds shares, who must agree, and what may be done. See [the reference](/reference/resources/vaultpolicy) |
| Witness | A vault that signs each new state of a ledger, so that nobody can be shown a different one. See [Have vaults witness the ledgers](/vault#have-vaults-witness-the-ledgers) |

## Acronyms

| Acronym | Stands for | Here |
| --- | --- | --- |
| API | Application programming interface | What programs call, such as the [HTTP API](/reference/http-api) of a server |
| ARN | Amazon Resource Name | The full name of something in AWS |
| CA | Certificate authority | Signs certificates. A proxy that [reads HTTPS](/proxies/http#trust-the-certificate) makes one for the run |
| CEL | Common Expression Language | Short conditions in [rules](/rules) and [transforms](/access-proxy/rules) |
| CFR | Class File Reader | The decompiler that shows [Java classes](/jvm-diagnostics-port) as source |
| CI | Continuous integration | Jobs that build and deploy, such as GitHub Actions |
| CLI | Command-line interface | The [`telltale` command](/reference/cli) |
| CRD | CustomResourceDefinition | Teaches a Kubernetes cluster about [Telltale's documents](/reference/resources/accesspolicy) |
| D1 | Cloudflare's SQL database | Where a [broker on Cloudflare](/access-proxy/broker-cloudflare) keeps its grants |
| DSN | Data source name | The address of a [database](/proxies/postgres), with its user and options |
| HAR | HTTP Archive | A file of HTTP requests, which [http](/traces/http) can export |
| HTTP, HTTPS | Hypertext Transfer Protocol, and the same with encryption | See [Record HTTP](/proxies/http) |
| IAM | Identity and Access Management | How [AWS](/access-proxy/aws) and [Google Cloud](/access-proxy/gcp) decide who may do what |
| JDBC, R2DBC | Java Database Connectivity, Reactive Relational Database Connectivity | How Java programs reach databases. Both are recorded by [sql](/traces/sql) |
| JDK, JRE | Java Development Kit, Java Runtime Environment | Java with and without its tools. [Attaching](/java-agent) needs the first |
| JFR | Java Flight Recorder | The JVM's own profiler. See [jvm_jfr](/traces/jvm_jfr) |
| JMS | Java Message Service | How Java programs exchange messages. See [jms](/traces/jms) |
| JMX, MBean | Java Management Extensions, managed bean | Values and actions that a Java program offers to [tools](/jvm-diagnostics-port) |
| JSON, NDJSON | JavaScript Object Notation, and the same with one object on each line | Output formats of the [command line](/reference/cli) |
| JVM | Java virtual machine | The program that runs Java. See [JVM diagnostics](/jvm-diagnostics-port) |
| JWT, JWKS | JSON Web Token, JSON Web Key Set | A signed token, and the public keys to check it. See [OpenID Connect](/access-proxy/oidc) |
| KMS | Key management service | A cloud service that uses a key without showing it. See [Keep a key in a cloud key service](/vault#keep-a-key-in-a-cloud-key-service) |
| LLM | Large language model | An AI model that works with text. See [llm](/traces/llm) and [Record AI calls](/proxies/ai) |
| MCP | Model Context Protocol | How AI agents use tools of other programs. See [MCP gateway](/mcp-gateway) |
| MITM | Man in the middle | A proxy mode that decrypts HTTPS to record it. See [Choose a mode](/proxies/http#choose-a-mode) |
| OGNL | Object-Graph Navigation Language | Expressions that read values in a running JVM. See [jvm_ognl](/traces/jvm_ognl) |
| OIDC | OpenID Connect | A standard for signing in, and for proving who a job is. See [OpenID Connect](/access-proxy/oidc) |
| OTel, OTLP | OpenTelemetry, OpenTelemetry Protocol | A standard for traces, and how they are sent. See [OpenTelemetry receiver](/otlp-receiver) |
| PID | Process ID | The number of a running process |
| RPC, gRPC | Remote procedure call, and a common form of it | One of the two ways to send traces to the [receiver](/otlp-receiver) |
| SDK | Software development kit | A library to build on, such as Telltale's [Go SDK](/go-sdk) |
| SSE | Server-sent events | How a server [streams](/reference/http-api) new records to the browser |
| TLS | Transport Layer Security | The encryption of HTTPS and of many databases |
| WAR | Web application archive | A way to install the agent in [a Java servlet container](/jvm-diagnostics-port#standalone-war) |

## Names of other tools

| Name | What it is |
| --- | --- |
| [Cedar](https://www.cedarpolicy.com) | The language of the rules that permit or refuse a request. See [Cedar and CEL reference](/access-proxy/rules) |
| [`captain`](https://github.com/flanksource/captain) | A Flanksource library that runs AI agents. The [Go SDK](/go-sdk#calls-to-ai-models) records its calls |
| [`clicky`](https://github.com/flanksource/clicky) | A Flanksource library for command-line tools in Go. See [entity](/traces/entity) and [task](/traces/task) |
| [`commons-db`](https://github.com/flanksource/commons-db) | A Flanksource library for databases and connections. The [Go SDK](/go-sdk#sql) records its SQL |
| [`gops`](https://github.com/google/gops) | A small agent for Go programs, which [goprof](/traces/goprof) and [stacks](/traces/stacks) can read |
| Worker | A program that runs on Cloudflare, such as the [access gateway](/access-proxy/gateway) |
