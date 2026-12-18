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
	"strings"
	"testing"

	argocdcommon "github.com/redhat-developer/gitops-operator/argocd-operator/common"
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

	for _, name := range []string{SingleArgoCDPerNamespacePolicyName} {
		policy := &admissionregistrationv1.ValidatingAdmissionPolicy{}
		assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: name}, policy))

		assert.Equal(t, *policy.Spec.FailurePolicy, admissionregistrationv1.Ignore)
		assert.Equal(t, len(policy.Spec.Validations), 1)
		assert.Equal(t, *policy.Spec.Validations[0].Reason, metav1.StatusReasonForbidden)

		binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
		assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: name}, binding))
		assert.Equal(t, binding.Spec.PolicyName, name)
		assert.DeepEqual(t, binding.Spec.ValidationActions,
			[]admissionregistrationv1.ValidationAction{admissionregistrationv1.Deny})
	}
}

func TestReconcileValidatingAdmissionPolicies_RepairsDrift(t *testing.T) {
	util.SetValidatingAdmissionPolicyAPIFound(true)
	defer util.SetValidatingAdmissionPolicyAPIFound(false)

	r := newAdmissionPolicyReconciler()
	ctx := context.Background()
	assert.NilError(t, r.reconcileValidatingAdmissionPolicies(ctx, logf.Log))

	// Someone weakens the policy and its binding.
	policy := &admissionregistrationv1.ValidatingAdmissionPolicy{}
	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: SingleArgoCDPerNamespacePolicyName}, policy))
	ignore := admissionregistrationv1.Ignore
	policy.Spec.FailurePolicy = &ignore
	policy.Spec.Validations[0].Expression = "true"
	assert.NilError(t, r.Client.Update(ctx, policy))

	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: SingleArgoCDPerNamespacePolicyName}, binding))
	binding.Spec.ValidationActions = []admissionregistrationv1.ValidationAction{admissionregistrationv1.Audit}
	assert.NilError(t, r.Client.Update(ctx, binding))

	assert.NilError(t, r.reconcileValidatingAdmissionPolicies(ctx, logf.Log))

	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: SingleArgoCDPerNamespacePolicyName}, policy))
	assert.Equal(t, *policy.Spec.FailurePolicy, admissionregistrationv1.Ignore)
	assert.Equal(t, policy.Spec.Validations[0].Expression, fmt.Sprintf(
		`!has(namespaceObject.metadata.labels) || !(%q in namespaceObject.metadata.labels) || `+
			`namespaceObject.metadata.labels[%q] == object.metadata.name`, argocdcommon.ArgoCDInstanceNamespaceLabel, argocdcommon.ArgoCDInstanceNamespaceLabel))

	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: SingleArgoCDPerNamespacePolicyName}, binding))
	assert.DeepEqual(t, binding.Spec.ValidationActions,
		[]admissionregistrationv1.ValidationAction{admissionregistrationv1.Deny})
}

func TestReconcileValidatingAdmissionPolicies_SkippedWhenAPIAbsent(t *testing.T) {
	util.SetValidatingAdmissionPolicyAPIFound(false)

	r := newAdmissionPolicyReconciler()
	ctx := context.Background()
	assert.NilError(t, r.reconcileValidatingAdmissionPolicies(ctx, logf.Log))

	policy := &admissionregistrationv1.ValidatingAdmissionPolicy{}
	err := r.Client.Get(ctx, types.NamespacedName{Name: SingleArgoCDPerNamespacePolicyName}, policy)
	assert.Assert(t, err != nil, "no policy should be created when the API is unavailable")
}

// TestSingleArgoCDPerNamespacePolicy checks the uniqueness policy: it matches argocds CREATE, gates on
// the namespace owner label versus the object's own name, and fails open (Ignore) because the operator
// reconcile guard is the authoritative backstop.
func TestSingleArgoCDPerNamespacePolicy(t *testing.T) {
	policy := newSingleArgoCDPerNamespacePolicy()

	rule := policy.Spec.MatchConstraints.ResourceRules[0]
	assert.DeepEqual(t, rule.Resources, []string{"argocds"})
	assert.DeepEqual(t, rule.Operations,
		[]admissionregistrationv1.OperationType{admissionregistrationv1.Create})

	// Not security-critical, and backstopped by the operator guard: must fail open, not closed.
	assert.Equal(t, *policy.Spec.FailurePolicy, admissionregistrationv1.Ignore)
	assert.Equal(t, *policy.Spec.Validations[0].Reason, metav1.StatusReasonForbidden)

	expr := policy.Spec.Validations[0].Expression
	assert.Assert(t, strings.Contains(expr, "gitops.openshift.io/argocd-instance"),
		"expression must gate on the owner label the operator writes")
	assert.Assert(t, strings.Contains(expr, "object.metadata.name"),
		"expression must allow the instance that already owns the namespace")
}

func TestReconcileValidatingAdmissionPolicies_CreatesSingleArgoCDPolicy(t *testing.T) {
	util.SetValidatingAdmissionPolicyAPIFound(true)
	defer util.SetValidatingAdmissionPolicyAPIFound(false)

	r := newAdmissionPolicyReconciler()
	ctx := context.Background()
	assert.NilError(t, r.reconcileValidatingAdmissionPolicies(ctx, logf.Log))

	policy := &admissionregistrationv1.ValidatingAdmissionPolicy{}
	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: SingleArgoCDPerNamespacePolicyName}, policy))

	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	assert.NilError(t, r.Client.Get(ctx, types.NamespacedName{Name: SingleArgoCDPerNamespacePolicyName}, binding))
	assert.DeepEqual(t, binding.Spec.ValidationActions,
		[]admissionregistrationv1.ValidationAction{admissionregistrationv1.Deny})
}
