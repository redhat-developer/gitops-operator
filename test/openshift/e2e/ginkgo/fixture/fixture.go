package fixture

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	securityv1 "github.com/openshift/api/security/v1"

	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rolloutmanagerv1alpha1 "github.com/argoproj-labs/argo-rollouts-manager/api/v1alpha1"
	olmv1alpha1 "github.com/operator-framework/api/pkg/operators/v1alpha1"
	argov1beta1api "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"

	"github.com/onsi/gomega/format"
	gitopsoperatorv1alpha1 "github.com/redhat-developer/gitops-operator/api/v1alpha1"
	argocdFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/argocd"
	deploymentFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/deployment"
	k8sFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/k8s"
	osFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/os"
	subscriptionFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/subscription"
	"github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/utils"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	crdv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierr "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// E2ETestLabelsKey and E2ETestLabelsValue are added to cluster-scoped resources (e.g. Namespaces) created by E2E tests (where possible). On startup (and before each test for sequential tests), any resources with this label will be deleted.
	E2ETestLabelsKey   = "app"
	E2ETestLabelsValue = "test-argo-app"

	// SidecarImage is the off-the-shelf image the sidecar tests run (1-070 runs argocd-cmp-server in it).
	// Pinned by digest so that an image rebuild cannot change test results. It is UBI 9 to match the base
	// the Argo CD binaries are built on, which also matters on FIPS clusters. ubi-minimal 9.8, 2026-11-05.
	SidecarImage = "registry.access.redhat.com/ubi9/ubi-minimal@sha256:4b79c93106c14ad1c234907f83441ff0e4f8d24e78426a36e159098e9f7e6fa5"
)

var NamespaceLabels = map[string]string{E2ETestLabelsKey: E2ETestLabelsValue}

func EnsureParallelCleanSlate() {

	// Increase the maximum length of debug output, for when tests fail
	format.MaxLength = 64 * 1024
	SetDefaultEventuallyTimeout(time.Second * 60)
	SetDefaultEventuallyPollingInterval(time.Second * 3)
	SetDefaultConsistentlyDuration(time.Second * 10)
	SetDefaultConsistentlyPollingInterval(time.Second * 1)

	k8sClient, _ := utils.GetE2ETestKubeClient()

	// Finally, wait for default openshift-gitops instance to be ready
	// - Parallel tests should not write to any resources in 'openshift-gitops' namespace (sequential only), but they are allowed to read from them.
	// default instance only runs on openshift clusters
	if RunningOnOpenShift() {
		defaultOpenShiftGitOpsArgoCD := &argov1beta1api.ArgoCD{
			ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops", Namespace: "openshift-gitops"},
		}
		err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(defaultOpenShiftGitOpsArgoCD), defaultOpenShiftGitOpsArgoCD)
		Expect(err).ToNot(HaveOccurred())

		Eventually(defaultOpenShiftGitOpsArgoCD, "5m", "5s").Should(argocdFixture.BeAvailableWithCustomSleepTime(3 * time.Second))
	}
	// Unlike sequential clean slate, parallel clean slate cannot assume that there are no other tests running. This limits our ability to clean up old test artifacts.
}

// EnsureSequentialCleanSlate will clean up resources that were created during previous sequential tests
// - Deletes namespaces that were created by previous tests
// - Deletes other cluster-scoped resources that were created
// - Reverts changes made to Subscription CR
// - etc
func EnsureSequentialCleanSlate() {
	Expect(EnsureSequentialCleanSlateWithError()).To(Succeed())
}

func EnsureSequentialCleanSlateWithError() error {

	// With sequential tests, we are always safe to assume that there is no other test running. That allows us to clean up old test artifacts before new test starts.

	// Increase the maximum length of debug output, for when tests fail
	format.MaxLength = 64 * 1024
	SetDefaultEventuallyTimeout(time.Second * 60)
	SetDefaultEventuallyPollingInterval(time.Second * 3)
	SetDefaultConsistentlyDuration(time.Second * 10)
	SetDefaultConsistentlyPollingInterval(time.Second * 1)

	ctx := context.Background()
	k8sClient, _ := utils.GetE2ETestKubeClient()

	// If the CSV in 'openshift-gitops-operator' NS exists, make sure the CSV does not contain the dynamic plugin env var
	if err := RemoveDynamicPluginFromCSV(ctx, k8sClient); err != nil {
		return err
	}

	RestoreSubscriptionToDefault()

	// ensure namespaces created during test are deleted
	err := ensureTestNamespacesDeleted(ctx, k8sClient)
	if err != nil {
		return err
	}

	// Clean up old cluster-scoped role from 1-034
	_ = k8sClient.Delete(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "custom-argocd-role"}})

	// don't wait for openshift-gitops ArgoCD to exist, if it is on xKS cluster
	// wait for openshift-gitops ArgoCD to exist, if it doesn't already
	if RunningOnOpenShift() {
		defaultOpenShiftGitOpsArgoCD := &argov1beta1api.ArgoCD{
			ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops", Namespace: "openshift-gitops"},
		}
		Eventually(defaultOpenShiftGitOpsArgoCD, "3m", "5s").Should(k8sFixture.ExistByName())

		// Ensure that default state of ArgoCD CR in openshift-gitops is restored
		if err := updateWithoutConflict(defaultOpenShiftGitOpsArgoCD, func(obj client.Object) {
			argocdObj, ok := obj.(*argov1beta1api.ArgoCD)
			Expect(ok).To(BeTrue())

			// HA should be disabled by default
			argocdObj.Spec.HA.Enabled = false

			// .spec.monitoring.disableMetrics should be nil by default
			argocdObj.Spec.Monitoring.DisableMetrics = nil

			// Ensure that api server route has not been disabled, nor exposed via different settings
			argocdObj.Spec.Server.Route = argov1beta1api.ArgoCDRouteSpec{
				Enabled: true,
				TLS:     nil,
				// TLS: &routev1.TLSConfig{
				// 	Termination:                   routev1.TLSTerminationReencrypt,
				// 	InsecureEdgeTerminationPolicy: routev1.InsecureEdgeTerminationPolicyRedirect,
				// },
			}

			// Reset app controller processors to default
			argocdObj.Spec.Controller.Processors = argov1beta1api.ArgoCDApplicationControllerProcessorsSpec{}

			// Reset repo server replicas to default
			argocdObj.Spec.Repo.Replicas = nil

			// Reset source namespaces
			argocdObj.Spec.SourceNamespaces = nil
			argocdObj.Spec.ApplicationSet.SourceNamespaces = nil

		}); err != nil {
			return err
		}

		gitopsService := &gitopsoperatorv1alpha1.GitopsService{
			ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
		}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(gitopsService), gitopsService); err != nil {
			return err
		}

		// Ensure that run on infra is disabled: some tests will enable it
		if err := updateWithoutConflict(gitopsService, func(obj client.Object) {
			goObj, ok := obj.(*gitopsoperatorv1alpha1.GitopsService)
			Expect(ok).To(BeTrue())

			goObj.Spec.NodeSelector = nil
			goObj.Spec.RunOnInfra = false
			goObj.Spec.Tolerations = nil
		}); err != nil {
			return err
		}

		// Delete all existing RolloutManagers in openshift-gitops Namespace
		var rolloutManagerList rolloutmanagerv1alpha1.RolloutManagerList
		if err := k8sClient.List(ctx, &rolloutManagerList, client.InNamespace("openshift-gitops")); err != nil {
			return err
		}
		for _, rm := range rolloutManagerList.Items {
			if err := k8sClient.Delete(ctx, &rm); err != nil {
				return err
			}
		}

		// Delete 'restricted-dropcaps' which is created by at least one test
		scc := &securityv1.SecurityContextConstraints{
			ObjectMeta: metav1.ObjectMeta{
				Name: "restricted-dropcaps",
			},
		}
		if err := k8sClient.Delete(ctx, scc); err != nil {
			if !apierr.IsNotFound(err) {
				return err
			}
			// Otherwise, expected error if it doesn't exist.
		}

		// Finally, wait for default openshift-gitops instance to be ready.
		failure := InterceptGomegaFailure(func() {
			Eventually(defaultOpenShiftGitOpsArgoCD, "5m", "5s").Should(argocdFixture.BeAvailable())
		})
		// Output debug information on argo startup failure
		if failure != nil {
			OutputDebug(defaultOpenShiftGitOpsArgoCD.Namespace)
			Fail(failure.Error())
		}
	}
	return nil
}

