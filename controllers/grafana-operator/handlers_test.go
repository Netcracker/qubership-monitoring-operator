package grafana_operator

import (
	"context"
	"testing"

	monv1 "github.com/Netcracker/qubership-monitoring-operator/api/v1"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/utils"
	grafv1 "github.com/grafana/grafana-operator/v5/api/v1beta1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	fakediscovery "k8s.io/client-go/discovery/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const testDashboardAsset = "home-dashboard.yaml"

func testPlatformMonitoring() *monv1.PlatformMonitoring {
	return &monv1.PlatformMonitoring{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "platformmonitoring",
			Namespace: "monitoring",
			UID:       types.UID("platform-monitoring-uid"),
		},
		Spec: monv1.PlatformMonitoringSpec{
			Grafana: &monv1.Grafana{},
		},
	}
}

func newGrafanaDashboardTestReconciler(t *testing.T, objs ...client.Object) *GrafanaOperatorReconciler {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, monv1.AddToScheme(scheme))
	require.NoError(t, grafv1.AddToScheme(scheme))
	return &GrafanaOperatorReconciler{
		ComponentReconciler: &utils.ComponentReconciler{
			Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build(),
			Scheme: scheme,
			Log:    utils.Logger("grafanaoperator_dashboard_test"),
		},
	}
}

func TestHandleGrafanaDashboardCreate(t *testing.T) {
	cr := testPlatformMonitoring()
	desired, err := grafanaDashboard(cr, testDashboardAsset)
	require.NoError(t, err)

	r := newGrafanaDashboardTestReconciler(t, cr)
	require.NoError(t, r.handleGrafanaDashboard(testDashboardAsset, cr))

	got := &grafv1.GrafanaDashboard{}
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(desired), got))
	assert.Equal(t, desired.Name, got.Name)
	assert.False(t, got.Spec.AllowCrossNamespaceImport)
	assert.Equal(t, desired.Spec.ResyncPeriod, got.Spec.ResyncPeriod)
}

func TestHandleGrafanaDashboardDoesNotRetryBadRequest(t *testing.T) {
	cr := testPlatformMonitoring()
	r := newGrafanaDashboardTestReconciler(t, cr)
	c, ok := r.Client.(client.WithWatch)
	require.True(t, ok)

	badRequest := apierrors.NewBadRequest("Invalid dashboard")
	var attempts int
	r.Client = interceptor.NewClient(c, interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			attempts++
			return badRequest
		},
	})

	err := r.handleGrafanaDashboard(testDashboardAsset, cr)
	assert.ErrorIs(t, err, badRequest)
	assert.Equal(t, 1, attempts)
}

func TestHandleGrafanaDashboardSkipsNoOpUpdate(t *testing.T) {
	cr := testPlatformMonitoring()
	desired, err := grafanaDashboard(cr, testDashboardAsset)
	require.NoError(t, err)
	desired.ResourceVersion = "1"

	r := newGrafanaDashboardTestReconciler(t, cr, desired.DeepCopy())
	require.NoError(t, r.handleGrafanaDashboard(testDashboardAsset, cr))

	got := &grafv1.GrafanaDashboard{}
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(desired), got))
	assert.Equal(t, "1", got.ResourceVersion, "no-op reconcile must not bump resourceVersion")
}

func TestHandleGrafanaDashboardUpdatesChangedSpec(t *testing.T) {
	cr := testPlatformMonitoring()
	desired, err := grafanaDashboard(cr, testDashboardAsset)
	require.NoError(t, err)

	stale := desired.DeepCopy()
	stale.ResourceVersion = "1"
	stale.Spec.AllowCrossNamespaceImport = true
	stale.Spec.ResyncPeriod = metav1.Duration{Duration: desired.Spec.ResyncPeriod.Duration * 2}

	r := newGrafanaDashboardTestReconciler(t, cr, stale)
	require.NoError(t, r.handleGrafanaDashboard(testDashboardAsset, cr))

	got := &grafv1.GrafanaDashboard{}
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(desired), got))
	assert.True(t, got.Spec.AllowCrossNamespaceImport)
	assert.Equal(t, desired.Spec.ResyncPeriod, got.Spec.ResyncPeriod)
	assert.NotEqual(t, "1", got.ResourceVersion, "spec change must trigger Update")
}

