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

package sequential

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	argov1beta1api "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture"
	k8sFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/k8s"
	"github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/utils"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var _ = Describe("GitOps Operator Sequential E2E Tests", func() {

	Context("1-143_validate_creator_privilege_admission_policy", func() {

		// The tenant is a plain username rather than a ServiceAccount: it is the shape of the
		// OLM role-aggregation escalation this policy closes, where a human with namespace 'edit'
		// reaches namespace 'admin' through an operand ServiceAccount.
		const tenantUser = "test-1-143-tenant"

		var (
			ctx        context.Context
			k8sClient  client.Client
			tenantClnt client.Client
			ns         *corev1.Namespace
		)

		BeforeEach(func() {
			fixture.EnsureSequentialCleanSlate()
			ctx = context.Background()
			k8sClient, _ = utils.GetE2ETestKubeClient()
			tenantClnt, _ = utils.GetE2ETestKubeClientWithImpersonation(tenantUser)
		})

		// grantInNamespace binds a Role with the given rules to the tenant user in ns.
		grantInNamespace := func(name string, rules []rbacv1.PolicyRule) {
			role := &rbacv1.Role{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns.Name},
				Rules:      rules,
			}
			Expect(k8sClient.Create(ctx, role)).To(Succeed())
			DeferCleanup(func() {
				Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, role))).To(Succeed())
			})

			roleBinding := &rbacv1.RoleBinding{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns.Name},
				RoleRef: rbacv1.RoleRef{
					APIGroup: rbacv1.GroupName,
					Kind:     "Role",
					Name:     name,
				},
				Subjects: []rbacv1.Subject{{
					Kind:     rbacv1.UserKind,
					APIGroup: rbacv1.GroupName,
					Name:     tenantUser,
				}},
			}
			Expect(k8sClient.Create(ctx, roleBinding)).To(Succeed())
			DeferCleanup(func() {
				Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, roleBinding))).To(Succeed())
			})
		}

		// grantCRAccess gives the tenant full access to the Argo CD custom resources in ns, which
		// is what OLM's aggregated edit role hands to any namespace editor. Granting it explicitly
		// keeps the test meaningful on clusters where role aggregation has been disabled: the only
		// thing left that can reject the request is the admission policy under test.
		grantCRAccess := func() {
			grantInNamespace("test-1-143-cr-access", []rbacv1.PolicyRule{{
				APIGroups: []string{"argoproj.io"},
				Resources: []string{"argocds", "namespacemanagements"},
				Verbs:     []string{"get", "list", "watch", "create", "update", "patch", "delete"},
			}})
		}

		// grantRBACWrite gives the tenant the privilege the policy demands: the ability to create
		// the Roles and RoleBindings that the operator would otherwise create on their behalf.
		grantRBACWrite := func() {
			grantInNamespace("test-1-143-rbac-write", []rbacv1.PolicyRule{{
				APIGroups: []string{rbacv1.GroupName},
				Resources: []string{"roles", "rolebindings"},
				Verbs:     []string{"create"},
			}})
		}

		newArgoCD := func() *argov1beta1api.ArgoCD {
			return &argov1beta1api.ArgoCD{
				ObjectMeta: metav1.ObjectMeta{Name: "test-1-143-argocd", Namespace: ns.Name},
				Spec:       argov1beta1api.ArgoCDSpec{},
			}
		}

		// The managing instance is named but never contacted: every create below is a dry run,
		// and the policy decides on the requester's own RBAC alone. A test-owned name is used
		// rather than 'openshift-gitops' so the spec does not depend on the default instance,
		// which the operator only installs on OpenShift.
		newNamespaceManagement := func() *argov1beta1api.NamespaceManagement {
			return &argov1beta1api.NamespaceManagement{
				ObjectMeta: metav1.ObjectMeta{Name: "test-1-143-nm", Namespace: ns.Name},
				Spec: argov1beta1api.NamespaceManagementSpec{
					ManagedBy: "test-1-143-managing-argocd",
				},
			}
		}

		It("creates the creator-privilege ValidatingAdmissionPolicies and their bindings", func() {
			for _, name := range []string{
				"openshift-gitops-argocd-creator-privilege-check",
				"openshift-gitops-namespacemanagement-creator-privilege-check",
			} {
				By("verifying ValidatingAdmissionPolicy " + name + " exists")
				policy := &admissionregistrationv1.ValidatingAdmissionPolicy{
					ObjectMeta: metav1.ObjectMeta{Name: name},
				}
				Eventually(policy, "2m", "5s").Should(k8sFixture.ExistByName())

				By("verifying it fails closed and denies on violation")
				Expect(*policy.Spec.FailurePolicy).To(Equal(admissionregistrationv1.Fail))

				binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{
					ObjectMeta: metav1.ObjectMeta{Name: name},
				}
				Eventually(binding, "2m", "5s").Should(k8sFixture.ExistByName())
				Expect(binding.Spec.PolicyName).To(Equal(name))
				Expect(binding.Spec.ValidationActions).
					To(ConsistOf(admissionregistrationv1.Deny))
			}
		})

		It("denies an ArgoCD resource from a tenant that cannot grant RBAC in the namespace, and allows it once they can", func() {
			var cleanupNamespace func()
			ns, cleanupNamespace = fixture.CreateRandomE2ETestNamespaceWithCleanupFunc()
			DeferCleanup(cleanupNamespace)
			grantCRAccess()

			By("verifying the ArgoCD resource is rejected by the admission policy")
			// The message distinguishes a policy rejection from a plain RBAC denial: the tenant
			// was granted create on argocds above, so RBAC alone would have let this through.
			Eventually(func() error {
				return tenantClnt.Create(ctx, newArgoCD(), client.DryRunAll)
			}, "1m", "5s").Should(MatchError(
				And(
					WithTransform(apierrors.IsForbidden, BeTrue()),
					MatchRegexp("roles and rolebindings"),
				),
			))

			By("granting the tenant the ability to create roles and rolebindings in the namespace")
			grantRBACWrite()

			By("verifying the ArgoCD resource is now accepted")
			Eventually(func() error {
				return tenantClnt.Create(ctx, newArgoCD(), client.DryRunAll)
			}, "2m", "5s").Should(Succeed())
		})

		It("denies a NamespaceManagement resource from a tenant that cannot grant RBAC in the namespace, and allows it once they can", func() {
			var cleanupNamespace func()
			ns, cleanupNamespace = fixture.CreateRandomE2ETestNamespaceWithCleanupFunc()
			DeferCleanup(cleanupNamespace)
			grantCRAccess()

			By("verifying the NamespaceManagement resource is rejected by the admission policy")
			Eventually(func() error {
				return tenantClnt.Create(ctx, newNamespaceManagement(), client.DryRunAll)
			}, "1m", "5s").Should(MatchError(
				And(
					WithTransform(apierrors.IsForbidden, BeTrue()),
					MatchRegexp("roles and rolebindings"),
				),
			))

			By("granting the tenant the ability to create roles and rolebindings in the namespace")
			grantRBACWrite()

			By("verifying the NamespaceManagement resource is now accepted")
			Eventually(func() error {
				return tenantClnt.Create(ctx, newNamespaceManagement(), client.DryRunAll)
			}, "2m", "5s").Should(Succeed())
		})

		It("does not interfere with the default Argo CD instance in openshift-gitops", func() {
			// The 'openshift-gitops' default instance is installed by the operator only on
			// OpenShift, so there is nothing to assert about it on a non-OpenShift (xKS)
			// cluster. The specs above cover the policy behaviour on every platform.
			fixture.EnsureRunningOnOpenShift()

			By("verifying the default instance, created by the operator, still exists and is available")
			Consistently(func() error {
				argoCD := &argov1beta1api.ArgoCD{}
				return k8sClient.Get(ctx, client.ObjectKey{
					Name: "openshift-gitops", Namespace: "openshift-gitops"}, argoCD)
			}, "30s", "5s").Should(Succeed())
		})
	})
})
