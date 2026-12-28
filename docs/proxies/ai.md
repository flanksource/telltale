---
description: Record the models, token counts, prompts, and answers of a command's calls to AI services.
---

# Record AI calls

This records the calls that a command makes to AI models: the model, token counts, errors, and the prompts and answers.

```sh
telltale run http_proxy --mode mitm --bodies 4MiB -- python agent.py
telltale records http_proxy --json
```

The command must use the proxy and trust its certificate: see [Record HTTP](/proxies/http#trust-the-certificate).

:::warning
Prompts and answers are recorded too, up to the `--bodies` limit. They can hold personal or confidential data. API keys in headers are blanked.
:::

## What is recognized

| Service | Calls | Recorded under `decoded.ai` |
| --- | --- | --- |
| `api.anthropic.com` | Messages and token counting | Model, finish reason, response ID, whether it streamed, and tokens: input, output, read from cache, and written to cache |
| `api.openai.com` | Responses and Chat Completions | The same, with total tokens |
| Any other, such as Gemini, Azure OpenAI, OpenRouter, or Ollama | | Not recognized as AI. The request and answer are still recorded as HTTP |
| Amazon Bedrock | | Recognized as an [AWS call](/proxies/aws), without the model or tokens |

Telltale records token counts, not prices.

## Get complete token counts

Telltale reads the counts from the recorded answer. With `--bodies 0` there are none.

- **Long conversations:** the default keeps 256 KiB of each request and answer. If either is cut off, some details are missing and the record says `partial`. Use `--bodies 4MiB`, the most allowed.
- **Streaming:** the call is recorded when its stream ends. If you stop the run first, the counts so far are kept and the record says `partial`.
- **OpenAI Chat Completions:** when streaming, OpenAI sends token counts only if the request sets `stream_options: {"include_usage": true}`.

## Give an agent access without the API key

The agent holds a placeholder, and Telltale adds the real key. [Set up the proxy](/proxies/credentials) with an AI endpoint:

```yaml
endpoints:
  - name: claude
    connection: connection://anthropic
    placeholder: sk-ant-placeholder-for-agents
```

The connection holds the key:

```yaml
apiVersion: mission-control.flanksource.com/v1
kind: Connection
metadata: {name: anthropic}
spec:
  anthropic:
    apiKey: {valueFrom: {onePassword: "op://ops/anthropic/key"}}
```

Then a policy limits which models the agent can use:

```yaml
endpoints: [claude]
policy: |
  @id("small-models")
  permit (principal, action == Action::"anthropic:call", resource is Model)
  when { principal.issuer == "k8s" && resource.name like "claude-haiku-*" };
```

The agent sets `ANTHROPIC_API_KEY=sk-ant-placeholder-for-agents`. It must send that as an API key, not as a subscription sign-in. For OpenAI, use an `openai` connection in the same way. Any other service that takes its key as `Authorization: Bearer` can use an `http` connection, but its rules see paths, not models.

A policy can't limit tokens or spending.

## Record inside the application

| You want | Use |
| --- | --- |
| Calls that an application makes through Captain | [llm](/traces/llm). It needs no proxy, and leaves out prompts unless you ask for them |
| Calls that an application already traces with OpenTelemetry | The [OpenTelemetry receiver](/otlp-receiver) |
| Model Context Protocol (MCP) servers that the agent reaches over HTTP | The same HTTP proxy. They are recorded as HTTP. MCP servers that run as local programs aren't recorded |
