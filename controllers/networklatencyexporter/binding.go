package networklatencyexporter

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	mon "github.com/Netcracker/qubership-monitoring-operator/api/v1"
	core "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Helm selects the binding and approves one account. A CR edit cannot redirect the grant.
func (r Reconciler) syncNodeAccess(ctx context.Context, cr *mon.PlatformMonitoring, sa string) error {
	name := os.Getenv("NETWORK_LATENCY_EXPORTER_BINDING")
	if name == "" {
		return nil
	}
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	binding := &rbac.ClusterRoleBinding{}
	if err := reader.Get(ctx, client.ObjectKey{Name: name}, binding); err != nil {
		if sa == "" && apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	prefix := cr.Namespace + "/" + cr.Name + "/"
	approved := binding.Annotations["monitoring.netcracker.com/network-latency-account"]
	role := rbac.RoleRef{APIGroup: rbac.GroupName, Kind: "ClusterRole", Name: name}
	if binding.RoleRef != role || !strings.HasPrefix(approved, prefix) {
		return fmt.Errorf("ClusterRoleBinding %q is not approved for this exporter", name)
	}
	if approved != prefix+sa {
		sa = ""
	}
	subjects, ownershipErr := nodeSubjects(ctx, reader, cr, sa)
	if !slices.Equal(binding.Subjects, subjects) {
		binding.Subjects = subjects
		if err := r.Client.Update(ctx, binding); err != nil {
			return err
		}
	}
	return ownershipErr
}

// Read through the API server because the informer may still hold a replaced account.
// Fail closed and clear the grant when ownership cannot be verified.
func nodeSubjects(ctx context.Context, reader client.Reader, cr *mon.PlatformMonitoring, sa string) ([]rbac.Subject, error) {
	if sa == "" {
		return nil, nil
	}
	account := &core.ServiceAccount{}
	if err := reader.Get(ctx, client.ObjectKey{Namespace: cr.Namespace, Name: sa}, account); err != nil {
		return nil, err
	}
	if !owned(cr, account) || !account.DeletionTimestamp.IsZero() {
		return nil, fmt.Errorf("refusing node access for unrelated or terminating ServiceAccount %q", sa)
	}
	return []rbac.Subject{{Kind: "ServiceAccount", Namespace: cr.Namespace, Name: sa}}, nil
}
