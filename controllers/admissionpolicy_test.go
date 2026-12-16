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
	"strings"
	"testing"

	"github.com/redhat-developer/gitops-operator/controllers/util"
	"gotest.tools/assert"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

func newAdmissionPolicyReconciler() *ReconcileGitopsService {
	// The policies are cluster-scoped and derived entirely from code, so the reconciler needs
	// nothing but a client that can serve admissionregistration.k8s.io.
	s := scheme.Scheme
	fakeClient := fake.NewClientBuilder().WithScheme(s).Build()
	return &ReconcileGitopsService{Client: fakeClient, Scheme: s}
}

func TestReconcileValidatingAdmissionPolicies_CreatesPoliciesAndBindings(t *testing.T) {
	util.SetValidatingAdmissionPolicyAPIFound(true)
	defer util.SetValidatingAdmissionPolicyAPIFound(false)

	r := newAdmissionPolicyReconciler()
	ctx := context.Background()

	assert.NilError(t, r.reconcileValidatingAdmissionPolicies(ctx, logf.Log))

	for _, name := range []string{ArgoCDCreatorPolicyName, NamespaceManagementCreatorPolicyName} {
		policy := &admissionregistrationv1.ValidatingAdmissionPolicy{}
		assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: name}, policy))

		assert.Equal(t, *policy.Spec.FailurePolicy, admissionregistrationv1.Fail)
		assert.Equal(t, len(policy.Spec.Validations), 1)
		assert.Equal(t, *policy.Spec.Validations[0].Reason, metav1.StatusReasonForbidden)

		// The check must be made against the namespace of the request, not of the operator.
		assert.Assert(t, strings.Contains(policy.Spec.Variables[0].Expression, "namespace(request.namespace)"))
		assert.Assert(t, strings.Contains(policy.Spec.Variables[0].Expression, "resource('roles')"))
		assert.Assert(t, strings.Contains(policy.Spec.Variables[0].Expression, "resource('rolebindings')"))

		binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
		assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: name}, binding))
		assert.Equal(t, binding.Spec.PolicyName, name)
		assert.DeepEqual(t, binding.Spec.ValidationActions,
			[]admissionregistrationv1.ValidationAction{admissionregistrationv1.Deny})
	}
}

func TestReconcileValidatingAdmissionPolicies_MatchConstraints(t *testing.T) {
	// ArgoCD matches CREATE only; blocking UPDATE would lock existing owners out of instances
	// they already have, without removing any privilege.
	argoCDRule := newArgoCDCreatorPolicy().Spec.MatchConstraints.ResourceRules[0]
	assert.DeepEqual(t, argoCDRule.Resources, []string{"argocds"})
	assert.DeepEqual(t, argoCDRule.APIGroups, []string{"argoproj.io"})
	assert.DeepEqual(t, argoCDRule.APIVersions, []string{"*"})
	assert.DeepEqual(t, argoCDRule.Operations,
		[]admissionregistrationv1.OperationType{admissionregistrationv1.Create})

	// NamespaceManagement also matches UPDATE: consent can be repointed after creation.
	nmRule := newNamespaceManagementCreatorPolicy().Spec.MatchConstraints.ResourceRules[0]
	assert.DeepEqual(t, nmRule.Resources, []string{"namespacemanagements"})
	assert.DeepEqual(t, nmRule.Operations, []admissionregistrationv1.OperationType{
		admissionregistrationv1.Create, admissionregistrationv1.Update})
}

func TestReconcileValidatingAdmissionPolicies_RepairsDrift(t *testing.T) {
	util.SetValidatingAdmissionPolicyAPIFound(true)
	defer util.SetValidatingAdmissionPolicyAPIFound(false)

	r := newAdmissionPolicyReconciler()
	ctx := context.Background()
	assert.NilError(t, r.reconcileValidatingAdmissionPolicies(ctx, logf.Log))

	// Someone weakens the policy and its binding.
	policy := &admissionregistrationv1.ValidatingAdmissionPolicy{}
	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: ArgoCDCreatorPolicyName}, policy))
	ignore := admissionregistrationv1.Ignore
	policy.Spec.FailurePolicy = &ignore
	policy.Spec.Validations[0].Expression = "true"
	assert.NilError(t, r.Client.Update(ctx, policy))

	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: ArgoCDCreatorPolicyName}, binding))
	binding.Spec.ValidationActions = []admissionregistrationv1.ValidationAction{admissionregistrationv1.Audit}
	assert.NilError(t, r.Client.Update(ctx, binding))

	assert.NilError(t, r.reconcileValidatingAdmissionPolicies(ctx, logf.Log))

	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: ArgoCDCreatorPolicyName}, policy))
	assert.Equal(t, *policy.Spec.FailurePolicy, admissionregistrationv1.Fail)
	assert.Equal(t, policy.Spec.Validations[0].Expression, "variables."+canGrantNamespaceAdminName)

	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: ArgoCDCreatorPolicyName}, binding))
	assert.DeepEqual(t, binding.Spec.ValidationActions,
		[]admissionregistrationv1.ValidationAction{admissionregistrationv1.Deny})
}

