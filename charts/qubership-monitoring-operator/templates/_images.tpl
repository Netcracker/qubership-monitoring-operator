{{/* vim: set filetype=mustache: */}}

{{/************************************ Monitoring-operator ************************************/}}

{{/*
Find a monitoring-operator image in various places.
Image can be found from:
* .Values.monitoringOperator.image from values file
* or default value
The release workflow keeps the default tags of the operator, int-tests, and etcd-certs-to-secret images
equal to the Chart.yaml appVersion.
*/}}
{{- define "monitoring.operator.image" -}}
  {{- if .Values.monitoringOperator.image -}}
    {{- printf "%s" .Values.monitoringOperator.image -}}
  {{- else -}}
    {{- print "ghcr.io/netcracker/qubership-monitoring-operator:0.89.0" -}}
  {{- end -}}
{{- end -}}

{{/****************************************** Grafana ******************************************/}}

{{/*
Find a grafana-operator image in various places.
Image can be found from:
* .Values.grafana.operator.image from values file
* or default value
*/}}
{{- define "grafana.operator.image" -}}
  {{- if .Values.grafana.operator -}}
    {{- if .Values.grafana.operator.image -}}
      {{- printf "%s" .Values.grafana.operator.image -}}
    {{- else -}}
      {{- /* # renovate: datasource=docker depName=quay.io/grafana-operator/grafana-operator */ -}}
      {{- print "quay.io/grafana-operator/grafana-operator:v5.24.0" -}}
    {{- end -}}
  {{- end -}}
{{- end -}}

{{/*
Find a grafana image in various places.
Image can be found from:
* .Values.grafana.image from values file
* or default value
*/}}
{{- define "grafana.image" -}}
  {{- if .Values.grafana.image -}}
    {{- printf "%s" .Values.grafana.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=grafana/grafana */ -}}
    {{- print "docker.io/grafana/grafana:13.3.1" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a grafana-init-container image in various places.
Image can be found from:
* .Values.grafana.operator.initContainerImage from values file
* or default value
*/}}
{{- define "grafana.initContainer.image" -}}
  {{- if .Values.grafana.operator -}}
    {{- if .Values.grafana.operator.initContainerImage -}}
      {{- printf "%s" .Values.grafana.operator.initContainerImage -}}
    {{- else -}}
      {{- /* # renovate: datasource=github-releases depName=Netcracker/qubership-grafana-plugins-init versioning=semver */ -}}
      {{- print "ghcr.io/netcracker/qubership-grafana-plugins-init:0.22.0" -}}
    {{- end -}}
  {{- end -}}
{{- end -}}

{{/************************************* Prometheus stack **************************************/}}

{{/*
Find a prometheus-operator image in various places.
Image can be found from:
* .Values..prometheusOperator.image from values file
* or default value
*/}}
{{- define "prometheus.operator.image" -}}
  {{- if .Values.prometheus.operator.image -}}
    {{- printf "%s" .Values.prometheus.operator.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=github-releases depName=prometheus-operator/prometheus-operator versioning=semver-coerced */ -}}
    {{- print "quay.io/prometheus-operator/prometheus-operator:v0.95.1" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a prometheus-config-reloader image in various places.
Image can be found from:
* .Values.prometheus.configmapReloaderImage from values file
* or default value
*/}}
{{- define "prometheus.configReloader.image" -}}
  {{- if .Values.prometheus.configReloaderImage -}}
    {{- printf "%s" .Values.prometheus.configReloaderImage -}}
  {{- else -}}
    {{- /* # renovate: datasource=github-releases depName=prometheus-operator/prometheus-operator versioning=semver-coerced */ -}}
    {{- print "quay.io/prometheus-operator/prometheus-config-reloader:v0.95.1" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a alertmanager image in various places.
Image can be found from:
* .Values.alertManager.image from values file
* or default value
*/}}
{{- define "alertmanager.image" -}}
  {{- if .Values.alertManager.image -}}
    {{- printf "%s" .Values.alertManager.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=prom/alertmanager */ -}}
    {{- print "docker.io/prom/alertmanager:v0.34.2" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a prometheus image in various places.
Image can be found from:
* .Values.prometheus.image from values file
* or default value
*/}}
{{- define "prometheus.image" -}}
  {{- if .Values.prometheus.image -}}
    {{- printf "%s" .Values.prometheus.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=prom/prometheus */ -}}
    {{- print "docker.io/prom/prometheus:v3.15.1" -}}
  {{- end -}}
{{- end -}}

{{/*********************************** VictoriaMetrics stack ***********************************/}}