func TestHandleGrafanaDashboardRetriesCompetingCreate(t *testing.T) {
	cr := testPlatformMonitoring()
	desired, err := grafanaDashboard(cr, testDashboardAsset)
	require.NoError(t, err)

	converted := desired.DeepCopy()
	converted.Spec.AllowCrossNamespaceImport = true
	converted.Spec.ResyncPeriod.Duration *= 2
	r := newGrafanaDashboardTestReconciler(t, cr)
	c, ok := r.Client.(client.WithWatch)
	require.True(t, ok)
	r.Client = interceptor.NewClient(c, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			// The converter creates the dashboard after the handler reads it and before it writes.
			require.NoError(t, c.Create(ctx, converted))
			err := c.Create(ctx, obj, opts...)
			require.True(t, apierrors.IsAlreadyExists(err))
			return err
		},
	})

	require.NoError(t, r.handleGrafanaDashboard(testDashboardAsset, cr))
	got := &grafv1.GrafanaDashboard{}
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(desired), got))
	assert.True(t, got.Spec.AllowCrossNamespaceImport)
	assert.Equal(t, desired.Spec.ResyncPeriod, got.Spec.ResyncPeriod)
}

func TestHandleGrafanaDashboardRetriesUpdateConflict(t *testing.T) {
	cr := testPlatformMonitoring()
	desired, err := grafanaDashboard(cr, testDashboardAsset)
	require.NoError(t, err)

	stale := desired.DeepCopy()
	stale.Spec.ResyncPeriod.Duration *= 2
	r := newGrafanaDashboardTestReconciler(t, cr, stale)
	c, ok := r.Client.(client.WithWatch)
	require.True(t, ok)
	var attempts int
	r.Client = interceptor.NewClient(c, interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			attempts++
			if attempts == 1 {
				// Advance the resource version after the handler reads the dashboard.
				current := &grafv1.GrafanaDashboard{}
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), current))
				current.Spec.AllowCrossNamespaceImport = true
				require.NoError(t, c.Update(ctx, current))
				err := c.Update(ctx, obj, opts...)
				require.True(t, apierrors.IsConflict(err))
				return err
			}
			return c.Update(ctx, obj, opts...)
		},
	})

	require.NoError(t, r.handleGrafanaDashboard(testDashboardAsset, cr))
	assert.Equal(t, 2, attempts)
	got := &grafv1.GrafanaDashboard{}
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(desired), got))
	assert.True(t, got.Spec.AllowCrossNamespaceImport)
	assert.Equal(t, desired.Spec.ResyncPeriod, got.Spec.ResyncPeriod)
}

func TestHandleGrafanaDashboardUpdatesChangedLabels(t *testing.T) {
	cr := testPlatformMonitoring()
	desired, err := grafanaDashboard(cr, testDashboardAsset)
	require.NoError(t, err)

	stale := desired.DeepCopy()
	stale.ResourceVersion = "1"
	labels := stale.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels["test.example.com/stale"] = "true"
	stale.SetLabels(labels)

	r := newGrafanaDashboardTestReconciler(t, cr, stale)
	require.NoError(t, r.handleGrafanaDashboard(testDashboardAsset, cr))

	got := &grafv1.GrafanaDashboard{}
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(desired), got))
	assert.Equal(t, desired.GetLabels(), got.GetLabels())
	assert.NotEqual(t, "1", got.ResourceVersion, "label change must trigger Update")
}

func newGrafanaOperatorWorkloadTestReconciler(t *testing.T, objs ...client.Object) *GrafanaOperatorReconciler {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, monv1.AddToScheme(scheme))
	require.NoError(t, grafv1.AddToScheme(scheme))
	require.NoError(t, appsv1.AddToScheme(scheme))
	require.NoError(t, rbacv1.AddToScheme(scheme))
	return &GrafanaOperatorReconciler{
		ComponentReconciler: &utils.ComponentReconciler{
			Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build(),
			Scheme: scheme,
			Dc:     &fakediscovery.FakeDiscovery{Fake: &k8stesting.Fake{}},
			Log:    utils.Logger("grafanaoperator_skip_test"),
		},
	}
}

