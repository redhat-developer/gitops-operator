/*
Copyright 2025.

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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	argov1beta1api "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture"
	argocdFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/argocd"
	fixtureUtils "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/utils"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// isGitOpsOwnedWorkload returns true for Argo CD and GitOps operator workloads.
// This excludes Applications that Argo CD may deploy into the same namespace.
func isGitOpsOwnedWorkload(labels map[string]string) bool {
	if labels == nil {
		return false
	}
	switch labels["app.kubernetes.io/part-of"] {
	case "argocd", "gitops-plugin":
		return true
	}
	// openshift-gitops-operator controller Deployment.
	return labels["control-plane"] == "gitops-operator"
}

func expectReadOnlyRootFilesystem(g Gomega, container corev1.Container, workloadName string) {
	g.Expect(container.SecurityContext).ToNot(BeNil(),
		"container %q in %s must have securityContext set", container.Name, workloadName)
	g.Expect(container.SecurityContext.ReadOnlyRootFilesystem).ToNot(BeNil(),
		"container %q in %s must explicitly set readOnlyRootFilesystem", container.Name, workloadName)
	g.Expect(*container.SecurityContext.ReadOnlyRootFilesystem).To(BeTrue(),
		"container %q in %s must have readOnlyRootFilesystem set to true", container.Name, workloadName)
}

func expectContainerAttributes(g Gomega, container corev1.Container, workloadName string, expected corev1.SecurityContext) {
	g.Expect(container.SecurityContext).ToNot(BeNil(), "container %s in %s has no security context", container.Name, workloadName)
	g.Expect(*container.SecurityContext).To(Equal(expected), "container %s in %s has unexpected security context", container.Name, workloadName)
	g.Expect(container.Resources.Limits).ToNot(BeNil(), "container %s in %s has no limits", container.Name, workloadName)
	g.Expect(container.Resources.Requests).ToNot(BeNil(), "container %s in %s has no requests", container.Name, workloadName)
}

func expectPodSpecAttributes(g Gomega, podSpec corev1.PodSpec, workloadName string, expected corev1.SecurityContext) {
	if fixture.RunningOnOpenShift() {
		g.Expect(podSpec.SecurityContext).ToNot(BeNil(), "workload %s has no pod security context", workloadName)
		g.Expect(podSpec.SecurityContext.SeccompProfile).ToNot(BeNil(), "workload %s has no seccomp profile", workloadName)
		g.Expect(podSpec.SecurityContext.SeccompProfile.Type).To(Equal(corev1.SeccompProfileTypeRuntimeDefault),
			"workload %s has unexpected seccomp profile", workloadName)
	}

	g.Expect(podSpec.Containers).To(HaveLen(1), "workload %s should have one container", workloadName)
	for _, container := range podSpec.Containers {
		expectContainerAttributes(g, container, workloadName, expected)
	}
	for _, container := range podSpec.InitContainers {
		expectContainerAttributes(g, container, workloadName, expected)
	}
}

func verifyNamespaceWorkloadsReadOnlyRootFilesystem(ctx context.Context, k8sClient client.Client, namespace string) {
	Eventually(func(g Gomega) {
		checked := 0

		deplList := &appsv1.DeploymentList{}
		g.Expect(k8sClient.List(ctx, deplList, client.InNamespace(namespace))).To(Succeed())
		for _, depl := range deplList.Items {
			if !isGitOpsOwnedWorkload(depl.Labels) {
				continue
			}
			workloadName := fmt.Sprintf("Deployment/%s", depl.Name)
			for _, container := range depl.Spec.Template.Spec.InitContainers {
				expectReadOnlyRootFilesystem(g, container, workloadName)
			}
			for _, container := range depl.Spec.Template.Spec.Containers {
				expectReadOnlyRootFilesystem(g, container, workloadName)
			}
			checked++
		}

		ssList := &appsv1.StatefulSetList{}
		g.Expect(k8sClient.List(ctx, ssList, client.InNamespace(namespace))).To(Succeed())
		for _, ss := range ssList.Items {
			if !isGitOpsOwnedWorkload(ss.Labels) {
				continue
			}
			workloadName := fmt.Sprintf("StatefulSet/%s", ss.Name)
			for _, container := range ss.Spec.Template.Spec.InitContainers {
				expectReadOnlyRootFilesystem(g, container, workloadName)
			}
			for _, container := range ss.Spec.Template.Spec.Containers {
				expectReadOnlyRootFilesystem(g, container, workloadName)
			}
			checked++
		}

		g.Expect(checked).To(BeNumerically(">", 0),
			"expected at least one GitOps-owned workload in namespace %s", namespace)
	}, "2m", "5s").Should(Succeed())
}

var _ = Describe("GitOps Operator Parallel E2E Tests", func() {

	Context("1-064_validate_deployment_attributes", func() {

		var (
			k8sClient client.Client
			ctx       context.Context
		)

		expectedSecurityContext := corev1.SecurityContext{
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			AllowPrivilegeEscalation: new(false),
			RunAsNonRoot:             new(true),
			ReadOnlyRootFilesystem:   new(true),
			SeccompProfile: &corev1.SeccompProfile{
				Type:             corev1.SeccompProfileTypeRuntimeDefault,
				LocalhostProfile: nil,
			},
		}

		initialResources := &corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("500m"),
				corev1.ResourceMemory: resource.MustParse("512Mi"),
			},
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("250m"),
				corev1.ResourceMemory: resource.MustParse("256Mi"),
			},
		}

		BeforeEach(func() {
			fixture.EnsureParallelCleanSlate()

			k8sClient, _ = fixtureUtils.GetE2ETestKubeClient()
			ctx = context.Background()
		})

		It("verifies that Argo CD deployments have expected config", func() {

			By("creating simple namespace-scoped Argo CD instance")
			ns, cleanupFunc := fixture.CreateRandomE2ETestNamespaceWithCleanupFunc()
			DeferCleanup(cleanupFunc)

			argoCD := &argov1beta1api.ArgoCD{
				ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: ns.Name},
				Spec: argov1beta1api.ArgoCDSpec{
					Controller: argov1beta1api.ArgoCDApplicationControllerSpec{
						Resources: initialResources,
					},
					ApplicationSet: &argov1beta1api.ArgoCDApplicationSet{
						Resources: initialResources,
					},
					Notifications: argov1beta1api.ArgoCDNotifications{
						Enabled:   true,
						Resources: initialResources,
					},
					Redis: argov1beta1api.ArgoCDRedisSpec{
						Resources: initialResources,
					},
					Repo: argov1beta1api.ArgoCDRepoSpec{
						Resources: initialResources,
						// Creates new init container
						SystemCATrust: &argov1beta1api.ArgoCDSystemCATrustSpec{
							DropImageCertificates: true,
						},
						// TODO: override the Ubuntu specified image with a RHEL one. Drop once all images are on UBI
						Image:   "quay.io/redhat-user-workloads/rh-openshift-gitops-tenant/argocd-rhel9",
						Version: "main",
					},
					Server: argov1beta1api.ArgoCDServerSpec{
						Resources: initialResources,
					},
					CommitServer: argov1beta1api.ArgoCDCommitServerSpec{
						Resources: initialResources,
					},
					SourceHydrator: argov1beta1api.ArgoCDSourceHydratorSpec{
						// Needed for commit server
						Enabled: new(true),
					},
					ImageUpdater: argov1beta1api.ArgoCDImageUpdaterSpec{
						Enabled:   true,
						Resources: initialResources,
					},
				},
			}

			if fixture.RunningOnOpenShift() {
				argoCD.Spec.SSO = &argov1beta1api.ArgoCDSSOSpec{
					Provider: argov1beta1api.SSOProviderTypeDex,
					Dex: &argov1beta1api.ArgoCDDexSpec{
						OpenShiftOAuth: true,
						Resources:      initialResources,
					},
				}
			}

			Expect(k8sClient.Create(ctx, argoCD)).To(Succeed())

			By("waiting for ArgoCD to be ready")
			Eventually(argoCD, "5m", "5s").Should(argocdFixture.BeAvailable())

			// GITOPS-7256: select GitOps-owned Deployments and StatefulSets by label, including
			// any component that is not in a fixed name list. The floor waits until the
			// components enabled above exist; additional owned workloads are checked too.
			By("verifying that each GitOps-owned workload has the expected security context and resources")
			Eventually(func(g Gomega) {
				minDeployments := 7
				if fixture.RunningOnOpenShift() {
					minDeployments = 8 // dex-server
				}

				deplList := &appsv1.DeploymentList{}
				g.Expect(k8sClient.List(ctx, deplList, client.InNamespace(ns.Name))).To(Succeed())
				ownedDeployments := 0
				for _, depl := range deplList.Items {
					if !isGitOpsOwnedWorkload(depl.Labels) {
						continue
					}
					ownedDeployments++
					expectPodSpecAttributes(g, depl.Spec.Template.Spec, fmt.Sprintf("Deployment/%s", depl.Name), expectedSecurityContext)
				}
				g.Expect(ownedDeployments).To(BeNumerically(">=", minDeployments),
					"expected at least %d GitOps-owned deployments in %s", minDeployments, ns.Name)

				ssList := &appsv1.StatefulSetList{}
				g.Expect(k8sClient.List(ctx, ssList, client.InNamespace(ns.Name))).To(Succeed())
				ownedStatefulSets := 0
				for _, ss := range ssList.Items {
					if !isGitOpsOwnedWorkload(ss.Labels) {
						continue
					}
					ownedStatefulSets++
					expectPodSpecAttributes(g, ss.Spec.Template.Spec, fmt.Sprintf("StatefulSet/%s", ss.Name), expectedSecurityContext)
				}
				g.Expect(ownedStatefulSets).To(BeNumerically(">=", 1),
					"expected the application-controller StatefulSet in %s", ns.Name)
			}, "2m", "5s").Should(Succeed())
		})

		It("verifies that openshift-gitops and operator workloads explicitly set readOnlyRootFilesystem to true", Label("openshift"), func() {

			openshiftGitopsArgoCD, err := argocdFixture.GetOpenShiftGitOpsNSArgoCD()
			Expect(err).ToNot(HaveOccurred())

			By("verifying that the openshift-gitops Argo CD instance exists and is available")
			Eventually(openshiftGitopsArgoCD, "5m", "5s").Should(argocdFixture.BeAvailable())

			By("verifying openshift-gitops workloads have readOnlyRootFilesystem set to true")
			verifyNamespaceWorkloadsReadOnlyRootFilesystem(ctx, k8sClient, "openshift-gitops")

			By("verifying openshift-gitops-operator workloads have readOnlyRootFilesystem set to true")
			verifyNamespaceWorkloadsReadOnlyRootFilesystem(ctx, k8sClient, "openshift-gitops-operator")
		})
	})
})
