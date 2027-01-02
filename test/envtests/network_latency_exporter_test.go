//go:build envtest

package envtests

import (
	"context"
	"time"

	mon "github.com/Netcracker/qubership-monitoring-operator/api/v1"
	"github.com/Netcracker/qubership-monitoring-operator/controllers"
	nle "github.com/Netcracker/qubership-monitoring-operator/controllers/networklatencyexporter"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	prom "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

var _ = Describe("Network Latency Exporter", func() {
	It("reconciles an independent workload, preserves API defaults and removes only owned resources", func() {
		ctx := context.Background()
		ns := &core.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "latency-"}}
		Expect(k8sClient.Create(ctx, ns)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, ns)).To(Succeed()) })
		pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "platformmonitoring", Namespace: ns.Name}}
		pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{Install: true, Image: "test/latency:1", ServiceMonitor: &mon.NetworkLatencyServiceMonitor{Enabled: true}}
		Expect(k8sClient.Create(ctx, pm)).To(Succeed())
		Expect(pm.Spec.NetworkLatencyExporter.PacketsNum).To(Equal(int32(10)))
		key := client.ObjectKeyFromObject(pm)
		child := client.ObjectKey{Name: "network-latency-exporter", Namespace: ns.Name}
		bindingName := ns.Name + "-" + child.Name
		binding := &rbac.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: bindingName, Annotations: map[string]string{
				"monitoring.netcracker.com/network-latency-account": ns.Name + "/" + pm.Name + "/" + child.Name,
			}},
			RoleRef: rbac.RoleRef{APIGroup: rbac.GroupName, Kind: "ClusterRole", Name: bindingName},
		}
		Expect(k8sClient.Create(ctx, binding)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, binding)).To(Succeed()) })
		GinkgoT().Setenv("NETWORK_LATENCY_EXPORTER_BINDING", bindingName)
		subjects := func() []rbac.Subject {
			current := &rbac.ClusterRoleBinding{}
			Expect(k8sClient.Get(ctx, client.ObjectKey{Name: bindingName}, current)).To(Succeed())
			return current.Subjects
		}
		ds := &apps.DaemonSet{}
		svc := &core.Service{}
		sm := &prom.ServiceMonitor{}
		sa := &core.ServiceAccount{}
		r := &controllers.PlatformMonitoringReconciler{Client: k8sClient, Scheme: scheme.Scheme, DiscoveryClient: discoveryClient, Config: cfg}
		run := func() {
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
			if pm.Spec.NetworkLatencyExporter != nil && !pm.Spec.NetworkLatencyExporter.Paused {
				Expect(result.RequeueAfter.Seconds()).To(Equal(10.0))
			}
			pm = &mon.PlatformMonitoring{}
			Expect(k8sClient.Get(ctx, key, pm)).To(Succeed())
		}
		run()
		Expect(pm.Status.Conditions).To(ContainElement(HaveField("Reason", nle.Reason)))
		children := []client.Object{sa, svc, sm, ds}
		versions := func() []string {
			var result []string
			for _, o := range children {
				Expect(k8sClient.Get(ctx, child, o)).To(Succeed())
				Expect(metav1.IsControlledBy(o, pm)).To(BeTrue())
				result = append(result, o.GetResourceVersion())
			}
			return result
		}
		Expect(subjects()).To(Equal([]rbac.Subject{{Kind: "ServiceAccount", Namespace: ns.Name, Name: child.Name}}))
		// Editing only the binding subjects must be repairable without a spec change.
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(binding), binding)).To(Succeed())
		Expect(binding.Annotations).To(HaveKeyWithValue("monitoring.netcracker.com/network-latency-parent-uid", string(pm.UID)))
		binding.Subjects = nil
		Expect(k8sClient.Update(ctx, binding)).To(Succeed())
		before := versions()
		Expect(pm.Status.NetworkLatencyExporterUIDs).To(HaveLen(4))
		Expect(pm.Status.NetworkLatencyExporterUIDs["ServiceAccount/"+sa.Name]).To(Equal(string(sa.UID)))
		run()
		Expect(versions()).To(Equal(before))
		Expect(subjects()).To(HaveLen(1))
		ip := svc.Spec.ClusterIP
		sm.Labels["release"] = "review-prom"
		Expect(k8sClient.Update(ctx, sm)).To(Succeed())
		run()
		versions()
		Expect(sm.Labels).To(HaveKeyWithValue("release", "review-prom"))
		pm.Spec.NetworkLatencyExporter.Paused = true
		Expect(k8sClient.Update(ctx, pm)).To(Succeed())
		Expect(k8sClient.Delete(ctx, sm)).To(Succeed())
		run()
		Expect(k8sClient.Get(ctx, child, sm)).To(MatchError(ContainSubstring("not found")))
		Expect(subjects()).To(HaveLen(1))
		// Copy every caller-controlled marker onto a replacement while paused.
		originalUID := sa.UID
		Expect(k8sClient.Delete(ctx, sa)).To(Succeed())
		replacement := &core.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
			Namespace: sa.Namespace, Name: sa.Name, Labels: sa.Labels, Annotations: sa.Annotations,
			OwnerReferences: sa.OwnerReferences,
		}}
		Expect(k8sClient.Create(ctx, replacement, client.FieldOwner("network-latency-exporter-"+string(pm.UID)))).To(Succeed())
		Expect(replacement.UID).NotTo(Equal(originalUID))
		run()
		Expect(subjects()).To(BeEmpty())
		Expect(k8sClient.Delete(ctx, replacement)).To(Succeed())
		pm.Spec.NetworkLatencyExporter.Paused = false
		pm.Spec.NetworkLatencyExporter.PacketsNum = 17
		Expect(k8sClient.Update(ctx, pm)).To(Succeed())
		svc.Spec.Type = core.ServiceTypeNodePort
		svc.Spec.Selector = map[string]string{"wrong": "true"}
		Expect(k8sClient.Update(ctx, svc)).To(Succeed())
		run()
		versions()
		Expect(sa.UID).NotTo(Equal(originalUID))
		Expect(pm.Status.NetworkLatencyExporterUIDs["ServiceAccount/"+sa.Name]).To(Equal(string(sa.UID)))
		Expect(subjects()).To(HaveLen(1))
		Expect(svc.Spec.ClusterIP).To(Equal(ip))
		Expect(svc.Spec.Type).To(Equal(core.ServiceTypeClusterIP))
		Expect(svc.Spec.Ports[0].NodePort).To(BeZero())
		Expect(svc.Spec.Selector).To(HaveKeyWithValue("app.kubernetes.io/name", child.Name))
		Expect(ds.Spec.Template.Spec.Containers[0].Env).To(ContainElement(core.EnvVar{Name: "PACKETS_NUM", Value: "17"}))
		external := &core.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "outside", Namespace: ns.Name}}
		Expect(k8sClient.Create(ctx, external)).To(Succeed())
		GinkgoT().Setenv("NETWORK_LATENCY_EXPORTER_EXTERNAL_ACCOUNT", ns.Name+"/"+pm.Name+"/"+external.Name+"@"+pm.Spec.NetworkLatencyExporter.Image)
		create := false
		pm.Spec.NetworkLatencyExporter.CreateServiceAccount = &create
		pm.Spec.NetworkLatencyExporter.ServiceAccountName = external.Name
		pm.Spec.NetworkLatencyExporter.ServiceMonitor.Enabled = false
		Expect(k8sClient.Update(ctx, pm)).To(Succeed())
		run()
		Expect(k8sClient.Get(ctx, child, ds)).To(Succeed())
		Expect(ds.Spec.Template.Spec.ServiceAccountName).To(Equal(external.Name))
		Expect(subjects()).To(BeEmpty())
		Expect(k8sClient.Get(ctx, child, sm)).To(MatchError(ContainSubstring("not found")))
		Expect(k8sClient.Get(ctx, child, sa)).To(MatchError(ContainSubstring("not found")))
		pm.Spec.NetworkLatencyExporter = nil
		Expect(k8sClient.Update(ctx, pm)).To(Succeed())
		run()
		Expect(pm.Status.NetworkLatencyExporterUIDs).To(BeEmpty())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(external), external)).To(Succeed())
		for _, o := range children {
			Expect(k8sClient.Get(ctx, child, o)).To(MatchError(ContainSubstring("not found")))
		}

		pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{Install: true, Image: "test/latency:1"}
		Expect(k8sClient.Update(ctx, pm)).To(Succeed())
		run()
		Expect(subjects()).To(HaveLen(1))
		pm.Spec.NetworkLatencyExporter.Paused = true
		Expect(k8sClient.Update(ctx, pm)).To(Succeed())
		Expect(k8sClient.Delete(ctx, pm)).To(Succeed())
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		Expect(subjects()).To(BeEmpty())
	})
})