func TestHandleClusterRoleSkipsNoOpUpdate(t *testing.T) {
	cr := testPlatformMonitoring()
	desired, err := grafanaOperatorClusterRole(cr)
	require.NoError(t, err)
	desired.ResourceVersion = "1"

	r := newGrafanaOperatorWorkloadTestReconciler(t, cr, desired.DeepCopy())
	require.NoError(t, r.handleClusterRole(cr))

	got := &rbacv1.ClusterRole{}
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(desired), got))
	assert.Equal(t, "1", got.ResourceVersion, "no-op reconcile must not bump resourceVersion")
}

func TestHandleDeploymentSkipsNoOpUpdateWithPreservedSelector(t *testing.T) {
	cr := testPlatformMonitoring()
	desired, err := grafanaOperatorDeployment(cr, false)
	require.NoError(t, err)
	desired.ResourceVersion = "1"

	r := newGrafanaOperatorWorkloadTestReconciler(t, cr, desired.DeepCopy())
	require.NoError(t, r.handleDeployment(cr))

	got := &appsv1.Deployment{}
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(desired), got))
	assert.Equal(t, "1", got.ResourceVersion, "no-op reconcile must not bump resourceVersion")
	assert.Equal(t, desired.Spec.Selector, got.Spec.Selector)
}

func TestHandleDeploymentUpdatesChangedImage(t *testing.T) {
	cr := testPlatformMonitoring()
	desired, err := grafanaOperatorDeployment(cr, false)
	require.NoError(t, err)
	live := desired.DeepCopy()
	live.ResourceVersion = "1"
	require.NotEmpty(t, live.Spec.Template.Spec.Containers)
	live.Spec.Template.Spec.Containers[0].Image = "stale:old"

	r := newGrafanaOperatorWorkloadTestReconciler(t, cr, live)
	require.NoError(t, r.handleDeployment(cr))

	got := &appsv1.Deployment{}
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(desired), got))
	assert.NotEqual(t, "1", got.ResourceVersion, "image change must trigger Update")
	require.NotEmpty(t, got.Spec.Template.Spec.Containers)
	assert.Equal(t, desired.Spec.Template.Spec.Containers[0].Image, got.Spec.Template.Spec.Containers[0].Image)
}

func TestHandleDeploymentSkipsAPIDefaultedTokenVolume(t *testing.T) {
	cr := testPlatformMonitoring()
	desired, err := grafanaOperatorDeployment(cr, false)
	require.NoError(t, err)
	live := desired.DeepCopy()
	live.ResourceVersion = "1"
	// The API server stores defaultMode 420 on every projected volume.
	tokenVolume := projectedVolume(t, live)
	tokenVolume.DefaultMode = ptr.To(int32(420))

	r := newGrafanaOperatorWorkloadTestReconciler(t, cr, live)
	require.NoError(t, r.handleDeployment(cr))

	got := &appsv1.Deployment{}
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(desired), got))
	assert.Equal(t, "1", got.ResourceVersion, "API-defaulted volume fields must not trigger Update")
}

func TestHandleDeploymentUpdatesChangedTokenVolume(t *testing.T) {
	cr := testPlatformMonitoring()
	desired, err := grafanaOperatorDeployment(cr, false)
	require.NoError(t, err)
	live := desired.DeepCopy()
	live.ResourceVersion = "1"
	projectedVolume(t, live).Sources[0].ServiceAccountToken.Audience = "stale"

	r := newGrafanaOperatorWorkloadTestReconciler(t, cr, live)
	require.NoError(t, r.handleDeployment(cr))

	got := &appsv1.Deployment{}
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(desired), got))
	assert.NotEqual(t, "1", got.ResourceVersion, "volume change must trigger Update")
	assert.Equal(t, projectedVolume(t, desired).Sources, projectedVolume(t, got).Sources)
}

func projectedVolume(t *testing.T, deployment *appsv1.Deployment) *corev1.ProjectedVolumeSource {
	t.Helper()
	for i := range deployment.Spec.Template.Spec.Volumes {
		if projected := deployment.Spec.Template.Spec.Volumes[i].Projected; projected != nil {
			return projected
		}
	}
	require.FailNow(t, "the Deployment has no projected volume")
	return nil
}
