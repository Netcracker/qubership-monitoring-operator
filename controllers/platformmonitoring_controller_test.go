package controllers

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	monv1 "github.com/Netcracker/qubership-monitoring-operator/api/v1"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/grafana"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/networklatencyexporter"
	vmetricsv1b1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/go-logr/logr"
	grafv1 "github.com/grafana/grafana-operator/v5/api/v1beta1"
	promv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	v1beta1ext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/discovery/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestRequestsForGrafanaExtraVarsSameNamespace(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, monv1.AddToScheme(scheme))
	reconciler := &PlatformMonitoringReconciler{Client: clientfake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&monv1.PlatformMonitoring{
			ObjectMeta: metav1.ObjectMeta{Name: "pm", Namespace: "monitoring"},
		},
		&monv1.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "other"}},
	).Build()}

	requests := reconciler.requestsForPlatformMonitorings(context.Background(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "grafana-extra-vars-secret", Namespace: "monitoring"},
	})

	assert.Equal(t, []reconcile.Request{{NamespacedName: types.NamespacedName{
		Name: "pm", Namespace: "monitoring",
	}}}, requests)
}

func TestIsGrafanaPendingForDatasourceMigration(t *testing.T) {
	t.Parallel()

	assert.True(t, isGrafanaPending(
		fmt.Errorf("wrap: %w", grafana.ErrDatasourceMigrationPending)))
}

func TestIsGrafanaPendingForAdminPasswordSync(t *testing.T) {
	t.Parallel()

	assert.True(t, isGrafanaPending(
		fmt.Errorf("wrap: %w", grafana.ErrAdminPasswordSyncPending)))
}

func TestIsGrafanaPendingFalseForOrdinaryError(t *testing.T) {
	t.Parallel()

	assert.False(t, isGrafanaPending(
		fmt.Errorf("listing Grafana datasources for migration: boom")))
}

func TestRequestsForGrafanaExtraVars(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, monv1.AddToScheme(scheme))
	reconciler := &PlatformMonitoringReconciler{Client: clientfake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&monv1.PlatformMonitoring{
			ObjectMeta: metav1.ObjectMeta{Name: "custom", Namespace: "monitoring"},
			Spec: monv1.PlatformMonitoringSpec{Grafana: &monv1.Grafana{
				Namespace: "grafana",
			}},
		},
		&monv1.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "other"}},
	).Build()}

	requests := reconciler.requestsForPlatformMonitorings(context.Background(), &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "grafana-extra-vars", Namespace: "grafana"},
	})

	assert.Equal(t, []reconcile.Request{{NamespacedName: types.NamespacedName{
		Name: "custom", Namespace: "monitoring",
	}}}, requests)
}

func TestRequestsForGrafanaExtraVarsReturnsNoRequestsWhenListFails(t *testing.T) {
	reconciler := &PlatformMonitoringReconciler{
		Client: clientfake.NewClientBuilder().WithScheme(runtime.NewScheme()).Build(),
		Log:    logr.Discard(),
	}

	requests := reconciler.requestsForPlatformMonitorings(context.Background(), &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "grafana-extra-vars", Namespace: "grafana"},
	})

	assert.Empty(t, requests)
}

