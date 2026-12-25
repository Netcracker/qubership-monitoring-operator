package grafana

import (
	"testing"

	monv1 "github.com/Netcracker/qubership-monitoring-operator/api/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestApplyGrafanaDesiredStateSkipsAPICanonicalEmptyAnnotations(t *testing.T) {
	cr := grafanaComparisonPlatformMonitoring(nil)
	desired, err := grafana(cr, grafanaCredentialSources{AdminSecretPresent: true}, false)
	require.NoError(t, err)

	live := desired.DeepCopy()
	live.Spec.Deployment.Spec.Template.Annotations = nil

	assert.False(t, applyGrafanaDesiredState(live, desired))
}

func TestApplyGrafanaDesiredStateUpdatesChangedAnnotation(t *testing.T) {
	desired, err := grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(map[string]string{"example.com/key": "desired"}))
	require.NoError(t, err)
	live := desired.DeepCopy()
	live.Spec.Deployment.Spec.Template.Annotations["example.com/key"] = "stale"

	assert.True(t, applyGrafanaDesiredState(live, desired))
	assert.Equal(t, map[string]string{"example.com/key": "desired"}, live.Spec.Deployment.Spec.Template.Annotations)
}

func TestApplyGrafanaDesiredStateRemovesStaleAnnotation(t *testing.T) {
	desired, err := grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(nil))
	require.NoError(t, err)
	live := desired.DeepCopy()
	live.Spec.Deployment.Spec.Template.Annotations = map[string]string{"example.com/stale": "value"}

	assert.True(t, applyGrafanaDesiredState(live, desired))
	assert.Nil(t, live.Spec.Deployment.Spec.Template.Annotations)
}

func TestApplyGrafanaDesiredStateUpdatesChangedLabels(t *testing.T) {
	desired, err := grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(nil))
	require.NoError(t, err)
	live := desired.DeepCopy()
	live.Labels = map[string]string{"example.com/stale": "value"}

	assert.True(t, applyGrafanaDesiredState(live, desired))
	assert.Equal(t, desired.Labels, live.Labels)
}

func grafanaComparisonPlatformMonitoring(annotations map[string]string) *monv1.PlatformMonitoring {
	return &monv1.PlatformMonitoring{
		ObjectMeta: metav1.ObjectMeta{Name: "platformmonitoring", Namespace: "monitoring"},
		Spec: monv1.PlatformMonitoringSpec{
			Grafana: &monv1.Grafana{Annotations: annotations},
		},
	}
}

const appliedNotificationPolicyAnnotation = "operator.grafana.com/applied-notificationpolicy"

func TestApplyGrafanaDesiredStateReconcilesManagedCRAnnotations(t *testing.T) {
	created, err := grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(map[string]string{"example.com/a": "1"}))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"example.com/a":                     "1",
		grafanaManagedAnnotationsAnnotation: "example.com/a",
	}, created.Annotations)
	assert.NotContains(t, created.Spec.Deployment.Spec.Template.Annotations, grafanaManagedAnnotationsAnnotation)

	live := created.DeepCopy()
	live.Annotations[appliedNotificationPolicyAnnotation] = "policy"
	live.Annotations[adminPasswordSyncedAnnotation] = "checksum"

	// Add a key and change another.
	desired, err := grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(map[string]string{"example.com/a": "2", "example.com/b": "x"}))
	require.NoError(t, err)
	assert.True(t, applyGrafanaDesiredState(live, desired))
	assert.Equal(t, map[string]string{
		"example.com/a":                     "2",
		"example.com/b":                     "x",
		appliedNotificationPolicyAnnotation: "policy",
		adminPasswordSyncedAnnotation:       "checksum",
		grafanaManagedAnnotationsAnnotation: "example.com/a,example.com/b",
	}, live.Annotations)
	assert.Equal(t, "2", live.Spec.Deployment.Spec.Template.Annotations["example.com/a"])
	assert.Equal(t, "x", live.Spec.Deployment.Spec.Template.Annotations["example.com/b"])
	assert.False(t, applyGrafanaDesiredState(live, desired))

	// Drift: a managed value is changed and another is deleted.
	live.Annotations["example.com/a"] = "edited"
	delete(live.Annotations, "example.com/b")
	assert.True(t, applyGrafanaDesiredState(live, desired))
	assert.Equal(t, "2", live.Annotations["example.com/a"])
	assert.Equal(t, "x", live.Annotations["example.com/b"])

	// Remove one key, then all keys.
	desired, err = grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(map[string]string{"example.com/b": "x"}))
	require.NoError(t, err)
	assert.True(t, applyGrafanaDesiredState(live, desired))
	assert.Equal(t, map[string]string{
		"example.com/b":                     "x",
		appliedNotificationPolicyAnnotation: "policy",
		adminPasswordSyncedAnnotation:       "checksum",
		grafanaManagedAnnotationsAnnotation: "example.com/b",
	}, live.Annotations)

	desired, err = grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(nil))
	require.NoError(t, err)
	assert.True(t, applyGrafanaDesiredState(live, desired))
	assert.Equal(t, map[string]string{
		appliedNotificationPolicyAnnotation: "policy",
		adminPasswordSyncedAnnotation:       "checksum",
	}, live.Annotations)
	assert.False(t, applyGrafanaDesiredState(live, desired))
}

