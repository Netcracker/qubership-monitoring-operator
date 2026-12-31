/*
Copyright 2021.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controllers

import (
	"context"
	"os"
	"strings"
	"time"

	qubershiporgv1 "github.com/Netcracker/qubership-monitoring-operator/api/v1"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/alertmanager"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/grafana"
	grafanaoperator "github.com/Netcracker/qubership-monitoring-operator/controllers/grafana-operator"
	kubernetesmonitors "github.com/Netcracker/qubership-monitoring-operator/controllers/kubernetes-monitors"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/kubestatemetrics"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/networklatencyexporter"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/nodeexporter"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/prometheus"
	prometheusoperator "github.com/Netcracker/qubership-monitoring-operator/controllers/prometheus-operator"
	prometheusrules "github.com/Netcracker/qubership-monitoring-operator/controllers/prometheus-rules"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/pushgateway"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/utils"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/victoriametrics/vmagent"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/victoriametrics/vmalert"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/victoriametrics/vmalertmanager"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/victoriametrics/vmauth"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/victoriametrics/vmcluster"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/victoriametrics/vmoperator"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/victoriametrics/vmsingle"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/victoriametrics/vmuser"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// PlatformMonitoringReconciler reconciles a PlatformMonitoring object
type PlatformMonitoringReconciler struct {
	Log logr.Logger
	client.Client
	APIReader client.Reader
	Scheme    *runtime.Scheme
	// Cluster Config
	Config *rest.Config
	// Client to discovery cluster API
	DiscoveryClient discovery.DiscoveryInterface
	// startupKinds is the discovery snapshot for one addWatchBasedSources call.
	// It is nil outside that call, so hasKind queries discovery directly.
	startupKinds map[string]map[string]struct{}
}

const (
	prometheusDeprecationType    = "Deprecated"
	prometheusDeprecationStatus  = "True"
	prometheusDeprecationReason  = "PrometheusDeprecated"
	prometheusDeprecationMessage = "Managed Prometheus is deprecated and will be removed in the next release. " +
		"Migrate to VictoriaMetrics."
	componentPendingRequeueAfter = 10 * time.Second
	grafanaAdminSecretSuffix     = "-admin-credentials"
)

// +kubebuilder:rbac:groups=monitoring.netcracker.com,resources=platformmonitorings,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=monitoring.netcracker.com,resources=platformmonitorings/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=monitoring.netcracker.com,resources=platformmonitorings/finalizers,verbs=update

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
// TODO(user): Modify the Reconcile function to compare the state specified by
// the PlatformMonitoring object against the actual cluster state, and then
// perform operations to make the cluster state reflect the state specified by
// the user.
//
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.7.0/pkg/reconcile
func (r *PlatformMonitoringReconciler) Reconcile(context context.Context, request ctrl.Request) (ctrl.Result, error) {
	// Cluster-scoped events can reference another installation. The direct API
	// reader bypasses the manager cache's namespace filter, including for cleanup.
	if ns := os.Getenv("WATCH_NAMESPACE"); ns != "" && request.Namespace != ns {
		return ctrl.Result{}, nil
	}

	customResourceInstance := &qubershiporgv1.PlatformMonitoring{}
	// Read the current status before comparing it with child readiness. A second
	// watch event may arrive before the cache observes our preceding status write.
	var reader client.Reader = r.Client
	if r.APIReader != nil {
		reader = r.APIReader
	}
	exporter := networklatencyexporter.Reconciler{APIReader: reader, ComponentReconciler: &utils.ComponentReconciler{Client: r.Client, Scheme: r.Scheme, Dc: r.DiscoveryClient, Log: r.Log}}
	err := reader.Get(context, request.NamespacedName, customResourceInstance)
	if errors.IsNotFound(err) {
		return ctrl.Result{}, exporter.RevokeStaleGrant(context, request.NamespacedName, nil)
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	// Check the previous grant before any paused or failed component can short-circuit cleanup.
	grantErr := exporter.RevokeStaleGrant(context, request.NamespacedName, customResourceInstance)
	if !customResourceInstance.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, grantErr
	}
	managedPrometheusEnabled := managedPrometheusExplicitlyEnabled(customResourceInstance)
	customResourceInstance.FillEmptyWithDefaults()
	successResult, intervalErr := successfulReconcileResult()

	r.Log.Info("Reconciliation started")
	_, cycleCondition := r.getCondition(customResourceInstance, "ReconcileCycleStatus")
	publishProgress := cycleCondition == nil ||
		customResourceInstance.Generation != customResourceInstance.Status.ObservedGeneration ||
		intervalErr != nil
	if publishProgress {
		r.syncPrometheusDeprecationCondition(customResourceInstance, managedPrometheusEnabled)
		if err = r.updateStatus(customResourceInstance, "In progress", "False", "ReconcileCycleStatus", "Monitoring service reconcile cycle in progress"); err != nil {
			r.Log.Error(err, "Error while update status")
		}
	}
	statusBeforeReconcile := customResourceInstance.Status.DeepCopy()
	if !publishProgress {
		r.syncPrometheusDeprecationCondition(customResourceInstance, managedPrometheusEnabled)
	}

	// Prometheus Operator should create first because it should create CRDs:
	// * Prometheus
	// * ServiceMonitor
	// * PodMonitor
	// * Alertmanager
	// * PrometheusRule
	poReconciler := prometheusoperator.NewPrometheusOperatorReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = poReconciler.Run(customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of prometheus-operator failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcilePrometheusOperatorStatus", "Prometheus operator reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcilePrometheusOperatorStatus")
	}

	kubernetesMonitorsReconciler := kubernetesmonitors.NewKubernetesMonitorsReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = kubernetesMonitorsReconciler.Run(customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of kubernetes-monitors failed")
	}

	// Reconcile Victoriametrics Operator custom resources
	vmoReconciler := vmoperator.NewVmOperatorReconciler(r.Client, r.Scheme, r.Config, r.DiscoveryClient)
	err = vmoReconciler.Run(customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of vm-operator failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileVictoriametricsOperatorStatus", "Victoriametrics operator reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileVictoriametricsOperatorStatus")
	}

	// Reconcile vmSingle Operator custom resources
	vmSingleReconciler := vmsingle.NewVmSingleReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = vmSingleReconciler.Run(context, customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of vmsingle failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileVictoriametricsSingleStatus", "Victoriametrics Single reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileVictoriametricsSingleStatus")
	}

	// Reconcile VmCluster Operator custom resources
	vmclusterReconciler := vmcluster.NewVmClusterReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = vmclusterReconciler.Run(context, customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of vmcluster failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileVictoriametricsClusterStatus", "Victoriametrics Cluster reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileVictoriametricsClusterStatus")
	}

	// Reconcile vmUser Operator custom resources
	vmUserReconciler := vmuser.NewVmUserReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = vmUserReconciler.Run(context, customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of vmuser failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileVictoriametricsUserStatus", "Victoriametrics User reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileVictoriametricsUserStatus")
	}

	// Reconcile VmAgent Operator custom resources
	vmagentReconciler := vmagent.NewVmAgentReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = vmagentReconciler.Run(context, customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of vmagent failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileVictoriametricsAgentStatus", "Victoriametrics Agent reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileVictoriametricsAgentStatus")
	}

	// Reconcile vmAuth Operator custom resources
	vmAuthReconciler := vmauth.NewVmAuthReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = vmAuthReconciler.Run(context, customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of vmauth failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileVictoriametricsAuthStatus", "Victoriametrics Auth reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileVictoriametricsAuthStatus")
	}

	//Reconcile Prometheus Operator custom resources
	pReconciler := prometheus.NewPrometheusReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = pReconciler.Run(customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of prometheus custom resources failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcilePrometheusStatus", "Prometheus reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcilePrometheusStatus")
	}

	// Reconcile vmAlertManager custom resources
	vmAlertManagerReconciler := vmalertmanager.NewVmAlertManagerReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = vmAlertManagerReconciler.Run(context, customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of vmalertmanager failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileVictoriametricsAlertManagerStatus", "Victoriametrics Alert Manager reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileVictoriametricsAlertManagerStatus")
	}

	aReconciler := alertmanager.NewAlertManagerReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = aReconciler.Run(customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of alertmanager custom resources failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileAlertManagerStatus", "AlertManager reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileAlertManagerStatus")
	}

	// Reconcile vmAlert custom resources
	vmAlertReconciler := vmalert.NewVmAlertReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = vmAlertReconciler.Run(context, customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of vmalert failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileVictoriametricsAlertStatus", "Victoriametrics Alert reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileVictoriametricsAlertStatus")
	}

	//// Reconcile Exporters
	ksmReconciler := kubestatemetrics.NewKubeStateMetricsReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = ksmReconciler.Run(customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of kube-state-metrics failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileKubeStateMetricsStatus", "KubeStateMetrics reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileKubeStateMetricsStatus")
	}

	neReconciler := nodeexporter.NewNodeExporterReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = neReconciler.Run(customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of node-exporter failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileNodeExporterStatus", "NodeExporter reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileNodeExporterStatus")
	}

	// Only revisit an absent spec to clean up a previously managed exporter.
	exporterPending := false
	_, previousExporter := r.getCondition(customResourceInstance, networklatencyexporter.Reason)
	if customResourceInstance.Spec.NetworkLatencyExporter != nil || previousExporter != nil || len(customResourceInstance.Status.NetworkLatencyExporterUIDs) > 0 || grantErr != nil {
		reconcileErr := grantErr
		var state string
		// Persist the cleanup marker before creating children. Status.Update replaces
		// the object with the API response, so keep the effective defaults on our copy.
		if cfg := customResourceInstance.Spec.NetworkLatencyExporter; reconcileErr == nil && cfg != nil && cfg.Install && !cfg.Paused && previousExporter == nil {
			progress := customResourceInstance.DeepCopy()
			reconcileErr = r.updateStatus(progress, "Progressing", "False", networklatencyexporter.Reason, "Network Latency Exporter: Progressing")
			if reconcileErr == nil {
				customResourceInstance.ResourceVersion = progress.ResourceVersion
				customResourceInstance.Status = progress.Status
			}
		}
		if reconcileErr == nil {
			state, reconcileErr = exporter.Run(context, customResourceInstance)
		}
		switch {
		case reconcileErr != nil:
			r.Log.Error(reconcileErr, "Reconciliation of network-latency-exporter failed")
			r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", networklatencyexporter.Reason, reconcileErr.Error())
		case customResourceInstance.Spec.NetworkLatencyExporter == nil:
			r.removeStatus(customResourceInstance, networklatencyexporter.Reason)
		default:
			exporterPending = state == "Progressing"
			status := "False"
			if state == "Ready" {
				status = "True"
			}
			r.prepareStatusForUpdate(customResourceInstance, state, status, networklatencyexporter.Reason, "Network Latency Exporter: "+state)
		}
	}

	//// Grafana Operator should create first because it should create CRDs:
	//// * Grafana
	//// * GrafanaDatasource
	//// * GrafanaDashboard
	goReconciler := grafanaoperator.NewGrafanaOperatorReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = goReconciler.Run(customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of grafana-operator failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileGrafanaOperatorStatus", "Grafana operator reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileGrafanaOperatorStatus")
	}

	gReconciler := grafana.NewGrafanaReconciler(r.Client, r.Scheme, r.DiscoveryClient, r.Config)
	err = gReconciler.Run(customResourceInstance)
	grafanaPendingErr := err
	grafanaPending := isGrafanaPending(err)
	if grafanaPending {
		r.removeStatus(customResourceInstance, "ReconcileGrafanaStatus")
	} else if err != nil {
		r.Log.Error(err, "Reconciliation of grafana custom resources failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileGrafanaStatus", "Grafana reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcileGrafanaStatus")
	}

	prReconciler := prometheusrules.NewPrometheusRulesReconciler(r.Client, r.Scheme)
	err = prReconciler.Run(customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of prometheus rules custom resources failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcilePrometheusRulesStatus", "Prometheus Rules reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcilePrometheusRulesStatus")
	}

	pgReconciler := pushgateway.NewPushgatewayReconciler(r.Client, r.Scheme, r.DiscoveryClient)
	err = pgReconciler.Run(customResourceInstance)
	if err != nil {
		r.Log.Error(err, "Reconciliation of pushgateway failed")
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcilePushgatewayStatus", "Pushgateway reconcile cycle failed")
	} else {
		r.removeStatus(customResourceInstance, "ReconcilePushgatewayStatus")
	}

	if intervalErr != nil {
		return reconcile.Result{}, intervalErr
	}

	failedStatus := hasFailedComponentCondition(customResourceInstance.Status.Conditions)

	if failedStatus {
		r.prepareStatusForUpdate(customResourceInstance, "Failed", "False", "ReconcileCycleStatus", "Monitoring service reconcile cycle failed")
		customResourceInstance.Status.ObservedGeneration = customResourceInstance.Generation

		if !apiequality.Semantic.DeepEqual(statusBeforeReconcile, &customResourceInstance.Status) {
			if err = r.Client.Status().Update(context, customResourceInstance); err != nil {
				r.Log.Error(err, "Update status failed.")
			}
		}

		r.Log.Info("Reconciliation failed. Run reconciliation again.")
		return reconcile.Result{Requeue: true}, nil
	}

	if grafanaPending || exporterPending {
		r.prepareStatusForUpdate(customResourceInstance, "In progress", "False",
			"ReconcileCycleStatus", "Monitoring service reconcile cycle in progress")
		customResourceInstance.Status.ObservedGeneration = customResourceInstance.Generation
		if grafanaPending {
			r.Log.Info("Grafana reconciliation is pending; requeue", "error", grafanaPendingErr)
		}
		if !apiequality.Semantic.DeepEqual(statusBeforeReconcile, &customResourceInstance.Status) {
			if err = r.Client.Status().Update(context, customResourceInstance); err != nil {
				r.Log.Error(err, "Update status failed")
			}
		}
		return reconcile.Result{RequeueAfter: componentPendingRequeueAfter}, nil
	}

	r.prepareStatusForUpdate(customResourceInstance, "Successful", "True", "ReconcileCycleStatus", "Monitoring service reconcile cycle succeeded")
	customResourceInstance.Status.ObservedGeneration = customResourceInstance.Generation
	if successResult.RequeueAfter == 0 {
		r.Log.Info("Reconciliation finished successful; waiting for watch events (no periodic requeue)")
	} else {
		r.Log.Info("Reconciliation finished successful, next reconciliation after " + utils.GetEnvWithDefaultValue("RECONCILIATION_INTERVAL") + " seconds")
	}

	if !apiequality.Semantic.DeepEqual(statusBeforeReconcile, &customResourceInstance.Status) {
		if err = r.Client.Status().Update(context, customResourceInstance); err != nil {
			r.Log.Error(err, "Update status failed")
			return reconcile.Result{}, err
		}
	}

	return successResult, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *PlatformMonitoringReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	b := ctrl.NewControllerManagedBy(mgr).
		For(&qubershiporgv1.PlatformMonitoring{}, builder.WithPredicates(platformMonitoringPredicate())).
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(r.requestsForPlatformMonitorings),
			builder.WithPredicates(predicate.NewPredicateFuncs(isGrafanaExtraVarsConfigMap))).
		// The admin credentials Secret is created by Helm without an owner reference, so Owns does
		// not see it. Watching it lets a password change reach the Grafana database without
		// waiting for the periodic repair, which can be disabled.
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.requestsForGrafanaSecret),
			builder.WithPredicates(predicate.NewPredicateFuncs(isGrafanaSecretCandidate)))
	// A parent deleted while the manager was offline produces no initial CR event.
	// Use the normal queue so failed revocations retry even with child watches off.
	if os.Getenv("NETWORK_LATENCY_EXPORTER_BINDING") != "" {
		b = b.WatchesRawSource(source.Func(enqueueExporterParent))
		// Revocation must also run when an owned account disappears after startup.
		// The general watch set already covers accounts when enabled.
		if !watchBasedReconcileEnabled() {
			b = b.Owns(&corev1.ServiceAccount{})
		}
	}
	if watchBasedReconcileEnabled() {
		var err error
		if b, err = r.addWatchBasedSources(b); err != nil {
			return err
		}
	}
	return b.Complete(r)
}

func enqueueExporterParent(_ context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
	if ns := os.Getenv("WATCH_NAMESPACE"); ns != "" {
		queue.Add(reconcile.Request{NamespacedName: client.ObjectKey{Namespace: ns, Name: "platformmonitoring"}})
	}
	return nil
}

func isGrafanaExtraVarsConfigMap(object client.Object) bool {
	return object.GetName() == "grafana-extra-vars"
}

func isGrafanaExtraVarsSecret(object client.Object) bool {
	return object.GetName() == "grafana-extra-vars-secret"
}

// isGrafanaSecretCandidate keeps the extra-vars Secret and every Secret named like a Grafana admin
// credentials Secret; requestsForGrafanaSecret then matches the exact name per PlatformMonitoring.
func isGrafanaSecretCandidate(object client.Object) bool {
	return isGrafanaExtraVarsSecret(object) || strings.HasSuffix(object.GetName(), grafanaAdminSecretSuffix)
}

// requestsForGrafanaSecret enqueues the PlatformMonitoring resources that use the Secret as their
// Grafana extra-vars Secret or as their Grafana admin credentials Secret.
func (r *PlatformMonitoringReconciler) requestsForGrafanaSecret(
	ctx context.Context,
	object client.Object,
) []reconcile.Request {
	return r.requestsForGrafanaNamespace(ctx, object, func(platformMonitoring *qubershiporgv1.PlatformMonitoring) bool {
		return isGrafanaExtraVarsSecret(object) || object.GetName() == grafana.AdminSecretName(platformMonitoring)
	})
}

func (r *PlatformMonitoringReconciler) requestsForPlatformMonitorings(
	ctx context.Context,
	object client.Object,
) []reconcile.Request {
	return r.requestsForGrafanaNamespace(ctx, object, nil)
}

// requestsForGrafanaNamespace enqueues the PlatformMonitoring resources whose Grafana runs in the
// namespace of object and, when matches is set, for which matches returns true.
func (r *PlatformMonitoringReconciler) requestsForGrafanaNamespace(
	ctx context.Context,
	object client.Object,
	matches func(*qubershiporgv1.PlatformMonitoring) bool,
) []reconcile.Request {
	platformMonitorings := &qubershiporgv1.PlatformMonitoringList{}
	if err := r.List(ctx, platformMonitorings); err != nil {
		r.Log.Error(err, "Cannot list PlatformMonitoring resources for Grafana extra-vars update")
		return nil
	}

	requests := make([]reconcile.Request, 0, len(platformMonitorings.Items))
	for i := range platformMonitorings.Items {
		platformMonitoring := &platformMonitorings.Items[i]
		grafanaNamespace := platformMonitoring.GetNamespace()
		if platformMonitoring.Spec.Grafana != nil && platformMonitoring.Spec.Grafana.Namespace != "" {
			grafanaNamespace = platformMonitoring.Spec.Grafana.Namespace
		}
		if grafanaNamespace == object.GetNamespace() && (matches == nil || matches(platformMonitoring)) {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(platformMonitoring)})
		}
	}
	return requests
}

func hasFailedComponentCondition(conditions []qubershiporgv1.PlatformMonitoringCondition) bool {
	for i := range conditions {
		if conditions[i].Type == "Failed" && conditions[i].Reason != "ReconcileCycleStatus" {
			return true
		}
	}
	return false
}

// isGrafanaPending reports whether the Grafana reconcile waits for Grafana to become ready.
func isGrafanaPending(err error) bool {
	return grafana.IsPending(err)
}

// getCondition retrieves condition of custom resource instance by given reason.
// Returns found condition and it's index in the list of conditions.
func (r *PlatformMonitoringReconciler) getCondition(customResourceInstance *qubershiporgv1.PlatformMonitoring, newConditionReason string) (int, *qubershiporgv1.PlatformMonitoringCondition) {

	if len(newConditionReason) == 0 || len(customResourceInstance.Status.Conditions) == 0 {
		return -1, nil
	}
	for i := range customResourceInstance.Status.Conditions {
		if customResourceInstance.Status.Conditions[i].Reason == newConditionReason {
			return i, &customResourceInstance.Status.Conditions[i]
		}
	}
	return -1, nil
}

// removeStatus removes condition of custom resource instance by given reason.
func (r *PlatformMonitoringReconciler) removeStatus(customResourceInstance *qubershiporgv1.PlatformMonitoring, reason string) bool {
	idx, condition := r.getCondition(customResourceInstance, reason)
	if condition != nil {
		customResourceInstance.Status.Conditions[idx] = customResourceInstance.Status.Conditions[len(customResourceInstance.Status.Conditions)-1]
		customResourceInstance.Status.Conditions = customResourceInstance.Status.Conditions[:len(customResourceInstance.Status.Conditions)-1]
		return true
	}
	return false
}

func managedPrometheusExplicitlyEnabled(customResourceInstance *qubershiporgv1.PlatformMonitoring) bool {
	return customResourceInstance.Spec.Prometheus != nil &&
		customResourceInstance.Spec.Prometheus.Install != nil &&
		*customResourceInstance.Spec.Prometheus.Install
}

func (r *PlatformMonitoringReconciler) syncPrometheusDeprecationCondition(
	customResourceInstance *qubershiporgv1.PlatformMonitoring,
	enabled bool,
) bool {
	if !enabled {
		return r.removeStatus(customResourceInstance, prometheusDeprecationReason)
	}

	idx, existingCondition := r.getCondition(customResourceInstance, prometheusDeprecationReason)
	if existingCondition != nil &&
		existingCondition.Type == prometheusDeprecationType &&
		existingCondition.Status == prometheusDeprecationStatus &&
		existingCondition.Message == prometheusDeprecationMessage {
		return false
	}

	condition := qubershiporgv1.PlatformMonitoringCondition{
		Type:               prometheusDeprecationType,
		Status:             prometheusDeprecationStatus,
		Reason:             prometheusDeprecationReason,
		Message:            prometheusDeprecationMessage,
		LastTransitionTime: metav1.Now().String(),
	}
	if existingCondition == nil {
		customResourceInstance.Status.Conditions = append(customResourceInstance.Status.Conditions, condition)
	} else {
		customResourceInstance.Status.Conditions[idx] = condition
	}
	return true
}

// updateStatus updates condition of custom resource instance
func (r *PlatformMonitoringReconciler) updateStatus(customResourceInstance *qubershiporgv1.PlatformMonitoring, statusType string, status string, reason string, message string) error {
	if r.prepareStatusForUpdate(customResourceInstance, statusType, status, reason, message) {
		// Update status if not equal to the last one
		if err := r.Client.Status().Update(context.TODO(), customResourceInstance); err != nil {
			r.Log.Error(err, "Update status failed")
			return err
		}
	}
	return nil
}

// prepareStatusForUpdate checks if old condition with same reason exist and change it on the new condition
func (r *PlatformMonitoringReconciler) prepareStatusForUpdate(customResourceInstance *qubershiporgv1.PlatformMonitoring, statusType string, status string, reason string, message string) bool {
	idx, oldCondition := r.getCondition(customResourceInstance, reason)

	if oldCondition == nil {
		newCondition := qubershiporgv1.PlatformMonitoringCondition{
			Type:               statusType,
			Status:             status,
			Reason:             reason,
			Message:            message,
			LastTransitionTime: metav1.Now().String(),
		}
		customResourceInstance.Status.Conditions = append(customResourceInstance.Status.Conditions, newCondition)
		return true
	}

	transitionTime := oldCondition.LastTransitionTime
	if oldCondition.Type != statusType || oldCondition.Status != status || transitionTime == "" {
		transitionTime = metav1.Now().String()
	}
	newCondition := qubershiporgv1.PlatformMonitoringCondition{
		Type:               statusType,
		Status:             status,
		Reason:             reason,
		Message:            message,
		LastTransitionTime: transitionTime,
	}
	isEqual := newCondition.Type == oldCondition.Type &&
		newCondition.Status == oldCondition.Status &&
		newCondition.Reason == oldCondition.Reason &&
		newCondition.Message == oldCondition.Message &&
		newCondition.LastTransitionTime == oldCondition.LastTransitionTime

	if !isEqual {
		//replace old status
		customResourceInstance.Status.Conditions[idx] = newCondition
	}
	return !isEqual
}
