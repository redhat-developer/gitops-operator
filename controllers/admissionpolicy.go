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
	"os"
	"strings"

	"github.com/go-logr/logr"
	"github.com/redhat-developer/gitops-operator/controllers/util"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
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

	// ClusterScopedCreatorPolicyName is the ValidatingAdmissionPolicy (and binding) that requires
	// the creator of an ArgoCD resource in a cluster-config namespace to already hold, cluster-wide,
	// the permission to create ClusterRoles and ClusterRoleBindings. A cluster-scoped instance binds
	// its application-controller ServiceAccount to a '*/*/*' ClusterRole (cluster-admin and more), a
	// privilege a mere namespace admin could never grant, so the namespaced check is not enough here.
	ClusterScopedCreatorPolicyName = "openshift-gitops-clusterscoped-creator-privilege-check"

	// clusterConfigNamespaceLabel marks the namespaces named in ARGOCD_CLUSTER_CONFIG_NAMESPACES so
	// the ClusterScopedCreatorPolicyName binding can select exactly those namespaces. The operator
	// owns this label (reconcileClusterConfigNamespaceLabels keeps it in sync); setting it requires
	// update on the cluster-scoped Namespace object, which namespace-scoped 'admin'/'edit' lack.
	clusterConfigNamespaceLabel      = "gitops.openshift.io/cluster-config"
	clusterConfigNamespaceLabelValue = "true"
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

// canGrantClusterAdminExpr is a CEL expression that evaluates to true only when the user making the
// admission request could create ClusterRoles and ClusterRoleBindings cluster-wide by themselves.
//
// It is the cluster-scoped counterpart of canGrantNamespaceAdminExpr. A cluster-scoped Argo CD
// instance (one whose namespace is in ARGOCD_CLUSTER_CONFIG_NAMESPACES) binds its
// application-controller ServiceAccount to a ClusterRole with rules '*/*/*' plus
// serviceaccounts/impersonate - strictly more than the built-in cluster-admin. The checks carry no
// .namespace(...) call, so they are evaluated at cluster scope.
const canGrantClusterAdminExpr = `authorizer.group('rbac.authorization.k8s.io').resource('clusterroles').check('create').allowed() && ` +
	`authorizer.group('rbac.authorization.k8s.io').resource('clusterrolebindings').check('create').allowed()`

// canGrantClusterAdminName is the variable name the cluster-scoped validation references.
const canGrantClusterAdminName = "canGrantClusterAdmin"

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

	// Instances in a cluster-config namespace are cluster-scoped: their ServiceAccount receives a
	// cluster-admin ClusterRole + ClusterRoleBinding on top of the namespaced grant, so creation
	// there must additionally require cluster-level RBAC-granting authority.
	return r.reconcileClusterScopedCreatorPolicy(ctx, reqLogger)
}

// reconcileClusterScopedCreatorPolicy installs the cluster-scoped creator-privilege policy and binds
// it to the namespaces that host cluster-scoped Argo CD instances (those named in
// ARGOCD_CLUSTER_CONFIG_NAMESPACES). The policy object always exists; the binding's namespace
// selector and the namespace labels follow the current configuration.
func (r *ReconcileGitopsService) reconcileClusterScopedCreatorPolicy(ctx context.Context, reqLogger logr.Logger) error {
	if err := reconcilePolicy(ctx, r.Client, newClusterScopedCreatorPolicy(), reqLogger); err != nil {
		return err
	}

	namespaces, wildcard := clusterConfigNamespaces()
	if wildcard {
		reqLogger.Info("WARNING: ARGOCD_CLUSTER_CONFIG_NAMESPACES is set to '*', so every namespace " +
			"can host a cluster-scoped Argo CD instance whose application-controller ServiceAccount " +
			"receives cluster-admin. Creating any ArgoCD resource now requires cluster-wide permission " +
			"to create clusterroles and clusterrolebindings. Prefer an explicit namespace list over '*'.")
	}

	if err := r.reconcileClusterConfigNamespaceLabels(ctx, namespaces, wildcard, reqLogger); err != nil {
		return err
	}

	return reconcilePolicyBinding(ctx, r.Client, newClusterScopedPolicyBinding(wildcard), reqLogger)
}