func TestApplyGrafanaDesiredStateBootstrapsWithoutOwnershipRecord(t *testing.T) {
	desired, err := grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(map[string]string{"example.com/a": "1"}))
	require.NoError(t, err)
	live := desired.DeepCopy()
	live.Annotations = map[string]string{
		"example.com/a":                     "old",
		"example.com/unknown":               "keep",
		appliedNotificationPolicyAnnotation: "policy",
		adminPasswordSyncedAnnotation:       "checksum",
	}

	assert.True(t, applyGrafanaDesiredState(live, desired))
	assert.Equal(t, map[string]string{
		"example.com/a":                     "1",
		"example.com/unknown":               "keep",
		appliedNotificationPolicyAnnotation: "policy",
		adminPasswordSyncedAnnotation:       "checksum",
		grafanaManagedAnnotationsAnnotation: "example.com/a",
	}, live.Annotations)
}

func TestApplyGrafanaDesiredStateTreatsNilAndEmptyCRAnnotationsAsEqual(t *testing.T) {
	desired, err := grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(map[string]string{}))
	require.NoError(t, err)
	assert.Nil(t, desired.Annotations)
	live := desired.DeepCopy()
	live.Annotations = map[string]string{}

	assert.False(t, applyGrafanaDesiredState(live, desired))
}

func TestGrafanaIgnoresConfiguredOwnershipRecord(t *testing.T) {
	m, err := grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(map[string]string{grafanaManagedAnnotationsAnnotation: "example.com/x"}))
	require.NoError(t, err)
	assert.Nil(t, m.Annotations)
	assert.Equal(t, "example.com/x", m.Spec.Deployment.Spec.Template.Annotations[grafanaManagedAnnotationsAnnotation])
}

func TestApplyGrafanaDesiredStateIgnoresConfiguredReservedAnnotations(t *testing.T) {
	for _, key := range []string{adminPasswordSyncedAnnotation, appliedNotificationPolicyAnnotation} {
		t.Run(key, func(t *testing.T) {
			desired, err := grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(map[string]string{
				"example.com/a": "1",
				key:             "bogus",
			}))
			require.NoError(t, err)
			assert.Equal(t, map[string]string{
				"example.com/a":                     "1",
				grafanaManagedAnnotationsAnnotation: "example.com/a",
			}, desired.Annotations)
			assert.Equal(t, "bogus", desired.Spec.Deployment.Spec.Template.Annotations[key])

			live := desired.DeepCopy()
			live.Annotations[key] = "synced"
			assert.False(t, applyGrafanaDesiredState(live, desired))
			assert.Equal(t, "synced", live.Annotations[key])

			// A record written before the key was reserved must not delete it.
			live.Annotations[grafanaManagedAnnotationsAnnotation] = "example.com/a," + key
			desired, err = grafanaWithDefaultSources(grafanaComparisonPlatformMonitoring(map[string]string{"example.com/a": "1"}))
			require.NoError(t, err)
			assert.True(t, applyGrafanaDesiredState(live, desired))
			assert.Equal(t, map[string]string{
				"example.com/a":                     "1",
				key:                                 "synced",
				grafanaManagedAnnotationsAnnotation: "example.com/a",
			}, live.Annotations)
		})
	}
}
