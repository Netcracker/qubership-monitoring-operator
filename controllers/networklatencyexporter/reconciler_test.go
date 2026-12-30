package networklatencyexporter

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	mon "github.com/Netcracker/qubership-monitoring-operator/api/v1"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/utils"
	prom "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"github.com/stretchr/testify/require"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/apimachinery/pkg/util/validation"
	fakediscovery "k8s.io/client-go/discovery/fake"
	ktesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"
)

// The fake API server does not assign UIDs on create.
type uidClient struct{ client.Client }

func (c uidClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if obj.GetUID() == "" {
		obj.SetUID(uuid.NewUUID())
	}
	return c.Client.Create(ctx, obj, opts...)
}

func TestOwnershipAndCleanup(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{mon.AddToScheme, core.AddToScheme, apps.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring", UID: "pm-id"}}
	pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{Name: "exporter"}
	foreign := service(pm)
	foreign.Name = "other"
	existing := service(pm)
	existing.Labels = nil
	existing.Spec.ClusterIP = "10.0.0.1"
	c := uidClient{fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pm).WithObjects(existing, foreign).Build()}
	require.NoError(t, c.Create(ctx, pm))
	r := Reconciler{ComponentReconciler: &utils.ComponentReconciler{Client: c, Scheme: scheme}}
	if _, err := ensure(ctx, r, pm, service(pm), utils.SyncService); err == nil {
		t.Fatal("took over unrelated Service")
	}
	if err := c.Delete(ctx, existing); err != nil {
		t.Fatal(err)
	}
	created, err := ensure(ctx, r, pm, service(pm), utils.SyncService)
	if err != nil || !metav1.IsControlledBy(created, pm) {
		t.Fatalf("creation failed: %v", err)
	}
	delete(created.Labels, ownerLabel)
	if err := c.Update(ctx, created); err != nil {
		t.Fatal(err)
	}
	repaired, err := ensure(ctx, r, pm, service(pm), utils.SyncService)
	if err != nil || repaired.Labels[ownerLabel] != string(pm.UID) {
		t.Fatalf("marker repair failed: %v", err)
	}
	delete(repaired.Labels, ownerLabel)
	if err := c.Update(ctx, repaired); err != nil {
		t.Fatal(err)
	}
	r.APIReader = c
	if err := r.prune(ctx, pm, false, "", "", ""); err != nil {
		t.Fatal(err)
	}
	list := &core.ServiceList{}
	if err := c.List(ctx, list); err != nil || len(list.Items) != 1 || list.Items[0].Name != foreign.Name {
		t.Fatalf("unsafe cleanup: %v, %v", list, err)
	}
}

func TestReadinessTransitions(t *testing.T) {
	ds := &apps.DaemonSet{ObjectMeta: metav1.ObjectMeta{Generation: 2, Labels: map[string]string{ownerLabel: "id"}}}
	ds.Status = apps.DaemonSetStatus{ObservedGeneration: 2, DesiredNumberScheduled: 1, UpdatedNumberScheduled: 1, NumberReady: 1, NumberAvailable: 1}
	old := ds.DeepCopy()
	old.Status.ObservedGeneration = 1
	if !ReadinessChanged(old, ds) || ReadinessChanged(ds, ds) {
		t.Fatal("incorrect rollout event")
	}
	old = ds.DeepCopy()
	ds.Status.NumberReady = 0
	if !ReadinessChanged(old, ds) {
		t.Fatal("missed loss of readiness")
	}
	ds.Labels = nil
	if ReadinessChanged(old, ds) {
		t.Fatal("unrelated DaemonSet")
	}
}

func TestRawSocketsBoundToHelmImage(t *testing.T) {
	t.Setenv("NETWORK_LATENCY_EXPORTER_PRIVILEGED_SHA256", "")
	pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "platformmonitoring", Namespace: "abcdefghijklmnopqrstuvwxy-prod"}}
	pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{Name: "exporter", Image: "example:1"}
	t.Setenv("NETWORK_LATENCY_EXPORTER_NET_RAW", pm.Namespace+"/platformmonitoring/exporter@example:1")
	for _, image := range []string{"example:1", "example:2"} {
		pm.Spec.NetworkLatencyExporter.Image = image
		ds, err := daemonSet(pm, "sa", false)
		if err != nil {
			t.Fatal(err)
		}
		pod := ds.Spec.Template
		if pod.Labels["app.kubernetes.io/instance"] != "abcdefghijklmnopqrstuvwxy-exporter" {
			t.Fatal(pod.Labels)
		}
		sc := pod.Spec.Containers[0].SecurityContext
		if *sc.AllowPrivilegeEscalation || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" {
			t.Fatal(sc)
		}
		if got := sc.Capabilities.Add; (len(got) == 1 && got[0] == "NET_RAW") != (image == "example:1") {
			t.Fatalf("image %s: capabilities %v", image, got)
		}
	}
}

