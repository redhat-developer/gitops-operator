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
	"github.com/redhat-developer/gitops-operator/argocd-operator/controllers/argocd"
	"github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture"
	argocdFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/argocd"
	deploymentFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/deployment"
	k8sFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/k8s"
	osFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/os"
	statefulsetFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/statefulset"
	fixtureUtils "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/utils"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var _ = Describe("GitOps Operator Parallel E2E Tests", func() {

	Context("1-145_validate_idler_scaledown", func() {

		var (
			k8sClient client.Client
			ctx       context.Context
		)

		BeforeEach(func() {
			fixture.EnsureParallelCleanSlate()
			k8sClient, _ = fixtureUtils.GetE2ETestKubeClient()
			ctx = context.Background()
		})

		It("verifies that setting the idled annotation on the ArgoCD CR scales workloads to 0 replicas, and removing it restores them", func() {

			By("creating a basic Argo CD instance")
			ns, cleanupFunc := fixture.CreateRandomE2ETestNamespaceWithCleanupFunc()
			DeferCleanup(cleanupFunc)

			if fixture.RunningOnOpenShift() {
				By("granting the default service account anyuid SCC permission, required by the Image Updater pod")
				_, err := osFixture.ExecCommand("oc", "adm", "policy", "add-scc-to-user", "anyuid", "-z", "default", "-n", ns.Name)
				Expect(err).NotTo(HaveOccurred(), "Failed to add anyuid SCC to default service account")
			}

			argoCD := &argov1beta1api.ArgoCD{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "example-argocd",
					Namespace: ns.Name,
				},
				Spec: argov1beta1api.ArgoCDSpec{
					// Enable ApplicationSet, SSO/Dex, and Image Updater so their Deployments are also
					// created and can be verified below, matching the components present on a default instance.
					ApplicationSet: &argov1beta1api.ArgoCDApplicationSet{
						Enabled: new(true),
					},
					SSO: &argov1beta1api.ArgoCDSSOSpec{
						Provider: argov1beta1api.SSOProviderTypeDex,
						Dex: &argov1beta1api.ArgoCDDexSpec{
							// A static connector config (rather than OpenShiftOAuth) keeps this test
							// portable across OpenShift and vanilla Kubernetes (e.g. KinD).
							Config: "test-config",
						},
					},
					ImageUpdater: argov1beta1api.ArgoCDImageUpdaterSpec{
						Enabled: true,
					},
				},
			}
			Expect(k8sClient.Create(ctx, argoCD)).To(Succeed())

			By("waiting for ArgoCD CR to be reconciled and the instance to be ready")
			Eventually(argoCD, "5m", "5s").Should(argocdFixture.BeAvailable())

			serverDepl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "example-argocd-server", Namespace: ns.Name}}
			repoDepl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "example-argocd-repo-server", Namespace: ns.Name}}
			redisDepl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "example-argocd-redis", Namespace: ns.Name}}
			appSetDepl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "example-argocd-applicationset-controller", Namespace: ns.Name}}
			dexDepl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "example-argocd-dex-server", Namespace: ns.Name}}
			imageUpdaterDepl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "example-argocd-argocd-image-updater-controller", Namespace: ns.Name}}
			appControllerSS := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "example-argocd-application-controller", Namespace: ns.Name}}

			deployments := []*appsv1.Deployment{serverDepl, repoDepl, redisDepl, appSetDepl, dexDepl, imageUpdaterDepl}

			By("verifying the workloads have started with their normal, non-idled replica counts")
			for _, depl := range deployments {
				Eventually(depl).Should(k8sFixture.ExistByName())
				Eventually(depl).Should(deploymentFixture.HaveReplicas(1))
			}
			Eventually(appControllerSS).Should(k8sFixture.ExistByName())
			Eventually(appControllerSS).Should(statefulsetFixture.HaveReplicas(1))

			By("setting the idled annotation on the ArgoCD CR")
			argocdFixture.Update(argoCD, func(ac *argov1beta1api.ArgoCD) {
				if ac.Annotations == nil {
					ac.Annotations = map[string]string{}
				}
				ac.Annotations[argocd.ArgoCDIdledAnnotationKey] = "true"
			})

			By("verifying the workloads are scaled down to 0 replicas while idled")
			for _, depl := range deployments {
				Eventually(depl).Should(deploymentFixture.HaveReplicas(0))
			}
			Eventually(appControllerSS).Should(statefulsetFixture.HaveReplicas(0))

			By("removing the idled annotation from the ArgoCD CR")
			argocdFixture.Update(argoCD, func(ac *argov1beta1api.ArgoCD) {
				delete(ac.Annotations, argocd.ArgoCDIdledAnnotationKey)
			})

			By("verifying the workloads are scaled back up to their normal replica counts")
			for _, depl := range deployments {
				Eventually(depl, "3m", "5s").Should(deploymentFixture.HaveReplicas(1))
			}
			Eventually(appControllerSS, "3m", "5s").Should(statefulsetFixture.HaveReplicas(1))

			By("verifying the ArgoCD CR is available again")
			Eventually(argoCD, "5m", "5s").Should(argocdFixture.BeAvailable())

		})

		It("verifies that un-idling restores the replica counts configured on the ArgoCD CR, rather than the component defaults", func() {

			By("creating an Argo CD instance with Server, Repo Server, and Application Controller replicas set to 2")
			ns, cleanupFunc := fixture.CreateRandomE2ETestNamespaceWithCleanupFunc()
			DeferCleanup(cleanupFunc)

			argoCD := &argov1beta1api.ArgoCD{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "example-argocd",
					Namespace: ns.Name,
				},
				Spec: argov1beta1api.ArgoCDSpec{
					Server: argov1beta1api.ArgoCDServerSpec{
						Replicas: new(int32(2)),
					},
					Repo: argov1beta1api.ArgoCDRepoSpec{
						Replicas: new(int32(2)),
					},
					Controller: argov1beta1api.ArgoCDApplicationControllerSpec{
						Sharding: argov1beta1api.ArgoCDApplicationControllerShardSpec{
							Enabled:  true,
							Replicas: 2,
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, argoCD)).To(Succeed())

			By("waiting for ArgoCD CR to be reconciled and the instance to be ready")
			Eventually(argoCD, "5m", "5s").Should(argocdFixture.BeAvailable())

			serverDepl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "example-argocd-server", Namespace: ns.Name}}
			repoDepl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "example-argocd-repo-server", Namespace: ns.Name}}
			appControllerSS := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "example-argocd-application-controller", Namespace: ns.Name}}

			By("verifying the Server, Repo Server, and Application Controller workloads start at the CR-configured replica count of 2")
			Eventually(serverDepl).Should(k8sFixture.ExistByName())
			Eventually(serverDepl).Should(deploymentFixture.HaveReplicas(2))
			Eventually(repoDepl).Should(k8sFixture.ExistByName())
			Eventually(repoDepl).Should(deploymentFixture.HaveReplicas(2))
			Eventually(appControllerSS).Should(k8sFixture.ExistByName())
			Eventually(appControllerSS).Should(statefulsetFixture.HaveReplicas(2))

			By("setting the idled annotation on the ArgoCD CR")
			argocdFixture.Update(argoCD, func(ac *argov1beta1api.ArgoCD) {
				if ac.Annotations == nil {
					ac.Annotations = map[string]string{}
				}
				ac.Annotations[argocd.ArgoCDIdledAnnotationKey] = "true"
			})

			By("verifying the Server, Repo Server, and Application Controller workloads are scaled down to 0 replicas while idled")
			Eventually(serverDepl).Should(deploymentFixture.HaveReplicas(0))
			Eventually(repoDepl).Should(deploymentFixture.HaveReplicas(0))
			Eventually(appControllerSS).Should(statefulsetFixture.HaveReplicas(0))

			By("removing the idled annotation from the ArgoCD CR")
			argocdFixture.Update(argoCD, func(ac *argov1beta1api.ArgoCD) {
				delete(ac.Annotations, argocd.ArgoCDIdledAnnotationKey)
			})

			By("verifying the Server, Repo Server, and Application Controller workloads are scaled back up to 2 replicas (the value configured on the CR before idling), not the component default of 1")
			Eventually(serverDepl, "3m", "5s").Should(deploymentFixture.HaveReplicas(2))
			Eventually(repoDepl, "3m", "5s").Should(deploymentFixture.HaveReplicas(2))
			Eventually(appControllerSS, "3m", "5s").Should(statefulsetFixture.HaveReplicas(2))

			By("verifying the ArgoCD CR is available again")
			Eventually(argoCD, "5m", "5s").Should(argocdFixture.BeAvailable())

		})

	})
})