func TestReconcileValidatingAdmissionPolicies_SkippedWhenAPIAbsent(t *testing.T) {
	util.SetValidatingAdmissionPolicyAPIFound(false)

	r := newAdmissionPolicyReconciler()
	ctx := context.Background()
	assert.NilError(t, r.reconcileValidatingAdmissionPolicies(ctx, logf.Log))

	policy := &admissionregistrationv1.ValidatingAdmissionPolicy{}
	err := r.Client.Get(ctx, types.NamespacedName{Name: ArgoCDCreatorPolicyName}, policy)
	assert.Assert(t, err != nil, "no policy should be created when the API is unavailable")
}

// TestReconcileValidatingAdmissionPolicies_NoDriftFromServerDefaults guards against a reconcile
// hot loop: every field the API server defaults must be set explicitly, or the object read back
// never equals the one built here and the operator updates it on every pass.
func TestReconcileValidatingAdmissionPolicies_NoDriftFromServerDefaults(t *testing.T) {
	for _, policy := range []*admissionregistrationv1.ValidatingAdmissionPolicy{
		newArgoCDCreatorPolicy(),
		newNamespaceManagementCreatorPolicy(),
		newClusterScopedCreatorPolicy(),
	} {
		assert.Assert(t, policy.Spec.FailurePolicy != nil, "%s: failurePolicy defaults to Fail", policy.Name)

		match := policy.Spec.MatchConstraints
		assert.Assert(t, match.MatchPolicy != nil, "%s: matchPolicy defaults to Equivalent", policy.Name)
		assert.Assert(t, match.NamespaceSelector != nil, "%s: namespaceSelector defaults to {}", policy.Name)
		assert.Assert(t, match.ObjectSelector != nil, "%s: objectSelector defaults to {}", policy.Name)
		for i, rule := range match.ResourceRules {
			assert.Assert(t, rule.Scope != nil, "%s: resourceRules[%d].scope defaults to *", policy.Name, i)
		}

		// An empty namespaceSelector on the policy is what lets it apply in every namespace; the
		// cluster-scoped binding, not the policy, is what narrows it to cluster-config namespaces.
		assert.Equal(t, len(match.NamespaceSelector.MatchLabels), 0)
		assert.Equal(t, len(match.NamespaceSelector.MatchExpressions), 0)
	}

	// The cluster-scoped binding carries a matchResources whose defaults the server also fills in.
	for _, wildcard := range []bool{false, true} {
		match := newClusterScopedPolicyBinding(wildcard).Spec.MatchResources
		assert.Assert(t, match != nil, "wildcard=%v: binding must set matchResources", wildcard)
		assert.Assert(t, match.MatchPolicy != nil, "wildcard=%v: matchPolicy defaults to Equivalent", wildcard)
		assert.Assert(t, match.NamespaceSelector != nil, "wildcard=%v: namespaceSelector must be set", wildcard)
		assert.Assert(t, match.ObjectSelector != nil, "wildcard=%v: objectSelector defaults to {}", wildcard)
	}
}

// TestClusterScopedCreatorPolicy_ChecksClusterRBAC guards the distinguishing property of the
// cluster-scoped policy: it must check cluster-level ClusterRole/ClusterRoleBinding authority, NOT
// the namespaced roles/rolebindings the base policy checks. Checking the namespaced permission here
// would let a namespace admin create a cluster-admin instance - the very gap this policy closes.
func TestClusterScopedCreatorPolicy_ChecksClusterRBAC(t *testing.T) {
	policy := newClusterScopedCreatorPolicy()
	expr := policy.Spec.Variables[0].Expression

	assert.Assert(t, strings.Contains(expr, "resource('clusterroles')"))
	assert.Assert(t, strings.Contains(expr, "resource('clusterrolebindings')"))
	// A cluster-scoped check must not be narrowed to a namespace.
	assert.Assert(t, !strings.Contains(expr, "namespace(request.namespace)"),
		"cluster-scoped check must be evaluated at cluster scope, not per-namespace")

	rule := policy.Spec.MatchConstraints.ResourceRules[0]
	assert.DeepEqual(t, rule.Resources, []string{"argocds"})
	assert.DeepEqual(t, rule.Operations,
		[]admissionregistrationv1.OperationType{admissionregistrationv1.Create})
}