func TestRequestsForGrafanaSecretMapsOwnerlessAdminSecret(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, monv1.AddToScheme(scheme))
	reconciler := &PlatformMonitoringReconciler{Client: clientfake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&monv1.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "monitoring"}},
		&monv1.PlatformMonitoring{
			ObjectMeta: metav1.ObjectMeta{Name: "custom", Namespace: "monitoring"},
			Spec:       monv1.PlatformMonitoringSpec{Grafana: &monv1.Grafana{Name: "custom-grafana"}},
		},
		&monv1.PlatformMonitoring{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "other"}},
	).Build()}
	request := func(name string) reconcile.Request {
		return reconcile.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: "monitoring"}}
	}

	tests := []struct {
		name   string
		secret string
		want   []reconcile.Request
	}{
		{name: "default admin Secret", secret: "grafana-admin-credentials", want: []reconcile.Request{request("default")}},
		{name: "custom admin Secret", secret: "custom-grafana-admin-credentials", want: []reconcile.Request{request("custom")}},
		{name: "extra-vars Secret", secret: "grafana-extra-vars-secret",
			want: []reconcile.Request{request("custom"), request("default")}},
		{name: "unrelated admin Secret", secret: "unknown-admin-credentials", want: []reconcile.Request{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Helm creates the admin Secret without an owner reference.
			requests := reconciler.requestsForGrafanaSecret(context.Background(), &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: tt.secret, Namespace: "monitoring"},
			})
			assert.ElementsMatch(t, tt.want, requests)
		})
	}
}

func TestIsGrafanaSecretCandidate(t *testing.T) {
	assert.True(t, isGrafanaSecretCandidate(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "grafana-extra-vars-secret"}}))
	assert.True(t, isGrafanaSecretCandidate(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "grafana-admin-credentials"}}))
	assert.True(t, isGrafanaSecretCandidate(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "custom-admin-credentials"}}))
	assert.False(t, isGrafanaSecretCandidate(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "grafana-tls"}}))
}

func TestGrafanaExtraVarsResourcePredicates(t *testing.T) {
	assert.True(t, isGrafanaExtraVarsConfigMap(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "grafana-extra-vars"}}))
	assert.False(t, isGrafanaExtraVarsConfigMap(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "grafana-extra-vars-secret"}}))
	assert.True(t, isGrafanaExtraVarsSecret(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "grafana-extra-vars-secret"}}))
	assert.False(t, isGrafanaExtraVarsSecret(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "grafana-extra-vars"}}))
}

type countingStatusWriter struct {
	client.SubResourceWriter
	updates int
}

func (w *countingStatusWriter) Update(
	ctx context.Context,
	obj client.Object,
	opts ...client.SubResourceUpdateOption,
) error {
	w.updates++
	return w.SubResourceWriter.Update(ctx, obj, opts...)
}

type statusCountingClient struct {
	client.Client
	statusWriter *countingStatusWriter
}

func newStatusCountingClient(delegate client.Client) *statusCountingClient {
	return &statusCountingClient{
		Client: delegate,
		statusWriter: &countingStatusWriter{
			SubResourceWriter: delegate.Status(),
		},
	}
}

func (c *statusCountingClient) Status() client.SubResourceWriter {
	return c.statusWriter
}

func TestPrepareStatusForUpdatePreservesTransitionTime(t *testing.T) {
	const transitionTime = "2026-08-11 12:00:00 +0000 UTC"

	tests := []struct {
		name        string
		oldMessage  string
		newMessage  string
		wantChanged bool
	}{
		{
			name:        "unchanged condition",
			oldMessage:  "Monitoring service reconcile cycle succeeded",
			newMessage:  "Monitoring service reconcile cycle succeeded",
			wantChanged: false,
		},
		{
			name:        "message-only update",
			oldMessage:  "Old diagnostic details",
			newMessage:  "New diagnostic details",
			wantChanged: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resource := &monv1.PlatformMonitoring{
				Status: monv1.PlatformMonitoringStatus{
					Conditions: []monv1.PlatformMonitoringCondition{{
						Type:               "Successful",
						Status:             "True",
						Reason:             "ReconcileCycleStatus",
						Message:            tt.oldMessage,
						LastTransitionTime: transitionTime,
					}},
				},
			}
			reconciler := &PlatformMonitoringReconciler{}

			changed := reconciler.prepareStatusForUpdate(
				resource,
				"Successful",
				"True",
				"ReconcileCycleStatus",
				tt.newMessage,
			)

			assert.Equal(t, tt.wantChanged, changed)
			assert.Equal(t, tt.newMessage, resource.Status.Conditions[0].Message)
			assert.Equal(t, transitionTime, resource.Status.Conditions[0].LastTransitionTime)
		})
	}
}