func TestStackValuesReachWorkload(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("Helm required for stack integration")
	}
	const values = `
networkLatencyExporter:
  install: true
  name: latency
  image: example/latency:custom
  serviceAccount: {create: false, name: existing}
  requestTimeout: 7
  timeout: 42s
  packetsNum: 13
  packetSize: 96
  discoverEnable: false
  checkTarget: "TCP:443"
  latencyTypes: custom
  priorityClassName: high
  extraArgs: ["--log.level=debug"]
  labels: {custom: pod, app.kubernetes.io/instance: custom-tag}
  additionalLabels: {extra: ds}
  annotations: {revision: test}
  nodeSelector: {pool: worker}
  affinity: {nodeAffinity: {}}
  tolerations: [{operator: Exists, key: worker}]
  resources: {requests: {cpu: 123m}}
  securityContext: {runAsUser: 3456}
  serviceMonitor: {enabled: true, interval: 51s, scrapeTimeout: 12s}
`
	cmd := exec.Command("helm", "template", "test", "../../charts/qubership-monitoring-operator", "--namespace", "monitoring", "--show-only", "templates/operator/platformmonitoring.yaml", "-f", "-")
	cmd.Stdin = strings.NewReader(values)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm: %v: %s", err, err.(*exec.ExitError).Stderr)
	}
	pm := &mon.PlatformMonitoring{}
	if err := yaml.Unmarshal(out, pm); err != nil {
		t.Fatal(err)
	}
	c := pm.Spec.NetworkLatencyExporter
	if c == nil || !c.Install || c.Paused || c.CreateServiceAccount == nil || *c.CreateServiceAccount || c.ServiceAccountName != "existing" || c.ServiceMonitor == nil || !c.ServiceMonitor.Enabled {
		t.Fatalf("unexpected CR: %+v", c)
	}
	t.Setenv("NETWORK_LATENCY_EXPORTER_NET_RAW", "")
	t.Setenv("NETWORK_LATENCY_EXPORTER_PRIVILEGED_SHA256", "")
	ds, err := daemonSet(pm, c.ServiceAccountName, false)
	if err != nil {
		t.Fatal(err)
	}
	pod := ds.Spec.Template
	ctr := pod.Spec.Containers[0]
	if pod.Labels["app.kubernetes.io/instance"] != "custom-tag" || ds.Labels["app.kubernetes.io/instance"] != "custom-tag" || ds.Name != "latency" || ctr.Image != "example/latency:custom" || pod.Spec.ServiceAccountName != "existing" ||
		ds.Labels["extra"] != "ds" || pod.Labels["extra"] != "" || pod.Labels["custom"] != "pod" || ds.Labels["custom"] != "pod" ||
		ds.Annotations["revision"] != "test" || pod.Annotations["revision"] != "test" || pod.Spec.PriorityClassName != "high" ||
		pod.Spec.NodeSelector["pool"] != "worker" || pod.Spec.Affinity == nil || pod.Spec.Affinity.NodeAffinity == nil ||
		len(pod.Spec.Tolerations) != 1 || pod.Spec.Tolerations[0].Key != "worker" || ctr.Resources.Requests.Cpu().MilliValue() != 123 ||
		len(ctr.Args) != 1 || ctr.Args[0] != "--log.level=debug" || *pod.Spec.SecurityContext.RunAsUser != 3456 {
		t.Fatalf("lost Helm setting: %+v", ds)
	}
	sc := ctr.SecurityContext
	if *sc.AllowPrivilegeEscalation || !*sc.ReadOnlyRootFilesystem || len(sc.Capabilities.Add) > 0 || sc.Capabilities.Drop[0] != "ALL" || pod.Spec.Volumes[0].EmptyDir.SizeLimit.String() != "100Mi" || pod.Spec.ShareProcessNamespace != nil {
		t.Fatal("unexpected security defaults")
	}
	env := map[string]string{}
	for _, v := range ctr.Env {
		env[v.Name] = v.Value
	}
	for key, want := range map[string]string{"REQUEST_TIMEOUT": "7", "TIMEOUT": "42s", "PACKETS_NUM": "13", "PACKET_SIZE": "96", "DISCOVER_ENABLE": "false", "CHECK_TARGET": "TCP:443", "LATENCY_TYPES": "custom"} {
		if env[key] != want {
			t.Errorf("%s = %q, want %q", key, env[key], want)
		}
	}
	ep := monitor(pm).Spec.Endpoints[0]
	if ep.Interval != "51s" || ep.ScrapeTimeout != "12s" {
		t.Fatalf("monitor: %+v", ep)
	}
	// An update must converge as well as an initial create.
	drift := ds.DeepCopy()
	drift.Spec.Template.Spec = core.PodSpec{HostNetwork: true, HostPID: true, HostIPC: true, InitContainers: []core.Container{{Name: "unexpected"}}}
	drift.Labels = nil
	drift.Spec.Template.Annotations = nil
	if !syncDaemonSet(drift, ds) || syncDaemonSet(drift, ds) || drift.Spec.Template.Spec.Containers[0].Image != ctr.Image || drift.Spec.Template.Spec.HostNetwork || drift.Spec.Template.Spec.HostPID || drift.Spec.Template.Spec.HostIPC || len(drift.Spec.Template.Spec.InitContainers) > 0 {
		t.Fatal("failed to converge")
	}
}

func TestStackValuesReachWorkloadNullOverrides(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("Helm required for stack integration")
	}
	cmd := exec.Command("helm", "template", "test", "../../charts/qubership-monitoring-operator",
		"--show-only", "templates/operator/deployment.yaml",
		"--show-only", "templates/operator/platformmonitoring.yaml", "-f", "-")
	cmd.Stdin = strings.NewReader(`
networkLatencyExporter:
  install: true
  paused: null
  serviceAccount: {create: null, name: existing}
  rbac: {privileged: true}
  timeout: null
  discoverEnable: null
  packetsNum: 0
`)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm: %v: %s", err, err.(*exec.ExitError).Stderr)
	}
	var approved, actual *mon.NetworkLatencyExporter
	for _, doc := range strings.Split(string(out), "\n---") {
		var obj struct {
			Kind string
			Data map[string]string
			Spec struct {
				NetworkLatencyExporter *mon.NetworkLatencyExporter
			}
		}
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			t.Fatal(err)
		}
		switch obj.Kind {
		case "PlatformMonitoring":
			actual = obj.Spec.NetworkLatencyExporter
		case "ConfigMap":
			if err := json.Unmarshal([]byte(obj.Data["spec.json"]), &approved); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Helm versions differ in whether null removes the key or restores the subchart
	// default. Neither may leave the decision to CRD defaulting.
	for _, cfg := range []*mon.NetworkLatencyExporter{actual, approved} {
		if cfg == nil || cfg.Paused || cfg.CreateServiceAccount == nil ||
			cfg.ServiceAccountName != "existing" || cfg.Timeout != "100s" || cfg.DiscoverEnable == nil ||
			!*cfg.DiscoverEnable || cfg.PacketsNum != 0 {
			t.Fatalf("unexpected normalized configuration: %+v", cfg)
		}
	}
	if *actual.CreateServiceAccount != *approved.CreateServiceAccount {
		t.Fatal("account ownership must match the approved configuration")
	}
}

