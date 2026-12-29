{{/* What telltale-vault-hub serve reads. */}}
{{- define "telltale.vaultHub.settings" -}}
{{- $settings := dict
  "internet" (dict "listen" ":8080")
  "directory" "/var/lib/telltale/hub"
  "interval" .Values.interval
  "key" (required "vaultHub.key is required: the key in a cloud's key service that protects what the hub keeps" (.Values.key | default ""))
  "organizations" (required "vaultHub.organizations is required: the genesis of each organization that may connect, as telltale vault hub well-known prints it" (.Values.organizations | default "")) }}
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