func TestPrepareStatusForUpdateAdvancesTransitionTime(t *testing.T) {
	const transitionTime = "2026-08-11 12:00:00 +0000 UTC"

	tests := []struct {
		name      string
		oldType   string
		newType   string
		oldStatus string
		newStatus string
		oldTime   string
	}{
		{
			name:      "type transition",
			oldType:   "Successful",
			newType:   "Failed",
			oldStatus: "True",
			newStatus: "True",
			oldTime:   transitionTime,
		},
		{
			name:      "status transition",
			oldType:   "Successful",
			newType:   "Successful",
			oldStatus: "False",
			newStatus: "True",
			oldTime:   transitionTime,
		},
		{
			name:      "missing transition time",
			oldType:   "Successful",
			newType:   "Successful",
			oldStatus: "True",
			newStatus: "True",
			oldTime:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resource := &monv1.PlatformMonitoring{
				Status: monv1.PlatformMonitoringStatus{
					Conditions: []monv1.PlatformMonitoringCondition{{
						Type:               tt.oldType,
						Status:             tt.oldStatus,
						Reason:             "ReconcileCycleStatus",
						Message:            "Monitoring service reconcile cycle completed",
						LastTransitionTime: tt.oldTime,
					}},
				},
			}
			reconciler := &PlatformMonitoringReconciler{}

			changed := reconciler.prepareStatusForUpdate(
				resource,
				tt.newType,
				tt.newStatus,
				"ReconcileCycleStatus",
				"Monitoring service reconcile cycle completed",
			)

			assert.True(t, changed)
			assert.NotEmpty(t, resource.Status.Conditions[0].LastTransitionTime)
			assert.NotEqual(t, tt.oldTime, resource.Status.Conditions[0].LastTransitionTime)
		})
	}
}

func TestHasFailedComponentConditionIgnoresCycleCondition(t *testing.T) {
	tests := []struct {
		name       string
		conditions []monv1.PlatformMonitoringCondition
		want       bool
	}{
		{
			name: "aggregate failure only",
			conditions: []monv1.PlatformMonitoringCondition{{
				Type:   "Failed",
				Reason: "ReconcileCycleStatus",
			}},
			want: false,
		},
		{
			name: "component failure",
			conditions: []monv1.PlatformMonitoringCondition{{
				Type:   "Failed",
				Reason: "ReconcilePrometheusStatus",
			}},
			want: true,
		},
		{
			name: "successful component condition",
			conditions: []monv1.PlatformMonitoringCondition{{
				Type:   "Successful",
				Reason: "ReconcilePrometheusStatus",
			}},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, hasFailedComponentCondition(tt.conditions))
		})
	}
}