func TestRestoreServiceAccountTokenPolicy(t *testing.T) {
	desired := &apps.DaemonSet{}
	live := desired.DeepCopy()
	disabled := false
	live.Spec.Template.Spec.AutomountServiceAccountToken = &disabled
	if !syncDaemonSet(live, desired) || live.Spec.Template.Spec.AutomountServiceAccountToken != nil {
		t.Fatal("expected to restore the inherited ServiceAccount token policy")
	}
	if syncDaemonSet(live, desired) {
		t.Fatal("second reconciliation must not write")
	}
}

func TestPrivilegedGrantRequiresApprovedSpec(t *testing.T) {
	pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "platformmonitoring", Namespace: "monitoring"}}
	cfg := &mon.NetworkLatencyExporter{Name: "exporter", Image: "example:1", ServiceAccountName: "sa"}
	pm.Spec.NetworkLatencyExporter = cfg
	approved, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WATCH_NAMESPACE", pm.Namespace)
	path := filepath.Join(t.TempDir(), "approval.json")
	if err := os.WriteFile(path, approved, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETWORK_LATENCY_EXPORTER_PRIVILEGED_SHA256", fmt.Sprintf("%x", sha256.Sum256(approved)))
	ds, err := buildDaemonSet(pm, "sa", false, path)
	if err != nil || !*ds.Spec.Template.Spec.Containers[0].SecurityContext.Privileged {
		t.Fatalf("approved spec: %v", err)
	}
	cfg.Image = "example:2"
	if _, err := buildDaemonSet(pm, "sa", false, path); err == nil {
		t.Fatal("unapproved image got the grant")
	}
	pm.Name = "other"
	ds, err = buildDaemonSet(pm, "sa", false, path)
	if err != nil || ds.Spec.Template.Spec.Containers[0].SecurityContext.Privileged != nil {
		t.Fatalf("unexpected grant to another CR: %v", err)
	}
}

func TestEmptyMonitorDurations(t *testing.T) {
	pm := &mon.PlatformMonitoring{}
	pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{ServiceMonitor: &mon.NetworkLatencyServiceMonitor{Enabled: true}}
	ep := monitor(pm).Spec.Endpoints[0]
	if ep.Interval != "30s" || ep.ScrapeTimeout != "20s" {
		t.Fatalf("missing fallback: %+v", ep)
	}
}

func TestMonitorPreservesExternalSelector(t *testing.T) {
	pm := &mon.PlatformMonitoring{}
	pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{Name: "nle", ServiceMonitor: &mon.NetworkLatencyServiceMonitor{Enabled: true}}
	live := monitor(pm)
	live.Labels["release"] = "review-prom"
	live.Labels[nameLabel] = "wrong"
	if !syncMonitor(live, monitor(pm)) || live.Labels["release"] != "review-prom" || live.Labels[nameLabel] != "nle" || syncMonitor(live, monitor(pm)) {
		t.Fatal(live.Labels)
	}
}

func TestObservedEmptyPool(t *testing.T) {
	ds := &apps.DaemonSet{ObjectMeta: metav1.ObjectMeta{Generation: 1, Labels: map[string]string{ownerLabel: "id"}}}
	old := ds.DeepCopy()
	ds.Status.ObservedGeneration = 1
	if noTargets(old) || !noTargets(ds) || ready(ds) || !ReadinessChanged(old, ds) {
		t.Fatal("empty pool must settle only once observed")
	}
}

func TestExternalAccountAndMonitorConflict(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{mon.AddToScheme, core.AddToScheme, apps.AddToScheme, prom.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring", UID: "pm-id"}}
	cfg := &mon.NetworkLatencyExporter{
		Name: "latency", Image: "example/latency:1", Install: true, CreateServiceAccount: ptr.To(false),
		ServiceMonitor: &mon.NetworkLatencyServiceMonitor{Enabled: true},
	}
	pm.Spec.NetworkLatencyExporter = cfg
	c := uidClient{fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pm).Build()}
	require.NoError(t, c.Create(ctx, pm))
	dc := &fakediscovery.FakeDiscovery{Fake: &ktesting.Fake{}}
	r := Reconciler{ComponentReconciler: &utils.ComponentReconciler{Client: c, Scheme: scheme, Dc: dc}, APIReader: c}
	_, err := r.Run(ctx, pm)
	require.ErrorContains(t, err, "ServiceMonitor API is not served")
	dc.Resources = []*metav1.APIResourceList{{
		GroupVersion: prom.SchemeGroupVersion.String(),
		APIResources: []metav1.APIResource{{Kind: "ServiceMonitor", Name: "servicemonitors"}},
	}}
	operator := &core.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "monitoring-operator", Namespace: pm.Namespace}}
	require.NoError(t, c.Create(ctx, operator))
	cfg.ServiceAccountName = operator.Name
	t.Setenv("NETWORK_LATENCY_EXPORTER_EXTERNAL_ACCOUNT", "")
	_, err = r.Run(ctx, pm)
	require.ErrorContains(t, err, "not approved")
	t.Setenv("NETWORK_LATENCY_EXPORTER_EXTERNAL_ACCOUNT", "monitoring/pm/default@example/latency:1")
	_, err = r.Run(ctx, pm)
	require.ErrorContains(t, err, "not approved")
	cfg.ServiceAccountName = ""
	_, err = r.Run(ctx, pm)
	require.ErrorContains(t, err, "not found")
	sa := &core.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: pm.Namespace}}
	require.NoError(t, c.Create(ctx, sa))
	cfg.Image = "different:1"
	_, err = r.Run(ctx, pm)
	require.ErrorContains(t, err, "not approved")
	cfg.Image = "example/latency:1"
	_, err = r.Run(ctx, pm)
	require.NoError(t, err)
	cfg.Name = "replacement"
	foreign := monitor(pm)
	require.NoError(t, c.Create(ctx, foreign))
	_, err = r.Run(ctx, pm)
	require.Error(t, err)
	workloads := &apps.DaemonSetList{}
	require.NoError(t, c.List(ctx, workloads))
	require.Len(t, workloads.Items, 1)
	require.Equal(t, "latency", workloads.Items[0].Name)
	require.Equal(t, "default", workloads.Items[0].Spec.Template.Spec.ServiceAccountName)
	cfg.Install = false
	state, err := r.Run(ctx, pm)
	require.NoError(t, err)
	require.Equal(t, "Disabled", state)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(sa), &core.ServiceAccount{}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(foreign), &prom.ServiceMonitor{}))
}