{{/*
Find a vmOperator image in various places.
Image can be found from:
* .Values.victoriametrics.vmOperator.image from values file
* or default value
*/}}
{{- define "vm.operator.image" -}}
  {{- if .Values.victoriametrics.vmOperator.image -}}
    {{- printf "%s" .Values.victoriametrics.vmOperator.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=github-releases depName=VictoriaMetrics/operator versioning=semver-coerced */ -}}
    {{- print "docker.io/victoriametrics/operator:v0.75.1" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a victoriametrics operator config-reload image in various places.
Image can be found from:
* .Values.victoriametrics.vmOperator.configReloaderImage from values file
* or default value
*/}}
{{- define "vm.operator.configReloader.image" -}}
  {{- if .Values.victoriametrics.vmOperator.configReloaderImage -}}
    {{- printf "%s" .Values.victoriametrics.vmOperator.configReloaderImage -}}
  {{- else -}}
    {{- /* # renovate: datasource=github-releases depName=VictoriaMetrics/operator versioning=semver-coerced */ -}}
    {{- print "docker.io/victoriametrics/operator:config-reloader-v0.75.1" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a vmagent image in various places.
Image can be found from:
* .Values.victoriametrics.vmAgent.image from values file
* or default value
*/}}
{{- define "vm.agent.image" -}}
  {{- if .Values.victoriametrics.vmAgent.image -}}
    {{- printf "%s" .Values.victoriametrics.vmAgent.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=victoriametrics/vmagent */ -}}
    {{- print "docker.io/victoriametrics/vmagent:v1.155.0" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a configmap-reload image in various places.
Image can be found from:
* .Values.victoriametrics.vmAgent.configReloadImage from values file
* or default value
*/}}
{{- define "vm.agent.configReloader.image" -}}
  {{- if .Values.victoriametrics.vmAgent.configReloadImage -}}
    {{- printf "%s" .Values.victoriametrics.vmAgent.configReloadImage -}}
  {{- else -}}
    {{- /* # renovate: datasource=github-releases depName=VictoriaMetrics/operator versioning=semver-coerced */ -}}
    {{- print "docker.io/victoriametrics/operator:config-reloader-v0.75.1" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a vmalert image in various places.
Image can be found from:
* .Values.victoriametrics.vmAlert.image from values file
* or default value
*/}}
{{- define "vm.alert.image" -}}
  {{- if .Values.victoriametrics.vmAlert.image -}}
    {{- printf "%s" .Values.victoriametrics.vmAlert.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=victoriametrics/vmalert */ -}}
    {{- print "docker.io/victoriametrics/vmalert:v1.155.0" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a configmap-reload image in various places.
Image can be found from:
* .Values.victoriametrics.vmAlert.configReloadImage from values file
* or default value
*/}}
{{- define "vm.alert.configReloader.image" -}}
  {{- if .Values.victoriametrics.vmAlert.configReloadImage -}}
    {{- printf "%s" .Values.victoriametrics.vmAlert.configReloadImage -}}
  {{- else -}}
    {{- /* # renovate: datasource=github-releases depName=VictoriaMetrics/operator versioning=semver-coerced */ -}}
    {{- print "docker.io/victoriametrics/operator:config-reloader-v0.75.1" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a vmalertmanager image in various places.
Image can be found from:
*.Values.victoriametrics.vmAlertmanager.image from values file
* or default value
*/}}
{{- define "vm.alertmanager.image" -}}
  {{- if .Values.victoriametrics.vmAlertManager.image -}}
    {{- printf "%s" .Values.victoriametrics.vmAlertManager.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=prom/alertmanager */ -}}
    {{- print "docker.io/prom/alertmanager:v0.34.2" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a configmap-reload image in various places.
Image can be found from:
* .Values.victoriametrics.vmAlertManager.configReloadImage from values file
* or default value
*/}}
{{- define "vm.alertmanager.configReloader.image" -}}
  {{- if .Values.victoriametrics.vmAlertManager.configReloadImage -}}
    {{- printf "%s" .Values.victoriametrics.vmAlertManager.configReloadImage -}}
  {{- else -}}
    {{- /* # renovate: datasource=github-releases depName=VictoriaMetrics/operator versioning=semver-coerced */ -}}
    {{- print "docker.io/victoriametrics/operator:config-reloader-v0.75.1" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a vmauth image in various places.
Image can be found from:
* .Values.victoriametrics.vmAuth.image from values file
* or default value
*/}}
{{- define "vm.auth.image" -}}
  {{- if .Values.victoriametrics.vmAuth.image -}}
    {{- printf "%s" .Values.victoriametrics.vmAuth.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=victoriametrics/vmauth */ -}}
    {{- print "docker.io/victoriametrics/vmauth:v1.155.0" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a vmselect image in various places.
Image can be found from:
* .Values.victoriametrics.vmCluster.vmSelectImage from values file
* or default value
*/}}
{{- define "vm.select.image" -}}
  {{- if .Values.victoriametrics.vmCluster.vmSelectImage -}}
    {{- printf "%s" .Values.victoriametrics.vmCluster.vmSelectImage -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=victoriametrics/vmselect */ -}}
    {{- print "docker.io/victoriametrics/vmselect:v1.155.0-cluster" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a vmstorage image in various places.
Image can be found from:
* .Values.victoriametrics.vmCluster.vmStorageImage from values file
* or default value
*/}}
{{- define "vm.storage.image" -}}
  {{- if .Values.victoriametrics.vmCluster.vmStorageImage -}}
    {{- printf "%s" .Values.victoriametrics.vmCluster.vmStorageImage -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=victoriametrics/vmstorage */ -}}
    {{- print "docker.io/victoriametrics/vmstorage:v1.155.0-cluster" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a vminsert image in various places.
Image can be found from:
* .Values.victoriametrics.vmCluster.vmInsertImage from values file
* or default value
*/}}
{{- define "vm.insert.image" -}}
  {{- if .Values.victoriametrics.vmCluster.vmInsertImage -}}
    {{- printf "%s" .Values.victoriametrics.vmCluster.vmInsertImage -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=victoriametrics/vminsert */ -}}
    {{- print "docker.io/victoriametrics/vminsert:v1.155.0-cluster" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a configmap-reload image in various places.
Image can be found from:
* .Values.victoriametrics.vmAuth.configReloadImage from values file
* or default value
*/}}
{{- define "vm.auth.configReloader.image" -}}
  {{- if .Values.victoriametrics.vmAuth.configReloadImage -}}
    {{- printf "%s" .Values.victoriametrics.vmAuth.configReloadImage -}}
  {{- else -}}
    {{- /* # renovate: datasource=github-releases depName=VictoriaMetrics/operator versioning=semver-coerced */ -}}
    {{- print "docker.io/victoriametrics/operator:config-reloader-v0.75.1" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a vmsingle image in various places.
Image can be found from:
* .Values.victoriametrics.vmSingle.image from values file
* or default value
*/}}
{{- define "vm.single.image" -}}
  {{- if .Values.victoriametrics.vmSingle.image -}}
    {{- printf "%s" .Values.victoriametrics.vmSingle.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=victoriametrics/victoria-metrics */ -}}
    {{- print "docker.io/victoriametrics/victoria-metrics:v1.155.0" -}}
  {{- end -}}
{{- end -}}