// RemoveDynamicPluginFromCSV ensures that if the CSV in 'openshift-gitops-operator' NS exists, that the CSV does not contain the dynamic plugin env var
func RemoveDynamicPluginFromCSV(ctx context.Context, k8sClient client.Client) error {

	if EnvNonOLM() || EnvLocalRun() {
		// Skipping as CSV does exist when not using OLM, nor does it exist when running locally
		return nil
	}

	var csv *olmv1alpha1.ClusterServiceVersion
	var csvList olmv1alpha1.ClusterServiceVersionList
	Expect(k8sClient.List(ctx, &csvList, client.InNamespace("openshift-gitops-operator"))).To(Succeed())

	for idx := range csvList.Items {
		idxCSV := csvList.Items[idx]
		if strings.Contains(idxCSV.Name, "gitops-operator") {
			csv = &idxCSV
			break
		}
	}
	Expect(csv).ToNot(BeNil(), "if you see this, it likely means, either: A) the operator is not installed via OLM (and you meant to install it), OR B) you are running the operator locally via 'make run', and thus should specify LOCAL_RUN=true env var when calling the test")

	if err := updateWithoutConflict(csv, func(obj client.Object) {

		csvObj, ok := obj.(*olmv1alpha1.ClusterServiceVersion)
		Expect(ok).To(BeTrue())

		envList := csvObj.Spec.InstallStrategy.StrategySpec.DeploymentSpecs[0].Spec.Template.Spec.Containers[0].Env

		newEnvList := []corev1.EnvVar{}
		for idx := range envList {
			idxEnv := envList[idx]
			if idxEnv.Name == "DYNAMIC_PLUGIN_START_OCP_VERSION" {
				continue
			} else {
				newEnvList = append(newEnvList, idxEnv)
			}
		}
		csvObj.Spec.InstallStrategy.StrategySpec.DeploymentSpecs[0].Spec.Template.Spec.Containers[0].Env = newEnvList

	}); err != nil {
		return err
	}
	return nil
}

func CreateRandomE2ETestNamespace() *corev1.Namespace {

	randomVal := string(uuid.NewUUID())
	randomVal = randomVal[0:13] // Only use 14 characters of randomness. If we use more, then we start to hit limits on parts of code which limit # of characters to 63

	testNamespaceName := "gitops-e2e-test-" + randomVal

	ns := CreateNamespace(testNamespaceName)
	return ns
}

func CreateRandomE2ETestNamespaceWithCleanupFunc() (*corev1.Namespace, func()) {

	ns := CreateRandomE2ETestNamespace()
	return ns, nsDeletionFunc(ns)
}

// CreatePerTestNs creates a random namespace for the running spec. The namespace is deleted when the spec ends,
// and it is included in the debug output if the spec fails, so the spec has nothing to register itself.
// Call it from the body of a spec or from a BeforeEach, not from a BeforeAll.
func CreatePerTestNs() *corev1.Namespace {

	ns := CreateRandomE2ETestNamespace()
	DeferCleanup(DeleteNamespace, ns)
	RegisterNsForDebug(ns)
	return ns
}

// CreateNamespaceWithArgoCDInstance creates a random namespace, creates an ArgoCD instance with
// the given name in it, waits for it to be available, and returns the ArgoCD, namespace, and a
// cleanup func that deletes the namespace.
func CreateNamespaceWithArgoCDInstance(instanceName string) (*argov1beta1api.ArgoCD, *corev1.Namespace, func()) {
	ns, cleanupFunc := CreateRandomE2ETestNamespaceWithCleanupFunc()
	argoCDInstance := argocdFixture.CreateNewArgoCDInstance(instanceName, ns.Name)
	Eventually(argoCDInstance, "5m", "5s").Should(argocdFixture.BeAvailable())
	return argoCDInstance, ns, cleanupFunc
}

