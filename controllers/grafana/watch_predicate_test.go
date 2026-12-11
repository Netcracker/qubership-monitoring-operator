package grafana

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestManagedAnnotationsChanged(t *testing.T) {
	managed := map[string]string{
		"a":                                 "1",
		"b":                                 "2",
		appliedNotificationPolicyAnnotation: "policy",
		adminPasswordSyncedAnnotation:       "checksum",
		grafanaManagedAnnotationsAnnotation: "a,b",
	}
	with := func(key, value string) map[string]string {
		changed := map[string]string{}
		for k, v := range managed {
			changed[k] = v
		}
		if value == "" {
			delete(changed, key)
		} else {
			changed[key] = value
		}
		return changed
	}
	tests := []struct {
		name     string
		old, new map[string]string
		want     bool
	}{
		{name: "nothing changed", old: managed, new: with("a", "1"), want: false},
		{name: "both nil", old: nil, new: nil, want: false},
		{name: "managed key changed", old: managed, new: with("a", "hacked"), want: true},
		{name: "managed key deleted", old: managed, new: with("b", ""), want: true},
		{name: "record changed", old: managed, new: with(grafanaManagedAnnotationsAnnotation, "a"), want: true},
		{name: "record deleted", old: managed, new: with(grafanaManagedAnnotationsAnnotation, ""), want: true},
		{name: "record added", old: nil, new: map[string]string{grafanaManagedAnnotationsAnnotation: "a", "a": "1"}, want: true},
		{name: "unmanaged key changed", old: managed, new: with(appliedNotificationPolicyAnnotation, "other"), want: false},
		{name: "admin checksum changed", old: managed, new: with(adminPasswordSyncedAnnotation, "other"), want: false},
		{name: "unmanaged key added", old: managed, new: with("foo/bar", "x"), want: false},
		{name: "unmanaged key changed without record", old: map[string]string{"a": "1"}, new: map[string]string{"a": "2"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ManagedAnnotationsChanged(tt.old, tt.new))
		})
	}
}