// reconcileClusterConfigNamespaceLabels keeps clusterConfigNamespaceLabel on exactly the namespaces
// named in ARGOCD_CLUSTER_CONFIG_NAMESPACES, so the cluster-scoped policy binding selects them and
// nothing else. With the '*' wildcard the binding matches every namespace directly, so no labels are
// needed and any left from a previous configuration are removed.
func (r *ReconcileGitopsService) reconcileClusterConfigNamespaceLabels(ctx context.Context, namespaces []string, wildcard bool, reqLogger logr.Logger) error {
	desired := make(map[string]bool, len(namespaces))
	if !wildcard {
		for _, name := range namespaces {
			desired[name] = true
			if err := r.setClusterConfigNamespaceLabel(ctx, name, true, reqLogger); err != nil {
				return err
			}
		}
	}

	// Strip the label from any namespace that currently carries it but is no longer configured as a
	// cluster-config namespace, so an instance there drops back to the namespaced-only check.
	labeled := &corev1.NamespaceList{}
	if err := r.Client.List(ctx, labeled, client.MatchingLabels{clusterConfigNamespaceLabel: clusterConfigNamespaceLabelValue}); err != nil {
		return fmt.Errorf("failed to list cluster-config namespaces: %w", err)
	}
	for i := range labeled.Items {
		if name := labeled.Items[i].Name; !desired[name] {
			if err := r.setClusterConfigNamespaceLabel(ctx, name, false, reqLogger); err != nil {
				return err
			}
		}
	}
	return nil
}

// setClusterConfigNamespaceLabel adds or removes clusterConfigNamespaceLabel on a single namespace,
// patching only when the current state differs. A namespace that does not exist yet is skipped: it
// is labeled when it appears and the reconcile runs again.
func (r *ReconcileGitopsService) setClusterConfigNamespaceLabel(ctx context.Context, name string, present bool, reqLogger logr.Logger) error {
	ns := &corev1.Namespace{}
	if err := r.Client.Get(ctx, types.NamespacedName{Name: name}, ns); err != nil {
		if apierrors.IsNotFound(err) {
			if present {
				reqLogger.Info("cluster-config namespace does not exist yet; it will be labeled when created", "namespace", name)
			}
			return nil
		}
		return fmt.Errorf("failed to get namespace %s: %w", name, err)
	}

	val, has := ns.Labels[clusterConfigNamespaceLabel]
	if hasCorrect := has && val == clusterConfigNamespaceLabelValue; hasCorrect == present {
		return nil
	}

	patch := client.MergeFrom(ns.DeepCopy())
	if present {
		if ns.Labels == nil {
			ns.Labels = map[string]string{}
		}
		ns.Labels[clusterConfigNamespaceLabel] = clusterConfigNamespaceLabelValue
		reqLogger.Info("labeling cluster-config namespace for the cluster-scoped creator policy", "namespace", name)
	} else {
		delete(ns.Labels, clusterConfigNamespaceLabel)
		reqLogger.Info("removing cluster-config label from a namespace that no longer hosts cluster-scoped instances", "namespace", name)
	}
	if err := r.Client.Patch(ctx, ns, patch); err != nil {
		return fmt.Errorf("failed to update cluster-config label on namespace %s: %w", name, err)
	}
	return nil
}

// clusterConfigNamespaces parses ARGOCD_CLUSTER_CONFIG_NAMESPACES exactly as the operand reconciler
// does (controllers/argoutil): a comma-separated list, with a leading '*' meaning every namespace is
// cluster-scoped. The wildcard is reported as wildcard=true with a nil list.
func clusterConfigNamespaces() (namespaces []string, wildcard bool) {
	for _, entry := range strings.Split(os.Getenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES"), ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			namespaces = append(namespaces, entry)
		}
	}
	if len(namespaces) > 0 && namespaces[0] == "*" {
		return nil, true
	}
	return namespaces, false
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
		canGrantNamespaceAdminName,
		canGrantNamespaceAdminExpr,
		`'cannot create an ArgoCD resource in namespace ' + request.namespace + `+
			`': its application-controller ServiceAccount is granted namespace-admin privileges there, `+
			`so this requires permission to create roles and rolebindings in that namespace'`,
	)
}

