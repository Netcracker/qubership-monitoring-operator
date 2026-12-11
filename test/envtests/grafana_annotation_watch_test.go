//go:build envtest

package envtests

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	monv1 "github.com/Netcracker/qubership-monitoring-operator/api/v1"
	"github.com/Netcracker/qubership-monitoring-operator/controllers"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/utils"
	"github.com/go-logr/logr/funcr"
	grafv1 "github.com/grafana/grafana-operator/v5/api/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

// With periodic repair off, only the Grafana watch predicate can enqueue the PlatformMonitoring after an
// annotation edit on the Grafana CR, because such an edit changes neither generation nor labels.
var _ = Describe("Grafana CR annotation watch", Ordered, func() {
	const namespaceName = "grafana-annotation-watch"
	ctx := context.Background()
	grafanaKey := client.ObjectKey{Namespace: namespaceName, Name: utils.GrafanaComponentName}
	var stopManager context.CancelFunc
	var managerDone chan struct{}

	grafanaAnnotations := func() map[string]string {
		grafana := &grafv1.Grafana{}
		if err := k8sClient.Get(ctx, grafanaKey, grafana); err != nil {
			return nil
		}
		return grafana.GetAnnotations()
	}
	// Reconcile logs one start and one end message per pass through the reconciler's own logger.
	// Counting them tracks only this manager: the workqueue gauges are shared by every manager in
	// the process, and a stopped manager can leave them nonzero.
	var started, ended atomic.Int32
	reconcileLog := funcr.New(func(prefix, args string) {
		_, _ = fmt.Fprintln(GinkgoWriter, prefix, args)
		switch {
		case strings.Contains(args, `"msg"="Reconciliation started"`):
			started.Add(1)
		case strings.Contains(args, `"msg"="Reconciliation finished`),
			strings.Contains(args, `"msg"="Reconciliation failed`),
			strings.Contains(args, `"msg"="Grafana reconciliation is pending`):
			ended.Add(1)
		}
	}, funcr.Options{})
	// controllerIdle reports whether no pass is running. Passes that the operator's own writes
	// enqueue would otherwise repair an edit without the watch.
	controllerIdle := func() bool {
		Expect(started.Load()).To(BeNumerically(">", 0), "the reconciler must log through reconcileLog")
		return started.Load() == ended.Load()
	}
	patchGrafanaAnnotations := func(change func(map[string]string)) {
		Eventually(controllerIdle, 3*time.Minute, time.Second).Should(BeTrue())
		// A pass that is queued but not started yet leaves the counters equal for a moment.
		Consistently(controllerIdle, 5*time.Second, 100*time.Millisecond).Should(BeTrue())
		grafana := &grafv1.Grafana{}
		Expect(k8sClient.Get(ctx, grafanaKey, grafana)).To(Succeed())
		patch := client.MergeFrom(grafana.DeepCopy())
		annotations := grafana.GetAnnotations()
		change(annotations)
		grafana.SetAnnotations(annotations)
		Expect(k8sClient.Patch(ctx, grafana, patch)).To(Succeed())
	}

	BeforeAll(func() {
		// The spec controls both settings so that an exported value cannot turn off the watch under test.
		for name, value := range map[string]string{"RECONCILIATION_INTERVAL": "0", "WATCH_BASED_RECONCILE": "true"} {
			original, wasSet := os.LookupEnv(name)
			Expect(os.Setenv(name, value)).To(Succeed())
			DeferCleanup(func() {
				if wasSet {
					Expect(os.Setenv(name, original)).To(Succeed())
					return
				}
				Expect(os.Unsetenv(name)).To(Succeed())
			})
		}
		prev := utils.PrivilegedRights
		utils.PrivilegedRights = false
		DeferCleanup(func() { utils.PrivilegedRights = prev })

		ensureNamespace(namespaceName)

		// The cache sees only this namespace, so the manager ignores resources of other specs.
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{
			Scheme:     scheme.Scheme,
			Metrics:    metricsserver.Options{BindAddress: "0"},
			Cache:      cache.Options{DefaultNamespaces: map[string]cache.Config{namespaceName: {}}},
			Controller: ctrlconfig.Controller{SkipNameValidation: ptr.To(true)},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect((&controllers.PlatformMonitoringReconciler{
			Client:          mgr.GetClient(),
			Scheme:          mgr.GetScheme(),
			Log:             reconcileLog,
			Config:          cfg,
			DiscoveryClient: discoveryClient,
		}).SetupWithManager(mgr)).To(Succeed())

		var managerCtx context.Context
		managerCtx, stopManager = context.WithCancel(context.Background())
		managerDone = make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(managerDone)
			_ = mgr.Start(managerCtx)
		}()

		resource := &monv1.PlatformMonitoring{}
		Expect(yaml.NewYAMLOrJSONDecoder(utils.MustAssetReader(assets, "assets/platformmonitoring.yaml"), 100).Decode(resource)).To(Succeed())
		resource.SetNamespace(namespaceName)
		// The asset's Alertmanager NodePort belongs to the Reconcile specs.
		resource.Spec.AlertManager.Port = 30905
		resource.Spec.Grafana.Annotations = map[string]string{"example.com/edited": "v", "example.com/empty": ""}
		Expect(k8sClient.Create(ctx, resource)).To(Succeed())

		Eventually(grafanaAnnotations, 3*time.Minute, time.Second).Should(And(
			HaveKeyWithValue("example.com/edited", "v"),
			HaveKeyWithValue("example.com/empty", ""),
		))
		// A failed or pending cycle requeues on its own and would repair drift without the watch.
		Eventually(func() []monv1.PlatformMonitoringCondition {
			pm := &monv1.PlatformMonitoring{}
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(resource), pm)).To(Succeed())
			return pm.Status.Conditions
		}, 3*time.Minute, time.Second).Should(ContainElement(And(
			HaveField("Type", "Successful"),
			HaveField("Reason", "ReconcileCycleStatus"),
		)))
	})

	AfterAll(func() {
		if stopManager != nil {
			stopManager()
			// The suite cannot stop the API server while the manager still holds watches.
			Eventually(managerDone, 2*time.Minute).Should(BeClosed())
		}
	})

	It("restores an edited managed annotation", func() {
		patchGrafanaAnnotations(func(a map[string]string) { a["example.com/edited"] = "changed" })
		Eventually(grafanaAnnotations, 2*time.Minute, time.Second).Should(HaveKeyWithValue("example.com/edited", "v"))
	})

	It("restores a deleted managed annotation whose configured value is empty", func() {
		patchGrafanaAnnotations(func(a map[string]string) { delete(a, "example.com/empty") })
		Eventually(grafanaAnnotations, 2*time.Minute, time.Second).Should(HaveKeyWithValue("example.com/empty", ""))
	})
})