var _ = Describe("Network Latency Exporter manager", func() {
	It("revokes orphaned and replaced account grants without optional watches or repair timers", func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ns := &core.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "grant-"}}
		Expect(k8sClient.Create(ctx, ns)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(context.Background(), ns)).To(Succeed()) })
		name := ns.Name + "-exporter"
		key := client.ObjectKey{Name: name}
		subject := rbac.Subject{Kind: "ServiceAccount", Namespace: ns.Name, Name: "exporter"}
		binding := &rbac.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: map[string]string{
				"monitoring.netcracker.com/network-latency-account":    ns.Name + "/platformmonitoring/exporter",
				"monitoring.netcracker.com/network-latency-parent-uid": "deleted",
			}},
			RoleRef:  rbac.RoleRef{APIGroup: rbac.GroupName, Kind: "ClusterRole", Name: name},
			Subjects: []rbac.Subject{subject},
		}
		Expect(k8sClient.Create(ctx, binding)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(context.Background(), binding)).To(Succeed()) })
		GinkgoT().Setenv("WATCH_NAMESPACE", ns.Name)
		GinkgoT().Setenv("NETWORK_LATENCY_EXPORTER_BINDING", name)
		GinkgoT().Setenv("WATCH_BASED_RECONCILE", "false")
		GinkgoT().Setenv("RECONCILIATION_INTERVAL", "0")
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{
			Scheme: scheme.Scheme, Metrics: metricsserver.Options{BindAddress: "0"},
			Controller: ctrlconfig.Controller{SkipNameValidation: ptr.To(true)},
			Cache:      cache.Options{DefaultNamespaces: map[string]cache.Config{ns.Name: {}}},
		})
		Expect(err).NotTo(HaveOccurred())
		r := &controllers.PlatformMonitoringReconciler{
			Client: mgr.GetClient(), Scheme: mgr.GetScheme(), DiscoveryClient: discoveryClient, Config: cfg,
		}
		Expect(r.SetupWithManager(mgr)).To(Succeed())
		stopped := make(chan error, 1)
		go func() { stopped <- mgr.Start(ctx) }()
		DeferCleanup(func() {
			cancel()
			Eventually(stopped, 30*time.Second).Should(Receive(BeNil()))
		})
		subjects := func() []rbac.Subject {
			current := &rbac.ClusterRoleBinding{}
			Expect(k8sClient.Get(ctx, key, current)).To(Succeed())
			return current.Subjects
		}
		// No parent or namespaced children exist, so only the startup source can trigger this.
		Eventually(subjects, 30*time.Second).Should(BeEmpty())

		pm := &mon.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "platformmonitoring", Namespace: ns.Name}}
		pm.Spec.NetworkLatencyExporter = &mon.NetworkLatencyExporter{Install: true, Paused: true, Image: "example:1"}
		Expect(k8sClient.Create(ctx, pm)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(context.Background(), pm)).To(Succeed()) })
		sa := &core.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
			Name: subject.Name, Namespace: ns.Name,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(pm, mon.GroupVersion.WithKind("PlatformMonitoring"))},
		}}
		Expect(k8sClient.Create(ctx, sa)).To(Succeed())
		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pm), pm); err != nil {
				return err
			}
			pm.Status.NetworkLatencyExporterUIDs = map[string]string{"ServiceAccount/exporter": string(sa.UID)}
			return k8sClient.Status().Update(ctx, pm)
		}, 30*time.Second).Should(Succeed())
		Eventually(func() []mon.PlatformMonitoringCondition {
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(pm), pm)).To(Succeed())
			return pm.Status.Conditions
		}, 30*time.Second).Should(ContainElement(And(HaveField("Reason", nle.Reason), HaveField("Type", "Paused"))))
		Expect(k8sClient.Get(ctx, key, binding)).To(Succeed())
		binding.Annotations["monitoring.netcracker.com/network-latency-parent-uid"] = string(pm.UID)
		binding.Subjects = []rbac.Subject{subject}
		Expect(k8sClient.Update(ctx, binding)).To(Succeed())
		Consistently(subjects, time.Second).Should(HaveLen(1))
		Expect(k8sClient.Delete(ctx, sa)).To(Succeed())
		replacement := &core.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: subject.Name, Namespace: ns.Name}}
		Expect(k8sClient.Create(ctx, replacement)).To(Succeed())
		Eventually(subjects, 30*time.Second).Should(BeEmpty())
	})
})
