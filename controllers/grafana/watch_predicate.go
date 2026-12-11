package grafana

import "strings"

// ManagedAnnotationsChanged reports whether the Grafana CR annotations that come from
// spec.grafana.annotations differ between oldAnnotations and newAnnotations: the ownership record
// itself, or the value or presence of a key that the record lists. Other annotations are ignored.
func ManagedAnnotationsChanged(oldAnnotations, newAnnotations map[string]string) bool {
	record := newAnnotations[grafanaManagedAnnotationsAnnotation]
	if oldAnnotations[grafanaManagedAnnotationsAnnotation] != record {
		return true
	}
	for _, key := range strings.Split(record, ",") {
		oldValue, oldFound := oldAnnotations[key]
		newValue, newFound := newAnnotations[key]
		if oldFound != newFound || oldValue != newValue {
			return true
		}
	}
	return false
}