func TestBindingChecksLiveAccount(t *testing.T) {
	ctx := t.Context()
	pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "ns", UID: "pm-id"}}
	account := &core.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "sa", Namespace: "ns"}}
	cached := account.DeepCopy()
	cached.UID = "original"
	pm.Status.NetworkLatencyExporterUIDs = map[string]string{"ServiceAccount/sa": string(cached.UID)}
	cached.OwnerReferences = []metav1.OwnerReference{{UID: pm.UID, Controller: ptr.To(true)}}
	mark(pm, cached)
	binding := &rbac.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "ns-exporter", Annotations: map[string]string{
			"monitoring.netcracker.com/network-latency-account": "ns/pm/sa",
		}},
		RoleRef:  rbac.RoleRef{APIGroup: rbac.GroupName, Kind: "ClusterRole", Name: "ns-exporter"},
		Subjects: []rbac.Subject{{Kind: "ServiceAccount", Namespace: "ns", Name: "sa"}},
	}
	t.Setenv("NETWORK_LATENCY_EXPORTER_BINDING", binding.Name)
	account = cached.DeepCopy()
	account.UID = "replacement"
	live := fake.NewClientBuilder().WithObjects(binding, account).Build()
	cache := fake.NewClientBuilder().WithReturnManagedFields().Build()
	require.NoError(t, cache.Create(ctx, cached))
	require.True(t, owned(pm, cached))
	r := Reconciler{APIReader: live, ComponentReconciler: &utils.ComponentReconciler{Client: staleAccountClient{Client: live, cache: cache}}}
	require.ErrorContains(t, r.syncNodeAccess(ctx, pm, "sa"), "refusing node access")
	require.NoError(t, live.Get(ctx, client.ObjectKeyFromObject(binding), binding))
	require.Empty(t, binding.Subjects)
}

type staleAccountClient struct {
	client.Client
	cache client.Reader
}

func (c staleAccountClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*core.ServiceAccount); ok {
		return c.cache.Get(ctx, key, obj, opts...)
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

func TestServiceMonitorTimingValidation(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("Helm required for stack integration")
	}
	for _, tc := range []struct {
		settings string
		valid    bool
	}{
		{"enabled=false,interval=1.5s,scrapeTimeout=0.5s", true},
		{"enabled=true,interval=1.5s", false},
		{"enabled=true,scrapeTimeout=0.5s", false},
		{"enabled=false,interval=12", false},
	} {
		flags := "networkLatencyExporter.install=true,networkLatencyExporter.serviceMonitor." + strings.ReplaceAll(tc.settings, ",", ",networkLatencyExporter.serviceMonitor.")
		cmd := exec.Command("helm", "template", "test", "../../charts/qubership-monitoring-operator", "--set", flags, "--show-only", "templates/operator/platformmonitoring.yaml")
		out, err := cmd.CombinedOutput()
		if tc.valid {
			require.NoError(t, err, "%s", out)
			require.Contains(t, string(out), "1.5s")
			require.Contains(t, string(out), "0.5s")
		} else {
			require.Error(t, err, tc.settings)
			require.Contains(t, string(out), "serviceMonitor")
		}
	}
}

func TestSiblingAccountCannotBeAdoptedOrPruned(t *testing.T) {
	ctx := t.Context()
	pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring", UID: "pm-id"}}
	for _, name := range []string{"monitoring-kube-state-metrics", "monitoring-node-exporter", "monitoring-alertmanager", "other"} {
		t.Run(name, func(t *testing.T) {
			sa := &core.ServiceAccount{ObjectMeta: metadata(pm, name)}
			sa.UID = "sibling"
			pm.Status.NetworkLatencyExporterUIDs = map[string]string{childKey(sa): "previous"}
			sa.OwnerReferences = []metav1.OwnerReference{{UID: pm.UID, Controller: ptr.To(true)}}
			mark(pm, sa)
			require.False(t, owned(pm, sa))
			if name != "other" {
				pm.Status.NetworkLatencyExporterUIDs[childKey(sa)] = string(sa.UID)
				require.False(t, owned(pm, sa))
				require.True(t, reservedAccount(pm.Namespace, name))
			}
			c := fake.NewClientBuilder().WithObjects(sa).Build()
			r := Reconciler{APIReader: c, ComponentReconciler: &utils.ComponentReconciler{Client: c}}
			_, err := ensure(ctx, r, pm, sa, utils.SyncLabels[*core.ServiceAccount])
			require.ErrorContains(t, err, "refusing to take over")
			require.NoError(t, r.prune(ctx, pm, false, "", "", ""))
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(sa), &core.ServiceAccount{}))
		})
	}
}

func TestManagedBindingChart(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("Helm required for stack integration")
	}
	for _, tc := range []struct {
		set  string
		bind bool
	}{
		{"name=custom", true},
		{"serviceAccount.create=false", false},
		{"rbac.createClusterRole=false", false},
		{"rbac.createClusterRoleBinding=false", false},
	} {
		t.Run(tc.set, func(t *testing.T) {
			cmd := exec.Command("helm", "template", "test", "../../charts/qubership-monitoring-operator", "--namespace", "monitoring",
				"--api-versions", "security.openshift.io/v1/SecurityContextConstraints", "--show-only", "templates/operator/clusterrole.yaml",
				"--set", "networkLatencyExporter.install=true,networkLatencyExporter."+tc.set)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
			var role rbac.ClusterRole
			require.NoError(t, yaml.Unmarshal(out, &role))
			var grants []rbac.PolicyRule
			for _, rule := range role.Rules {
				if slices.Contains(rule.Verbs, "bind") {
					grants = append(grants, rule)
				}
			}
			if tc.bind {
				require.Equal(t, []rbac.PolicyRule{{APIGroups: []string{rbac.GroupName}, Resources: []string{"clusterroles"},
					ResourceNames: []string{"monitoring-custom"}, Verbs: []string{"bind"}}}, grants)
			} else {
				require.Empty(t, grants)
			}
		})
	}
}

