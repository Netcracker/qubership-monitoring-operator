package networklatencyexporter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	mon "github.com/Netcracker/qubership-monitoring-operator/api/v1"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/utils"
	prom "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const Reason = "ReconcileNetworkLatencyExporterStatus"

type Reconciler struct {
	*utils.ComponentReconciler
	APIReader client.Reader
}

// Run reconciles the exporter and the subject of its optional Helm binding.
func (r Reconciler) Run(ctx context.Context, cr *mon.PlatformMonitoring) (string, error) {
	c := cr.Spec.NetworkLatencyExporter
	if c != nil && c.Paused {
		return "Paused", nil
	}
	served, discoveryErr := utils.ResourceExists(r.Dc, prom.SchemeGroupVersion.String(), "ServiceMonitor")
	if c == nil || !c.Install {
		if err := r.syncNodeAccess(ctx, cr, ""); err != nil {
			return "", err
		}
		// A delayed informer must not hide a recently created child on the final cleanup pass.
		if err := r.prune(ctx, cr, served, "", "", ""); err != nil {
			return "", err
		}
		return "Disabled", discoveryErr
	}
	sa := c.ServiceAccountName
	if sa == "" {
		sa = c.Name
		if !ptr.Deref(c.CreateServiceAccount, true) {
			sa = "default"
		}
	}
	if ptr.Deref(c.CreateServiceAccount, true) && reservedAccount(cr.Namespace, sa) {
		return "", errors.Join(fmt.Errorf("ServiceAccount %q is reserved for another component", sa), r.syncNodeAccess(ctx, cr, ""))
	}
	openShift, err := r.IsOpenShift()
	if err != nil {
		return "", err
	}
	ds, err := daemonSet(cr, sa, openShift)
	if err != nil {
		return "", err
	}
	monitorName := ""
	if c.ServiceMonitor != nil && c.ServiceMonitor.Enabled {
		if discoveryErr != nil {
			return "", discoveryErr
		}
		if !served {
			return "", fmt.Errorf("ServiceMonitor API is not served")
		}
		monitorName = c.Name
	}

	if ptr.Deref(c.CreateServiceAccount, true) {
		if _, err := ensure(ctx, r, cr, &core.ServiceAccount{ObjectMeta: metadata(cr, sa)}, utils.SyncLabels[*core.ServiceAccount]); err != nil {
			return "", errors.Join(err, r.syncNodeAccess(ctx, cr, ""))
		}
		if err := r.syncNodeAccess(ctx, cr, sa); err != nil {
			return "", err
		}
	} else {
		if err := r.syncNodeAccess(ctx, cr, ""); err != nil {
			return "", err
		}
		// Editing PlatformMonitoring must not grant access to arbitrary namespace identities.
		grant := cr.Namespace + "/" + cr.Name + "/" + sa + "@" + c.Image
		if os.Getenv("NETWORK_LATENCY_EXPORTER_EXTERNAL_ACCOUNT") != grant {
			return "", fmt.Errorf("external ServiceAccount %q is not approved for this exporter image", sa)
		}
		account := &core.ServiceAccount{}
		if err := r.Client.Get(ctx, client.ObjectKey{Namespace: cr.Namespace, Name: sa}, account); err != nil {
			return "", fmt.Errorf("external ServiceAccount %q: %w", sa, err)
		}
		if owned(cr, account) || !account.DeletionTimestamp.IsZero() {
			return "", fmt.Errorf("choose an existing external ServiceAccount instead of managed or terminating account %q", sa)
		}
	}
	// Validate and reconcile the monitor before starting a replacement workload.
	if monitorName != "" {
		if _, err := ensure(ctx, r, cr, monitor(cr), syncMonitor); err != nil {
			return "", err
		}
	}
	if _, err := ensure(ctx, r, cr, service(cr), syncService); err != nil {
		return "", err
	}
	ds, err = ensure(ctx, r, cr, ds, syncDaemonSet)
	if err != nil {
		return "", err
	}
	if err := r.prune(ctx, cr, served, c.Name, sa, monitorName); err != nil {
		return "", err
	}
	if discoveryErr != nil {
		return "", discoveryErr
	}
	if noTargets(ds) {
		return "NoTargets", nil
	}
	if !ready(ds) {
		return "Progressing", nil
	}
	return "Ready", nil
}

