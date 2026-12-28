{{/* Not empty when setup in the browser gives the network, the seed and the ledger's settings. */}}
{{- define "telltale.vault.fromSetup" -}}
{{- if not (or .Values.network .Values.existingNetworkConfigMap) }}
{{- if or .Values.ledger.organization .Values.ledger.seedSecret }}
{{- fail "vault.network is required: give it with --set-file vault.network=network.yaml, or name a ConfigMap in vault.existingNetworkConfigMap. To set the ledger up from the browser, leave out vault.ledger.organization and vault.ledger.seedSecret too" }}
{{- end }}
{{- if .Values.ledger.tlsSecret }}
{{- fail "vault.ledger.tlsSecret needs vault.network: a ledger that was set up from the browser answers in the clear, for vault.ledger.ingress to add the certificate" }}
{{- end }}
{{- print "true" }}
{{- end }}
{{- end }}

{{- define "telltale.vault.setupName" -}}
{{ include "telltale.fullname" . }}-vault-setup
{{- end }}

{{- define "telltale.vault.networkName" -}}
{{- if .Values.existingNetworkConfigMap }}{{ .Values.existingNetworkConfigMap }}
{{- else if include "telltale.vault.fromSetup" . }}{{ include "telltale.vault.setupName" . }}
{{- else }}{{ include "telltale.fullname" . }}-vault-network
{{- end }}
{{- end }}

{{/* A service account of a component, and all that it may do in this namespace. Takes (dict "context" . "component" "..." "annotations" ... "rules" ...). */}}
{{- define "telltale.vault.account" -}}
{{- $name := printf "%s-%s" (include "telltale.fullname" .context) .component }}
{{- $labels := include "telltale.labels" (list .context .component) }}
apiVersion: v1
kind: ServiceAccount
metadata:
  name: {{ $name }}
  labels:
    {{- $labels | nindent 4 }}
  {{- with .annotations }}
  annotations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
{{- if .rules }}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: {{ $name }}
  labels:
    {{- $labels | nindent 4 }}
rules:
  {{- toYaml .rules | nindent 2 }}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: {{ $name }}
  labels:
    {{- $labels | nindent 4 }}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: {{ $name }}
subjects:
  - kind: ServiceAccount
    name: {{ $name }}
    namespace: {{ .context.Release.Namespace }}
{{- end }}
{{- end }}

{{/* A pod of telltale-vault. Takes (dict "context" . "component" "..." "command" "..." "values" ...), and
     "settings" "...", or without that the settings of the ledger from setup,
     "secret" "..." to mount one,
     "port" 1234 where it answers,
     "account" true to run it with the service account of telltale.vault.account. */}}
{{- define "telltale.vault.pod" -}}
{{- $name := printf "%s-%s" (include "telltale.fullname" .context) .component }}
{{- $component := list .context .component }}
{{- include "telltale.claim" (dict "context" .context "component" .component "name" $name "persistence" .values.persistence) }}
{{- if .settings }}
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ $name }}
  labels:
    {{- include "telltale.labels" $component | nindent 4 }}
data:
  settings.yaml: |
    {{- .settings | nindent 4 }}
{{- end }}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ $name }}
  labels:
    {{- include "telltale.labels" $component | nindent 4 }}
spec:
  # Two at once could state different things.
  replicas: 1
  strategy: {type: Recreate}
  selector:
    matchLabels:
      {{- include "telltale.selector" $component | nindent 6 }}
  template:
    metadata:
      labels:
        {{- include "telltale.labels" $component | nindent 8 }}
      annotations:
        checksum/settings: {{ printf "%s%s" (.settings | default "") .context.Values.network | sha256sum }}
        {{- with .values.podAnnotations }}
        {{- toYaml . | nindent 8 }}
        {{- end }}
    spec:
      {{- if .account }}
      serviceAccountName: {{ $name }}
      automountServiceAccountToken: true
      {{- else }}
      {{- if .values.serviceAccount.annotations }}
      serviceAccountName: {{ $name }}
      {{- end }}
      automountServiceAccountToken: false
      {{- end }}
      {{- include "telltale.pullSecrets" .context | nindent 6 }}
      securityContext:
        {{- include "telltale.podSecurity" .context | nindent 8 }}
        {{- if eq .component "vault" }}
        # Or Kubernetes would let the group read the keys on the volume each time.
        fsGroupChangePolicy: OnRootMismatch
        {{- end }}
      {{- include "telltale.placement" .values | nindent 6 }}
      # It finishes what it is at.
      terminationGracePeriodSeconds: 75
      containers:
        - name: {{ .component }}
          image: {{ include "telltale.image" .context }}
          imagePullPolicy: {{ .context.Values.global.image.pullPolicy }}
          command: [/usr/local/bin/telltale-vault]
          args: [{{ .command }}, /etc/telltale-vault/{{ if .settings }}settings.yaml{{ else }}ledger.yaml{{ end }}]
          {{- with .port }}
          ports:
            - {name: {{ $.component }}, containerPort: {{ . }}}
          readinessProbe:
            tcpSocket: {port: {{ $.component }}}
          {{- end }}
          {{- if eq .component "ledger" }}
          livenessProbe:
            tcpSocket: {port: ledger}
            periodSeconds: 30
          {{- end }}
          resources:
            {{- toYaml .values.resources | nindent 12 }}
          securityContext:
            {{- include "telltale.containerSecurity" .context | nindent 12 }}
          volumeMounts:
            - {name: state, mountPath: /var/lib/telltale-vault}
            - {name: settings, mountPath: /etc/telltale-vault, readOnly: true}
            - {name: network, mountPath: /etc/telltale-network, readOnly: true}
            {{- if .secret }}
            - {name: secret, mountPath: /etc/telltale-secret, readOnly: true}
            {{- end }}
            {{- if .values.tlsSecret }}
            - {name: tls, mountPath: /etc/telltale-tls, readOnly: true}
            {{- end }}
            - {name: tmp, mountPath: /tmp}
      volumes:
        - name: state
          persistentVolumeClaim: {claimName: {{ .values.persistence.existingClaim | default $name }}}
        - name: settings
          configMap: {name: {{ if .settings }}{{ $name }}{{ else }}{{ include "telltale.vault.setupName" .context }}{{ end }}}
        - name: network
          configMap: {name: {{ include "telltale.vault.networkName" .context }}}
        {{- with .secret }}
        - name: secret
          secret: {secretName: {{ . }}, defaultMode: 0440}
        {{- end }}
        {{- with .values.tlsSecret }}
        - name: tls
          secret: {secretName: {{ . }}, defaultMode: 0440}
        {{- end }}
        - {name: tmp, emptyDir: {}}
{{- end }}

{{/* The Service of a component. Takes (dict "context" . "component" "..." "service" ... "port" 1234). */}}
{{- define "telltale.vault.service" -}}
apiVersion: v1
kind: Service
metadata:
  name: {{ include "telltale.fullname" .context }}-{{ .component }}
  labels:
    {{- include "telltale.labels" (list .context .component) | nindent 4 }}
  {{- with .service.annotations }}
  annotations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
spec:
  type: {{ .service.type }}
  selector:
    {{- include "telltale.selector" (list .context .component) | nindent 4 }}
  ports:
    - {name: {{ .component }}, port: {{ .port }}, targetPort: {{ .component }}}
{{- end }}