func TestSiblingDaemonSetSurvivesExporterCleanup(t *testing.T) {
	ctx := t.Context()
	for _, marker := range []string{"label", "annotation"} {
		t.Run(marker, func(t *testing.T) {
			pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring", UID: "parent"}}
			ds := &apps.DaemonSet{ObjectMeta: metav1.ObjectMeta{
				Name: "node-exporter", Namespace: pm.Namespace, UID: "sibling",
				OwnerReferences: []metav1.OwnerReference{{UID: pm.UID, Controller: ptr.To(true)}},
			}}
			if marker == "label" {
				ds.Labels = map[string]string{ownerLabel: string(pm.UID)}
			} else {
				mark(pm, ds)
			}
			pm.Status.NetworkLatencyExporterUIDs = map[string]string{"DaemonSet/node-exporter": "original"}
			c := fake.NewClientBuilder().WithObjects(ds).Build()
			r := Reconciler{APIReader: c, ComponentReconciler: &utils.ComponentReconciler{Client: c}}
			_, err := ensure(ctx, r, pm, ds.DeepCopy(), syncDaemonSet)
			require.ErrorContains(t, err, "refusing to take over")
			require.NoError(t, r.prune(ctx, pm, false, "", "", ""))
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ds), &apps.DaemonSet{}))
			require.Empty(t, pm.Status.NetworkLatencyExporterUIDs)
		})
	}
}

func TestChildCreationRollsBackOnStatusConflict(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, mon.AddToScheme(scheme))
	require.NoError(t, core.AddToScheme(scheme))
	pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring"}}
	pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{Name: "latency"}
	c := uidClient{fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pm).Build()}
	require.NoError(t, c.Create(ctx, pm))
	// Conflict before the intent is saved must prevent creation altogether.
	stale := pm.DeepCopy()
	pm.Labels = map[string]string{"revision": "new"}
	require.NoError(t, c.Update(ctx, pm))
	r := Reconciler{ComponentReconciler: &utils.ComponentReconciler{Client: c, Scheme: scheme}}
	child := service(stale)
	require.True(t, apierrors.IsConflict(r.createChild(ctx, stale, child)))
	require.Empty(t, child.UID)

	// A conflict after Create must roll back only the UID returned by that call.
	r.Client = interceptor.NewClient(c.Client.(client.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, _ client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			require.NoError(t, c.Create(ctx, obj, opts...))
			concurrent := pm.DeepCopy()
			concurrent.Labels["revision"] = "newer"
			return c.Update(ctx, concurrent)
		},
		Delete: func(ctx context.Context, cc client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			options := (&client.DeleteOptions{}).ApplyOptions(opts)
			require.NotNil(t, options.Preconditions)
			require.Equal(t, &child.UID, options.Preconditions.UID)
			return cc.Delete(ctx, obj, opts...)
		},
	})
	child = service(pm)
	require.Error(t, r.createChild(ctx, pm, child))
	require.NotEmpty(t, child.UID)
	require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(child), &core.Service{})))
	reloaded := &mon.PlatformMonitoring{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pm), reloaded))
	require.Equal(t, "newer", reloaded.Labels["revision"])
	require.Empty(t, reloaded.Status.NetworkLatencyExporterUIDs)
	require.NoError(t, r.prune(ctx, reloaded, false, "", "", ""))
	r.Client = c
	_, err := ensure(ctx, r, reloaded, service(reloaded), utils.SyncService)
	require.NoError(t, err)
}

func TestLostDaemonSetCreateResponseBlocksDisablement(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, mon.AddToScheme(scheme))
	require.NoError(t, apps.AddToScheme(scheme))
	pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring"}}
	c := uidClient{fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pm).Build()}
	require.NoError(t, c.Create(ctx, pm))
	var delayed client.Object
	lost := interceptor.NewClient(c.Client.(client.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, _ client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			delayed = obj.DeepCopyObject().(client.Object)
			return context.DeadlineExceeded
		},
	})
	r := Reconciler{ComponentReconciler: &utils.ComponentReconciler{Client: lost, Scheme: scheme,
		Dc: &fakediscovery.FakeDiscovery{Fake: &ktesting.Fake{}}}, APIReader: c}
	ds := &apps.DaemonSet{ObjectMeta: metadata(pm, "latency")}
	require.ErrorIs(t, r.createChild(ctx, pm, ds), context.DeadlineExceeded)
	reloaded := &mon.PlatformMonitoring{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pm), reloaded))
	require.True(t, strings.HasPrefix(reloaded.Status.NetworkLatencyExporterUIDs["DaemonSet/latency"], pendingPrefix))
	state, err := r.Run(ctx, reloaded)
	require.ErrorContains(t, err, "unconfirmed creation of DaemonSet/latency")
	require.NotEqual(t, "Disabled", state)
	require.Contains(t, reloaded.Status.NetworkLatencyExporterUIDs, "DaemonSet/latency")
	require.NoError(t, c.Create(ctx, delayed))
	for range 2 {
		state, err = r.Run(ctx, reloaded)
		require.ErrorContains(t, err, "unconfirmed creation")
		require.NotEqual(t, "Disabled", state)
	}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ds), ds))
	require.False(t, owned(reloaded, ds))
	require.NoError(t, c.Delete(ctx, ds))
	_, err = r.Run(ctx, reloaded)
	require.ErrorContains(t, err, "unconfirmed creation")
	// An administrator confirmed the request completed and removed the verified child.
	delete(reloaded.Status.NetworkLatencyExporterUIDs, "DaemonSet/latency")
	require.NoError(t, c.Status().Update(ctx, reloaded))
	state, err = r.Run(ctx, reloaded)
	require.NoError(t, err)
	require.Equal(t, "Disabled", state)
	require.Empty(t, reloaded.Status.NetworkLatencyExporterUIDs)
}

