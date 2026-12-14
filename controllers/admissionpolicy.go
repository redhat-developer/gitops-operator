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
	"github.com/redhat-developer/gitops-operator/controllers/util"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// ArgoCDCreatorPolicyName is the ValidatingAdmissionPolicy (and binding) that requires the
	// creator of an ArgoCD resource to already hold, in the target namespace, the RBAC-granting
	// permissions that the operand ServiceAccount will receive there.
	ArgoCDCreatorPolicyName = "openshift-gitops-argocd-creator-privilege-check"

	// NamespaceManagementCreatorPolicyName is the ValidatingAdmissionPolicy (and binding) that
	// requires whoever consents to a namespace being managed by a foreign Argo CD instance to hold
	// the same RBAC-granting permissions in the consenting namespace.
	NamespaceManagementCreatorPolicyName = "openshift-gitops-namespacemanagement-creator-privilege-check"
)

// canGrantNamespaceAdminExpr is a CEL expression that evaluates to true only when the user making
// the admission request could create Roles and RoleBindings in the request's namespace by
// themselves.
//
// This is the API server's own "you cannot grant a permission you do not hold" rule, applied at the
// custom resource boundary. Reconciling an ArgoCD resource creates, in each managed namespace, a
// Role whose rules are a copy of the cluster 'admin' ClusterRole (see
// controllers/argocd/openshift/openshift.go) and binds it to the application-controller
// ServiceAccount. A controller never sees the identity of the original requester, so without this
// check a tenant holding only namespace 'edit' - which OLM hands out for every owned CRD through
// role aggregation - can obtain namespace 'admin' by creating an ArgoCD resource and then running a
// Pod as that ServiceAccount.
const canGrantNamespaceAdminExpr = `authorizer.group('rbac.authorization.k8s.io').resource('roles').namespace(request.namespace).check('create').allowed() && ` +
	`authorizer.group('rbac.authorization.k8s.io').resource('rolebindings').namespace(request.namespace).check('create').allowed()`

// canGrantNamespaceAdminName is the variable name the validations reference.
const canGrantNamespaceAdminName = "canGrantNamespaceAdmin"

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
			"policies", []string{ArgoCDCreatorPolicyName, NamespaceManagementCreatorPolicyName})
		return nil
	}

	for _, policy := range []*admissionregistrationv1.ValidatingAdmissionPolicy{
		newArgoCDCreatorPolicy(),
		newNamespaceManagementCreatorPolicy(),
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

// newArgoCDCreatorPolicy denies creation of an ArgoCD resource by a requester who could not grant
// the operand ServiceAccount its namespace privileges themselves.
//
// Only CREATE is matched. The Role and RoleBinding are a consequence of the resource existing, so
// blocking creation closes the escalation; matching UPDATE as well would lock existing tenants out
// of instances they already own without taking any privilege away from them.
func newArgoCDCreatorPolicy() *admissionregistrationv1.ValidatingAdmissionPolicy {
	return newCreatorPrivilegePolicy(
		ArgoCDCreatorPolicyName,
		"argocds",
		[]admissionregistrationv1.OperationType{admissionregistrationv1.Create},
		`'cannot create an ArgoCD resource in namespace ' + request.namespace + `+
			`': its application-controller ServiceAccount is granted namespace-admin privileges there, `+
			`so this requires permission to create roles and rolebindings in that namespace'`,
	)
}

// newNamespaceManagementCreatorPolicy denies consent to management by a foreign Argo CD instance
// from a requester who could not grant that instance's ServiceAccount its privileges themselves.
//
// The consenting namespace is the namespace the NamespaceManagement resource lives in, which is
// where the operand gets its Role and RoleBinding. UPDATE is matched too: the consent a
// NamespaceManagement resource expresses can be repointed at a different instance after creation.
func newNamespaceManagementCreatorPolicy() *admissionregistrationv1.ValidatingAdmissionPolicy {
	return newCreatorPrivilegePolicy(
		NamespaceManagementCreatorPolicyName,
		"namespacemanagements",
		[]admissionregistrationv1.OperationType{admissionregistrationv1.Create, admissionregistrationv1.Update},
		`'cannot consent to namespace ' + request.namespace + `+
			`' being managed by another Argo CD instance: the ServiceAccount of that instance is `+
			`granted namespace-admin privileges here, so this requires permission to create roles `+
			`and rolebindings in that namespace'`,
	)
}

func newCreatorPrivilegePolicy(name, resource string, operations []admissionregistrationv1.OperationType, messageExpression string) *admissionregistrationv1.ValidatingAdmissionPolicy {
	// Fail closed: a CEL evaluation or authorization-check failure must not let through a request
	// that the policy exists to deny.
	failurePolicy := admissionregistrationv1.Fail
	reason := metav1.StatusReasonForbidden

	// matchPolicy, the two selectors and the rule scope are all defaulted by the API server. They
	// are set explicitly so that the object read back matches the one built here; otherwise every
	// reconcile would see a difference and issue a pointless update.
	matchPolicy := admissionregistrationv1.Equivalent
	scope := admissionregistrationv1.AllScopes

	return &admissionregistrationv1.ValidatingAdmissionPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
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
						Operations: operations,
						Rule: admissionregistrationv1.Rule{
							APIGroups:   []string{"argoproj.io"},
							APIVersions: []string{"*"},
							Resources:   []string{resource},
							Scope:       &scope,
						},
					},
				}},
			},
			Variables: []admissionregistrationv1.Variable{{
				Name:       canGrantNamespaceAdminName,
				Expression: canGrantNamespaceAdminExpr,
			}},
			Validations: []admissionregistrationv1.Validation{{
				Expression:        "variables." + canGrantNamespaceAdminName,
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