func TestReconcileStatusWrites(t *testing.T) {
	const transitionTime = "2026-08-11 12:00:00 +0000 UTC"

	tests := []struct {
		name               string
		generation         int64
		observedGeneration int64
		wantUpdates        int
	}{
		{
			name:               "idle observed generation",
			generation:         1,
			observedGeneration: 1,
			wantUpdates:        0,
		},
		{
			name:               "new generation",
			generation:         2,
			observedGeneration: 1,
			wantUpdates:        2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resource := &monv1.PlatformMonitoring{
				ObjectMeta: metav1.ObjectMeta{
					Name:       "monitoring",
					Namespace:  "monitoring",
					Generation: tt.generation,
				},
				Status: monv1.PlatformMonitoringStatus{
					ObservedGeneration: tt.observedGeneration,
					Conditions: []monv1.PlatformMonitoringCondition{{
						Type:               "Successful",
						Status:             "True",
						Reason:             "ReconcileCycleStatus",
						Message:            "Monitoring service reconcile cycle succeeded",
						LastTransitionTime: transitionTime,
					}},
				},
			}
			reconciler, countingClient := newStatusTestReconciler(t, resource)

			result, err := reconciler.Reconcile(
				context.Background(),
				ctrl.Request{NamespacedName: types.NamespacedName{Name: resource.Name, Namespace: resource.Namespace}},
			)

			require.NoError(t, err)
			assert.Equal(t, time.Hour, result.RequeueAfter)
			assert.Equal(t, tt.wantUpdates, countingClient.statusWriter.updates)

			stored := &monv1.PlatformMonitoring{}
			require.NoError(t, countingClient.Get(
				context.Background(),
				client.ObjectKeyFromObject(resource),
				stored,
			))
			assert.Equal(t, tt.generation, stored.Status.ObservedGeneration)
			assert.Equal(t, "Successful", stored.Status.Conditions[0].Type)
			if tt.wantUpdates == 0 {
				assert.Equal(t, transitionTime, stored.Status.Conditions[0].LastTransitionTime)
			}
		})
	}
}

func TestReconcileGrafanaDatasourceMigrationPending(t *testing.T) {
	resource := &monv1.PlatformMonitoring{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "monitoring",
			Namespace:  "monitoring",
			Generation: 2,
		},
		Spec: monv1.PlatformMonitoringSpec{
			Grafana: &monv1.Grafana{
				Operator: monv1.GrafanaOperator{Paused: true},
			},
		},
		Status: monv1.PlatformMonitoringStatus{
			ObservedGeneration: 1,
			Conditions: []monv1.PlatformMonitoringCondition{
				{
					Type:               "Failed",
					Status:             "False",
					Reason:             "ReconcileGrafanaStatus",
					Message:            "Grafana reconcile cycle failed",
					LastTransitionTime: "2026-08-11 12:00:00 +0000 UTC",
				},
				{
					Type:               "Successful",
					Status:             "True",
					Reason:             "ReconcileCycleStatus",
					Message:            "Monitoring service reconcile cycle succeeded",
					LastTransitionTime: "2026-08-11 12:00:00 +0000 UTC",
				},
			},
		},
	}
	legacyDatasource := &unstructured.Unstructured{}
	legacyDatasource.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   "integreatly.org",
		Version: "v1alpha1",
		Kind:    "GrafanaDataSource",
	})
	legacyDatasource.SetName("platform-monitoring-prometheus")
	legacyDatasource.SetNamespace("monitoring")

	reconciler, countingClient := newStatusTestReconciler(t, resource, legacyDatasource)
	reconciler.Config.Host = "https://kube.example.invalid"
	reconciler.Config.Transport = kubeAPINotFoundTransport{}

	result, err := reconciler.Reconcile(
		context.Background(),
		ctrl.Request{NamespacedName: client.ObjectKeyFromObject(resource)},
	)

	require.NoError(t, err)
	assert.Equal(t, 10*time.Second, result.RequeueAfter)
	assert.False(t, result.Requeue)
	assert.Equal(t, 2, countingClient.statusWriter.updates)

	stored := &monv1.PlatformMonitoring{}
	require.NoError(t, countingClient.Get(context.Background(), client.ObjectKeyFromObject(resource), stored))
	require.Len(t, stored.Status.Conditions, 1)
	assert.Equal(t, "ReconcileCycleStatus", stored.Status.Conditions[0].Reason)
	assert.Equal(t, "In progress", stored.Status.Conditions[0].Type)
	assert.Equal(t, "False", stored.Status.Conditions[0].Status)
	assert.Equal(t, int64(2), stored.Status.ObservedGeneration)
}

type kubeAPINotFoundTransport struct{}

func (kubeAPINotFoundTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	const body = `{"kind":"Status","apiVersion":"v1","metadata":{},"status":"Failure","message":"not found","reason":"NotFound","code":404}`
	response := &http.Response{
		StatusCode: http.StatusNotFound,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    request,
	}
	response.Header.Set("Content-Type", "application/json")
	return response, nil
}

