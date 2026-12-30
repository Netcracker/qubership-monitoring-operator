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

const (
	bindingEnv = "NETWORK_LATENCY_EXPORTER_BINDING"
	accountKey = "monitoring.netcracker.com/network-latency-account"
	parentKey  = "monitoring.netcracker.com/network-latency-parent-uid"
)

// RevokeStaleGrant runs even when a deleted parent no longer has a status
// condition. Helm owns the binding itself and any explicitly external subjects.
func (r Reconciler) RevokeStaleGrant(ctx context.Context, key client.ObjectKey, cr *mon.PlatformMonitoring) error {
	name := os.Getenv(bindingEnv)
	if name == "" {
		return nil
	}
	binding := &rbac.ClusterRoleBinding{}
	if err := r.APIReader.Get(ctx, client.ObjectKey{Name: name}, binding); err != nil {
		return client.IgnoreNotFound(err)
	}
	prefix := key.Namespace + "/" + key.Name + "/"
	sa, managed := strings.CutPrefix(binding.Annotations[accountKey], prefix)
	if !managed || binding.RoleRef != exporterRole(name) || len(binding.Subjects) == 0 {
		return nil
	}
	if cr != nil && cr.DeletionTimestamp.IsZero() && cr.Spec.NetworkLatencyExporter != nil &&
		binding.Annotations[parentKey] == string(cr.UID) {
		// Pausing preserves a valid grant, never a grant to a replacement identity.
		subjects, err := nodeSubjects(ctx, r.APIReader, cr, sa)
		if err == nil && slices.Equal(binding.Subjects, subjects) {
			return nil
		}
	}
	return r.writeGrant(ctx, binding, nil, "")
}

func exporterRole(name string) rbac.RoleRef {
	return rbac.RoleRef{APIGroup: rbac.GroupName, Kind: "ClusterRole", Name: name}
}

// Helm selects the binding and approves one account. A CR edit cannot redirect the grant.
func (r Reconciler) syncNodeAccess(ctx context.Context, cr *mon.PlatformMonitoring, sa string) error {
	name := os.Getenv(bindingEnv)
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
	approved := binding.Annotations[accountKey]
	role := exporterRole(name)
	if binding.RoleRef != role || !strings.HasPrefix(approved, prefix) {
		return fmt.Errorf("ClusterRoleBinding %q is not approved for this exporter", name)
	}
	if approved != prefix+sa {
		sa = ""
	}
	subjects, ownershipErr := nodeSubjects(ctx, reader, cr, sa)
	if err := r.writeGrant(ctx, binding, subjects, string(cr.UID)); err != nil {
		return err
	}
	return ownershipErr
}

func (r Reconciler) writeGrant(ctx context.Context, binding *rbac.ClusterRoleBinding, subjects []rbac.Subject, uid string) error {
	if len(subjects) == 0 {
		uid = ""
	}
	if slices.Equal(binding.Subjects, subjects) && binding.Annotations[parentKey] == uid {
		return nil
	}
	if uid == "" {
		delete(binding.Annotations, parentKey)
	} else {
		binding.Annotations[parentKey] = uid
	}
	binding.Subjects = subjects
	return r.Client.Update(ctx, binding)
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