// Create namespace for tests having a specific label for identification
// - If the namespace already exists, it will be deleted first
func CreateNamespace(name string) *corev1.Namespace {

	k8sClient, _ := utils.GetE2ETestKubeClient()

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	// If the Namespace already exists, delete it first
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(ns), ns); err == nil {
		// Namespace exists, so delete it first
		Expect(deleteNamespaceAndVerify(context.Background(), ns.Name, k8sClient)).To(Succeed())
	}

	ns = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   name,
		Labels: NamespaceLabels,
	}}

	By("creating namespace '" + ns.Name + "'")

	err := k8sClient.Create(context.Background(), ns)
	Expect(err).ToNot(HaveOccurred())

	return ns
}

func CreateNamespaceWithCleanupFunc(name string) (*corev1.Namespace, func()) {

	ns := CreateNamespace(name)
	return ns, nsDeletionFunc(ns)
}

// Create a namespace 'name' that is managed by another namespace 'managedByNamespace', via managed-by label.
func CreateManagedNamespace(name string, managedByNamespace string) *corev1.Namespace {
	k8sClient, _ := utils.GetE2ETestKubeClient()

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}

	// If the Namespace already exists, delete it first
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(ns), ns); err == nil {
		// Namespace exists, so delete it first
		Expect(deleteNamespaceAndVerify(context.Background(), ns.Name, k8sClient)).To(Succeed())
	}

	ns = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: name,
		Labels: map[string]string{
			E2ETestLabelsKey:                E2ETestLabelsValue,
			"argocd.argoproj.io/managed-by": managedByNamespace,
		},
	}}

	Expect(k8sClient.Create(context.Background(), ns)).To(Succeed())

	return ns

}

func CreateManagedNamespaceWithCleanupFunc(name string, managedByNamespace string) (*corev1.Namespace, func()) {
	ns := CreateManagedNamespace(name, managedByNamespace)
	return ns, nsDeletionFunc(ns)
}

// Create a namespace 'name' that is managed by a cluster-scoped ArgoCD instance, via managed-by-cluster-argocd label.
func CreateClusterScopedManagedNamespace(name string, managedByArgoCDInstance string) *corev1.Namespace {
	k8sClient, _ := utils.GetE2ETestKubeClient()

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}

	// If the Namespace already exists, delete it first
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(ns), ns); err == nil {
		// Namespace exists, so delete it first
		Expect(deleteNamespaceAndVerify(context.Background(), ns.Name, k8sClient)).To(Succeed())
	}

	ns = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: name,
		Labels: map[string]string{
			E2ETestLabelsKey: E2ETestLabelsValue,
			"argocd.argoproj.io/managed-by-cluster-argocd": managedByArgoCDInstance,
		},
	}}

	Expect(k8sClient.Create(context.Background(), ns)).To(Succeed())

	return ns

}

func CreateClusterScopedManagedNamespaceWithCleanupFunc(name string, managedByArgoCDInstance string) (*corev1.Namespace, func()) {
	ns := CreateClusterScopedManagedNamespace(name, managedByArgoCDInstance)
	return ns, nsDeletionFunc(ns)
}

// nsDeletionFunc is a convenience function that returns a function that deletes a namespace. This is used for Namespace cleanup by other functions.
func nsDeletionFunc(ns *corev1.Namespace) func() {

	return func() {
		DeleteNamespace(ns)
	}

}

func DeleteNamespace(ns *corev1.Namespace) {
	// If you are debugging an E2E test and want to prevent its namespace from being deleted when the test ends (so that you can examine the state of resources in the namespace) you can set E2E_DEBUG_SKIP_CLEANUP env var.
	if os.Getenv("E2E_DEBUG_SKIP_CLEANUP") != "" {
		GinkgoWriter.Println("Skipping namespace cleanup as E2E_DEBUG_SKIP_CLEANUP is set")
		return
	}

	k8sClient, _, err := utils.GetE2ETestKubeClientWithError()
	Expect(err).ToNot(HaveOccurred())

	err = deleteNamespaceAndVerify(context.Background(), ns.Name, k8sClient)
	Expect(err).ToNot(HaveOccurred())

}

// EnvNonOLM checks if NON_OLM var is set; this variable is set when testing on GitOps operator that is not installed via OLM
func EnvNonOLM() bool {
	_, exists := os.LookupEnv("NON_OLM")
	return exists
}

func EnvLocalRun() bool {
	_, exists := os.LookupEnv("LOCAL_RUN")
	return exists
}

// EnvCI checks if CI env var is set; this variable is set when testing on GitOps Operator running via CI pipeline (and using an OLM Subscription)
func EnvCI() bool {
	_, exists := os.LookupEnv("CI")
	return exists
}

// GetEnvInOperatorSubscriptionOrDeployment will return the value of an environment variable, in either operator Subscription or operator Deployment, depending on which mode the test is running in.
func GetEnvInOperatorSubscriptionOrDeployment(key string) (*string, error) {

	k8sClient, _, err := utils.GetE2ETestKubeClientWithError()
	if err != nil {
		return nil, nil
	}

	if EnvNonOLM() {
		depl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-operator-controller-manager", Namespace: "openshift-gitops-operator"}}

		return deploymentFixture.GetEnv(depl, "manager", key)

	} else if EnvCI() {

		sub, err := GetSubscriptionInEnvCIEnvironment(k8sClient)
		if err != nil {
			return nil, err
		}
		if sub == nil {
			return nil, nil
		}

		envVal, err := subscriptionFixture.GetEnv(sub, key)

		return envVal, err

	} else {

		sub := &olmv1alpha1.Subscription{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-operator", Namespace: "openshift-gitops-operator"}}
		if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(sub), sub); err != nil {
			return nil, err
		}

		return subscriptionFixture.GetEnv(sub, key)

	}

}