func TestReconcileStatusRecoversFromPriorFailure(t *testing.T) {
	resource := &monv1.PlatformMonitoring{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "monitoring",
			Namespace:  "monitoring",
			Generation: 1,
		},
		Status: monv1.PlatformMonitoringStatus{
			ObservedGeneration: 1,
			Conditions: []monv1.PlatformMonitoringCondition{
				{
					Type:               "Failed",
					Status:             "False",
					Reason:             "ReconcilePrometheusStatus",
					Message:            "Prometheus reconcile cycle failed",
					LastTransitionTime: "2026-08-11 12:00:00 +0000 UTC",
				},
				{
					Type:               "Failed",
					Status:             "False",
					Reason:             "ReconcileCycleStatus",
					Message:            "Monitoring service reconcile cycle failed",
					LastTransitionTime: "2026-08-11 12:00:00 +0000 UTC",
				},
			},
		},
	}
	reconciler, countingClient := newStatusTestReconciler(t, resource)

	result, err := reconciler.Reconcile(
		context.Background(),
		ctrl.Request{NamespacedName: client.ObjectKeyFromObject(resource)},
	)

	require.NoError(t, err)
	assert.Equal(t, time.Hour, result.RequeueAfter)
	assert.Equal(t, 1, countingClient.statusWriter.updates)

	stored := &monv1.PlatformMonitoring{}
	require.NoError(t, countingClient.Get(context.Background(), client.ObjectKeyFromObject(resource), stored))
	require.Len(t, stored.Status.Conditions, 1)
	assert.Equal(t, "ReconcileCycleStatus", stored.Status.Conditions[0].Reason)
	assert.Equal(t, "Successful", stored.Status.Conditions[0].Type)
	assert.Equal(t, "True", stored.Status.Conditions[0].Status)
}

func TestReconcileInvalidIntervalRunsComponents(t *testing.T) {
	resource := &monv1.PlatformMonitoring{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "monitoring",
			Namespace:  "monitoring",
			Generation: 1,
		},
		Spec: monv1.PlatformMonitoringSpec{
			KubernetesMonitors: map[string]monv1.Monitor{
				"apiserverServiceMonitor": {Install: ptr.To(false)},
			},
		},
		Status: monv1.PlatformMonitoringStatus{
			ObservedGeneration: 1,
			Conditions: []monv1.PlatformMonitoringCondition{{
				Type:               "Successful",
				Status:             "True",
				Reason:             "ReconcileCycleStatus",
				Message:            "Monitoring service reconcile cycle succeeded",
				LastTransitionTime: "2026-08-11 12:00:00 +0000 UTC",
			}},
		},
	}
	staleServiceMonitor := &promv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{
		Name:      "monitoring-kube-apiserver-service-monitor",
		Namespace: "monitoring",
	}}
	reconciler, countingClient := newStatusTestReconciler(t, resource, staleServiceMonitor)
	t.Setenv("RECONCILIATION_INTERVAL", "invalid")

	_, err := reconciler.Reconcile(
		context.Background(),
		ctrl.Request{NamespacedName: client.ObjectKeyFromObject(resource)},
	)

	require.Error(t, err)
	assert.ErrorContains(t, err, "invalid syntax")
	assert.Equal(t, 1, countingClient.statusWriter.updates)

	deleted := &promv1.ServiceMonitor{}
	err = countingClient.Get(context.Background(), client.ObjectKeyFromObject(staleServiceMonitor), deleted)
	assert.True(t, apierrors.IsNotFound(err))

	stored := &monv1.PlatformMonitoring{}
	require.NoError(t, countingClient.Get(context.Background(), client.ObjectKeyFromObject(resource), stored))
	assert.Equal(t, int64(1), stored.Status.ObservedGeneration)
	require.Len(t, stored.Status.Conditions, 1)
	assert.Equal(t, "In progress", stored.Status.Conditions[0].Type)
}

