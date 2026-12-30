{{/* lookup cannot see accounts that Helm will create in the same release.
Render the account templates so their enablement and naming rules stay authoritative. */}}
{{- define "monitoring.validateLatencyAccount" -}}
{{- $nle := .Values.networkLatencyExporter -}}
{{- if and .Values.global.privilegedRights $nle.rbac.createClusterRoleBinding $nle.serviceAccount.create $nle.serviceAccount.name -}}
  {{- $accounts := list "default" -}}
  {{- range $file := list "operator/serviceaccount" "operator/grafana-cleanup-rbac" "operator/rbac-cleanup-rbac" "etcd-certs-to-secret-job/serviceaccount" -}}
    {{- with (include (printf "%s/%s.yaml" $.Template.BasePath $file) $ | fromYaml).metadata -}}
      {{- $accounts = append $accounts .name -}}
    {{- end -}}
  {{- end -}}
  {{- $files := dict "grafana" (list "mcp/serviceaccount") "victoriametrics" (list "mcp/serviceaccount" "pre-delete/serviceaccount") "cloudEventsExporter" (list "service-account") -}}
  {{- range $dep := .Chart.Dependencies -}}
    {{- $key := $dep.Name -}}
    {{- if not (has $key (list "networkLatencyExporter" "prometheus" "promxy" "commonDashboards")) -}}
      {{- $base := printf "%s/charts/%s/templates" (trimSuffix "/templates" $.Template.BasePath) $key -}}
      {{- /* Helm 3.6 lacks Subcharts. */ -}}
      {{- $ctx := index ($.Subcharts | default dict) $key | default (dict "Values" (index $.Values $key) "Chart" (dict "Name" $key "Version" $dep.Version) "Release" $.Release "Capabilities" $.Capabilities) -}}
      {{- range $file := index $files $key | default (list "serviceaccount") -}}
        {{- with (include (printf "%s/%s.yaml" $base $file) $ctx | fromYaml).metadata -}}
          {{- $accounts = append $accounts .name -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
  {{- if has $nle.serviceAccount.name $accounts -}}
    {{- fail (printf "Refusing to bind node access to reserved or shared ServiceAccount %s/%s" .Release.Namespace $nle.serviceAccount.name) -}}
  {{- end -}}
{{- end -}}
{{- end -}}