// SetEnvInOperatorSubscriptionOrDeployment will set the value of an environment variable, in either operator Subscription (under .spec.config.env) or operator Deployment (under template spec), depending on which mode the test is running in.
func SetEnvInOperatorSubscriptionOrDeployment(key string, value string) {

	k8sClient, _ := utils.GetE2ETestKubeClient()
	if EnvNonOLM() {
		depl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-operator-controller-manager", Namespace: "openshift-gitops-operator"}}

		deploymentFixture.SetEnv(depl, "manager", key, value)

		WaitForAllDeploymentsInTheNamespaceToBeReady("openshift-gitops-operator", k8sClient)

	} else if EnvCI() {

		sub, err := GetSubscriptionInEnvCIEnvironment(k8sClient)
		Expect(err).ToNot(HaveOccurred())
		Expect(sub).ToNot(BeNil())

		subscriptionFixture.SetEnv(sub, key, value)

		waitForEnvVarToBePresentOnDeployment(sub.Namespace, "openshift-gitops-operator-controller-manager", key, value)
		WaitForAllDeploymentsInTheNamespaceToBeReady(sub.Namespace, k8sClient)

	} else {

		sub := &olmv1alpha1.Subscription{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-operator", Namespace: "openshift-gitops-operator"}}
		Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(sub), sub)).To(Succeed())

		subscriptionFixture.SetEnv(sub, key, value)

		waitForEnvVarToBePresentOnDeployment(sub.Namespace, "openshift-gitops-operator-controller-manager", key, value)
		WaitForAllDeploymentsInTheNamespaceToBeReady(sub.Namespace, k8sClient)

	}
}

// waitForEnvVarToBePresentOnDeployment waits until the named Deployment's pod template contains an environment variable with the given key/value, on any container.
// This is used after updating an operator Subscription (or Deployment) with a new environment variable, to ensure the change has actually propagated to the Deployment spec before proceeding:
// OLM applies Subscription config changes asynchronously (Subscription -> CSV -> Deployment), so a naive "wait for Deployment to be ready" check can race ahead and
// succeed immediately against the Deployment's prior (already-ready) state, before the new env var has even been added to the spec.
func waitForEnvVarToBePresentOnDeployment(ns string, deploymentName string, key string, value string) {
	k8sClient, _ := utils.GetE2ETestKubeClient()

	Eventually(func() bool {
		depl := &appsv1.Deployment{}
		if err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: deploymentName}, depl); err != nil {
			GinkgoWriter.Println(err)
			return false
		}

		for _, container := range depl.Spec.Template.Spec.Containers {
			for _, env := range container.Env {
				if env.Name == key && env.Value == value {
					return true
				}
			}
		}

		GinkgoWriter.Println("Waiting: env var", key, "=", value, "not yet present in Deployment", depl.Name)
		return false

	}, "30s", "5s").Should(BeTrue())
}

// RemoveEnvFromOperatorSubscriptionOrDeployment will delete an environment variable from either operator Subscription or operator Deployment, depending on which mode the test is running in.
func RemoveEnvFromOperatorSubscriptionOrDeployment(key string) error {

	k8sClient, _, err := utils.GetE2ETestKubeClientWithError()
	if err != nil {
		return err
	}

	if EnvNonOLM() {
		depl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-operator-controller-manager", Namespace: "openshift-gitops-operator"}}

		deploymentFixture.RemoveEnv(depl, "manager", key)

		WaitForAllDeploymentsInTheNamespaceToBeReady("openshift-gitops-operator", k8sClient)

	} else if EnvCI() {

		sub, err := GetSubscriptionInEnvCIEnvironment(k8sClient)
		if err != nil {
			return err
		}
		if sub == nil {
			return nil
		}

		subscriptionFixture.RemoveEnv(sub, key)

		WaitForAllDeploymentsInTheNamespaceToBeReady(sub.Namespace, k8sClient)

	} else {

		sub := &olmv1alpha1.Subscription{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-operator", Namespace: "openshift-gitops-operator"}}
		if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(sub), sub); err != nil {
			return err
		}

		subscriptionFixture.RemoveEnv(sub, key)

		WaitForAllDeploymentsInTheNamespaceToBeReady(sub.Namespace, k8sClient)

	}
	return nil
}

func GetSubscriptionInEnvCIEnvironment(k8sClient client.Client) (*olmv1alpha1.Subscription, error) {
	subscriptionList := olmv1alpha1.SubscriptionList{}
	if err := k8sClient.List(context.Background(), &subscriptionList, client.InNamespace("openshift-gitops-operator")); err != nil {
		return nil, err
	}

	var sub *olmv1alpha1.Subscription

	for idx := range subscriptionList.Items {
		currsub := subscriptionList.Items[idx]

		if strings.HasPrefix(currsub.Name, "gitops-operator-") {
			sub = &currsub
		}
	}

	return sub, nil

}

// RestoreSubscriptionToDefault ensures that the Subscription (or Deployment env vars) are restored to a default state before each test.
func RestoreSubscriptionToDefault() {

	k8sClient, _, err := utils.GetE2ETestKubeClientWithError()
	Expect(err).ToNot(HaveOccurred())

	// optionalEnvVarsToRemove is a non-exhaustive list of environment variables that are known to be added to Subscription or operator Deployment by tests
	optionalEnvVarsToRemove := []string{"DISABLE_DEFAULT_ARGOCD_CONSOLELINK", "CONTROLLER_CLUSTER_ROLE", "SERVER_CLUSTER_ROLE", "ARGOCD_LABEL_SELECTOR", "ALLOW_NAMESPACE_MANAGEMENT_IN_NAMESPACE_SCOPED_INSTANCES", "IMAGE_PULL_POLICY"}

	if EnvNonOLM() {

		depl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-operator-controller-manager", Namespace: "openshift-gitops-operator"}}

		// ARGOCD_IMAGE is removed only here. On OLM the CSV keeps it on the Deployment, so waiting for it to disappear fails BeforeEach.
		envVarsToRemove := append(append([]string{}, optionalEnvVarsToRemove...), "ARGOCD_IMAGE")
		for _, envKey := range envVarsToRemove {
			deploymentFixture.RemoveEnv(depl, "manager", envKey)
		}

		waitForAllEnvVarsToBeRemovedFromDeployments(depl.Namespace, envVarsToRemove, k8sClient)

		Eventually(depl, "3m", "1s").Should(deploymentFixture.HaveReadyReplicas(1))

	} else if EnvCI() {

		sub, err := GetSubscriptionInEnvCIEnvironment(k8sClient)
		Expect(err).ToNot(HaveOccurred())

		if sub != nil {
			subscriptionFixture.RemoveSpecConfig(sub)
		}

		waitForAllEnvVarsToBeRemovedFromDeployments("openshift-gitops-operator", optionalEnvVarsToRemove, k8sClient)

		WaitForAllDeploymentsInTheNamespaceToBeReady("openshift-gitops-operator", k8sClient)

	} else if EnvLocalRun() {
		// When running locally, there are no cluster resources to clean up

	} else {

		sub := &olmv1alpha1.Subscription{ObjectMeta: metav1.ObjectMeta{Name: "openshift-gitops-operator", Namespace: "openshift-gitops-operator"}}
		err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(sub), sub)
		Expect(err).ToNot(HaveOccurred())

		subscriptionFixture.RemoveSpecConfig(sub)

		waitForAllEnvVarsToBeRemovedFromDeployments("openshift-gitops-operator", optionalEnvVarsToRemove, k8sClient)

		WaitForAllDeploymentsInTheNamespaceToBeReady("openshift-gitops-operator", k8sClient)

	}

}