func newStatusTestReconciler(
	t *testing.T,
	objects ...client.Object,
) (*PlatformMonitoringReconciler, *statusCountingClient) {
	t.Helper()
	t.Setenv("LOG_LEVEL", "error")

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, monv1.AddToScheme(scheme))
	require.NoError(t, promv1.AddToScheme(scheme))
	require.NoError(t, grafv1.AddToScheme(scheme))
	require.NoError(t, vmetricsv1b1.AddToScheme(scheme))
	require.NoError(t, v1beta1ext.AddToScheme(scheme))
	baseClient := clientfake.NewClientBuilder().
		WithScheme(scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if obj.GetUID() == "" {
					obj.SetUID(uuid.NewUUID())
				}
				return c.Create(ctx, obj, opts...)
			},
		}).
		WithStatusSubresource(&monv1.PlatformMonitoring{}).
		WithObjects(objects...).
		Build()
	countingClient := newStatusCountingClient(baseClient)

	return &PlatformMonitoringReconciler{
		Client: countingClient,
		Log:    logr.Discard(),
		Scheme: scheme,
		Config: &rest.Config{},
		DiscoveryClient: &fake.FakeDiscovery{
			Fake:               &k8stesting.Fake{},
			FakedServerVersion: &version.Info{Major: "1", Minor: "30"},
		},
	}, countingClient
}

func TestReconcileNetworkLatencyExporterLifecycle(t *testing.T) {
	ctx := t.Context()
	t.Setenv("NETWORK_LATENCY_EXPORTER_PRIVILEGED_SHA256", "")
	t.Setenv("RECONCILIATION_INTERVAL", "3600")
	pm := &monv1.PlatformMonitoring{
		ObjectMeta: metav1.ObjectMeta{Name: "platformmonitoring", Namespace: "monitoring", UID: "monitoring-id", Generation: 1},
		Spec: monv1.PlatformMonitoringSpec{NetworkLatencyExporter: &monv1.NetworkLatencyExporter{
			Install: true, Name: "latency", Image: "example/latency:1",
			ServiceMonitor: &monv1.NetworkLatencyServiceMonitor{Enabled: true},
		}},
	}
	r, c := newStatusTestReconciler(t, pm)
	r.APIReader = c
	r.DiscoveryClient.(*fake.FakeDiscovery).Resources = []*metav1.APIResourceList{{
		GroupVersion: promv1.SchemeGroupVersion.String(),
		APIResources: []metav1.APIResource{{Kind: "ServiceMonitor", Name: "servicemonitors"}},
	}}
	key := client.ObjectKeyFromObject(pm)
	child := client.ObjectKey{Namespace: pm.Namespace, Name: "latency"}
	reconcile := func(want string) {
		t.Helper()
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)
		pm = &monv1.PlatformMonitoring{}
		require.NoError(t, c.Get(ctx, key, pm))
		_, condition := r.getCondition(pm, networklatencyexporter.Reason)
		if want == "" {
			require.Nil(t, condition)
			return
		}
		require.NotNil(t, condition)
		require.Equal(t, want, condition.Type, condition.Message)
	}
	reconcile("NoTargets")
	ds := &appsv1.DaemonSet{}
	require.NoError(t, c.Get(ctx, child, ds))
	require.True(t, metav1.IsControlledBy(ds, pm))
	ds.Status = appsv1.DaemonSetStatus{ObservedGeneration: ds.Generation, DesiredNumberScheduled: 1}
	require.NoError(t, c.Status().Update(ctx, ds))
	reconcile("Progressing")
	require.NoError(t, c.Get(ctx, child, ds))
	ds.Status.UpdatedNumberScheduled, ds.Status.NumberReady, ds.Status.NumberAvailable = 1, 1, 1
	require.NoError(t, c.Status().Update(ctx, ds))
	reconcile("Ready")
	pm.Spec.NetworkLatencyExporter.Paused = true
	require.NoError(t, c.Update(ctx, pm))
	reconcile("Paused")
	require.NoError(t, c.Get(ctx, child, ds))
	pm.Spec.NetworkLatencyExporter = nil
	require.NoError(t, c.Update(ctx, pm))
	reconcile("")
	for _, obj := range []client.Object{&appsv1.DaemonSet{}, &corev1.Service{}, &corev1.ServiceAccount{}, &promv1.ServiceMonitor{}} {
		require.True(t, apierrors.IsNotFound(c.Get(ctx, child, obj)), "expected removal of %T", obj)
	}
}