func TestLongManagedAccountName(t *testing.T) {
	pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring", UID: "parent"}}
	for _, name := range []string{strings.Repeat("a", 64), strings.Repeat("a", 62) + "." + strings.Repeat("b", 17)} {
		t.Run(name, func(t *testing.T) {
			require.Empty(t, validation.IsDNS1123Subdomain(name))
			sa := &core.ServiceAccount{ObjectMeta: metadata(pm, name)}
			require.Equal(t, name, sa.Name)
			for _, key := range []string{"name", nameLabel} {
				require.NotEmpty(t, sa.Labels[key])
				require.Empty(t, validation.IsValidLabelValue(sa.Labels[key]), key)
			}
		})
	}
}

func TestExporterDeploymentApprovals(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("Helm required for stack integration")
	}
	for _, tc := range []struct {
		name, settings, binding string
	}{
		{"managed", "", "monitoring-network-latency-exporter"},
		{"custom", "name=custom,networkLatencyExporter.serviceAccount.name=dedicated", "monitoring-custom"},
		{"net-raw", "name=probe,networkLatencyExporter.rbac.allowNetRaw=true", "monitoring-probe"},
		{"external", "serviceAccount.create=false,networkLatencyExporter.serviceAccount.name=existing", ""},
		{"privileged", "rbac.privileged=true", "monitoring-network-latency-exporter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"template", "test", "../../charts/qubership-monitoring-operator", "--namespace", "monitoring",
				"--set", "networkLatencyExporter.install=true,networkLatencyExporter.image=example/latency:1", "--show-only", "templates/operator/deployment.yaml",
				"--show-only", "charts/networkLatencyExporter/templates/clusterrolebinding.yaml"}
			if tc.name == "privileged" {
				args = append(args, "--show-only", "templates/operator/platformmonitoring.yaml")
			}
			if tc.settings != "" {
				args = append(args, "--set", "networkLatencyExporter."+tc.settings)
			}
			out, err := exec.Command("helm", args...).Output()
			require.NoError(t, err)
			var deployment apps.Deployment
			var binding rbac.ClusterRoleBinding
			var approval core.ConfigMap
			var pm mon.PlatformMonitoring
			for _, doc := range strings.Split(string(out), "\n---") {
				var meta metav1.TypeMeta
				require.NoError(t, yaml.Unmarshal([]byte(doc), &meta))
				switch meta.Kind {
				case "PlatformMonitoring":
					require.NoError(t, yaml.Unmarshal([]byte(doc), &pm))
				case "Deployment":
					require.NoError(t, yaml.Unmarshal([]byte(doc), &deployment))
				case "ClusterRoleBinding":
					require.NoError(t, yaml.Unmarshal([]byte(doc), &binding))
				case "ConfigMap":
					require.NoError(t, yaml.Unmarshal([]byte(doc), &approval))
				}
			}
			pod := deployment.Spec.Template.Spec
			idx := slices.IndexFunc(pod.Containers, func(c core.Container) bool { return c.Name == "monitoring-operator" })
			require.NotEqual(t, -1, idx)
			operator := pod.Containers[idx]
			env := map[string]string{}
			for _, v := range operator.Env {
				require.NotContains(t, env, v.Name)
				env[v.Name] = v.Value
			}
			if tc.binding != "" {
				require.Equal(t, tc.binding, binding.Name)
				require.Equal(t, rbac.RoleRef{APIGroup: rbac.GroupName, Kind: "ClusterRole", Name: tc.binding}, binding.RoleRef)
				require.Equal(t, binding.Name, env[bindingEnv])
				account := "network-latency-exporter"
				if tc.name == "custom" {
					account = "dedicated"
				}
				require.Equal(t, "monitoring/platformmonitoring/"+account, binding.Annotations[accountKey])
			} else {
				require.NotEmpty(t, binding.Name)
				require.NotContains(t, binding.Annotations, accountKey)
				require.NotContains(t, env, bindingEnv)
			}
			if tc.name == "external" {
				require.Equal(t, "monitoring/platformmonitoring/existing@example/latency:1", env[externalAccountEnv])
				require.Equal(t, []rbac.Subject{{Kind: "ServiceAccount", Name: "existing", Namespace: "monitoring"}}, binding.Subjects)
			} else {
				require.NotContains(t, env, externalAccountEnv)
			}
			const raw = "NETWORK_LATENCY_EXPORTER_NET_RAW"
			if tc.name == "net-raw" {
				require.Equal(t, "monitoring/platformmonitoring/probe@example/latency:1", env[raw])
			} else {
				require.NotContains(t, env, raw)
			}
			const checksum = "NETWORK_LATENCY_EXPORTER_PRIVILEGED_SHA256"
			if tc.name != "privileged" {
				require.NotContains(t, env, checksum)
				return
			}
			require.NotEmpty(t, approval.Data["spec.json"])
			require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte(approval.Data["spec.json"]))), env[checksum])
			idx = slices.IndexFunc(operator.VolumeMounts, func(m core.VolumeMount) bool { return m.MountPath == "/etc/latency-approval" })
			require.NotEqual(t, -1, idx)
			mount := operator.VolumeMounts[idx]
			require.True(t, mount.ReadOnly)
			require.True(t, slices.ContainsFunc(pod.Volumes, func(v core.Volume) bool {
				return v.Name == mount.Name && v.ConfigMap != nil && v.ConfigMap.Name == approval.Name
			}), "operator must mount the approved ConfigMap")
			// Helm assigns the release namespace to resources without an explicit one.
			if pm.Namespace == "" {
				pm.Namespace = "monitoring"
			}
			cfg := pm.Spec.NetworkLatencyExporter
			require.NotNil(t, cfg)
			require.Equal(t, "example/latency:1", cfg.Image)
			require.NotEmpty(t, cfg.Tolerations)
			path := filepath.Join(t.TempDir(), "spec.json")
			require.NoError(t, os.WriteFile(path, []byte(approval.Data["spec.json"]), 0600))
			t.Setenv("WATCH_NAMESPACE", "monitoring")
			t.Setenv(checksum, env[checksum])
			ds, err := buildDaemonSet(&pm, cfg.ServiceAccountName, false, path)
			require.NoError(t, err)
			require.Equal(t, ptr.To(true), ds.Spec.Template.Spec.Containers[0].SecurityContext.Privileged)
		})
	}
}

