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
	} {
		assert.Assert(t, policy.Spec.FailurePolicy != nil, "%s: failurePolicy defaults to Fail", policy.Name)

		match := policy.Spec.MatchConstraints
		assert.Assert(t, match.MatchPolicy != nil, "%s: matchPolicy defaults to Equivalent", policy.Name)
		assert.Assert(t, match.NamespaceSelector != nil, "%s: namespaceSelector defaults to {}", policy.Name)
		assert.Assert(t, match.ObjectSelector != nil, "%s: objectSelector defaults to {}", policy.Name)
		for i, rule := range match.ResourceRules {
			assert.Assert(t, rule.Scope != nil, "%s: resourceRules[%d].scope defaults to *", policy.Name, i)
		}

		// An empty namespaceSelector is what makes the policy apply cluster-wide. A non-empty one
		// would silently exempt namespaces, which is the escalation this policy exists to stop.
		assert.Equal(t, len(match.NamespaceSelector.MatchLabels), 0)
		assert.Equal(t, len(match.NamespaceSelector.MatchExpressions), 0)
	}
}
