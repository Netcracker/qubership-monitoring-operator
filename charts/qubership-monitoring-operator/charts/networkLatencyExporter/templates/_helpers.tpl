{{/* vim: set filetype=mustache: */}}

{{/*
Find a network-latency-exporter image in various places.
Image can be found from:
* .Values.networkLatencyExporter.image from values file
* or default value
*/}}
{{- define "networkLatencyExporter.image" -}}
  {{- if .Values.image -}}
    {{- printf "%s" .Values.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=ghcr.io/netcracker/qubership-network-latency-exporter versioning=semver */ -}}
    {{- print "ghcr.io/netcracker/qubership-network-latency-exporter:2.11.0" -}}
  {{- end -}}
{{- end -}}

{{/*
Return securityContext for network-latency-exporter.
*/}}
{{- define "networkLatencyExporter.securityContext" -}}
{{- include "monitoring.security.podContext" (dict "root" . "configured" .Values.securityContext "id" 2001) -}}
{{- end -}}

{{/*
Fullname suffixed with -operator
Adding 9 to 26 truncation of monitoring.fullname
*/}}
{{- define "networkLatencyExporter.rbac.fullname" -}}
  {{- printf "%s-%s" (include "monitoring.namespace" .) .Values.name -}}
{{- end -}}

{{/* The operator owns the workload. Keep the privileged approval and CR in sync. */}}
{{- define "networkLatencyExporter.spec" -}}
install: true
paused: {{ .Values.paused | default false }}
image: {{ include "networkLatencyExporter.image" . | quote }}
{{- if and (not .Values.serviceAccount.name) (or .Values.serviceAccount.create (and .Values.global.privilegedRights .Values.rbac.createClusterRoleBinding)) }}
{{- fail "networkLatencyExporter.serviceAccount.name is required when creating an account or a cluster role binding" }}
{{- end }}
serviceAccountName: {{ .Values.serviceAccount.name | default "default" | quote }}
createServiceAccount: {{ .Values.serviceAccount.create | default false }}
resources:
  {{- include "networkLatencyExporter.resources" . | nindent 2 }}
securityContext:
  {{- include "networkLatencyExporter.securityContext" . | nindent 2 }}
{{- $settings := pick .Values "name" "labels" "additionalLabels" "annotations" "priorityClassName" "extraArgs" "tolerations" "nodeSelector" "affinity" "requestTimeout" "timeout" "packetsNum" "packetSize" "checkTarget" "discoverEnable" "latencyTypes" }}
{{- /* Helm removes null overrides. Match CRD defaults before hashing the privileged approval.
     An explicit false or zero must survive. */}}
{{- $defaults := dict "name" "network-latency-exporter" "requestTimeout" 3 "timeout" "100s" "packetsNum" 10 "packetSize" 64 "checkTarget" "UDP:80,TCP:80,ICMP" "discoverEnable" true "latencyTypes" "node_collector" }}
{{- range $key, $value := $defaults }}
  {{- if kindIs "invalid" (index $settings $key) }}{{- $_ := set $settings $key $value }}{{- end }}
{{- end }}
{{- range $key := list "nodeSelector" "labels" "additionalLabels" "annotations" "affinity" }}
  {{- if not (get $settings $key) }}{{- $_ := unset $settings $key }}{{- end }}
{{- end }}
{{- $settings | toYaml | nindent 0 }}
{{- with .Values.serviceMonitor }}
serviceMonitor:
  enabled: {{ .enabled | default false }}
  interval: {{ .interval | default "30s" | quote }}
  scrapeTimeout: {{ .scrapeTimeout | default "20s" | quote }}
{{- end }}
{{- end -}}
