/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package argocd

import (
	"context"
	"fmt"

	argoproj "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/argocd-operator/common"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// A namespace supports at most one Argo CD instance. This is documented but was never enforced, so a
// second instance in a namespace would be reconciled too — minting its own ServiceAccounts, Roles and
// Deployments and causing reconcile churn. The functions here make the operator reconcile only the
// oldest instance in a namespace and record the owner on the namespace, so the
// openshift-gitops-single-argocd-per-namespace ValidatingAdmissionPolicy can deny creating another.

// namespaceArgoCDOwner returns the name of the Argo CD instance that owns the namespace: the oldest
// one by creation time, breaking ties by name so the choice is stable. Instances being deleted are
// ignored, so a surviving instance can take over once the owner is gone. It returns "" when the
// namespace has no live instance.
func (r *ReconcileArgoCD) namespaceArgoCDOwner(ctx context.Context, namespace string) (string, error) {
	list := &argoproj.ArgoCDList{}
	if err := r.List(ctx, list, client.InNamespace(namespace)); err != nil {
		return "", fmt.Errorf("failed to list ArgoCD instances in namespace %s: %w", namespace, err)
	}

	var owner *argoproj.ArgoCD
	for i := range list.Items {
		candidate := &list.Items[i]
		if candidate.GetDeletionTimestamp() != nil {
			continue
		}
		if owner == nil || isOlderInstance(candidate, owner) {
			owner = candidate
		}
	}
	if owner == nil {
		return "", nil
	}
	return owner.Name, nil
}

// isOlderInstance reports whether a should be preferred over b as the namespace owner: earlier
// creation time wins, and an equal creation time is broken by the lexicographically smaller name.
func isOlderInstance(a, b *argoproj.ArgoCD) bool {
	if a.CreationTimestamp.Equal(&b.CreationTimestamp) {
		return a.Name < b.Name
	}
	return a.CreationTimestamp.Before(&b.CreationTimestamp)
}

// setNamespaceArgoCDOwnerLabel records, on the namespace, that it is owned by the named instance, so
// the admission policy can allow that instance and deny any other. It patches only when the value
// changes. The label is an advisory backstop for the admission policy — namespaceArgoCDOwner is the
// authoritative in-process guard — so a missing namespace is tolerated rather than failing reconcile.
func (r *ReconcileArgoCD) setNamespaceArgoCDOwnerLabel(ctx context.Context, namespace, name string) error {
	ns := &corev1.Namespace{}
	if err := r.Get(ctx, types.NamespacedName{Name: namespace}, ns); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("failed to get namespace %s: %w", namespace, err)
	}
	if ns.Labels[common.ArgoCDInstanceNamespaceLabel] == name {
		return nil
	}

	patch := client.MergeFrom(ns.DeepCopy())
	if ns.Labels == nil {
		ns.Labels = map[string]string{}
	}
	ns.Labels[common.ArgoCDInstanceNamespaceLabel] = name
	if err := r.Patch(ctx, ns, patch); err != nil {
		return fmt.Errorf("failed to label namespace %s with its Argo CD owner: %w", namespace, err)
	}
	return nil
}

// clearNamespaceArgoCDOwnerLabel removes the owner label when the named instance owns it, so a new
// instance can be created in the namespace after the owner is deleted. A label pointing at a
// different instance is left untouched.
func (r *ReconcileArgoCD) clearNamespaceArgoCDOwnerLabel(ctx context.Context, namespace, name string) error {
	ns := &corev1.Namespace{}
	if err := r.Get(ctx, types.NamespacedName{Name: namespace}, ns); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("failed to get namespace %s: %w", namespace, err)
	}
	if ns.Labels[common.ArgoCDInstanceNamespaceLabel] != name {
		return nil
	}

	patch := client.MergeFrom(ns.DeepCopy())
	delete(ns.Labels, common.ArgoCDInstanceNamespaceLabel)
	if err := r.Patch(ctx, ns, patch); err != nil {
		return fmt.Errorf("failed to clear the Argo CD owner label from namespace %s: %w", namespace, err)
	}
	return nil
}
