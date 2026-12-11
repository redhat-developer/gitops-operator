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

package parallel

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	argov1beta1api "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture"
	argocdFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/argocd"
	configmapFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/configmap"
	fixtureUtils "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/utils"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

var _ = Describe("GitOps Operator Parallel E2E Tests", func() {

	Context("1-146_validate_status_badge_root_url", func() {

		var (
			k8sClient client.Client
			ctx       context.Context
		)

		BeforeEach(func() {
			fixture.EnsureParallelCleanSlate()
			k8sClient, _ = fixtureUtils.GetE2ETestKubeClient()
			ctx = context.Background()
		})

		It("verifies status badge root URL is applied, updated, and cleared in argocd-cm", func() {

			By("creating simple namespace-scoped Argo CD instance")
			ns := fixture.CreatePerTestNs()

			argoCD := &argov1beta1api.ArgoCD{
				ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: ns.Name},
			}
			Expect(k8sClient.Create(ctx, argoCD)).To(Succeed())

			By("waiting for ArgoCD CR to be reconciled and the instance to be ready")
			Eventually(argoCD, "5m", "5s").Should(argocdFixture.BeAvailable())

			argocdConfigMap := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "argocd-cm", Namespace: ns.Name}}

			By("verifying statusbadge.url is absent from argocd-cm by default")
			Eventually(argocdConfigMap, "2m", "5s").Should(configmapFixture.NotHaveStringDataKey("statusbadge.url"))

			By("configuring status badge enabled and root URL on the ArgoCD CR")
			argocdFixture.Update(argoCD, func(ac *argov1beta1api.ArgoCD) {
				ac.Spec.StatusBadgeEnabled = false
				ac.Spec.StatusBadgeRootUrl = "https://custom.example.com/"
			})

			By("verifying status badge settings are stored in argocd-cm ConfigMap")
			Eventually(argocdConfigMap, "2m", "5s").Should(And(
				configmapFixture.HaveStringDataKeyValue("statusbadge.enabled", "false"),
				configmapFixture.HaveStringDataKeyValue("statusbadge.url", "https://custom.example.com/"),
			))

			By("updating the status badge enabled and root URL")
			argocdFixture.Update(argoCD, func(ac *argov1beta1api.ArgoCD) {
				ac.Spec.StatusBadgeEnabled = true
				ac.Spec.StatusBadgeRootUrl = "https://updated.example.com/"
			})

			By("verifying the updated enabled and root URL is reflected in ConfigMap")
			Eventually(argocdConfigMap, "2m", "5s").Should(And(
				configmapFixture.HaveStringDataKeyValue("statusbadge.enabled", "true"),
				configmapFixture.HaveStringDataKeyValue("statusbadge.url", "https://updated.example.com/"),
			))

			By("clearing the status badge root URL")
			argocdFixture.Update(argoCD, func(ac *argov1beta1api.ArgoCD) {
				ac.Spec.StatusBadgeRootUrl = ""
			})

			By("verifying statusbadge.url is removed from ConfigMap while enabled remains true")
			Eventually(argocdConfigMap, "2m", "5s").Should(And(
				configmapFixture.HaveStringDataKeyValue("statusbadge.enabled", "true"),
				configmapFixture.NotHaveStringDataKey("statusbadge.url"),
			))
		})
	})
})
