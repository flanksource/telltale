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
            { text: 'Quick start', link: '/getting-started' },
          ],
        },
        {
          text: 'Concepts',
          items: [
            { text: 'Runs and records', link: '/concepts/runs' },
            { text: 'Seams', link: '/concepts/seams' },
            { text: 'Connections', link: '/concepts/connections' },
            { text: 'Trace definitions', link: '/concepts/definitions' },
            { text: 'How proxies work', link: '/concepts/proxies' },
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
            { text: 'Setup', link: '/access-proxy/setup' },
            { text: 'Review a policy', link: '/access-policies' },
            { text: 'Share secrets between organizations', link: '/vault' },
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
          text: 'Guides',
          items: [
            { text: 'Web workspace', link: '/web-ui' },
            { text: 'OpenTelemetry receiver', link: '/otlp-receiver' },
            { text: 'Resource monitoring rules', link: '/rules' },
            { text: 'Replay recorded traces', link: '/replay' },
            { text: 'Top views of captures', link: '/top' },
            { text: 'SQL Server captures', link: '/sqlserver' },
            { text: 'Cloudflare gateway', link: '/cloudflare-gateway' },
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
          items: [{ text: 'OTLP Profiles wire format', link: '/otlp-profiles' }],
        },
        {
          text: 'Trace kinds',
          items: [
            { text: 'Overview', link: '/traces/' },
            ...['entity', 'exec', 'goprof', 'http', 'http_top', 'jms', 'jms_top', 'jvm_jfr', 'jvm_notifications', 'jvm_ognl', 'jvm_redefine', 'jvm_trace', 'llm', 'logs', 'opensearch_top', 'process', 'prometheus', 'query', 'spans', 'sql', 'sql_deadlock', 'sql_plancache', 'sql_top', 'sql_xevent', 'stacks', 'task', 'terminal'].map((kind) => ({ text: kind, link: `/traces/${kind}` })),
          ],
        },
      ],
    },
  },
});
