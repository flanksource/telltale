package cli

// examples are the examples of each command by its name below telltale, for its help and
// the reference on the website. A test runs their flags and arguments past the commands.
var examples = map[string]string{
	"access": `
  # Sign in, see what you can have, and ask for a role
  telltale access login --broker https://access.example.com
  telltale access list
  telltale access request inventory-cli --duration 30m --reason "OPS-417"

  # Run one command with it, and give it back
  telltale access exec inventory-cli -- aws ec2 describe-instances
  telltale access revoke inventory-cli
`,
	"access gateway": `
  telltale access gateway serve --listen :8080
`,
	"access gateway publish": `
  # As the operator runs it, with the settings of telltale access gateway serve and these
  export WORKER=main-access-gateway WORKER_DIR=/usr/local/lib/telltale/worker
  export CLOUDFLARE_ACCOUNT=0123456789abcdef0123456789abcdef CLOUDFLARE_ZONE=example.com
  export CLOUDFLARE_STORE=credentials CLOUDFLARE_CONNECTION=cloudflare-api
  telltale access gateway publish
`,
	"access gateway serve": `
  # As the operator runs it, with the settings as environment variables
  export GATEWAY=https://access-gateway.example.com BROKER=https://access.example.com
  export NAME=main NAMESPACE=ai-gateway POLICIES_NAMESPACE=telltale-access
  export CONNECTIONS='[{"matchLabels":{"gateway":"main"}}]'
  telltale access gateway serve

  # With a minute for streams to end when it stops
  telltale access gateway serve --grace 1m
`,
	"access login": `
  # The first time, name the broker
  telltale access login --broker https://access.example.com

  # After that, the last one is used
  telltale access login
`,
	"access list": `
  telltale access list

  # For a script
  telltale access list --format json
`,
	"access types": `
  # What a role can open, and the variables that a command gets for it
  telltale access types

  telltale access types --format markdown
`,
	"access request": `
  # One role, for 20 minutes
  telltale access request inspect-orders --duration 20m --reason "Trace order 1042"

  # Several, each as a grant of its own
  telltale access request inspect-orders inventory-cli --duration 1h --reason "OPS-417"

  # Choose how it reaches your tools
  telltale access request inventory-cli --access install --duration 15m --reason "OPS-417"
`,
	"access exec": `
  # Ask for the role first
  telltale access request inventory-cli --duration 30m --reason "OPS-417"
  telltale access exec inventory-cli -- aws ec2 describe-instances

  # Two roles at once
  telltale access exec inspect-orders inventory-cli -- ./compare.sh

  # Through the access gateway, which keeps the API key
  telltale access exec writing-assistant -- claude

  # A credential that has no variable of its own
  telltale access exec release-token --variable RELEASE_TOKEN -- ./release.sh
  telltale access exec release-token inventory-cli --variable release-token=RELEASE_TOKEN -- ./release.sh
`,
	"access env": `
  # For this shell and all that it starts
  eval "$(telltale access env inventory-cli)"
  aws ec2 describe-instances

  # A credential that has no variable of its own
  eval "$(telltale access env release-token --variable RELEASE_TOKEN)"
`,
	"access status": `
  telltale access status

  # For administrators: a person's, with the IDs of their devices, and everybody's
  telltale access status --person ada@example.com
  telltale access status --all --format json
`,
	"access revoke": `
  # End all that you have of a role
  telltale access revoke inspect-orders

  # End one grant or request, by its ID in telltale access status
  telltale access revoke --grant 7f3c2a

  # For administrators: end all that a person has, on every device
  telltale access revoke --person ada@example.com

  # For administrators: end what is on a lost laptop
  telltale access revoke --person ada@example.com --device 4b1d90
`,
	"access github-actions": `
  # The action flanksource/telltale/actions/access downloads telltale and does this for you:
  #   permissions: {id-token: write}
  #   steps:
  #     - uses: flanksource/telltale/actions/access@v0.0.54
  #       with: {broker: "https://access.example.com", roles: migrate-database}

  # In a step of your own. Later steps have the variables, masked in the log
  telltale access github-actions migrate-database --broker https://access.example.com

  # Several roles, for longer, and a variable for one that has none of its own
  telltale access github-actions dns-read release-token --broker https://access.example.com \
    --duration 30m --reason "Release 1.4" --variable release-token=RELEASE_TOKEN

  # In a last step with if: always()
  telltale access github-actions --release --broker https://access.example.com
`,
	"access policies": `
  # Write the IDs of GitHub names, then check the policies and see what they give
  telltale access policies pin broker.yaml policies/
  telltale access policies validate policies/
  telltale access policies explain policies/
`,
	"access policies pin": `
  # Before, in policies/deploy.yaml:
  #   principals:
  #     - provider: github-actions
  #       claims:
  #         repository: acme/shop
  telltale access policies pin policies/deploy.yaml
  # After:
  #         repository: acme/shop
  #         repository_id: "1234567"

  # The broker's settings, a directory of policies, a Worker's settings and Cedar rules
  telltale access policies pin broker.yaml policies/ wrangler.toml policy.cedar

  # In CI: fail if an ID is missing, or a name is something else now
  telltale access policies pin --check .

  # A repository was made again under its name, and you know why
  telltale access policies pin --update policies/deploy.yaml

  # With a token that can see private repositories
  GH_TOKEN="$(gh auth token)" telltale access policies pin policies/
`,
	"access policies validate": `
  # A file, or all in a directory
  telltale access policies validate policies/deploy.yaml
  telltale access policies validate policies/
`,
	"access policies explain": `
  # Who can have what, how it reaches their tools, and which rules do not reach it
  telltale access policies explain policies/

  telltale access policies explain policies/deploy.yaml --format json
`,
	"access policies crd": `
  telltale access policies crd > accesspolicies.yaml

  # Into the cluster that kubectl uses
  telltale access policies crd | kubectl apply --server-side -f -
`,
	"access serve": `
  # As the operator runs it. An AccessBroker is the easier way
  telltale access serve --listen :8080 --database /data/access.db --secrets /secrets --namespace telltale-access
`,
	"access operator": `
  # For every namespace, with brokers of the operator's own release
  telltale access operator --image ghcr.io/flanksource/telltale:v0.0.54

  # For one namespace
  telltale access operator --image ghcr.io/flanksource/telltale:v0.0.54 --namespace telltale-access
`,
	"access github-app": `
  # Only shows what it would do. Add --apply to do it
  telltale access github-app create --organization acme --name acme-runners --homepage https://acme.example.com \
    --repository storefront --permission administration=write \
    --key-ring projects/acme-prod/locations/europe-west1/keyRings/telltale-access
`,
	"access github-app create": `
  # Only shows what it would do
  telltale access github-app create --organization acme --name acme-runners --homepage https://acme.example.com \
    --repository storefront --permission administration=write --permission metadata=read \
    --key-ring projects/acme-prod/locations/europe-west1/keyRings/telltale-access

  # Does it, lets the broker sign with the key, and keeps the VaultPolicy that it prints
  telltale access github-app create --organization acme --name acme-runners --homepage https://acme.example.com \
    --repository storefront --repository warehouse --permission administration=write --permission metadata=read \
    --key-ring projects/acme-prod/locations/europe-west1/keyRings/telltale-access \
    --signer serviceAccount:broker@acme-prod.iam.gserviceaccount.com --namespace telltale-access \
    --apply > policies/acme-runners.yaml
`,
	"access oauth-client": `
  telltale access oauth-client create google --project acme-prod --name "Access broker" \
    --redirect https://access.example.com/callback --secret-file secrets.enc.yaml
`,
	"access oauth-client create": `
  telltale access oauth-client create google --project acme-prod --name "Access broker" \
    --redirect https://access.example.com/callback --secret-file secrets.enc.yaml
`,
	"access oauth-client create google": `
  # Into a new Secret, encrypted by the rules of .sops.yaml
  telltale access oauth-client create google --project acme-prod --name "Access broker" \
    --redirect https://access.example.com/callback \
    --secret-file secrets.enc.yaml --secret-name telltale-access --secret-namespace telltale-access

  # Into a Secret that is there, under a key of your own
  telltale access oauth-client create google --project acme-prod --name "Access broker" \
    --redirect https://access.example.com/callback --secret-file secrets.enc.yaml --secret-key SIGN_IN_SECRET
`,
	"access oauth-client create github": `
  # Into a new Secret, encrypted by the rules of .sops.yaml
  telltale access oauth-client create github --organization acme --name "Acme sign-in" \
    --homepage https://app.example.com --callback https://app.example.com/callback \
    --secret-file secrets.enc.yaml --secret-name app --secret-namespace app
`,
	"access signing-key": `
  telltale access signing-key create --secret-file secrets.enc.yaml
`,
	"access signing-key create": `
  # Into a new Secret, encrypted by the rules of .sops.yaml
  telltale access signing-key create --secret-file secrets.enc.yaml \
    --secret-name telltale-access --secret-namespace telltale-access

  # Into a Secret that is there. An old key under SIGNING_KEY is replaced
  telltale access signing-key create --secret-file secrets.enc.yaml
`,
	"access cloudflare-token": `
  # Only shows what it would do. Add --apply to do it
  telltale access cloudflare-token create --account 0123456789abcdef0123456789abcdef \
    --zone fedcba9876543210fedcba9876543210 --permission "DNS Write" --name access-gateway-dns \
    --store 00112233445566778899aabbccddeeff --secret access-gateway-cloudflare-dns
`,
	"access cloudflare-token create": `
  # Only shows what it would do
  telltale access cloudflare-token create --account 0123456789abcdef0123456789abcdef \
    --zone fedcba9876543210fedcba9876543210 --permission "DNS Write" --name access-gateway-dns \
    --store 00112233445566778899aabbccddeeff --secret access-gateway-cloudflare-dns

  # Does it: you sign in to Cloudflare in your browser
  telltale access cloudflare-token create --account 0123456789abcdef0123456789abcdef \
    --zone fedcba9876543210fedcba9876543210 --permission "DNS Write" --name access-gateway-dns \
    --store 00112233445566778899aabbccddeeff --secret access-gateway-cloudflare-dns --apply

  # For a role that deploys Workers with routes in one zone, for 90 days
  telltale access cloudflare-token create --account 0123456789abcdef0123456789abcdef \
    --zone fedcba9876543210fedcba9876543210 --name access-gateway-workers --days 90 \
    --permission "Workers Scripts Write" --permission "Workers Routes Write" \
    --store 00112233445566778899aabbccddeeff --secret access-gateway-cloudflare-workers --apply

  # Through an OAuth client of your own account
  telltale access cloudflare-token create --account 0123456789abcdef0123456789abcdef \
    --client-id 0f1e2d3c4b5a69788796a5b4c3d2e1f0 --zone fedcba9876543210fedcba9876543210 \
    --permission "DNS Write" --name access-gateway-dns \
    --store 00112233445566778899aabbccddeeff --secret access-gateway-cloudflare-dns --apply
`,
	"": `
  # Record the HTTP requests of a command, and look at them
  telltale run http -- curl -sS https://example.com
  telltale trace list
  telltale records http

  # See what uses this computer, and open the web UI
  telltale top
  telltale serve
`,
	"agents": `
  telltale agents list
  telltale agents install java --pid 1234 --directory /opt/telltale --service orders
`,
	"agents get": `
  # An agent by its ID in telltale agents list
  telltale agents get orders

  # From a server, with TELLTALE_API_TOKEN
  telltale agents get orders --server https://telltale.example.com --format json
`,
	"agents list": `
  # On this computer, and those that were deployed
  telltale agents list

  # On a server, with TELLTALE_API_TOKEN
  telltale agents list --server https://telltale.example.com
`,
	"agents install": `
  telltale agents install java --namespace shop sts/orders
`,
	"agents install java": `
  # Every running pod of a StatefulSet
  telltale agents install java --namespace shop sts/orders

  # Only list the pods
  telltale agents install java --namespace shop sts/orders --dry-run

  # A process on this computer, which operations may change
  telltale agents install java --pid 1234 --directory /opt/telltale --service orders --allow-mutation

  # A newer agent, without a restart of the JVM
  telltale agents install java --pid 1234 --directory /opt/telltale --service orders --upgrade

  # Over SSH, to connect to a server
  telltale agents install java --destination ssh --host app-host --pid 1234 --directory /opt/telltale \
    --hub-url https://telltale.example.com --token-file /home/example/.config/agent-token
`,
	"agents token": `
  telltale agents token create checkout
`,
	"agents token create": `
  # For an agent. Run it on the server, as the user that runs telltale serve
  telltale agents token create checkout

  # For a person or a script that calls the API
  telltale agents token create ops --scope api
`,
	"connection": `
  telltale connection list
  telltale connection get connection://shop/orders
`,
	"connection get": `
  # By name, or as a trace refers to it
  telltale connection get orders
  telltale connection get connection://shop/orders
`,
	"connection list": `
  telltale connection list

  # Of one type
  telltale connection list --type sql_server
`,
	"definitions": `
  telltale definitions list
  telltale definitions validate .telltale/traces/checkout.yaml
`,
	"definitions crd": `
  telltale definitions crd | kubectl apply --server-side -f -
`,
	"definitions get": `
  # With its file and what its entries resolve to
  telltale definitions get gops
  telltale definitions get gops --format yaml
`,
	"definitions list": `
  telltale definitions list
`,
	"definitions validate": `
  telltale definitions validate .telltale/traces/checkout.yaml

  # With egress policies that are not in a config directory
  telltale definitions validate agent-egress.yaml --policy policies/
`,
	"explain": `
  # Every trace kind, then the settings of one
  telltale explain
  telltale explain http

  telltale explain http --format json
`,
	"jvm": `
  # The only Java agent there is, or one by a short name
  telltale jvm status
  telltale jvm metrics --agent orders

  # What takes time, then the arguments and results of a method
  telltale jvm top --agent orders
  telltale jvm watch --agent orders --allow-mutation --duration 10s \
    --targets '[{"class":"example.Worker","method":"compute"}]'
`,
	"jvm call": `
  # An operation of an extension
  telltale jvm call --agent orders --operation extension.example.greet --params '{"name":"operator"}'

  # Parameters from a file, for an operation that changes the JVM
  telltale jvm call --agent orders --operation jvm.classes.restore --params-file restore.json --allow-mutation
`,
	"jvm catalog": `
  telltale jvm catalog --agent orders
`,
	"jvm classes": `
  telltale jvm classes --agent orders --query example.Worker

  # The second page of 50, with the classes of the JDK
  telltale jvm classes --agent orders --include-platform --limit 50 --offset 50
`,
	"jvm decompile": `
  telltale jvm decompile --agent orders --class example.Worker

  # One method
  telltale jvm decompile --agent orders --class example.Worker --method compute
`,
	"jvm decompile bytecode": `
  telltale jvm decompile bytecode --agent orders --class example.Worker --format json
`,
	"jvm deploy": `
  # Every running pod of a StatefulSet
  telltale jvm deploy --namespace shop sts/orders

  # Only show what would be done to one pod
  telltale jvm deploy orders-0 --dry-run

  # From a Deployer file: list the pods, then do it
  telltale jvm deploy --file deployers/orders.yaml --dry-run
  telltale jvm deploy --file deployers/orders.yaml

  # A newer agent, without a restart of the JVMs
  telltale jvm deploy --file deployers/orders.yaml --upgrade
`,
	"jvm deployers": `
  telltale jvm deployers
`,
	"jvm extensions": `
  telltale jvm extensions list --agent orders
`,
	"jvm extensions install": `
  telltale jvm extensions install --agent orders --jar-file example-extension.jar --allow-mutation
`,
	"jvm extensions list": `
  telltale jvm extensions list --agent orders
`,
	"jvm extensions replace": `
  telltale jvm extensions replace --agent orders --jar-file example-extension.jar --allow-mutation
`,
	"jvm extensions unload": `
  # By its ID in telltale jvm extensions list
  telltale jvm extensions unload --agent orders --id example --allow-mutation
`,
	"jvm flags": `
  telltale jvm flags --agent orders
  telltale jvm flags --agent orders --format json
`,
	"jvm groovy": `
  telltale jvm groovy eval --agent orders --allow-mutation --source 'return 3 + 4'
`,
	"jvm groovy eval": `
  telltale jvm groovy eval --agent orders --allow-mutation --source 'println args.name; return 3 + 4' --args '{"name":"example"}'

  # From a file, for at most 30 seconds
  telltale jvm groovy eval --agent orders --allow-mutation --source-file inspect.groovy --timeout-seconds 30
`,
	"jvm heap": `
  telltale jvm heap histogram --agent orders --top 20
`,
	"jvm heap histogram": `
  # The 20 classes that hold the most
  telltale jvm heap histogram --agent orders --top 20

  # Of one package. --live first forces a full garbage collection, which pauses the JVM
  telltale jvm heap histogram --agent orders --class-pattern 'com.example.*' --live
`,
	"jvm jmx": `
  telltale jvm jmx search --agent orders --pattern 'java.lang:*'
  telltale jvm jmx read --agent orders --object-name java.lang:type=Memory
`,
	"jvm jmx info": `
  telltale jvm jmx info --agent orders --object-name java.lang:type=Memory
`,
	"jvm jmx invoke": `
  # Without arguments
  telltale jvm jmx invoke --agent orders --allow-mutation --object-name java.lang:type=Memory --operation gc

  # With arguments and their types
  telltale jvm jmx invoke --agent orders --allow-mutation --object-name java.util.logging:type=Logging \
    --operation setLoggerLevel --signature java.lang.String,java.lang.String --args '["com.example","FINE"]'
`,
	"jvm jmx read": `
  # One attribute, or all
  telltale jvm jmx read --agent orders --object-name java.lang:type=Memory --attribute HeapMemoryUsage
  telltale jvm jmx read --agent orders --object-name java.lang:type=Runtime --format json
`,
	"jvm jmx search": `
  telltale jvm jmx search --agent orders --pattern 'java.lang:*'
`,
	"jvm jmx write": `
  # The value is JSON
  telltale jvm jmx write --agent orders --allow-mutation --object-name java.lang:type=Memory --attribute Verbose --value true
`,
	"jvm loaders": `
  telltale jvm loaders --agent orders
`,
	"jvm logging": `
  telltale jvm logging list --agent orders
  telltale jvm logging set --agent orders --allow-mutation --name com.example --level FINE
`,
	"jvm logging list": `
  telltale jvm logging list --agent orders
`,
	"jvm logging set": `
  telltale jvm logging set --agent orders --allow-mutation --name com.example --level FINE

  # Back to the level of its parent
  telltale jvm logging set --agent orders --allow-mutation --name com.example --level null
`,
	"jvm metrics": `
  # The only agent there is, a service, or a pod by the start of its name
  telltale jvm metrics
  telltale jvm metrics --agent orders
  telltale jvm metrics --agent orders-7d --format json
`,
	"jvm notifications": `
  telltale jvm notifications list --agent orders
`,
	"jvm notifications list": `
  telltale jvm notifications list --agent orders
`,
	"jvm ognl": `
  telltale jvm ognl eval --agent orders --allow-mutation --expression '@java.lang.Runtime@getRuntime().availableProcessors()'
`,
	"jvm ognl eval": `
  telltale jvm ognl eval --agent orders --allow-mutation --expression '@java.lang.Runtime@getRuntime().availableProcessors()'

  # From a file
  telltale jvm ognl eval --agent orders --allow-mutation --expression-file inspect.ognl
`,
	"jvm patch": `
  # See whether it compiles, use it for five minutes, and take it back
  telltale jvm patch compile --agent orders --class example.Worker --source-file Worker.java
  telltale jvm patch apply --agent orders --allow-mutation --class example.Worker --source-file Worker.java --lease-seconds 300
  telltale jvm patch restore --agent orders --allow-mutation --class example.Worker
`,
	"jvm patch apply": `
  # The original is back after five minutes, unless the lease is renewed
  telltale jvm patch apply --agent orders --allow-mutation --class example.Worker --source-file Worker.java --lease-seconds 300
`,
	"jvm patch compile": `
  # Changes nothing
  telltale jvm patch compile --agent orders --class example.Worker --source-file Worker.java
`,
	"jvm patch lease": `
  # Keep a patch for ten more minutes
  telltale jvm patch lease --agent orders --allow-mutation --class example.Worker --seconds 600
`,
	"jvm patch list": `
  telltale jvm patch list --agent orders
`,
	"jvm patch restore": `
  # The original class
  telltale jvm patch restore --agent orders --allow-mutation --class example.Worker

  # Only remove one probe
  telltale jvm patch restore --agent orders --allow-mutation --class example.Worker --probe '{"key":"compute"}'
`,
	"jvm profiler": `
  # With Flight Recorder
  telltale jvm profiler --agent orders --duration 30s

  # What allocates memory, with async-profiler, in the browser
  telltale jvm profiler --agent orders --engine async-profiler --event alloc --duration 30s --ui
`,
	"jvm resources": `
  telltale jvm resources --agent orders
`,
	"jvm settings": `
  telltale jvm settings --agent orders
`,
	"jvm snapshot": `
  # Of a process on this computer
  telltale jvm snapshot --pid 1234 --output support.zip

  # With a recording and what is on the heap, which can pause the JVM
  telltale jvm snapshot --agent orders --jfr 30s --heap-histogram --output support.zip

  # Of an agent that is connected to a server
  telltale jvm snapshot --server https://telltale.example.com --agent hub/orders --output support.zip
`,
	"jvm status": `
  telltale jvm status --agent orders
`,
	"jvm telemetry": `
  telltale jvm telemetry --agent orders
`,
	"jvm threads": `
  # What each thread does, over half a second
  telltale jvm threads --agent orders --sample-ms 500
`,
	"jvm threads dump": `
  telltale jvm threads dump --agent orders
`,
	"jvm threads stack": `
  # By its ID in telltale jvm threads
  telltale jvm threads stack --agent orders --id 14
`,
	"jvm top": `
  telltale jvm top --agent orders --every 5s

  # Once, for a script
  telltale jvm top --agent orders --once --format json

  # Through a server, with TELLTALE_API_TOKEN
  telltale jvm top --agent orders --server https://telltale.example.com
`,
	"jvm trace": `
  # A method and the calls that it makes
  telltale jvm trace --agent orders --allow-mutation --duration 10s --follow \
    --targets '[{"class":"example.Worker","method":"compute"}]'

  # Only calls that took 250 ms or more
  telltale jvm trace --agent orders --allow-mutation --duration 1m --min-cost 250ms \
    --targets '[{"class":"example.Worker","method":"compute"}]'
`,
	"jvm trace freeze": `
  telltale jvm trace freeze --agent orders --allow-mutation --key compute
`,
	"jvm trace instrument": `
  # For five minutes. Read it with telltale jvm trace read --key compute
  telltale jvm trace instrument --agent orders --allow-mutation --class example.Worker --method compute \
    --probe '{"key":"compute","return":true}' --lease-seconds 300
`,
	"jvm trace probes": `
  telltale jvm trace probes --agent orders
`,
	"jvm trace read": `
  # By its key in telltale jvm trace probes
  telltale jvm trace read --agent orders --key compute --limit 50
`,
	"jvm watch": `
  # Arguments, results and exceptions, as they happen
  telltale jvm watch --agent orders --allow-mutation --duration 10s --follow \
    --targets '[{"class":"example.Worker","method":"compute"}]'

  # Only calls that failed
  telltale jvm watch --agent orders --allow-mutation --duration 5m --exceptions-only \
    --targets '[{"class":"example.Worker","method":"compute"}]'
`,
	"policies": `
  telltale policies list
  telltale policies validate policies/browser-use.yaml
`,
	"policies crd": `
  telltale policies crd | kubectl apply --server-side -f -
`,
	"policies get": `
  telltale policies get browser-use --format yaml
`,
	"policies list": `
  telltale policies list
`,
	"policies validate": `
  # A file, or all in a directory
  telltale policies validate policies/browser-use.yaml
  telltale policies validate policies/
`,
	"records": `
  # The newest run that has the kind
  telltale records http
  telltale records process --json

  # Filter by columns, or with CEL
  telltale records process --result metrics --since 2h --filter 'rssBytes=>=1048576' --where 'row.cpuPercent > 10' --all

  # Numbers by group, or how many rows each has
  telltale records process --result metrics --stats cpuPercent,rssBytes --group-by entity
  telltale records process --result metrics --group-by entity --format csv

  # The traces that telltale serve --otlp received
  telltale records spans --run receiver --filter service=checkout --limit 5
  telltale records spans --run receiver --stats durationMs --group-by operation

  # SQL statements that a run repeats
  telltale records sql --view repeats

  # Follow one run
  telltale records process --result facets --run buildhost20261107T123000Z --follow --format ndjson
`,
	"rules": `
  telltale rules validate --rules rules.yaml
  telltale rules preview --rules rules.yaml
`,
	"rules events": `
  # From a server on this computer
  telltale rules events --rule agent-cpu --limit 20

  # Since a time, from another one
  telltale rules events --server https://telltale.example.com --since 2026-12-28T08:00:00Z
`,
	"rules preview": `
  # What would match now, and what the hooks would do to it
  telltale rules preview --rules rules.yaml
`,
	"rules status": `
  telltale rules status
  telltale rules status --server https://telltale.example.com --format json
`,
	"rules validate": `
  telltale rules validate --rules rules.yaml
`,
	"serve": `
  # The web UI and the API at http://localhost:8080
  telltale serve

  # Also receive OpenTelemetry traces, and keep them for three days
  telltale serve --otlp --otlp-retention 72h

  # For others on the network, with data of its own. This needs a token
  telltale serve --host 0.0.0.0 --port 8080 --data-dir /srv/telltale

  # Watch resource rules, and run their hooks
  telltale serve --rules rules.yaml --enforce-rules
`,
	"serve setup": `
  # Beside a server that has its address
  telltale serve setup --release telltale
  telltale serve --setup-address http://127.0.0.1:8082
`,
	"storage": `
  telltale storage
  telltale storage --data-dir /srv/telltale
`,
	"storage history": `
  # A store by its ID in telltale storage
  telltale storage history receiver:v6

  telltale storage history receiver:v6 --from 2026-12-28T04:00:00Z --until 2026-12-28T05:00:00Z --json
`,
	"top": `
  # Live, and nothing is kept
  telltale top

  # Only some tools, by memory
  telltale top --groups claude,vitest --sort mem

  # Keep ten minutes as a run, with network traffic
  telltale top --record --duration 10m --net

  # Once, for a script
  telltale top --once --format json
`,
	"trace": `
  telltale trace run --http -- curl -sS https://example.com
  telltale trace list --since 2h
  telltale trace replay buildhost20261107T123000Z --ui
`,
	"trace list": `
  # What failed in the last two hours
  telltale trace list --status failed --since 2h

  # By kind, and by a word of the command
  telltale trace list --kind http --query checkout --limit 5

  # Those that still run
  telltale trace list --status running,standing
`,
	"trace replay": `
  telltale trace replay buildhost20261107T123000Z

  # Two runs side by side, in the browser
  telltale trace replay buildhost20261107T123000Z buildhost20261107T123000Z_2 --ui

  # For a script, by time
  telltale trace replay buildhost20261107T123000Z --format ndjson --sort timestamp
`,
	"vault": `
  # Ask for something that others have to agree to
  telltale vault request github-app-key github-token --input repository=deploy --reason "deploy v1.4.0"

  # As one of them: see what is open, look at it, and agree
  telltale vault log
  telltale vault show b028a5d1
  telltale vault approve b028a5d1
`,
	"vault app": `
  # Find what has to be signed, have others agree to it once, and put the signatures in
  telltale vault app prepare Example.app --certificates developer-id.pem --request request.json > digests.txt
  telltale vault request developer-id sign-files --input-file digests=digests.txt --reason "v1.4.0" > signatures.json
  telltale vault app finish Example.app --request request.json --signatures signatures.json
`,
	"vault app finish": `
  telltale vault app finish Example.app --request request.json --signatures signatures.json
`,
	"vault app prepare": `
  # The app needs an ad hoc signature first
  codesign --force --sign - --options runtime Example.app
  telltale vault app prepare Example.app --certificates developer-id.pem --request request.json > digests.txt
`,
	"vault approve": `
  # Look at it first
  telltale vault show b028a5d1
  telltale vault approve b028a5d1
`,
	"vault aws": `
  telltale vault aws init partner-deploy.yaml --vault acme-aws-1 --organization acme --region eu-west-1
`,
	"vault aws init": `
  # Only shows what it would make
  telltale vault aws init partner-deploy.yaml --vault acme-aws-1 --organization acme --region eu-west-1

  # Makes it, with every policy that names the vault
  telltale vault aws init partner-deploy.yaml partner-release.yaml --vault acme-aws-1 --organization acme \
    --region eu-west-1 --account 123456789012 --apply
`,
	"vault azure": `
  telltale vault azure init partner-deploy.yaml --vault partner-azure --location westeurope \
    --subscription 00000000-0000-0000-0000-000000000000 --release-policy release.json
`,
	"vault azure init": `
  # Only shows what it would make
  telltale vault azure init partner-deploy.yaml --vault partner-azure --location westeurope \
    --subscription 00000000-0000-0000-0000-000000000000 --release-policy release.json

  # Makes it
  telltale vault azure init partner-deploy.yaml --vault partner-azure --location westeurope \
    --subscription 00000000-0000-0000-0000-000000000000 --release-policy release.json --apply
`,
	"vault clear": `
  # A canary by its ID in telltale vault log. Every affected organization signs the draft
  telltale vault clear 5e21c7 --reason "a test of ours" > draft.json
  telltale vault sign draft.json > signed.json
  telltale vault record signed.json
`,
	"vault drafts": `
  # What waits for you, then sign one of them
  telltale vault drafts
  telltale vault drafts --format json
`,
	"vault enrol": `
  # Draft a member, sign it as an administrator, and record it
  telltale vault enrol alice-mac.yaml > draft.json
  telltale vault sign draft.json > signed.json
  telltale vault record signed.json
`,
	"vault hub": `
  telltale vault hub connect https://hub.example.com
  telltale vault hub watch acme/alice-iphone
`,
	"vault hub connect": `
  # Give the hub's operator what this prints first
  telltale vault hub well-known > telltale-vault
  telltale vault hub connect https://hub.example.com
`,
	"vault hub watch": `
  # Tell this device what waits for you
  telltale vault hub watch acme/alice-iphone

  # Tell none
  telltale vault hub watch
`,
	"vault hub webhook": `
  # Tell a chat channel what happens
  telltale vault hub webhook https://chat.example.com/hooks/vault

  # Tell none
  telltale vault hub webhook
`,
	"vault hub well-known": `
  # Serve this file at https://acme.example.com/.well-known/telltale-vault
  telltale vault hub well-known > telltale-vault
`,
	"vault init": `
  # Asks for what it needs, and writes nothing until you agree
  telltale vault init

  # A ledger to try things with, from a file
  telltale vault init genesis.yaml

  # One for production, which it stays
  telltale vault init genesis.yaml --environment production --seed ledger.seed --url https://ledger.example.com
`,
	"vault invite": `
  # Say the three words to Alice only
  telltale vault invite alice-iphone --person alice
`,
	"vault join": `
  # With the three words of an administrator
  telltale vault join acme.com harbor violin copper

  # As an administrator, whom telltale vault admins add invited
  telltale vault join acme.com harbor violin copper --administrator

  # Wait again after you stopped it
  telltale vault join
`,
	"vault admins": `
  telltale vault admins
  telltale vault admins add carla --person carla
`,
	"vault admins add": `
  # Say the three words to Carla only
  telltale vault admins add carla --person carla

  # Without a hub, with what she sent you
  telltale vault admins add carla --person carla --from carla.yaml > draft.json
`,
	"vault admins remove": `
  # Leave it at your hub for the others to sign
  telltale vault admins remove alice --reason "left the company" --share

  # Have one person sign from then on
  telltale vault admins remove alice --need 1 > draft.json
`,
	"vault admins prepare": `
  telltale vault admins prepare network.yaml --name acme/carla --person carla > carla.yaml
`,
	"vault keys": `
  # Asks where to keep them
  telltale vault keys

  # In this Mac's Secure Enclave, with Touch ID
  telltale vault keys --in enclave

  # In the keychain of a computer without one
  telltale vault keys --in keychain

  # Move keys that an earlier version made as files
  telltale vault keys --in keychain --from ~/.config/telltale/keys

  # Show what a key for a deploy job in AWS KMS takes, and make it with --apply
  telltale vault keys --in aws-kms --name acme/deploy --allow arn:aws:iam::123456789012:role/deploy

  # The same in Google Cloud KMS
  telltale vault keys --in gcp-kms --name acme/deploy --key-ring projects/acme-prod/locations/europe-west1/keyRings/telltale \
    --allow serviceAccount:deploy@acme-prod.iam.gserviceaccount.com --apply

  # Use a key that is there
  telltale vault keys --in aws-kms --key-id alias/deploy
`,
	"vault lock": `
  # Before you leave your Mac: the next command asks for your finger again
  telltale vault lock
`,
	"vault log": `
  telltale vault log
  telltale vault log --format json
`,
	"vault network": `
  telltale vault network add partner-network.yaml
  telltale vault network update
`,
	"vault network show": `
  telltale vault network show > network.yaml
`,
	"vault network add": `
  # Another organization, by the file that it gave you
  telltale vault network add partner-network.yaml

  # An app that devices may use
  telltale vault network add --app ABCDE12345.com.flanksource.telltale.vault
`,
	"vault network update": `
  # After enough administrators signed the change
  telltale vault network update
`,
	"vault policy": `
  telltale vault policy validate partner-deploy.yaml
  telltale vault policy apply partner-deploy.yaml > draft.json
`,
	"vault policy apply": `
  # Draft it, sign it for each organization, and record it
  telltale vault policy apply partner-deploy.yaml > draft.json
  telltale vault sign draft.json > signed.json
  telltale vault record signed.json
`,
	"vault policy crd": `
  telltale vault policy crd | kubectl apply --server-side -f -
`,
	"vault policy validate": `
  telltale vault policy validate partner-deploy.yaml
`,
	"vault put": `
  # From a file, so that it is not in your shell's history. Then sign and record the draft
  telltale vault put github-app-key < key.pem > draft.json
  telltale vault sign draft.json > signed.json
  telltale vault record signed.json
`,
	"vault record": `
  telltale vault record signed.json
`,
	"vault refuse": `
  telltale vault refuse b028a5d1 --reason "not during the freeze"
`,
	"vault request": `
  # Ask, and wait for the result
  telltale vault request github-app-key github-token --input repository=deploy --reason "deploy v1.4.0"

  # From one vault, and wait for at most ten minutes
  telltale vault request github-app-key github-token --input repository=deploy --reason "deploy v1.4.0" \
    --executor acme/acme-aws-1 --wait 10m
`,
	"vault result": `
  # On the computer that asked. It can be read once
  telltale vault result b028a5d1
`,
	"vault seal": `
  # The seed of a ledger, with a key that telltale vault keys --for storage made
  telltale vault seal ledger.seed --in aws-kms --key-id alias/telltale/acme/ledger-storage > ledger.sealed
`,
	"vault show": `
  telltale vault show b028a5d1
`,
	"vault sign": `
  # Shows what the draft says before you sign it
  telltale vault sign draft.json > signed.json
`,
	"vault suspend": `
  # A lost phone. One administrator is enough
  telltale vault suspend acme/alice-iphone --reason lost
`,
}
