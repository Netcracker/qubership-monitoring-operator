package networklatencyexporter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"

	mon "github.com/Netcracker/qubership-monitoring-operator/api/v1"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/utils"
	prom "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const externalAccountEnv = "NETWORK_LATENCY_EXPORTER_EXTERNAL_ACCOUNT"
const pendingPrefix = "pending:"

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
	if reservedWorkloadName(cr.Namespace, c.Name, c.ServiceMonitor != nil && c.ServiceMonitor.Enabled) {
		return "", fmt.Errorf("networkLatencyExporter.name %q conflicts with a resource managed by another controller", c.Name)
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
		if os.Getenv(externalAccountEnv) != grant {
			return "", fmt.Errorf("external ServiceAccount %q is not approved for this exporter image", sa)
		}
		account := &core.ServiceAccount{}
		if err := r.Client.Get(ctx, client.ObjectKey{Namespace: cr.Namespace, Name: sa}, account); err != nil {
			return "", fmt.Errorf("external ServiceAccount %q: %w", sa, err)
		}
		if err := pendingCreation(cr, childKey(account)); err != nil {
			return "", err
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

// HasWorkloadMarker is a watch hint only. Reconciliation checks live UIDs
// and controller references before modifying any existing resource.
func HasWorkloadMarker(obj client.Object) bool {
	switch obj.(type) {
	case *apps.DaemonSet, *core.Service, *prom.ServiceMonitor:
		return obj.GetLabels()[ownerLabel] != "" || obj.GetAnnotations()[ownerLabel] != ""
	default:
		return false
	}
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

// Reserve sibling resource names before creation. Disabled controllers can
// delete them during cleanup and paused controllers can overwrite them on resume.
func reservedWorkloadName(namespace, name string, monitorEnabled bool) bool {
	switch name {
	case utils.NodeExporterComponentName, utils.KubestatemetricsComponentName,
		utils.PrometheusOperatorComponentName, utils.VmOperatorComponentName,
		utils.AlertManagerComponentName, utils.PushgatewayComponentName,
		utils.VmKubeletName, utils.VmKubeSchedulerName, utils.VmKubeControllerManagerName:
		return true
	}
	component, prefixed := strings.CutPrefix(name, namespace+"-")
	if monitorEnabled && prefixed {
		switch component {
		case utils.NodeExporterComponentName, utils.KubestatemetricsComponentName,
			utils.VmOperatorComponentName, utils.PushgatewayComponentName,
			utils.ApiserverMonitorSuffix, utils.KubeletMonitorSuffix, utils.CoreDNSMonitorSuffix,
			utils.OpenshiftApiserver, utils.OpenshiftApiServerOperator, utils.OpenshiftClusterVersionOperator,
			utils.OpenshiftStatemetrics, utils.OpenshiftHAProxy:
			return true
		}
	}
	return false
}

// Sibling reconcilers use these names even after a pause or a later install.
// Their shared PlatformMonitoring owner cannot establish exclusive access.
func reservedAccount(namespace, name string) bool {
	// RBAC subjects identify accounts by namespace and name, even across CRs.
	identity, _, _ := strings.Cut(os.Getenv(externalAccountEnv), "@")
	ns, rest, _ := strings.Cut(identity, "/")
	if _, sa, ok := strings.Cut(rest, "/"); ok && ns == namespace && sa == name {
		return true
	}
	return reservedStackAccount(namespace, name)
}

// External approval restricts new managed accounts. It cannot change ownership
// of an account already created and tracked by this controller.
func reservedStackAccount(namespace, name string) bool {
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

// These typed children use the same Go and Kubernetes kind names.
func childKey(obj client.Object) string {
	return reflect.TypeOf(obj).Elem().Name() + "/" + obj.GetName()
}

// Sibling controllers share the same parent and can copy user-provided metadata.
// Only trust UIDs returned by Create and persisted through the status subresource.
func owned(cr *mon.PlatformMonitoring, obj client.Object) bool {
	if account, ok := obj.(*core.ServiceAccount); ok && reservedStackAccount(cr.Namespace, account.Name) {
		return false
	}
	return obj.GetUID() != "" && cr.Status.NetworkLatencyExporterUIDs[childKey(obj)] == string(obj.GetUID()) &&
		metav1.IsControlledBy(obj, cr)
}

func (r Reconciler) createChild(ctx context.Context, cr *mon.PlatformMonitoring, obj client.Object) error {
	if err := controllerutil.SetControllerReference(cr, obj, r.Scheme); err != nil {
		return err
	}
	// Distinguish attempts even if the parent changes during the API request.
	key := childKey(obj)
	attempt := pendingPrefix + string(uuid.NewUUID())
	if err := r.recordUID(ctx, cr, key, attempt); err != nil {
		return err
	}
	if err := r.Client.Create(ctx, obj); err != nil {
		// A definitive rejection leaves no outstanding write to guard.
		if apierrors.IsInvalid(err) || apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) ||
			apierrors.IsBadRequest(err) || apierrors.IsAlreadyExists(err) || apierrors.IsTooManyRequests(err) {
			return errors.Join(err, r.clearAttempt(ctx, cr, key, attempt))
		}
		return err
	}
	uid := string(obj.GetUID())
	if uid == "" {
		return fmt.Errorf("API returned no UID for %s", key)
	}
	if err := r.recordUID(ctx, cr, key, uid); err != nil {
		rollback := r.Client.Delete(ctx, obj, client.Preconditions{UID: ptr.To(obj.GetUID())})
		if client.IgnoreNotFound(rollback) != nil {
			return errors.Join(err, rollback)
		}
		return errors.Join(err, r.clearAttempt(ctx, cr, key, attempt))
	}
	return nil
}

// A rejected create or UID-guarded delete settles only this attempt. Never
// advance the caller's resource version past a concurrent spec or status edit.
func (r Reconciler) clearAttempt(ctx context.Context, cr *mon.PlatformMonitoring, key, attempt string) error {
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current := &mon.PlatformMonitoring{}
		if err := reader.Get(ctx, client.ObjectKeyFromObject(cr), current); err != nil {
			return err
		}
		if current.UID != cr.UID || current.Status.NetworkLatencyExporterUIDs[key] != attempt {
			return nil
		}
		sameRevision := current.ResourceVersion == cr.ResourceVersion
		delete(current.Status.NetworkLatencyExporterUIDs, key)
		if err := r.Client.Status().Update(ctx, current); err != nil {
			return err
		}
		delete(cr.Status.NetworkLatencyExporterUIDs, key)
		if sameRevision {
			cr.ResourceVersion = current.ResourceVersion
		}
		return nil
	})
}

func (r Reconciler) recordUID(ctx context.Context, cr *mon.PlatformMonitoring, key, uid string) error {
	// Checkpoint before using the child. Status.Update also refreshes Spec, so
	// use a copy to preserve defaults applied by the parent reconciler.
	next := cr.DeepCopy()
	if next.Status.NetworkLatencyExporterUIDs == nil {
		next.Status.NetworkLatencyExporterUIDs = make(map[string]string)
	}
	next.Status.NetworkLatencyExporterUIDs[key] = uid
	if err := r.Client.Status().Update(ctx, next); err != nil {
		return err
	}
	cr.ResourceVersion = next.ResourceVersion
	cr.Status = next.Status
	if saved, ok := cr.Status.NetworkLatencyExporterUIDs[key]; !ok || saved != uid {
		return fmt.Errorf("PlatformMonitoring CRD did not persist the UID for %s", key)
	}
	return nil
}

func pendingCreation(cr *mon.PlatformMonitoring, key string) error {
	if uid, ok := cr.Status.NetworkLatencyExporterUIDs[key]; ok && (uid == "" || strings.HasPrefix(uid, pendingPrefix)) {
		return fmt.Errorf("unconfirmed creation of %s: verify ownership before manual recovery", key)
	}
	return nil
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
	if err := pendingCreation(cr, childKey(want)); err != nil {
		return want, err
	}
	mark(cr, want)
	live := want.DeepCopyObject().(T)
	key := client.ObjectKeyFromObject(want)
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	err := reader.Get(ctx, key, live)
	if apierrors.IsNotFound(err) {
		return want, r.createChild(ctx, cr, want)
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
	keep := map[string]string{"DaemonSet": name, "Service": name, "ServiceAccount": sa, "ServiceMonitor": sm}
	for key := range cr.Status.NetworkLatencyExporterUIDs {
		// NotFound cannot prove that a timed-out Create will not commit later.
		if err := pendingCreation(cr, key); err != nil {
			return err
		}
		kind, child, ok := strings.Cut(key, "/")
		if !ok || child == "" {
			continue
		}
		var obj client.Object
		switch kind {
		case "DaemonSet":
			obj = &apps.DaemonSet{}
		case "Service":
			obj = &core.Service{}
		case "ServiceAccount":
			obj = &core.ServiceAccount{}
		case "ServiceMonitor":
			if !served {
				continue
			}
			obj = &prom.ServiceMonitor{}
		default:
			continue
		}
		if keep[kind] == child {
			continue
		}
		if err := r.removeChild(ctx, cr, child, obj); err != nil {
			return err
		}
		delete(cr.Status.NetworkLatencyExporterUIDs, key)
	}
	return nil
}

func (r Reconciler) removeChild(ctx context.Context, cr *mon.PlatformMonitoring, name string, obj client.Object) error {
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	if err := reader.Get(ctx, client.ObjectKey{Namespace: cr.Namespace, Name: name}, obj); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !owned(cr, obj) {
		return nil
	}
	return client.IgnoreNotFound(r.Client.Delete(ctx, obj, client.Preconditions{
		UID: ptr.To(obj.GetUID()), ResourceVersion: ptr.To(obj.GetResourceVersion()),
	}))
}