func TestPausedGrantRecovery(t *testing.T) {
	const name = "ns-exporter"
	t.Setenv(bindingEnv, name)
	for _, change := range []string{"timeout", "503", "replacement", "parent", "authorization", "empty"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "ns", UID: "parent"}}
			pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{Install: true, Paused: true, Name: "sa"}
			pm.Status.NetworkLatencyExporterUIDs = map[string]string{"ServiceAccount/sa": "original"}
			sa := &core.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "sa", Namespace: "ns", UID: "original",
				OwnerReferences: []metav1.OwnerReference{{UID: pm.UID, Controller: ptr.To(true)}}}}
			subjects := []rbac.Subject{{Kind: "ServiceAccount", Namespace: "ns", Name: "sa"}}
			binding := &rbac.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: map[string]string{
				accountKey: "ns/pm/sa", parentKey: string(pm.UID)}}, RoleRef: exporterRole(name), Subjects: subjects}
			c := fake.NewClientBuilder().WithObjects(sa, binding).Build()
			failure := context.DeadlineExceeded
			if change == "503" {
				failure = apierrors.NewServiceUnavailable("unavailable")
			}
			reader := interceptor.NewClient(c, interceptor.Funcs{
				Get: func(ctx context.Context, cc client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*core.ServiceAccount); ok {
						return failure
					}
					return cc.Get(ctx, key, obj, opts...)
				},
			})
			r := Reconciler{ComponentReconciler: &utils.ComponentReconciler{Client: c}, APIReader: reader}
			key := client.ObjectKeyFromObject(pm)
			readBinding := func() *rbac.ClusterRoleBinding {
				b := &rbac.ClusterRoleBinding{}
				require.NoError(t, c.Get(ctx, client.ObjectKey{Name: name}, b))
				return b
			}
			for range 2 {
				require.ErrorIs(t, r.RevokeStaleGrant(ctx, key, pm), failure)
				binding = readBinding()
				require.Empty(t, binding.Subjects)
				require.NotEmpty(t, binding.Annotations[retryKey])
			}
			switch change {
			case "replacement":
				require.NoError(t, c.Delete(ctx, sa))
				sa.UID, sa.ResourceVersion = "new", ""
				require.NoError(t, c.Create(ctx, sa))
			case "parent":
				pm.UID = "new"
			case "authorization":
				binding.Annotations[accountKey] = "ns/pm/other"
				require.NoError(t, c.Update(ctx, binding))
			case "empty":
				delete(binding.Annotations, retryKey)
				require.NoError(t, c.Update(ctx, binding))
			}
			r.APIReader = c
			for range 2 {
				require.NoError(t, r.RevokeStaleGrant(ctx, key, pm))
				binding = readBinding()
				require.NotContains(t, binding.Annotations, retryKey)
				if change == "timeout" || change == "503" {
					require.Equal(t, subjects, binding.Subjects)
				} else {
					require.Empty(t, binding.Subjects)
				}
			}
		})
	}
}

func TestManagedAccountCannotReuseExternalIdentity(t *testing.T) {
	t.Setenv(externalAccountEnv, "monitoring/pm/external@example/exporter@sha256:abc")
	t.Setenv(bindingEnv, "")
	for _, parent := range []string{"pm", "other"} {
		t.Run(parent, func(t *testing.T) {
			pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: parent, Namespace: "monitoring"}}
			pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{
				Install: true, Name: "external", Image: "other:latest", CreateServiceAccount: ptr.To(true),
			}
			r := Reconciler{ComponentReconciler: &utils.ComponentReconciler{
				Dc: &fakediscovery.FakeDiscovery{Fake: &ktesting.Fake{}}, Client: fake.NewClientBuilder().Build(),
			}}
			_, err := r.Run(t.Context(), pm)
			require.ErrorContains(t, err, "reserved")
			require.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKey{Namespace: "monitoring", Name: "external"}, &core.ServiceAccount{})))
			require.False(t, reservedAccount("other", "external"))
		})
	}
}

func TestRejectedCreateCanRetry(t *testing.T) {
	for name, denial := range map[string]error{
		"quota":      apierrors.NewForbidden(core.Resource("services"), "latency", fmt.Errorf("quota exceeded")),
		"rate-limit": apierrors.NewTooManyRequests("busy", 1),
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			scheme := runtime.NewScheme()
			require.NoError(t, mon.AddToScheme(scheme))
			require.NoError(t, core.AddToScheme(scheme))
			pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring", UID: "parent"}}
			pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{Name: "latency"}
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pm).WithObjects(pm).Build()
			attempts := 0
			reject := interceptor.NewClient(c, interceptor.Funcs{
				Create: func(ctx context.Context, cc client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					attempts++
					if attempts <= 3 {
						return denial
					}
					return uidClient{cc}.Create(ctx, obj, opts...)
				},
			})
			r := Reconciler{ComponentReconciler: &utils.ComponentReconciler{Client: reject, Scheme: scheme}, APIReader: c}
			for i := 1; i <= 4; i++ {
				current := &mon.PlatformMonitoring{}
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pm), current))
				require.Empty(t, current.Status.NetworkLatencyExporterUIDs)
				child, err := ensure(ctx, r, current, service(current), utils.SyncService)
				require.Equal(t, i, attempts)
				if i <= 3 {
					require.ErrorIs(t, err, denial)
				} else {
					require.NoError(t, err)
					require.NotEmpty(t, child.UID)
					require.Equal(t, string(child.UID), current.Status.NetworkLatencyExporterUIDs["Service/latency"])
				}
			}
		})
	}
}