func noTargets(ds *apps.DaemonSet) bool {
	s := ds.Status
	return s.ObservedGeneration >= ds.Generation && s.DesiredNumberScheduled == 0 && s.CurrentNumberScheduled == 0 && s.NumberMisscheduled == 0
}

func ready(ds *apps.DaemonSet) bool {
	s := ds.Status
	return s.ObservedGeneration >= ds.Generation && s.DesiredNumberScheduled > 0 &&
		s.UpdatedNumberScheduled == s.DesiredNumberScheduled && s.NumberAvailable == s.DesiredNumberScheduled &&
		s.NumberReady == s.DesiredNumberScheduled && s.NumberMisscheduled == 0
}

// ReadinessChanged is intentionally limited to exporter DaemonSets.
func ReadinessChanged(old, current client.Object) bool {
	a, ok := old.(*apps.DaemonSet)
	b, isDS := current.(*apps.DaemonSet)
	return ok && isDS && b.Labels[ownerLabel] != "" && (ready(a) != ready(b) || noTargets(a) != noTargets(b))
}

// Additional labels can select this monitor for an external Prometheus installation.
func syncMonitor(existing, desired *prom.ServiceMonitor) bool {
	for k, v := range existing.Labels {
		if _, managed := desired.Labels[k]; !managed {
			desired.Labels[k] = v
		}
	}
	return utils.SyncServiceMonitor(existing, desired)
}

func syncService(existing, desired *core.Service) bool {
	return utils.AnyChanged(utils.SyncService(existing, desired),
		utils.SetIfChanged(&existing.Spec.Type, desired.Spec.Type),
		utils.SetIfChanged(&existing.Spec.ExternalIPs, desired.Spec.ExternalIPs),
		utils.SetIfChanged(&existing.Spec.ExternalName, desired.Spec.ExternalName))
}

func syncDaemonSet(existing, desired *apps.DaemonSet) bool {
	pod, want := &existing.Spec.Template, &desired.Spec.Template
	// Only remove annotations formerly mirrored from the pod template.
	annotations := existing.Annotations
	if annotations == nil {
		annotations = map[string]string{}
	}
	changed := false
	for k := range pod.Annotations {
		if _, keep := desired.Annotations[k]; !keep {
			if _, found := annotations[k]; found {
				delete(annotations, k)
				changed = true
			}
		}
	}
	for k, v := range desired.Annotations {
		if old, found := annotations[k]; !found || old != v {
			annotations[k] = v
			changed = true
		}
	}
	existing.Annotations = annotations
	// Older API servers mirror the account into the deprecated alias.
	if pod.Spec.DeprecatedServiceAccount != "" && pod.Spec.DeprecatedServiceAccount != want.Spec.ServiceAccountName {
		pod.Spec.DeprecatedServiceAccount = want.Spec.ServiceAccountName
		changed = true
	}
	return utils.AnyChanged(changed,
		utils.SetLabelsIfChanged(existing, desired.Labels),
		utils.SetLabelsIfChanged(pod, want.Labels),
		utils.SetAnnotationsIfChanged(pod, want.Annotations),
		utils.SetIfChanged(&existing.Spec.UpdateStrategy, desired.Spec.UpdateStrategy),
		utils.SyncPodSpec(&pod.Spec, &want.Spec),
		utils.SetIfChanged(&pod.Spec.AutomountServiceAccountToken, want.Spec.AutomountServiceAccountToken),
		utils.SetIfChanged(&pod.Spec.HostNetwork, want.Spec.HostNetwork),
		utils.SetIfChanged(&pod.Spec.HostPID, want.Spec.HostPID),
		utils.SetIfChanged(&pod.Spec.HostIPC, want.Spec.HostIPC),
		utils.SetIfChanged(&pod.Spec.ShareProcessNamespace, want.Spec.ShareProcessNamespace),
		utils.SetIfChanged(&pod.Spec.InitContainers, want.Spec.InitContainers),
		utils.SetIfChanged(&pod.Spec.Tolerations, want.Spec.Tolerations),
		utils.SetIfChanged(&pod.Spec.NodeSelector, want.Spec.NodeSelector),
	)
}

// Sibling reconcilers use these names even after a pause or a later install.
// Their shared PlatformMonitoring owner cannot establish exclusive access.
func reservedAccount(namespace, name string) bool {
	component, ok := strings.CutPrefix(name, namespace+"-")
	if !ok {
		return name == "default"
	}
	switch component {
	case utils.PrometheusOperatorComponentName, utils.PrometheusComponentName, utils.AlertManagerComponentName,
		utils.NodeExporterComponentName, utils.KubestatemetricsComponentName, utils.GrafanaOperatorComponentName,
		utils.VmOperatorComponentName, utils.VmSingleComponentName, utils.VmClusterComponentName,
		utils.VmAgentComponentName, utils.VmAlertComponentName, utils.VmAlertManagerComponentName, utils.VmAuthComponentName:
		return true
	}
	return false
}

