{{/* What telltale-vault-hub serve reads. */}}
{{- define "telltale.vaultHub.settings" -}}
{{- $hosting := .Values.hosting }}
{{- if not (or .Values.organizations $hosting.enabled) }}
{{- fail "vaultHub.organizations is required: the genesis of each organization that may connect, as telltale vault hub well-known prints it. Or set vaultHub.hosting.enabled, for the hub to run ledgers itself" }}
{{- end }}
{{- $settings := dict
  "internet" (dict "listen" ":8080")
  "directory" "/var/lib/telltale/hub"
  "interval" .Values.interval
  "key" (required "vaultHub.key is required: the key in a cloud's key service that protects what the hub keeps" (.Values.key | default ""))
  "organizations" .Values.organizations }}
{{- if $hosting.enabled }}
{{- if .Values.privateAddresses }}
{{- fail "vaultHub.privateAddresses can't be with vaultHub.hosting.enabled: whoever signs up could have the hub reach your network" }}
{{- end }}
{{- $_ := required "vaultHub.hosting.url is required: the address of the hub, such as https://hub.example.com. Ledgers are under it for good" $hosting.url }}
{{- $_ := set $settings "hosting" (omit $hosting "enabled") }}
{{- /* Helm reads numbers as floats, and writes a large one as 5.24288e+06. */}}
{{- range list "total" "vaults" "entries" "bytes" }}
{{- $_ := set $settings.hosting . (index $hosting . | int64) }}
{{- end }}
{{- end }}
{{- with .Values.accounts }}
{{- if .signUp }}
{{- if not $hosting.enabled }}
{{- fail "vaultHub.accounts.signUp needs vaultHub.hosting.enabled: people sign up for a ledger that the hub runs" }}
{{- end }}
{{- $_ := required "vaultHub.accounts.issuer is required: the address of the Clerk app, such as https://clerk.example.com" .issuer }}
{{- $_ := required "vaultHub.accounts.publishableKey is required: that of the Clerk app, which starts with pk_" .publishableKey }}
{{- $_ := set $settings "accounts" (omit . "app") }}
{{- if .app.url }}
{{- $_ := required "vaultHub.accounts.app.version is required: that of the app at vaultHub.accounts.app.url" .app.version }}
{{- $_ := set $settings.accounts "app" (pick .app "url" "version") }}
{{- end }}
{{- with .app.testFlight }}
{{- $_ := set $settings.accounts "app" (merge (dict "testFlight" .) ($settings.accounts.app | default dict)) }}
{{- end }}
{{- end }}
{{- end }}
{{- if .Values.privateAddresses }}
{{- $_ := set $settings "privateAddresses" true }}
{{- end }}
{{- $apns := .Values.apns }}
{{- if or $apns.secret $apns.keyID $apns.teamID }}
{{- $_ := required "vaultHub.apns.secret is required: a Secret with AuthKey.p8" $apns.secret }}
{{- $_ := set $settings "apns" (dict "topic" $apns.topic "key" (dict
  "file" "/etc/telltale-apns/AuthKey.p8"
  "keyID" (required "vaultHub.apns.keyID is required: Apple's ID of the key" $apns.keyID)
  "teamID" (required "vaultHub.apns.teamID is required: the ID of the team that has the key" $apns.teamID))) }}
{{- end }}
{{- toYaml $settings }}
{{- end }}
