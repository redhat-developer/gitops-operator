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

package controllers

import (
	"context"
	"fmt"

	"github.com/go-logr/logr"
	argocdcommon "github.com/redhat-developer/gitops-operator/argocd-operator/common"
	"github.com/redhat-developer/gitops-operator/controllers/util"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (

	// SingleArgoCDPerNamespacePolicyName is the ValidatingAdmissionPolicy (and binding) that denies
	// creating a second ArgoCD resource in a namespace that already hosts one. A namespace supports a
	// single Argo CD instance; this prevents a second instance from being created and from driving a
	// competing reconcile. It is an operational guard, not a security control.
	SingleArgoCDPerNamespacePolicyName = "openshift-gitops-single-argocd-per-namespace"
)

// reconcileValidatingAdmissionPolicies ensures the admission policies that keep the privileges
// handed to an operand ServiceAccount tied to the privileges of whoever asked for it.
//
// ValidatingAdmissionPolicy reached v1 in Kubernetes 1.30 (OpenShift 4.17). Older clusters are
// skipped with a warning rather than failing the reconcile: no fallback admission webhook is
// shipped, so on those clusters disabling OLM role aggregation is the only remaining control.
func (r *ReconcileGitopsService) reconcileValidatingAdmissionPolicies(ctx context.Context, reqLogger logr.Logger) error {
	if !util.IsValidatingAdmissionPolicyAPIFound() {
		reqLogger.Info("WARNING: the ValidatingAdmissionPolicy API is not available on this cluster "+
			"(it requires OpenShift 4.17 / Kubernetes 1.30 or later), so the creator-privilege admission "+
			"policies will not be installed. Creating an ArgoCD or NamespaceManagement resource is NOT "+
			"checked against the creator's own permissions on this cluster: a user holding only namespace "+
			"'edit' can reach namespace 'admin' through the operand ServiceAccount. Disable OLM role "+
			"aggregation (OLMConfig.spec.features.roleAggregation.disable) to close this instead.",
			"policies", []string{SingleArgoCDPerNamespacePolicyName})
		return nil
	}

	for _, policy := range []*admissionregistrationv1.ValidatingAdmissionPolicy{
		newSingleArgoCDPerNamespacePolicy(),
	} {
		if err := reconcilePolicy(ctx, r.Client, policy, reqLogger); err != nil {
			return err
		}
		if err := reconcilePolicyBinding(ctx, r.Client, newPolicyBinding(policy.Name), reqLogger); err != nil {
			return err
		}
	}
	return nil
}

func reconcilePolicy(ctx context.Context, c client.Client, expected *admissionregistrationv1.ValidatingAdmissionPolicy, reqLogger logr.Logger) error {
	existing := &admissionregistrationv1.ValidatingAdmissionPolicy{}
	if err := c.Get(ctx, types.NamespacedName{Name: expected.Name}, existing); err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to get ValidatingAdmissionPolicy %s: %w", expected.Name, err)
		}
		reqLogger.Info("Creating ValidatingAdmissionPolicy", "name", expected.Name)
		if err := c.Create(ctx, expected); err != nil {
			return fmt.Errorf("failed to create ValidatingAdmissionPolicy %s: %w", expected.Name, err)
		}
		return nil
	}

	if equality.Semantic.DeepEqual(existing.Spec, expected.Spec) {
		return nil
	}

	reqLogger.Info("Updating ValidatingAdmissionPolicy to match expected state", "name", expected.Name)
	existing.Spec = expected.Spec
	if err := c.Update(ctx, existing); err != nil {
		return fmt.Errorf("failed to update ValidatingAdmissionPolicy %s: %w", expected.Name, err)
	}
	return nil
}

