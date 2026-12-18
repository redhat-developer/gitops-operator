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
	"fmt"
	"testing"

	argocdcommon "github.com/redhat-developer/gitops-operator/argocd-operator/common"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	plugincel "k8s.io/apiserver/pkg/admission/plugin/cel"
	"k8s.io/apiserver/pkg/admission/plugin/policy/validating"
	"k8s.io/apiserver/pkg/cel/environment"
)

// TestAdmissionPolicyCELCompiles compiles every CEL expression the operator ships through the same
// compiler the API server uses to admit a ValidatingAdmissionPolicy.
//
// Without this, a malformed expression is only discovered on a live cluster: the API server
// rejects the policy object, the operator logs an error, and - because nothing else enforces the
// check - the escalation the policy exists to prevent is silently open.
func TestAdmissionPolicyCELCompiles(t *testing.T) {
	envSet := environment.MustBaseEnvSet(environment.DefaultCompatibilityVersion())
	compiler, err := plugincel.NewCompositedCompiler(envSet)
	if err != nil {
		t.Fatalf("failed to create CEL compiler: %v", err)
	}

	// HasAuthorizer mirrors what the API server grants a ValidatingAdmissionPolicy: the policies
	// rely on the 'authorizer' variable to check the requester's own permissions.
	opts := plugincel.OptionalVariableDeclarations{HasParams: false, HasAuthorizer: true}

	for _, variable := range []*validating.Variable{
		{Name: SingleArgoCDPerNamespacePolicyName, Expression: fmt.Sprintf(
			`!has(namespaceObject.metadata.labels) || !(%q in namespaceObject.metadata.labels) || `+
				`namespaceObject.metadata.labels[%q] == object.metadata.name`, argocdcommon.ArgoCDInstanceNamespaceLabel, argocdcommon.ArgoCDInstanceNamespaceLabel)},
	} {
		if result := compiler.CompileAndStoreVariable(variable, opts, environment.StoredExpressions); result.Error != nil {
			t.Fatalf("variable %q failed to compile: %v", variable.Name, result.Error)
		}
	}

	for _, policy := range []*admissionregistrationv1.ValidatingAdmissionPolicy{
		newSingleArgoCDPerNamespacePolicy(),
	} {
		for i, validation := range policy.Spec.Validations {
			compileOrFail(t, compiler, opts, policy.Name, "expression",
				&validating.ValidationCondition{Expression: validation.Expression}, i)
			compileOrFail(t, compiler, opts, policy.Name, "messageExpression",
				&validating.MessageExpressionCondition{MessageExpression: validation.MessageExpression}, i)
		}
	}
}

func compileOrFail(t *testing.T, compiler *plugincel.CompositedCompiler, opts plugincel.OptionalVariableDeclarations, policyName, field string, accessor plugincel.ExpressionAccessor, index int) {
	t.Helper()

	evaluator := compiler.CompileCondition([]plugincel.ExpressionAccessor{accessor}, opts, environment.StoredExpressions)
	for _, compileErr := range evaluator.CompilationErrors() {
		if compileErr != nil {
			t.Errorf("policy %s: validations[%d].%s failed to compile: %v", policyName, index, field, compileErr)
		}
	}
}
