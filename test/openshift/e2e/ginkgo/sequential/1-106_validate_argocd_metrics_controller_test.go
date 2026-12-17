package sequential

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	argov1beta1api "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture"
	argocdFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/argocd"
	k8sFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/k8s"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = Describe("GitOps Operator Sequential E2E Tests", func() {

	Context("1-106_validate_argocd_metrics_controller", func() {

		BeforeEach(func() {
			fixture.EnsureSequentialCleanSlate()
		})

		appSetMonitor := func() *monitoringv1.ServiceMonitor {
			return &monitoringv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{
				Name: "openshift-gitops-applicationset-controller", Namespace: "openshift-gitops",
			}}
		}

		// expectMetricsEnabled verifies that ArgoCD monitoring is enabled in 'openshift-gitops' ns
		expectMetricsEnabled := func() {

			openshiftGitopsNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops"}}
			Eventually(openshiftGitopsNS).Should(k8sFixture.HaveLabelWithValue("openshift.io/cluster-monitoring", "true"))

			// ServiceMonitors
			Eventually(appSetMonitor()).Should(k8sFixture.ExistByName())

			Eventually(&monitoringv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops", Namespace: "openshift-gitops"}}).Should(k8sFixture.ExistByName())

			Eventually(&monitoringv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-repo-server", Namespace: "openshift-gitops"}}).Should(k8sFixture.ExistByName())

			Eventually(&monitoringv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-server", Namespace: "openshift-gitops"}}).Should(k8sFixture.ExistByName())

			// Roles/Bindings

			Eventually(&rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-read", Namespace: "openshift-gitops"}}, "30s", "1s").Should(k8sFixture.ExistByName())

			Eventually(&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-prometheus-k8s-read-binding", Namespace: "openshift-gitops"}}).Should(k8sFixture.ExistByName())

			// PrometheusRules
			Eventually(&monitoringv1.PrometheusRule{ObjectMeta: metav1.ObjectMeta{Name: "gitops-operator-argocd-alerts", Namespace: "openshift-gitops"}}).Should(k8sFixture.ExistByName())
			Eventually(&monitoringv1.PrometheusRule{ObjectMeta: metav1.ObjectMeta{Name: "gitops-operator-argocd-sync-loop-alerts", Namespace: "openshift-gitops"}}).Should(k8sFixture.ExistByName())

		}

		It("verifies Argo CD metrics can be disabled and re-enabled", Label("openshift"), func() {

			By("verifying Argo CD metrics are enabled by default in openshift-gitops")

			defaultArgoCD, err := argocdFixture.GetOpenShiftGitOpsNSArgoCD()
			Expect(err).ToNot(HaveOccurred())
			Eventually(defaultArgoCD, "5m", "5s").Should(argocdFixture.BeAvailable())

			expectMetricsEnabled()

			By("disabling metrics via ArgoCD CR .spec.monitoring.disableMetrics")
			original := defaultArgoCD.Spec.Monitoring.DisableMetrics
			DeferCleanup(func() {
				argocdFixture.Update(defaultArgoCD, func(ac *argov1beta1api.ArgoCD) {
					ac.Spec.Monitoring.DisableMetrics = original
				})
			})

			argocdFixture.Update(defaultArgoCD, func(ac *argov1beta1api.ArgoCD) {
				ac.Spec.Monitoring.DisableMetrics = new(true)
			})

			By("verifying all metrics resources are in disabled state")
			Eventually(appSetMonitor()).Should(k8sFixture.NotExistByName())
			openshiftGitopsNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: defaultArgoCD.Namespace}}

			Eventually(openshiftGitopsNS).Should(k8sFixture.NotHaveLabelWithValue("openshift.io/cluster-monitoring", "true"))
			Consistently(openshiftGitopsNS).Should(k8sFixture.NotHaveLabelWithValue("openshift.io/cluster-monitoring", "true"))

			Eventually(&monitoringv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops", Namespace: "openshift-gitops"}}).Should(k8sFixture.NotExistByName())

			Eventually(&monitoringv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-repo-server", Namespace: "openshift-gitops"}}).Should(k8sFixture.NotExistByName())

			Eventually(&monitoringv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-server", Namespace: "openshift-gitops"}}).Should(k8sFixture.NotExistByName())

			Eventually(&rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-read", Namespace: "openshift-gitops"}}).Should(k8sFixture.NotExistByName())

			Eventually(&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-prometheus-k8s-read-binding", Namespace: "openshift-gitops"}}).Should(k8sFixture.NotExistByName())

			Eventually(&monitoringv1.PrometheusRule{ObjectMeta: metav1.ObjectMeta{Name: "gitops-operator-argocd-alerts", Namespace: "openshift-gitops"}}).Should(k8sFixture.NotExistByName())
			Eventually(&monitoringv1.PrometheusRule{ObjectMeta: metav1.ObjectMeta{Name: "gitops-operator-argocd-sync-loop-alerts", Namespace: "openshift-gitops"}}).Should(k8sFixture.NotExistByName())

			By("re-enabling metrics")
			argocdFixture.Update(defaultArgoCD, func(ac *argov1beta1api.ArgoCD) {
				ac.Spec.Monitoring.DisableMetrics = new(false)
			})

			By("verifying metrics are re-enabled")

			expectMetricsEnabled()

		})

		It("scrapes samples from the ApplicationSet controller metrics port", Label("openshift"), func(ctx SpecContext) {
			Eventually(appSetMonitor()).Should(k8sFixture.ExistByName())
			const target = `{namespace="openshift-gitops",service="openshift-gitops-applicationset-controller",endpoint="metrics"}`
			const query = "up" + target + " == 1 and scrape_samples_scraped" + target + " > 0"
			Eventually(ctx, func(g Gomega) {
				attemptCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				out, err := exec.CommandContext(attemptCtx, "oc", "exec", "-n", "openshift-monitoring", "prometheus-k8s-0", "-c", "prometheus",
					"--", "curl", "-fsSG", "--max-time", "10", "http://localhost:9090/api/v1/query", "--data-urlencode", "query="+query).Output()
				g.Expect(err).NotTo(HaveOccurred())
				var response struct {
					Status string
					Data   struct{ Result []json.RawMessage }
				}
				g.Expect(json.Unmarshal(out, &response)).To(Succeed())
				g.Expect(response.Status).To(Equal("success"))
				g.Expect(response.Data.Result).NotTo(BeEmpty(), "no healthy ApplicationSet target with scraped samples")
			}, "5m", "10s").Should(Succeed())
		})

	})

})