func reconcilePolicyBinding(ctx context.Context, c client.Client, expected *admissionregistrationv1.ValidatingAdmissionPolicyBinding, reqLogger logr.Logger) error {
	existing := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	if err := c.Get(ctx, types.NamespacedName{Name: expected.Name}, existing); err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to get ValidatingAdmissionPolicyBinding %s: %w", expected.Name, err)
		}
		reqLogger.Info("Creating ValidatingAdmissionPolicyBinding", "name", expected.Name)
		if err := c.Create(ctx, expected); err != nil {
			return fmt.Errorf("failed to create ValidatingAdmissionPolicyBinding %s: %w", expected.Name, err)
		}
		return nil
	}

	if equality.Semantic.DeepEqual(existing.Spec, expected.Spec) {
		return nil
	}

	reqLogger.Info("Updating ValidatingAdmissionPolicyBinding to match expected state", "name", expected.Name)
	existing.Spec = expected.Spec
	if err := c.Update(ctx, existing); err != nil {
		return fmt.Errorf("failed to update ValidatingAdmissionPolicyBinding %s: %w", expected.Name, err)
	}
	return nil
}

// newSingleArgoCDPerNamespacePolicy denies creating a second ArgoCD resource in a namespace that
// already hosts one. The operator records the owning instance on the namespace with
// common.ArgoCDInstanceNamespaceLabel (see the ArgoCD controller's single_instance.go); this policy
// allows a CREATE only when the namespace carries no owner label yet, or the label already names the
// instance being created.
//
// A ValidatingAdmissionPolicy cannot list the other ArgoCD objects in a namespace, so uniqueness is
// expressed against that namespace label rather than by counting. failurePolicy is Ignore, not Fail:
// this is an operational guard (not a security control) and the operator's reconcile guard is the
// authoritative backstop, so a transient CEL/namespace-lookup failure should not block creating a
// legitimate first instance (including the default one).
func newSingleArgoCDPerNamespacePolicy() *admissionregistrationv1.ValidatingAdmissionPolicy {
	failurePolicy := admissionregistrationv1.Ignore
	reason := metav1.StatusReasonForbidden
	matchPolicy := admissionregistrationv1.Equivalent
	scope := admissionregistrationv1.AllScopes

	label := argocdcommon.ArgoCDInstanceNamespaceLabel
	expression := fmt.Sprintf(
		`!has(namespaceObject.metadata.labels) || !(%q in namespaceObject.metadata.labels) || `+
			`namespaceObject.metadata.labels[%q] == object.metadata.name`, label, label)
	messageExpression := fmt.Sprintf(
		`'namespace ' + request.namespace + ' already contains the Argo CD instance ' + `+
			`namespaceObject.metadata.labels[%q] + ': only one Argo CD instance is supported per namespace'`, label)

	return &admissionregistrationv1.ValidatingAdmissionPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:   SingleArgoCDPerNamespacePolicyName,
			Labels: policyLabels(),
		},
		Spec: admissionregistrationv1.ValidatingAdmissionPolicySpec{
			FailurePolicy: &failurePolicy,
			MatchConstraints: &admissionregistrationv1.MatchResources{
				MatchPolicy:       &matchPolicy,
				NamespaceSelector: &metav1.LabelSelector{},
				ObjectSelector:    &metav1.LabelSelector{},
				ResourceRules: []admissionregistrationv1.NamedRuleWithOperations{{
					RuleWithOperations: admissionregistrationv1.RuleWithOperations{
						Operations: []admissionregistrationv1.OperationType{admissionregistrationv1.Create},
						Rule: admissionregistrationv1.Rule{
							APIGroups:   []string{"argoproj.io"},
							APIVersions: []string{"*"},
							Resources:   []string{"argocds"},
							Scope:       &scope,
						},
					},
				}},
			},
			Validations: []admissionregistrationv1.Validation{{
				Expression:        expression,
				MessageExpression: messageExpression,
				Reason:            &reason,
			}},
		},
	}
}

func newPolicyBinding(policyName string) *admissionregistrationv1.ValidatingAdmissionPolicyBinding {
	return &admissionregistrationv1.ValidatingAdmissionPolicyBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:   policyName,
			Labels: policyLabels(),
		},
		Spec: admissionregistrationv1.ValidatingAdmissionPolicyBindingSpec{
			PolicyName:        policyName,
			ValidationActions: []admissionregistrationv1.ValidationAction{admissionregistrationv1.Deny},
		},
	}
}

func policyLabels() map[string]string {
	return map[string]string{
		"app.kubernetes.io/managed-by": "gitops-operator",
		"app.kubernetes.io/part-of":    "openshift-gitops",
	}
}