// waitForAllEnvVarsToBeRemovedFromDeployments checks all Deployments in the Namespace, to ensure that none of those Deployments contain environment variables defined within envVarKeys.
// This can be used before a test starts to ensure that Operator or Argo CD containers are back to default state.
func waitForAllEnvVarsToBeRemovedFromDeployments(ns string, envVarKeys []string, k8sClient client.Client) {

	Eventually(func() bool {
		var deplList appsv1.DeploymentList

		if err := k8sClient.List(context.Background(), &deplList, client.InNamespace(ns)); err != nil {
			GinkgoWriter.Println(err)
			return false
		}

		// For each Deployment in the list...
		for _, depl := range deplList.Items {

			// If at least one of the Deployments has not been observed, wait and try again
			if depl.Generation != depl.Status.ObservedGeneration {
				return false
			}

			// For each container of the deployment
			for _, container := range depl.Spec.Template.Spec.Containers {

				// For each env var we are looking for
				for _, envVarKey := range envVarKeys {

					for _, containerEnvKey := range container.Env {

						if containerEnvKey.Name == envVarKey {
							GinkgoWriter.Println("Waiting:", containerEnvKey, "is still present in Deployment ", depl.Name)
							return false
						}

					}
				}
			}
		}

		// All Deployments in NS are reconciled and ready
		return true

	}, "3m", "1s").Should(BeTrue())

}

func WaitForAllDeploymentsInTheNamespaceToBeReady(ns string, k8sClient client.Client) {

	Eventually(func() bool {
		var deplList appsv1.DeploymentList

		if err := k8sClient.List(context.Background(), &deplList, client.InNamespace(ns)); err != nil {
			GinkgoWriter.Println(err)
			return false
		}

		for _, depl := range deplList.Items {

			// If at least one of the Deployments has not been observed, wait and try again
			if depl.Generation != depl.Status.ObservedGeneration {
				GinkgoWriter.Printf("'%s' observed generation differed: %d %d\n", depl.Name, depl.Generation, depl.Status.ObservedGeneration)
				return false
			}

			if int64(depl.Status.Replicas) != int64(depl.Status.ReadyReplicas) {
				GinkgoWriter.Printf("'%s' replicas differed: %d %d\n", depl.Name, depl.Status.Replicas, depl.Status.ReadyReplicas)
				return false
			}

		}

		// All Deployments in NS are reconciled and ready
		return true

	}, "5m", "1s").Should(BeTrue())

	// The above logic will successfully wait for Deployments to be ready. However, this does not mean that the operator's controller logic has completed it's initial cluster reconciliation logic (starting a watch then reconciling existing resources)
	// - I'm not aware of a way to detect when this has completed, so instead I am inserting a 15 second pause.
	// - If anyone has a better way of doing this, let us know.
	// time.Sleep(15 * time.Second)
	// TODO: Uncomment this once the sequential test suite timeout has increased.
}

func WaitForAllStatefulSetsInTheNamespaceToBeReady(ns string, k8sClient client.Client) {

	Eventually(func() bool {
		var ssList appsv1.StatefulSetList

		if err := k8sClient.List(context.Background(), &ssList, client.InNamespace(ns)); err != nil {
			GinkgoWriter.Println(err)
			return false
		}

		for _, ss := range ssList.Items {

			// If at least one of the StatefulSets has not been observed, wait and try again
			if ss.Generation != ss.Status.ObservedGeneration {
				return false
			}

			if int64(ss.Status.Replicas) != int64(ss.Status.ReadyReplicas) {
				return false
			}

		}

		// All StatefulSets in NS are reconciled and ready
		return true

	}, "3m", "1s").Should(BeTrue())

}

func WaitForAllPodsInTheNamespaceToBeReady(ns string, k8sClient client.Client) {

	Eventually(func() bool {
		var podList corev1.PodList

		if err := k8sClient.List(context.Background(), &podList, client.InNamespace(ns)); err != nil {
			GinkgoWriter.Println(err)
			return false
		}

		for _, pod := range podList.Items {
			for _, containerStatus := range pod.Status.ContainerStatuses {

				if !containerStatus.Ready {
					GinkgoWriter.Println(pod.Name, "has container", containerStatus.Name, "which is not ready")
					return false
				}
			}

		}

		// All Pod in NS are ready
		return true

	}, "3m", "1s").Should(BeTrue())

}

// Delete all namespaces having a specific label used to identify namespaces that are created by e2e tests.
func ensureTestNamespacesDeleted(ctx context.Context, k8sClient client.Client) error {

	// fetch all namespaces having given label
	nsList, err := listE2ETestNamespaces(ctx, k8sClient)
	if err != nil {
		return fmt.Errorf("unable to delete test namespace: %w", err)
	}

	// delete selected namespaces
	for _, namespace := range nsList.Items {
		if err := deleteNamespaceAndVerify(ctx, namespace.Name, k8sClient); err != nil {
			return fmt.Errorf("unable to delete namespace '%s': %w", namespace.Name, err)
		}
	}
	return nil
}