{{/***************************************** Exporters *****************************************/}}

{{/*
Find a kube-state-metrics image in various places.
Image can be found from:
* .Values.kubeStateMetrics.image from values file
* or default value
*/}}
{{- define "kubeStateMetrics.image" -}}
  {{- if .Values.kubeStateMetrics.image -}}
    {{- printf "%s" .Values.kubeStateMetrics.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=github-releases depName=kubernetes/kube-state-metrics */ -}}
    {{- print "registry.k8s.io/kube-state-metrics/kube-state-metrics:v2.20.0" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a node-exporter image in various places.
Image can be found from:
* .Values.nodeExporter.image from values file
* or default value
*/}}
{{- define "nodeExporter.image" -}}
  {{- if .Values.nodeExporter.image -}}
    {{- printf "%s" .Values.nodeExporter.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=prom/node-exporter */ -}}
    {{- print "docker.io/prom/node-exporter:v1.12.1" -}}
  {{- end -}}
{{- end -}}

{{/*
Find a pushgateway image in various places.
Image can be found from:
* .Values.pushgateway.image from values file
* or default value
*/}}
{{- define "pushgateway.image" -}}
  {{- if .Values.pushgateway.image -}}
    {{- printf "%s" .Values.pushgateway.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=docker depName=prom/pushgateway */ -}}
    {{- print "docker.io/prom/pushgateway:v1.11.5" -}}
  {{- end -}}
{{- end -}}

{{/********************************* Platform Monitoring Tests *********************************/}}

{{/*
Find a platform_monitoring_tests image in various places.
Image can be found from:
* .Values.platform_monitoring_tests.image from values file
* or default value
*/}}
{{- define "integrationTests.image" -}}
  {{- if .Values.integrationTests.image -}}
    {{- printf "%s" .Values.integrationTests.image -}}
  {{- else -}}
    {{- print "ghcr.io/netcracker/qubership-monitoring-int-tests:0.89.0" -}}
  {{- end -}}
{{- end -}}

{{/********************************* OAuth2-Proxy *********************************/}}

{{/*
Find a oauth2_proxy image in various places.
Image can be found from:
* .Values.oAuthProxy.image from values file
* or default value
*/}}
{{- define "oauth2proxy.image" -}}
  {{- if .Values.oAuthProxy.image -}}
    {{- printf "%s" .Values.oAuthProxy.image -}}
  {{- else -}}
    {{- /* # renovate: datasource=github-releases depName=oauth2-proxy/oauth2-proxy */ -}}
    {{- print "quay.io/oauth2-proxy/oauth2-proxy:7.15.5" -}}
  {{- end -}}
{{- end -}}

{{/********************************* Etcd Certificates Job *********************************/}}

{{/*
Find a etcd_certs_job image in various places.
Image can be found from:
* .Values.platform_monitoring_tests.image from values file
* or default value
*/}}
{{- define "etcdCertsJob.image" -}}
  {{- if .Values.etcdCertsJob.image -}}
    {{- printf "%s" .Values.etcdCertsJob.image -}}
  {{- else -}}
    {{- print "ghcr.io/netcracker/qubership-etcd-certs-to-secret:0.89.0" -}}
  {{- end -}}
{{- end -}}