// Only the exporter create request sets this field manager. Sibling CR metadata
// can copy labels and annotations, but cannot select the API request's manager.
func accountManager(cr *mon.PlatformMonitoring) string {
	return "network-latency-exporter-" + string(cr.UID)
}

func createdAccount(cr *mon.PlatformMonitoring, account *core.ServiceAccount) bool {
	if reservedAccount(cr.Namespace, account.Name) {
		return false
	}
	for _, entry := range account.ManagedFields {
		if entry.Manager == accountManager(cr) && entry.Operation == metav1.ManagedFieldsOperationUpdate {
			return true
		}
	}
	return false
}

// The owner reference alone cannot distinguish other components of the same PlatformMonitoring.
// Retain a second marker so an accidental label edit can be repaired.
func owned(cr *mon.PlatformMonitoring, obj client.Object) bool {
	if account, ok := obj.(*core.ServiceAccount); ok && !createdAccount(cr, account) {
		return false
	}
	return metav1.IsControlledBy(obj, cr) && (obj.GetLabels()[ownerLabel] == string(cr.UID) || obj.GetAnnotations()[ownerLabel] == string(cr.UID))
}

func mark(cr *mon.PlatformMonitoring, obj client.Object) bool {
	a := obj.GetAnnotations()
	if a == nil {
		a = map[string]string{}
	}
	if a[ownerLabel] == string(cr.UID) {
		return false
	}
	a[ownerLabel] = string(cr.UID)
	obj.SetAnnotations(a)
	return true
}

func ensure[T client.Object](ctx context.Context, r Reconciler, cr *mon.PlatformMonitoring, want T, sync func(T, T) bool) (T, error) {
	mark(cr, want)
	live := want.DeepCopyObject().(T)
	key := client.ObjectKeyFromObject(want)
	var reader client.Reader = r.Client
	_, account := client.Object(want).(*core.ServiceAccount)
	if account && r.APIReader != nil {
		reader = r.APIReader
	}
	err := reader.Get(ctx, key, live)
	if apierrors.IsNotFound(err) {
		if err := controllerutil.SetControllerReference(cr, want, r.Scheme); err != nil {
			return live, err
		}
		if account {
			return want, r.Client.Create(ctx, want, client.FieldOwner(accountManager(cr)))
		}
		return want, r.Client.Create(ctx, want)
	}
	if err != nil {
		return live, err
	}
	if !live.GetDeletionTimestamp().IsZero() {
		return live, fmt.Errorf("%T %s is terminating", live, key)
	}
	if !owned(cr, live) {
		return live, fmt.Errorf("refusing to take over %T %s", live, key)
	}
	changed := utils.AnyChanged(sync(live, want), mark(cr, live))
	if changed {
		return live, r.Client.Update(ctx, live)
	}
	return live, nil
}

// Prune old names and optional children only after all desired resources are in place.
func (r Reconciler) prune(ctx context.Context, cr *mon.PlatformMonitoring, served bool, name, sa, sm string) error {
	type target struct {
		list client.ObjectList
		keep string
	}
	lists := []target{
		{&apps.DaemonSetList{}, name}, {&core.ServiceList{}, name}, {&core.ServiceAccountList{}, sa},
	}
	if served {
		lists = append(lists, target{&prom.ServiceMonitorList{}, sm})
	}
	var reader client.Reader = r.Client
	if name == "" && r.APIReader != nil {
		reader = r.APIReader
	}
	for _, entry := range lists {
		if err := reader.List(ctx, entry.list, client.InNamespace(cr.Namespace)); err != nil {
			return err
		}
		if err := meta.EachListItem(entry.list, func(item runtime.Object) error {
			obj := item.(client.Object)
			if obj.GetName() == entry.keep || !owned(cr, obj) {
				return nil
			}
			return client.IgnoreNotFound(r.Client.Delete(ctx, obj, client.Preconditions{UID: ptr.To(obj.GetUID()), ResourceVersion: ptr.To(obj.GetResourceVersion())}))
		}); err != nil {
			return err
		}
	}
	return nil
}