const loadBalancerCleanupFinalizer = "service.kubernetes.io/load-balancer-cleanup"

//strip load-balancer-cleanup so agent/principal LB services don't pin the ns forever
func removeLoadBalancerCleanupFinalizers(ctx context.Context, namespace string, k8sClient client.Client) {
	svcList := &corev1.ServiceList{}
	if err := k8sClient.List(ctx, svcList, client.InNamespace(namespace)); err != nil {
		GinkgoWriter.Printf("Unable to list services in '%s': %v\n", namespace, err)
		return
	}
	for i := range svcList.Items {
		svc := &svcList.Items[i]
		if !slices.Contains(svc.Finalizers, loadBalancerCleanupFinalizer) {
			continue
		}
		updated := svc.DeepCopy()
		updated.Finalizers = slices.DeleteFunc(updated.Finalizers, func(f string) bool {
			return f == loadBalancerCleanupFinalizer
		})
		GinkgoWriter.Printf("Removing load-balancer-cleanup finalizer from %s/%s\n", svc.Namespace, svc.Name)
		if err := k8sClient.Patch(ctx, updated, client.MergeFrom(svc)); err != nil && !apierr.IsNotFound(err) {
			GinkgoWriter.Printf("Unable to patch service %s/%s: %v\n", svc.Namespace, svc.Name, err)
		}
	}
}

// deleteNamespaceAndVerify deletes a namespace, and waits for it to be reported as deleted.
func deleteNamespaceAndVerify(ctx context.Context, namespaceParam string, k8sClient client.Client) error {

	GinkgoWriter.Println("Deleting Namespace", namespaceParam)

	// Delete the namespace:
	// - Issue a request to Delete the namespace
	// - Strip stuck LB service finalisers that block ns deletion on cloud OCP
	// - Finally, we check if it has been deleted.
	if err := wait.PollUntilContextTimeout(ctx, time.Second*5, time.Minute*6, true, func(ctx context.Context) (done bool, err error) {
		// Delete the namespace, if it exists
		namespace := corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: namespaceParam,
			},
		}
		if err := k8sClient.Delete(ctx, &namespace); err != nil {
			if !apierr.IsNotFound(err) {
				GinkgoWriter.Printf("Unable to delete namespace '%s': %v\n", namespaceParam, err)
				return false, nil
			}
		}

		removeLoadBalancerCleanupFinalizers(ctx, namespaceParam, k8sClient)

		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(&namespace), &namespace); err != nil {
			if apierr.IsNotFound(err) {
				return true, nil
			} else {
				GinkgoWriter.Printf("Unable to Get namespace '%s': %v\n", namespaceParam, err)
				return false, nil
			}
		}

		return false, nil
	}); err != nil {
		return fmt.Errorf("namespace was never deleted, after delete was issued. '%s':%v", namespaceParam, err)
	}

	return nil
}

// Retrieve list of namespaces having a specific label used to identify namespaces that are created by e2e tests.
func listE2ETestNamespaces(ctx context.Context, k8sClient client.Client) (corev1.NamespaceList, error) {
	nsList := corev1.NamespaceList{}

	// set e2e label
	req, err := labels.NewRequirement(E2ETestLabelsKey, selection.Equals, []string{E2ETestLabelsValue})
	if err != nil {
		return nsList, fmt.Errorf("unable to set labels while fetching list of test namespace: %w", err)
	}

	// fetch all namespaces having given label
	err = k8sClient.List(ctx, &nsList, &client.ListOptions{LabelSelector: labels.NewSelector().Add(*req)})
	if err != nil {
		return nsList, fmt.Errorf("unable to fetch list of test namespace: %w", err)
	}
	return nsList, nil
}

// Update will keep trying to update object until it succeeds, or times out.
func updateWithoutConflict(obj client.Object, modify func(client.Object)) error {
	k8sClient, _, err := utils.GetE2ETestKubeClientWithError()
	if err != nil {
		return err
	}

	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		// Retrieve the latest version of the object
		err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(obj), obj)
		if err != nil {
			return err
		}

		modify(obj)

		// Attempt to update the object
		return k8sClient.Update(context.Background(), obj)
	})

	return err
}

type testReportEntry struct {
	isOutputted bool
}

var testReportLock sync.Mutex
var testReportMap = map[string]testReportEntry{} // acquire testReportLock before reading/writing to this map, or any values within this map

// OutputDebugOnFail can be used to debug a failing test: it will output the operator logs and namespace info
// Parameters:
// - Will output debug information on namespaces specified as parameters.
// - Namespace parameter may be a string, *Namespace, or Namespace
func OutputDebugOnFail(namespaceParams ...any) {
	if !CurrentSpecReport().Failed() || os.Getenv("SKIP_DEBUG_OUTPUT") == "true" {
		return
	}
	OutputDebug(namespaceParams...)
}

var debugNamespacesLock sync.Mutex
var debugNamespaces = []string{} // namespaces registered by the running spec: acquire debugNamespacesLock before reading/writing

// RegisterNsForDebug adds namespaces to the debug output that is printed if the running spec fails. It can be
// called any number of times during a spec, and the namespaces are forgotten when the spec ends.
// Namespaces created with CreatePerTestNs are registered automatically.
// Call it from the body of a spec or from a BeforeEach, not from a BeforeAll: the registered namespaces are forgotten
// when the first spec of the container ends.
// - Namespace parameter may be a string, *Namespace, or Namespace
func RegisterNsForDebug(namespaceParams ...any) {
	namespaces := namespaceNames(namespaceParams...)

	debugNamespacesLock.Lock()
	defer debugNamespacesLock.Unlock()
	debugNamespaces = append(debugNamespaces, namespaces...)
}

// takeDebugNamespaces returns the namespaces registered so far, and forgets them
func takeDebugNamespaces() []any {
	debugNamespacesLock.Lock()
	defer debugNamespacesLock.Unlock()

	params := make([]any, 0, len(debugNamespaces))
	for _, namespace := range debugNamespaces {
		params = append(params, namespace)
	}
	debugNamespaces = []string{}
	return params
}