// newClusterScopedCreatorPolicy denies creation of an ArgoCD resource that will run as a
// cluster-scoped instance (its namespace is in ARGOCD_CLUSTER_CONFIG_NAMESPACES) by a requester who
// could not grant the operand ServiceAccount cluster-admin themselves.
//
// This policy is bound only to the cluster-config namespaces (see newClusterScopedPolicyBinding); in
// those namespaces it applies in addition to the namespaced ArgoCD policy, because a cluster-scoped
// instance receives both a namespaced admin Role and a cluster-admin ClusterRole. Only CREATE is
// matched, for the same reason as newArgoCDCreatorPolicy.
func newClusterScopedCreatorPolicy() *admissionregistrationv1.ValidatingAdmissionPolicy {
	return newCreatorPrivilegePolicy(
		ClusterScopedCreatorPolicyName,
		"argocds",
		[]admissionregistrationv1.OperationType{admissionregistrationv1.Create},
		canGrantClusterAdminName,
		canGrantClusterAdminExpr,
		`'cannot create a cluster-scoped ArgoCD resource in namespace ' + request.namespace + `+
			`': its application-controller ServiceAccount is granted cluster-admin privileges, so this `+
			`requires permission to create clusterroles and clusterrolebindings'`,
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
		canGrantNamespaceAdminName,
		canGrantNamespaceAdminExpr,
		`'cannot consent to namespace ' + request.namespace + `+
			`' being managed by another Argo CD instance: the ServiceAccount of that instance is `+
			`granted namespace-admin privileges here, so this requires permission to create roles `+
			`and rolebindings in that namespace'`,
	)
}

func newCreatorPrivilegePolicy(name, resource string, operations []admissionregistrationv1.OperationType, variableName, variableExpression, messageExpression string) *admissionregistrationv1.ValidatingAdmissionPolicy {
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
				Name:       variableName,
				Expression: variableExpression,
			}},
			Validations: []admissionregistrationv1.Validation{{
				Expression:        "variables." + variableName,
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

// newClusterScopedPolicyBinding binds the cluster-scoped creator policy to the namespaces that host
// cluster-scoped instances. For an explicit namespace list the operator labels those namespaces
// (reconcileClusterConfigNamespaceLabels) and the binding selects that label; for the '*' wildcard
// every namespace is cluster-scoped, so the namespace selector is empty and matches all of them.
func newClusterScopedPolicyBinding(wildcard bool) *admissionregistrationv1.ValidatingAdmissionPolicyBinding {
	binding := newPolicyBinding(ClusterScopedCreatorPolicyName)

	namespaceSelector := &metav1.LabelSelector{
		MatchLabels: map[string]string{clusterConfigNamespaceLabel: clusterConfigNamespaceLabelValue},
	}
	if wildcard {
		namespaceSelector = &metav1.LabelSelector{}
	}

	// matchPolicy and objectSelector are defaulted by the API server, so they are set explicitly to
	// keep the object read back equal to the one built here (otherwise the reconcile would loop).
	// resourceRules is intentionally left unset: on a binding that means "do not constrain
	// resources", so matching defers to the policy's matchConstraints (argocds CREATE).
	matchPolicy := admissionregistrationv1.Equivalent
	binding.Spec.MatchResources = &admissionregistrationv1.MatchResources{
		MatchPolicy:       &matchPolicy,
		NamespaceSelector: namespaceSelector,
		ObjectSelector:    &metav1.LabelSelector{},
	}
	return binding
}

func policyLabels() map[string]string {
	return map[string]string{
		"app.kubernetes.io/managed-by": "gitops-operator",
		"app.kubernetes.io/part-of":    "openshift-gitops",
	}
}