func TestReconcileWatchNamespace(t *testing.T) {
	ctx := t.Context()
	r, c := newStatusTestReconciler(t)
	// An SCC outside the cache can still enqueue its annotated owner.
	scc := &unstructured.Unstructured{}
	scc.SetAnnotations(map[string]string{
		nodeExporterSCCOwnerNameAnnotation:      "platformmonitoring",
		nodeExporterSCCOwnerNamespaceAnnotation: "installation-b",
	})
	requests := r.mapSecurityContextConstraintsToPlatformMonitorings(ctx, scc)
	require.Len(t, requests, 1)
	req := requests[0]
	require.Equal(t, "installation-b", req.Namespace)

	read := fmt.Errorf("direct parent read")
	var reads int
	r.APIReader = interceptor.NewClient(c.Client.(client.WithWatch), interceptor.Funcs{
		Get: func(_ context.Context, _ client.WithWatch, key client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			reads++
			require.Equal(t, req.NamespacedName, key)
			return read
		},
	})
	t.Setenv("WATCH_NAMESPACE", "installation-a")
	result, err := r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, ctrl.Result{}, result)
	require.Zero(t, reads)

	for _, ns := range []string{"installation-b", ""} {
		t.Setenv("WATCH_NAMESPACE", ns)
		_, err = r.Reconcile(ctx, req)
		require.ErrorIs(t, err, read, "WATCH_NAMESPACE=%q", ns)
	}
}

func TestDeletedExporterParentRetriesRevocation(t *testing.T) {
	ctx := t.Context()
	name := "monitoring-latency"
	t.Setenv("NETWORK_LATENCY_EXPORTER_BINDING", name)
	binding := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: map[string]string{
			"monitoring.netcracker.com/network-latency-account":    "monitoring/platformmonitoring/latency",
			"monitoring.netcracker.com/network-latency-parent-uid": "old-uid",
		}},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: name},
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: "monitoring", Name: "latency"}},
	}
	r, c := newStatusTestReconciler(t, binding)
	r.APIReader = c
	r.Client = interceptor.NewClient(c.Client.(client.WithWatch), interceptor.Funcs{
		Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
			return fmt.Errorf("temporary binding error")
		},
	})
	t.Setenv("WATCH_BASED_RECONCILE", "false")
	t.Setenv("WATCH_NAMESPACE", "monitoring")
	queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[ctrl.Request]())
	defer queue.ShutDown()
	require.NoError(t, enqueueExporterParent(ctx, queue))
	require.Equal(t, 1, queue.Len())
	req, shutdown := queue.Get()
	require.False(t, shutdown)
	defer queue.Done(req)
	_, err := r.Reconcile(ctx, req)
	require.ErrorContains(t, err, "temporary binding error")
	r.Client = c
	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(binding), binding))
	require.Empty(t, binding.Subjects)
	binding.Annotations = nil
	binding.Subjects = []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: "monitoring", Name: "external"}}
	require.NoError(t, c.Update(ctx, binding))
	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(binding), binding))
	require.Len(t, binding.Subjects, 1)
	require.Equal(t, "external", binding.Subjects[0].Name)
}