// Defined at the top level, this AfterEach runs after the AfterEach of the containers of the spec, and before the
// cleanups registered with DeferCleanup. A spec that calls OutputDebugOnFail itself still prints its own output
// first: OutputDebug only prints once per test.
var _ = AfterEach(func() {
	OutputDebugOnFail(takeDebugNamespaces()...)
})

// namespaceNames converts parameters to namespace names:
// - You can specify Namespace, *Namespace, or string, and we will convert it to string namespace
func namespaceNames(namespaceParams ...any) []string {
	namespaces := []string{}
	for _, param := range namespaceParams {

		if param == nil {
			continue
		}

		if str, isString := (param).(string); isString {
			namespaces = append(namespaces, str)

		} else if nsPtr, isNsPtr := (param).(*corev1.Namespace); isNsPtr {
			// A typed nil (*corev1.Namespace)(nil) is not caught by the 'param == nil'
			// check above, since an interface holding a typed nil is itself non-nil.
			// Skip it here to avoid dereferencing a nil pointer.
			if nsPtr == nil {
				continue
			}
			namespaces = append(namespaces, nsPtr.Name)

		} else if ns, isNs := (param).(corev1.Namespace); isNs {
			namespaces = append(namespaces, ns.Name)

		} else {
			Fail(fmt.Sprintf("unrecognized parameter value: %v", param))
		}
	}
	return namespaces
}

func OutputDebug(namespaceParams ...any) {

	namespaces := namespaceNames(namespaceParams...)

	csr := CurrentSpecReport()
	testName := strings.Join(csr.ContainerHierarchyTexts, " ")
	testReportLock.Lock()
	defer testReportLock.Unlock()
	debugOutput, exists := testReportMap[testName]

	if exists && debugOutput.isOutputted {
		// Skip output if we have already outputted once for this test
		return
	}

	testReportMap[testName] = testReportEntry{
		isOutputted: true,
	}

	outputPodLog("openshift-gitops-operator-controller-manager")

	for _, namespace := range namespaces {

		kubectlOutput, err := osFixture.ExecCommandWithOutputParam(false, true, "kubectl", "get", "all,serviceaccount", "-n", namespace)
		if err != nil {
			GinkgoWriter.Println("unable to list", namespace, err, kubectlOutput)
			continue
		}

		GinkgoWriter.Println("")
		GinkgoWriter.Println("----------------------------------------------------------------")
		GinkgoWriter.Println("'kubectl get all -n", namespace+"' output:")
		GinkgoWriter.Println(kubectlOutput)
		GinkgoWriter.Println("----------------------------------------------------------------")

		kubectlOutput, err = osFixture.ExecCommandWithOutputParam(false, true, "kubectl", "get", "deployments", "-n", namespace, "-o", "yaml")
		if err != nil {
			GinkgoWriter.Println("unable to list", namespace, err, kubectlOutput)
			continue
		}

		// Uncomment this to output the pod logs from app controller and repo server in ns
		// outputAppControllerAndRepoLogsInNamespace(namespace)

		GinkgoWriter.Println("")
		GinkgoWriter.Println("----------------------------------------------------------------")
		GinkgoWriter.Println("'kubectl get deployments -n " + namespace + " -o yaml")
		GinkgoWriter.Println(kubectlOutput)
		GinkgoWriter.Println("----------------------------------------------------------------")

		kubectlOutput, err = osFixture.ExecCommandWithOutputParam(false, true, "kubectl", "get", "statefulsets", "-n", namespace)
		if err != nil {
			GinkgoWriter.Println("unable to get statefulsets for namespace", err, kubectlOutput)
		} else {
			GinkgoWriter.Println("")
			GinkgoWriter.Println("----------------------------------------------------------------")
			GinkgoWriter.Println("'kubectl get statefulsets -n " + namespace + ":")
			GinkgoWriter.Println(kubectlOutput)
			GinkgoWriter.Println("----------------------------------------------------------------")
		}

		kubectlOutput, err = osFixture.ExecCommandWithOutputParam(false, true, "kubectl", "get", "events", "-n", namespace)
		if err != nil {
			GinkgoWriter.Println("unable to get events for namespace", err, kubectlOutput)
		} else {
			GinkgoWriter.Println("")
			GinkgoWriter.Println("----------------------------------------------------------------")
			GinkgoWriter.Println("'kubectl get events -n " + namespace + ":")
			GinkgoWriter.Println(kubectlOutput)
			GinkgoWriter.Println("----------------------------------------------------------------")
		}

	}

	kubectlOutput, err := osFixture.ExecCommandWithOutputParam(false, true, "kubectl", "get", "argocds", "-A", "-o", "yaml")
	if err != nil {
		GinkgoWriter.Println("unable to output all argo cd statuses", err, kubectlOutput)
	} else {
		GinkgoWriter.Println("")
		GinkgoWriter.Println("----------------------------------------------------------------")
		GinkgoWriter.Println("'kubectl get argocds -A -o yaml':")
		GinkgoWriter.Println(kubectlOutput)
		GinkgoWriter.Println("----------------------------------------------------------------")
	}

	kubectlOutput, err = osFixture.ExecCommandWithOutputParam(false, true, "kubectl", "get", "applications", "-A", "-o", "yaml")
	if err != nil {
		GinkgoWriter.Println("unable to output all argo cd statuses", err, kubectlOutput)
	} else {
		GinkgoWriter.Println("")
		GinkgoWriter.Println("----------------------------------------------------------------")
		GinkgoWriter.Println("'kubectl get applications -A -o yaml':")
		GinkgoWriter.Println(kubectlOutput)
		GinkgoWriter.Println("----------------------------------------------------------------")
	}

	GinkgoWriter.Println("You can skip this debug output by setting 'SKIP_DEBUG_OUTPUT=true'")

}

// EnsureRunningOnOpenShift should be called if a test requires OpenShift (for example, it uses Route CR).
func EnsureRunningOnOpenShift() {

	runningOnOpenShift := RunningOnOpenShift()

	if !runningOnOpenShift {
		Skip("This test requires the cluster to be OpenShift")
		return
	}

	Expect(runningOnOpenShift).To(BeTrueBecause("this test is marked as requiring an OpenShift cluster, and we have detected the cluster is OpenShift"))

}