// TestReconcileClusterScopedPolicy_LabelsConfiguredNamespaces checks that an explicit
// ARGOCD_CLUSTER_CONFIG_NAMESPACES list is reflected on the namespaces and in the binding selector,
// and that a namespace dropped from the list has its label removed.
func TestReconcileClusterScopedPolicy_LabelsConfiguredNamespaces(t *testing.T) {
	util.SetValidatingAdmissionPolicyAPIFound(true)
	defer util.SetValidatingAdmissionPolicyAPIFound(false)
	t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", "cluster-a, cluster-b")

	s := scheme.Scheme
	// cluster-a and cluster-b are configured; stale already carries the label but is not configured.
	fakeClient := fake.NewClientBuilder().WithScheme(s).WithObjects(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "cluster-b"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "plain"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   "stale",
			Labels: map[string]string{clusterConfigNamespaceLabel: clusterConfigNamespaceLabelValue},
		}},
	).Build()
	r := &ReconcileGitopsService{Client: fakeClient, Scheme: s}
	ctx := context.Background()

	assert.NilError(t, r.reconcileValidatingAdmissionPolicies(ctx, logf.Log))

	assertHasClusterConfigLabel(t, r, "cluster-a", true)
	assertHasClusterConfigLabel(t, r, "cluster-b", true)
	assertHasClusterConfigLabel(t, r, "plain", false)
	assertHasClusterConfigLabel(t, r, "stale", false) // label removed: not in the configured list

	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: ClusterScopedCreatorPolicyName}, binding))
	assert.Equal(t, binding.Spec.MatchResources.NamespaceSelector.MatchLabels[clusterConfigNamespaceLabel],
		clusterConfigNamespaceLabelValue)
}

// TestReconcileClusterScopedPolicy_Wildcard checks that '*' binds the policy to every namespace
// through an empty selector, and labels nothing.
func TestReconcileClusterScopedPolicy_Wildcard(t *testing.T) {
	util.SetValidatingAdmissionPolicyAPIFound(true)
	defer util.SetValidatingAdmissionPolicyAPIFound(false)
	t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", "*")

	s := scheme.Scheme
	fakeClient := fake.NewClientBuilder().WithScheme(s).WithObjects(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "anything"}},
	).Build()
	r := &ReconcileGitopsService{Client: fakeClient, Scheme: s}
	ctx := context.Background()

	assert.NilError(t, r.reconcileValidatingAdmissionPolicies(ctx, logf.Log))

	// No namespace is labeled under the wildcard; the binding matches them all with an empty selector.
	assertHasClusterConfigLabel(t, r, "anything", false)

	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: ClusterScopedCreatorPolicyName}, binding))
	sel := binding.Spec.MatchResources.NamespaceSelector
	assert.Equal(t, len(sel.MatchLabels), 0)
	assert.Equal(t, len(sel.MatchExpressions), 0)
}

func TestClusterConfigNamespaces_Parsing(t *testing.T) {
	cases := []struct {
		raw          string
		wantList     []string
		wantWildcard bool
	}{
		{"", nil, false},
		{"  ", nil, false},
		{"a, b ,c", []string{"a", "b", "c"}, false},
		{"*", nil, true},
		{"*, a", nil, true},
	}
	for _, tc := range cases {
		t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", tc.raw)
		list, wildcard := clusterConfigNamespaces()
		assert.Equal(t, wildcard, tc.wantWildcard, "raw=%q", tc.raw)
		assert.DeepEqual(t, list, tc.wantList)
	}
}

func assertHasClusterConfigLabel(t *testing.T, r *ReconcileGitopsService, name string, want bool) {
	t.Helper()
	ns := &corev1.Namespace{}
	assert.NilError(t, r.Client.Get(context.Background(), types.NamespacedName{Name: name}, ns))
	_, has := ns.Labels[clusterConfigNamespaceLabel]
	assert.Equal(t, has, want, "namespace %s cluster-config label presence", name)
}