func TestClearAttemptPreservesConcurrentWrites(t *testing.T) {
	const key = "Service/latency"
	for _, change := range []string{"parent", "attempt", "confirmed"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			scheme := runtime.NewScheme()
			require.NoError(t, mon.AddToScheme(scheme))
			pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring", UID: "parent"}}
			pm.Status.NetworkLatencyExporterUIDs = map[string]string{key: "pending:first"}
			current := pm.DeepCopy()
			switch change {
			case "parent":
				current.UID = "replacement"
			case "attempt":
				current.Status.NetworkLatencyExporterUIDs[key] = "pending:second"
			case "confirmed":
				current.Status.NetworkLatencyExporterUIDs[key] = "child"
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pm).WithObjects(current).Build()
			r := Reconciler{ComponentReconciler: &utils.ComponentReconciler{Client: c}, APIReader: c}
			require.NoError(t, r.clearAttempt(ctx, pm, key, "pending:first"))
			reloaded := &mon.PlatformMonitoring{}
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pm), reloaded))
			require.Equal(t, current.Status.NetworkLatencyExporterUIDs, reloaded.Status.NetworkLatencyExporterUIDs)
		})
	}
}

func TestExternalApprovalPreservesManagedOwnership(t *testing.T) {
	for _, name := range []string{"network-latency-exporter", "custom"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			t.Setenv(bindingEnv, "")
			t.Setenv(externalAccountEnv, "")
			scheme := runtime.NewScheme()
			for _, add := range []func(*runtime.Scheme) error{mon.AddToScheme, core.AddToScheme, apps.AddToScheme} {
				require.NoError(t, add(scheme))
			}
			pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring", UID: "parent"}}
			cfg := &mon.NetworkLatencyExporter{Name: "network-latency-exporter", Install: true, ServiceAccountName: name, Image: "example/latency:1"}
			pm.Spec.NetworkLatencyExporter = cfg
			c := uidClient{fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pm).Build()}
			require.NoError(t, c.Create(ctx, pm))
			r := Reconciler{ComponentReconciler: &utils.ComponentReconciler{Client: c, Scheme: scheme, Dc: &fakediscovery.FakeDiscovery{Fake: &ktesting.Fake{}}}, APIReader: c}
			_, err := r.Run(ctx, pm)
			require.NoError(t, err)
			key := "ServiceAccount/" + name
			uid := pm.Status.NetworkLatencyExporterUIDs[key]
			require.NotEmpty(t, uid)
			t.Setenv(externalAccountEnv, "monitoring/pm/"+name+"@"+cfg.Image)
			cfg.CreateServiceAccount = ptr.To(false)
			_, err = r.Run(ctx, pm)
			require.ErrorContains(t, err, "instead of managed")
			require.Equal(t, uid, pm.Status.NetworkLatencyExporterUIDs[key])
			cfg.Install = false
			state, err := r.Run(ctx, pm)
			require.NoError(t, err)
			require.Equal(t, "Disabled", state)
			require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKey{Namespace: pm.Namespace, Name: name}, &core.ServiceAccount{})))
			require.NotContains(t, pm.Status.NetworkLatencyExporterUIDs, key)
			t.Setenv(externalAccountEnv, "")
			cfg.Install = true
			cfg.CreateServiceAccount = ptr.To(true)
			_, err = r.Run(ctx, pm)
			require.NoError(t, err)
			require.NotEmpty(t, pm.Status.NetworkLatencyExporterUIDs[key])
			require.NotEqual(t, uid, pm.Status.NetworkLatencyExporterUIDs[key])
		})
	}
}

func TestSiblingResourceNamesRejectedBeforeCreation(t *testing.T) {
	t.Setenv(bindingEnv, "")
	for _, name := range []string{"node-exporter", "kube-state-metrics", "prometheus-operator", "victoriametrics-operator", "alertmanager", "pushgateway",
		"kubelet", "kube-scheduler", "kube-controller-manager",
		"monitoring-node-exporter", "monitoring-kube-state-metrics", "monitoring-victoriametrics-operator", "monitoring-pushgateway",
		"monitoring-kube-apiserver-service-monitor", "monitoring-kubelet-service-monitor", "monitoring-core-dns-service-monitor",
		"monitoring-openshift-apiserver-service-monitor", "monitoring-openshift-apiserver-operator-service-monitor",
		"monitoring-openshift-cluster-version-operator-service-monitor", "monitoring-openshift-state-metrics-service-monitor",
		"monitoring-openshift-haproxy-service-monitor"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring", UID: "parent"}}
			pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{
				Name: name, Install: true, ServiceAccountName: "dedicated", Image: "example/latency:1",
				ServiceMonitor: &mon.NetworkLatencyServiceMonitor{Enabled: strings.HasPrefix(name, "monitoring-")},
			}
			scheme := runtime.NewScheme()
			for _, add := range []func(*runtime.Scheme) error{mon.AddToScheme, core.AddToScheme, apps.AddToScheme} {
				require.NoError(t, add(scheme))
			}
			c := uidClient{fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pm).WithObjects(pm).Build()}
			r := Reconciler{ComponentReconciler: &utils.ComponentReconciler{Client: c, Scheme: scheme, Dc: &fakediscovery.FakeDiscovery{Fake: &ktesting.Fake{}}}, APIReader: c}
			for range 2 {
				_, err := r.Run(ctx, pm)
				require.ErrorContains(t, err, "conflicts with a resource")
				require.Empty(t, pm.Status.NetworkLatencyExporterUIDs)
			}
			if pm.Spec.NetworkLatencyExporter.ServiceMonitor.Enabled {
				require.False(t, reservedWorkloadName(pm.Namespace, name, false))
			}
		})
	}
}