// RunningOnOpenShift returns true if the cluster is an OpenShift cluster, false otherwise.
func RunningOnOpenShift() bool {
	k8sClient, _ := utils.GetE2ETestKubeClient()

	crdList := crdv1.CustomResourceDefinitionList{}
	Expect(k8sClient.List(context.Background(), &crdList)).To(Succeed())

	openshiftAPIsFound := 0
	for _, crd := range crdList.Items {
		if strings.Contains(crd.Spec.Group, "openshift.io") {
			openshiftAPIsFound++
		}
	}
	return openshiftAPIsFound > 5 // I picked 5 as an arbitrary number, could also just be 1
}

// IsOperatorRunningOnOLM returns true if the operator is running on OLM, false otherwise.
// TODO: Update to check the actual installation method by verifying whether a gitops Subscription is present,
// rather than just checking for OLM CRDs.
func IsOperatorRunningOnOLM() bool {
	k8sClient, _ := utils.GetE2ETestKubeClient()

	crdList := crdv1.CustomResourceDefinitionList{}
	Expect(k8sClient.List(context.Background(), &crdList)).To(Succeed())

	olmAPIsFound := 0
	for _, crd := range crdList.Items {
		if strings.Contains(crd.Spec.Group, "operators.coreos.com") {
			olmAPIsFound++
		}
	}
	return olmAPIsFound > 0
}

//nolint:unused
func outputPodLog(podSubstring string) {
	k8sClient, _, err := utils.GetE2ETestKubeClientWithError()
	if err != nil {
		GinkgoWriter.Println(err)
		return
	}

	// List all pods on the cluster
	var podList corev1.PodList
	if err := k8sClient.List(context.Background(), &podList); err != nil {
		GinkgoWriter.Println(err)
		return
	}

	// Look specifically for pod with name
	matchingPods := []corev1.Pod{}
	for idx := range podList.Items {
		pod := podList.Items[idx]
		if strings.Contains(pod.Name, podSubstring) {
			matchingPods = append(matchingPods, pod)
		}
	}

	if len(matchingPods) == 0 {
		// This can happen when the operator is not running on the cluster
		GinkgoWriter.Println("outputPodLog was called looking for substring '" + podSubstring + "', but no pods were found.")
		return
	}

	if len(matchingPods) != 1 {
		GinkgoWriter.Println("unexpected number of pods", matchingPods)
		return
	}

	// Extract operator logs
	kubectlLogOutput, err := osFixture.ExecCommandWithOutputParam(false, true, "kubectl", "logs", "pod/"+matchingPods[0].Name, "manager", "-n", matchingPods[0].Namespace)
	if err != nil {
		GinkgoWriter.Println("unable to extract logs for", matchingPods[0].Name, err)
		return
	}

	// Output only the last 500 lines
	lines := strings.Split(kubectlLogOutput, "\n")

	startIndex := max(len(lines)-500, 0)

	GinkgoWriter.Println("")
	GinkgoWriter.Println("----------------------------------------------------------------")
	GinkgoWriter.Println("Log output from pod '" + matchingPods[0].Name + "' in " + matchingPods[0].Namespace + ":")
	for _, line := range lines[startIndex:] {
		GinkgoWriter.Println(">", line)
	}
	GinkgoWriter.Println("----------------------------------------------------------------")

}

//nolint:unused
func outputAppControllerAndRepoLogsInNamespace(namespace string) {

	var podList corev1.PodList
	k8sClient, _ := utils.GetE2ETestKubeClient()
	err := k8sClient.List(context.Background(), &podList, client.InNamespace(namespace))
	Expect(err).ToNot(HaveOccurred())
	for _, pod := range podList.Items {

		want := strings.Contains(pod.Name, "repo-server") || strings.Contains(pod.Name, "application-controller")
		if !want {
			continue
		}

		kubectlLogOutput, err := osFixture.ExecCommandWithOutputParam(false, true, "kubectl", "logs", "pod/"+pod.Name, "-n", pod.Namespace)
		if err != nil {
			GinkgoWriter.Println("unable to extract logs for", pod.Name, err)
			return
		}

		// Output only the last 500 lines
		lines := strings.Split(kubectlLogOutput, "\n")

		startIndex := max(len(lines)-500, 0)

		GinkgoWriter.Println("")
		GinkgoWriter.Println("----------------------------------------------------------------")
		GinkgoWriter.Println("Log output from pod '" + pod.Name + "' in " + pod.Namespace + ":")
		for _, line := range lines[startIndex:] {
			GinkgoWriter.Println(">", line)
		}
		GinkgoWriter.Println("----------------------------------------------------------------")
	}
}

func IsUpstreamOperatorTests() bool {
	return false // This function should return true if running from argocd-operator repo, false if running from gitops-operator repo. This is to distinguish between tests in upstream argocd-operator and downstream gitops-operator repos.
}

type OCPVersion struct {
	Major int
	Minor int
}

var OCP4_22 = OCPVersion{
	Major: 4,
	Minor: 22,
}

func Parse(version string) (OCPVersion, error) {
	version = strings.TrimSpace(version)

	parts := strings.Split(version, ".")
	if len(parts) < 2 {
		return OCPVersion{}, fmt.Errorf("invalid OCP version %q", version)
	}

	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return OCPVersion{}, fmt.Errorf("invalid OCP major version %q: %w", version, err)
	}

	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return OCPVersion{}, fmt.Errorf("invalid OCP minor version %q: %w", version, err)
	}

	return OCPVersion{
		Major: major,
		Minor: minor,
	}, nil
}

func SkipIfMinOCPVersion(currentVersion string, minimumVersion OCPVersion) {
	current, err := Parse(currentVersion)
	Expect(err).NotTo(HaveOccurred())

	if current.Major > minimumVersion.Major ||
		(current.Major == minimumVersion.Major && current.Minor >= minimumVersion.Minor) {
		return
	}

	Skip(fmt.Sprintf(
		"skipping test: OCP version %s is below minimum required version %d.%d",
		currentVersion,
		minimumVersion.Major,
		minimumVersion.Minor,
	))
}
