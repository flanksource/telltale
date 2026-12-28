import { defineConfig } from '@rspress/core';

export default defineConfig({
  root: '.',
  title: 'Telltale',
  description: 'Trace applications and inspect the processes running on your host.',
  outDir: 'doc_build',
  route: {
    extensions: ['.md', '.mdx'],
    exclude: ['plans/**', 'doc_build/**'],
  },
  markdown: {
    link: { checkDeadLinks: true, checkAnchors: true },
  },
  builderConfig: {
    plugins: [{
      name: 'telltale-docs-watch',
      setup(api) {
        api.modifyRsbuildConfig((config) => {
          const watches = config.dev?.watchFiles;
          if (!watches) return;
          for (const watch of Array.isArray(watches) ? watches : [watches]) {
            if (watch.type !== 'restart') continue;
            const ignored = watch.options?.ignored;
            watch.options = {
              ...watch.options,
              ignored: [
                ...(ignored ? (Array.isArray(ignored) ? ignored : [ignored]) : []),
                /(^|[/\\])(node_modules|\.git|\.rspress|doc_build|plans)([/\\]|$)/,
              ],
            };
          }
        });
      },
    }],
  },
  themeConfig: {
    nav: [
      { text: 'Guide', link: '/getting-started' },
      { text: 'GitHub', link: 'https://github.com/flanksource/telltale' },
    ],
    sidebar: {
      '/': [
        {
          text: 'Get started',
          items: [
            { text: 'Introduction', link: '/' },
            { text: 'Install', link: '/install' },
            { text: 'Quick start', link: '/getting-started' },
            { text: 'Troubleshooting', link: '/troubleshooting' },
          ],
        },
        {
          text: 'Tutorials',
          items: [
            { text: 'Give access with your first broker', link: '/tutorials/first-broker' },
            { text: 'Share your first secret', link: '/tutorials/first-vault' },
            { text: 'Trace a Go application', link: '/tutorials/trace-go' },
            { text: 'Find a slow method in a JVM', link: '/tutorials/diagnose-jvm' },
          ],
        },
        {
          text: 'Concepts',
          items: [
            { text: 'How Telltale fits together', link: '/concepts/architecture' },
            { text: 'Runs and records', link: '/concepts/runs' },
            { text: 'Seams', link: '/concepts/seams' },
            { text: 'Connections', link: '/concepts/connections' },
            { text: 'Trace definitions', link: '/concepts/definitions' },
            { text: 'How proxies work', link: '/concepts/proxies' },
            { text: 'Agents', link: '/concepts/agents' },
            { text: 'Glossary', link: '/concepts/glossary' },
          ],
        },
        {
          text: 'Proxies',
          items: [
            { text: 'Record HTTP', link: '/proxies/http' },
            { text: 'Record PostgreSQL', link: '/proxies/postgres' },
            { text: 'Record AI calls', link: '/proxies/ai' },
            { text: 'Record Kubernetes calls', link: '/proxies/kubernetes' },
            { text: 'Record AWS calls', link: '/proxies/aws' },
            { text: 'Give access without credentials', link: '/proxies/credentials' },
          ],
        },
        {
          text: 'Access Proxy',
          items: [
            { text: 'Overview', link: '/access-proxy/' },
            { text: 'Concepts', link: '/access-proxy/concepts' },
            { text: 'Set up your computer', link: '/access-proxy/setup' },
            { text: 'Give jobs and workloads access', link: '/access-proxy/jobs' },
            { text: 'Run a broker', link: '/access-proxy/broker' },
            { text: 'Run a broker on Cloudflare', link: '/access-proxy/broker-cloudflare' },
            { text: 'Run a broker on Kubernetes', link: '/access-proxy/broker-kubernetes' },
            { text: 'Run the access gateway', link: '/access-proxy/gateway' },
            { text: 'Run the access gateway on Kubernetes', link: '/access-proxy/gateway-kubernetes' },
            { text: 'Publish the access gateway at Cloudflare', link: '/access-proxy/gateway-publish' },
            { text: 'Exchange a workload\'s token', link: '/access-proxy/exchange' },
            { text: 'Review a policy', link: '/access-policies' },
            { text: 'Approval and delivery modes', link: '/access-proxy/modes' },
            { text: 'AccessPolicy and CLI reference', link: '/access-proxy/reference' },
            { text: 'Cedar and CEL reference', link: '/access-proxy/rules' },
            {
              text: 'Upstreams',
              items: [
                { text: 'GitHub', link: '/access-proxy/github' },
                { text: 'AWS', link: '/access-proxy/aws' },
                { text: 'Google Cloud', link: '/access-proxy/gcp' },
                { text: 'Kubernetes', link: '/access-proxy/kubernetes' },
                { text: 'Anthropic', link: '/access-proxy/anthropic' },
                { text: 'OpenAI', link: '/access-proxy/openai' },
                { text: 'Cloudflare', link: '/access-proxy/cloudflare' },
                { text: 'MCP', link: '/access-proxy/mcp' },
                { text: 'HTTP', link: '/access-proxy/http' },
                { text: 'OpenID Connect', link: '/access-proxy/oidc' },
              ],
            },
          ],
        },
        {
          text: 'Vault',
          items: [
            { text: 'Concepts', link: '/vault/concepts' },
            { text: 'Share secrets between organizations', link: '/vault' },
            { text: 'Approve on a Mac or iPhone', link: '/vault/apps' },
            { text: 'Use a hub\'s secrets as connections', link: '/vault/connections' },
            { text: 'Policy and CLI reference', link: '/vault/reference' },
          ],
        },
        {
          text: 'Run a server',
          items: [
            { text: 'Run Telltale as a service', link: '/server/' },
            { text: 'Run on Kubernetes', link: '/server/kubernetes' },
            { text: 'Install with Helm', link: '/server/helm' },
            { text: 'Secure a server', link: '/server/security' },
            { text: 'Storage and retention', link: '/server/storage' },
          ],
        },
        {
          text: 'Guides',
          items: [
            { text: 'Web workspace', link: '/web-ui' },
            { text: 'OpenTelemetry receiver', link: '/otlp-receiver' },
            { text: 'Resource monitoring rules', link: '/rules' },
            { text: 'Replay recorded traces', link: '/replay' },
            { text: 'Top views', link: '/top' },
            { text: 'SQL Server captures', link: '/sqlserver' },
            { text: 'Instrument a Go application', link: '/go-sdk' },
            { text: 'Cloudflare gateway', link: '/cloudflare-gateway' },
            { text: 'MCP gateway', link: '/mcp-gateway' },
          ],
        },
        {
          text: 'JVM',
          items: [
            { text: 'Install the Java agent', link: '/java-agent' },
            { text: 'JVM diagnostics', link: '/jvm-diagnostics-port' },
            { text: 'JVM Top', link: '/jvm-top' },
            { text: 'JVM support snapshots', link: '/jvm-snapshot' },
          ],
        },
        {
          text: 'Reference',
          items: [
            { text: 'Command line', link: '/reference/cli' },
            { text: 'Configuration and environment', link: '/reference/configuration' },
            { text: 'HTTP API', link: '/reference/http-api' },
            {
              text: 'Resources',
              items: [
                { text: 'AccessBroker', link: '/reference/resources/accessbroker' },
                { text: 'AccessGateway', link: '/reference/resources/accessgateway' },
                { text: 'AccessPolicy', link: '/reference/resources/accesspolicy' },
                { text: 'Deployer', link: '/reference/resources/deployer' },
                { text: 'EgressPolicy', link: '/reference/resources/egresspolicy' },
                { text: 'TraceDefinition', link: '/reference/resources/tracedefinition' },
                { text: 'VaultPolicy', link: '/reference/resources/vaultpolicy' },
              ],
            },
            { text: 'OTLP Profiles wire format', link: '/otlp-profiles' },
          ],
        },
        {
          text: 'Trace kinds',
          items: [
            { text: 'Overview', link: '/traces/' },
            ...['entity', 'exec', 'goprof', 'http', 'http_proxy', 'http_top', 'jms', 'jms_top', 'jvm_jfr', 'jvm_notifications', 'jvm_ognl', 'jvm_redefine', 'jvm_trace', 'llm', 'logs', 'opensearch_top', 'pg_proxy', 'process', 'prometheus', 'query', 'spans', 'sql', 'sql_deadlock', 'sql_plancache', 'sql_top', 'sql_xevent', 'stacks', 'task', 'terminal'].map((kind) => ({ text: kind, link: `/traces/${kind}` })),
          ],
        },
      ],
    },
  },
});
