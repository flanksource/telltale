# MCP access

## Offer search while hiding publishing tools

An engineer signed in through Google with the group `engineering@example.com` wants to search documentation. The upstream advertises two tools, `search` and `publish`. The policy should expose only `search` through the gateway.

### Prepare the policy

Save the following as `mcp.yaml` in a new working directory. In a repository checkout, you can also copy `examples/access-proxy/mcp.yaml`. You can [check it](/access-proxy/setup#write-a-policy) without a sign-in or a credential.

```yaml file="../../examples/access-proxy/mcp.yaml"
```

### Check the result

```sh
telltale access policies validate mcp.yaml --yaml
telltale access policies explain mcp.yaml --json
```

Validation prints the policy. Compare these fields from the role summary.

| Role | Target | Callers | Approval | Access | Longest |
| --- | --- | --- | --- | --- | --- |
| `search-docs` | `mcp` | `people` | `auto` | `remote-proxy` | (empty) |

### Use the role

Add the server's address on the gateway to the MCP client and sign in. The role is automatic, so there is nothing to ask for.

1. **Connect.** The gateway passes requests on to `https://docs.example.com/mcp` with the credential stored as `docs`. The role allows only the tool `search`.
2. **List the tools.** The server answers `[{"name":"search"},{"name":"publish"}]`. The CEL filter leaves `[{"name":"search"}]`. If the server adds an `archive` tool later, the client does not see it.
3. **Call one.** These are the parameters of an MCP `tools/call` request and a sample result. The role returns `params` and `result` unchanged.

```json
{
  "params": {"name": "search", "arguments": {"query": "replay a trace"}},
  "result": {"content": [{"type": "text", "text": "Open the replay guide."}]}
}
```

Hiding a tool does not forbid it. The role's `tools` list does that, so a client that calls `publish` by name is refused.

### Reproduce a validation failure

Use the generic HTTP request variable inside the MCP role. Replace `request: params` with `request: request` in your copy.

```sh
telltale access policies validate mcp.yaml
```

```text
Error: access policy mcp-access: role search-docs: transform.request: ERROR: <input>:1:1: undeclared reference to 'request'
 | request
 | ^
```

Restore `params`. At MCP role scope, use `result` for a response and `tools` for discovery. Rerun validation to confirm the correction.

## MCP fields

| Field | Meaning |
| --- | --- |
| `mcp.url` | Required public HTTPS server address, including its MCP path. |
| `mcp.credential` | Optional gateway credential name. Omit for a server that needs no credential. |
| `mcp.tools` | Required nonempty list of tool names. A literal `"*"` includes future tools too. |

Only `remote-proxy` is accepted. Use the [URL rules](/access-proxy/reference#public-urls) and [MCP transform variables](/access-proxy/rules). To open a server with an `EgressPolicy` and no broker, see the [MCP gateway](https://github.com/flanksource/telltale/blob/main/gateway/MCP.md).
