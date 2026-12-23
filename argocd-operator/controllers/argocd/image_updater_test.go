package argocd

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	configv1 "github.com/openshift/api/config/v1"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/redhat-developer/gitops-operator/argocd-operator/controllers/argoutil"
	tlsProfile "github.com/redhat-developer/gitops-operator/argocd-operator/pkg/tlsprofile"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	testclient "k8s.io/client-go/kubernetes/fake"

	v1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	promoter "github.com/argoproj-labs/gitops-promoter/api/v1alpha1"
	apiregistrationv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"

	argoproj "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/argocd-operator/common"
)

// testResolveWatchNamespaces mirrors the logic in reconcileImageUpdaterControllerEnabled:
// it extracts watchNamespaces from the CR env and expands patterns to concrete namespace
// names using the fake client. Tests use this to obtain pre-computed values before calling
// reconcileImageUpdaterRBAC or reconcileImageUpdaterDeployment directly.
func testResolveWatchNamespaces(t *testing.T, r *ReconcileArgoCD, a *argoproj.ArgoCD) (string, []string) {
	t.Helper()
	watchNamespaces := ""
	if env := argoutil.EnvGet(a.Spec.ImageUpdater.Env, "IMAGE_UPDATER_WATCH_NAMESPACES"); env != nil {
		watchNamespaces = strings.TrimSpace(env.Value)
	}
	var expanded []string
	if watchNamespaces != "" && watchNamespaces != "*" {
		// expandImageUpdaterWatchNamespaces matches directly against real Namespace
		// objects in the cluster.
		var err error
		expanded, err = r.expandImageUpdaterWatchNamespaces(watchNamespaces)
		require.NoError(t, err)
	}
	return watchNamespaces, expanded
}

func TestReconcileImageUpdater_CreateRoles(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())
	desiredPolicyRules := policyRuleForRoleForImageUpdaterController()

	_, err := r.reconcileImageUpdaterRole(a, desiredPolicyRules)
	assert.NoError(t, err)

	testRole := &rbacv1.Role{}
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
		Namespace: a.Namespace,
	}, testRole))

	assert.Equal(t, desiredPolicyRules, testRole.Rules)

	a.Spec.ImageUpdater.Enabled = false
	_, err = r.reconcileImageUpdaterRole(a, desiredPolicyRules)
	assert.NoError(t, err)

	err = r.Get(context.TODO(), types.NamespacedName{
		Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
		Namespace: a.Namespace,
	}, testRole)
	assert.True(t, errors.IsNotFound(err))
}

func TestReconcileImageUpdater_CreateClusterRoles(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	_, err := r.reconcileImageUpdaterClusterRole(a)
	assert.NoError(t, err)

	testRole := &rbacv1.ClusterRole{}
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name: GenerateUniqueResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
	}, testRole))

	desiredPolicyRules := policyRuleForRoleManagerRoleForImageUpdaterController()

	assert.Equal(t, desiredPolicyRules, testRole.Rules)

	a.Spec.ImageUpdater.Enabled = false
	_, err = r.reconcileImageUpdaterClusterRole(a)
	assert.NoError(t, err)

	err = r.Get(context.TODO(), types.NamespacedName{
		Name: GenerateUniqueResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
	}, testRole)
	assert.True(t, errors.IsNotFound(err))
}

func TestReconcileImageUpdater_CreateServiceAccount(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	desiredSa, err := r.reconcileImageUpdaterServiceAccount(a)
	assert.NoError(t, err)

	testSa := &v1.ServiceAccount{}
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
		Namespace: a.Namespace,
	}, testSa))

	assert.Equal(t, testSa.Name, desiredSa.Name)

	a.Spec.ImageUpdater.Enabled = false
	_, err = r.reconcileImageUpdaterServiceAccount(a)
	assert.NoError(t, err)

	err = r.Get(context.TODO(), types.NamespacedName{
		Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
		Namespace: a.Namespace,
	}, testSa)
	assert.True(t, errors.IsNotFound(err))
}

func TestReconcileImageUpdater_CreateRoleBinding(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	role := &rbacv1.Role{Name: "role-name"}
	sa := &v1.ServiceAccount{Name: "sa-name"}

	err := r.reconcileImageUpdaterRoleBinding(a, role, sa)
	assert.NoError(t, err)

	roleBinding := &rbacv1.RoleBinding{}
	assert.NoError(t, r.Get(
		context.TODO(),
		types.NamespacedName{
			Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
			Namespace: a.Namespace,
		},
		roleBinding))

	assert.Equal(t, roleBinding.RoleRef.Name, role.Name)
	assert.Equal(t, roleBinding.Subjects[0].Name, sa.Name)

	a.Spec.ImageUpdater.Enabled = false
	err = r.reconcileImageUpdaterRoleBinding(a, role, sa)
	assert.NoError(t, err)

	err = r.Get(context.TODO(), types.NamespacedName{
		Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
		Namespace: a.Namespace,
	}, roleBinding)
	assert.True(t, errors.IsNotFound(err))
}

func TestReconcileImageUpdater_CreateClusterRoleBinding(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	role := &rbacv1.ClusterRole{Name: "cluster-role-name"}
	sa := &v1.ServiceAccount{Name: "sa-name"}

	err := r.reconcileImageUpdaterClusterRoleBinding(a, role, sa)
	assert.NoError(t, err)

	roleBinding := &rbacv1.ClusterRoleBinding{}
	assert.NoError(t, r.Get(
		context.TODO(),
		types.NamespacedName{
			Name: GenerateUniqueResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
		},
		roleBinding))

	assert.Equal(t, roleBinding.RoleRef.Name, role.Name)
	assert.Equal(t, roleBinding.Subjects[0].Name, sa.Name)

	a.Spec.ImageUpdater.Enabled = false
	err = r.reconcileImageUpdaterClusterRoleBinding(a, role, sa)
	assert.NoError(t, err)

	err = r.Get(context.TODO(), types.NamespacedName{
		Name: GenerateUniqueResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
	}, roleBinding)
	assert.True(t, errors.IsNotFound(err))
}

func TestReconcileImageUpdater_CreateDeployments(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())
	sa := v1.ServiceAccount{}

	assert.NoError(t, r.reconcileImageUpdaterDeployment(a, &sa, "", nil))

	deployment := &appsv1.Deployment{}
	assert.NoError(t, r.Get(
		context.TODO(),
		types.NamespacedName{
			Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
			Namespace: a.Namespace,
		},
		deployment))

	// Ensure the created Deployment has the expected properties
	assert.Equal(t, deployment.Spec.Template.Spec.ServiceAccountName, sa.Name)
	assert.True(t, *deployment.Spec.Template.Spec.AutomountServiceAccountToken)

	// No Command is expected: the container must inherit the image ENTRYPOINT so that
	// tini stays PID 1 and reaps git child processes (GITOPS-11648).
	want := []v1.Container{{
		Args:            []string{"run"},
		Image:           argoutil.CombineImageTag(DefaultImageUpdaterImage, DefaultImageUpdaterTag),
		ImagePullPolicy: v1.PullIfNotPresent,
		Name:            common.ArgoCDImageUpdaterControllerComponent,
		Ports: []v1.ContainerPort{
			{
				Name:          "webhook",
				ContainerPort: 8082,
				Protocol:      v1.ProtocolTCP,
			},
		},
		SecurityContext: argoutil.DefaultSecurityContext(),
		VolumeMounts: []v1.VolumeMount{
			{
				Name:      "tls-certs",
				MountPath: "/app/config/tls",
			},
			{
				Name:      "image-updater-conf",
				MountPath: "/app/config",
			},
			{
				Name:      "ssh-known-hosts",
				MountPath: "/app/config/ssh",
			},
			{
				Name:      "ssh-config",
				MountPath: "/app/.ssh",
			},
			{
				Name:      "tmp",
				MountPath: "/tmp",
			},
			{
				Name:      "ssh-signing-key",
				MountPath: "/app/ssh-keys/id_rsa",
				ReadOnly:  true,
				SubPath:   "sshPrivateKey",
			},
		},
		Resources: v1.ResourceRequirements{},
		LivenessProbe: &v1.Probe{
			HTTPGet: &v1.HTTPGetAction{
				Path: "/healthz",
				Port: intstr.IntOrString{
					IntVal: int32(8081),
				},
			},
			InitialDelaySeconds: 15,
			PeriodSeconds:       20,
		},
		ReadinessProbe: &v1.Probe{
			HTTPGet: &v1.HTTPGetAction{
				Path: "/readyz",
				Port: intstr.IntOrString{
					IntVal: int32(8081),
				},
			},
			InitialDelaySeconds: 5,
			PeriodSeconds:       10,
		},
	}}

	if diff := cmp.Diff(want, deployment.Spec.Template.Spec.Containers); diff != "" {
		t.Fatalf("failed to reconcile image-updater-controller deployment containers:\n%s", diff)
	}

	volumes := []v1.Volume{
		{
			Name: "tls-certs",
			ConfigMap: &v1.ConfigMapVolumeSource{
				Name: "argocd-tls-certs-cm",
			},
		},
		{
			Name: "image-updater-conf",
			ConfigMap: &v1.ConfigMapVolumeSource{
				Optional: new(true),
				Name:     ArgocdImageUpdaterConfigCM,
				Items: []v1.KeyToPath{
					{
						Key:  "registries.conf",
						Path: "registries.conf",
					},
					{
						Key:  "git.commit-message-template",
						Path: "commit.template",
					},
				},
			},
		},
		{
			Name: "ssh-known-hosts",
			ConfigMap: &v1.ConfigMapVolumeSource{
				Optional: new(true),
				Name:     "argocd-ssh-known-hosts-cm",
			},
		},
		{
			Name: "ssh-config",
			ConfigMap: &v1.ConfigMapVolumeSource{
				Optional: new(true),
				Name:     ArgocdImageUpdaterSSHConfigCM,
			},
		},
		{
			Name: "ssh-signing-key",
			Secret: &v1.SecretVolumeSource{
				SecretName: "ssh-git-creds",
				Optional:   new(true),
			},
		},
		{
			Name:     "tmp",
			EmptyDir: &v1.EmptyDirVolumeSource{},
		},
	}

	if diff := cmp.Diff(volumes, deployment.Spec.Template.Spec.Volumes); diff != "" {
		t.Fatalf("failed to reconcile image-updater-controller deployment volumes:\n%s", diff)
	}

	expectedSelector := &metav1.LabelSelector{
		MatchLabels: map[string]string{
			common.ArgoCDKeyName: deployment.Name,
		},
	}

	if diff := cmp.Diff(expectedSelector, deployment.Spec.Selector); diff != "" {
		t.Fatalf("failed to reconcile image-updater-controller label selector:\n%s", diff)
	}

	a.Spec.ImageUpdater.Enabled = false
	err := r.reconcileImageUpdaterDeployment(a, &sa, "", nil)
	assert.NoError(t, err)

	err = r.Get(context.TODO(), types.NamespacedName{
		Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
		Namespace: a.Namespace,
	}, deployment)
	assert.True(t, errors.IsNotFound(err))
}

func TestReconcileImageUpdater_CreateSecret(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	err := r.reconcileImageUpdaterSecret(a)
	assert.NoError(t, err)

	testSecret := &v1.Secret{}
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      "argocd-image-updater-secret",
		Namespace: a.Namespace,
	}, testSecret))

	a.Spec.ImageUpdater.Enabled = false
	err = r.reconcileImageUpdaterSecret(a)
	assert.NoError(t, err)
	secret := &v1.Secret{}
	err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-image-updater-secret", Namespace: a.Namespace}, secret)
	assertNotFound(t, err)
}

func TestReconcileImageUpdater_CreateConfigMap(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	imageUpdaterConfigMaps := []*v1.ConfigMap{
		{
			Name:      ArgocdImageUpdaterConfigCM,
			Namespace: a.Namespace,
		},
	}

	err := r.reconcileImageUpdaterConfigMap(a, imageUpdaterConfigMaps[0])
	assert.NoError(t, err)

	testConfigMap := &v1.ConfigMap{}
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      "argocd-image-updater-config",
		Namespace: a.Namespace,
	}, testConfigMap))

	a.Spec.ImageUpdater.Enabled = false
	err = r.reconcileImageUpdaterConfigMap(a, testConfigMap)
	assert.NoError(t, err)
	configMap := &v1.ConfigMap{}
	err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-image-updater-config", Namespace: a.Namespace}, configMap)
	assertNotFound(t, err)
}

func TestDeleteImageUpdaterClusterRBAC(t *testing.T) {
	logf.SetLogger(ZapLogger(true))

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	clusterRBACName := GenerateUniqueResourceName(common.ArgoCDImageUpdaterControllerComponent, a)

	t.Run("no-op when ClusterRole and ClusterRoleBinding do not exist", func(t *testing.T) {
		assert.NoError(t, r.deleteImageUpdaterClusterRBAC(a))
	})

	t.Run("deletes existing ClusterRole and ClusterRoleBinding", func(t *testing.T) {
		// Pre-create the ClusterRole and ClusterRoleBinding the same way the enabled reconciler would.
		clusterRole, err := r.reconcileImageUpdaterClusterRole(a)
		assert.NoError(t, err)
		assert.NotNil(t, clusterRole)

		if clusterRole != nil {
			assert.NoError(t, r.reconcileImageUpdaterClusterRoleBinding(a, clusterRole, &v1.ServiceAccount{
				Name: "sa", Namespace: a.Namespace,
			}))
		}

		// Verify they exist before deletion.
		assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACName}, &rbacv1.ClusterRole{}))
		assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACName}, &rbacv1.ClusterRoleBinding{}))

		// Delete.
		assert.NoError(t, r.deleteImageUpdaterClusterRBAC(a))

		// Verify they are gone.
		err = r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACName}, &rbacv1.ClusterRole{})
		assert.True(t, errors.IsNotFound(err))

		err = r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACName}, &rbacv1.ClusterRoleBinding{})
		assert.True(t, errors.IsNotFound(err))
	})

	t.Run("idempotent: second call is a no-op after deletion", func(t *testing.T) {
		assert.NoError(t, r.deleteImageUpdaterClusterRBAC(a))
	})
}

func TestReconcileImageUpdater_RoleForNamespace(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const targetNS = "target-ns"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	desiredPolicyRules := policyRuleForRoleManagerRoleForImageUpdaterController()
	_, err := r.reconcileImageUpdaterRoleForNamespace(targetNS, a, desiredPolicyRules)
	assert.NoError(t, err)

	testRole := &rbacv1.Role{}
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace(targetNS, a),
		Namespace: targetNS,
	}, testRole))

	assert.Equal(t, targetNS, testRole.Namespace)
	assert.Equal(t, desiredPolicyRules, testRole.Rules)

	a.Spec.ImageUpdater.Enabled = false
	_, err = r.reconcileImageUpdaterRoleForNamespace(targetNS, a, desiredPolicyRules)
	assert.NoError(t, err)

	err = r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace(targetNS, a),
		Namespace: targetNS,
	}, testRole)
	assert.True(t, errors.IsNotFound(err))
}

// TestReconcileImageUpdaterRoleForNamespace_BackfillsOwnerNamespaceLabel is a regression test for
// GITOPS-11825: reconcileRoleHelper only updates an existing Role when its policy rules differ, so
// a legacy Role (created before imageUpdaterOwnerNamespaceLabel existed) would otherwise never
// pick up the label and would remain dependent on its RoleBinding for ownership confirmation
// indefinitely. reconcileImageUpdaterRoleForNamespace must backfill the label on every reconcile
// of a still-desired namespace, even when the policy rules are already up to date.
func TestReconcileImageUpdaterRoleForNamespace_BackfillsOwnerNamespaceLabel(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const targetNS = "target-ns"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	desiredPolicyRules := policyRuleForRoleManagerRoleForImageUpdaterController()
	role, err := r.reconcileImageUpdaterRoleForNamespace(targetNS, a, desiredPolicyRules)
	require.NoError(t, err)
	require.NotNil(t, role)

	// Simulate a legacy Role created before imageUpdaterOwnerNamespaceLabel existed by stripping
	// the label, while leaving the policy rules unchanged.
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: role.Name, Namespace: targetNS}, role))
	delete(role.Labels, imageUpdaterOwnerNamespaceLabel)
	require.NoError(t, r.Update(context.TODO(), role))

	// Reconciling again with identical policy rules must still backfill the label: the rules
	// being unchanged must not short-circuit the backfill.
	_, err = r.reconcileImageUpdaterRoleForNamespace(targetNS, a, desiredPolicyRules)
	require.NoError(t, err)

	backfilled := &rbacv1.Role{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: role.Name, Namespace: targetNS}, backfilled))
	assert.Equal(t, a.Namespace, backfilled.Labels[imageUpdaterOwnerNamespaceLabel])
}

func TestReconcileImageUpdater_RoleBindingForNamespace(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const targetNS = "target-ns"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	role := &rbacv1.Role{
		Name:      imageUpdaterRoleNameForNamespace(targetNS, a),
		Namespace: targetNS}
	sa := &v1.ServiceAccount{
		Name:      "sa-name",
		Namespace: a.Namespace}

	err := r.reconcileImageUpdaterRoleBindingForNamespace(targetNS, a, role, sa)
	assert.NoError(t, err)

	rb := &rbacv1.RoleBinding{}
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace(targetNS, a),
		Namespace: targetNS,
	}, rb))

	// RoleBinding must be in targetNS, not cr.Namespace
	assert.Equal(t, targetNS, rb.Namespace)
	assert.Equal(t, role.Name, rb.RoleRef.Name)
	assert.Equal(t, sa.Name, rb.Subjects[0].Name)
	// Subject namespace must be explicit because SA is in a different namespace
	assert.Equal(t, a.Namespace, rb.Subjects[0].Namespace)

	a.Spec.ImageUpdater.Enabled = false
	err = r.reconcileImageUpdaterRoleBindingForNamespace(targetNS, a, role, sa)
	assert.NoError(t, err)

	err = r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace(targetNS, a),
		Namespace: targetNS,
	}, rb)
	assert.True(t, errors.IsNotFound(err))
}

func TestReconcileImageUpdaterRBAC_WatchScope(t *testing.T) {
	logf.SetLogger(ZapLogger(true))

	tests := []struct {
		name string
		// watchNamespacesEnv is the raw value placed in IMAGE_UPDATER_WATCH_NAMESPACES.
		// An empty string means the env var is not set at all.
		watchNamespacesEnv string
		// clusterConfigNS, when non-empty, is set as ARGOCD_CLUSTER_CONFIG_NAMESPACES.
		clusterConfigNS string
		// clusterNamespaces are Namespace objects pre-created in the fake client so that
		// expandImageUpdaterWatchNamespaces can match patterns against real namespace names.
		clusterNamespaces []string
		// managedNamespaces, when non-empty, seeds r.ManagedNamespaces directly (bypassing
		// setManagedNamespaces, which this test does not exercise) to simulate namespaces
		// that already consented to being managed by this instance via the
		// "argocd.argoproj.io/managed-by" label or a NamespaceManagement CR.
		managedNamespaces []string
		expectError       bool
		expectClusterRole bool
		expectClusterRB   bool
		// expectManagerRoleInNS lists every namespace where a manager Role is expected.
		// Use testNamespace to assert the combined (base + manager) role in cr.Namespace.
		expectManagerRoleInNS []string
	}{
		{
			name:                  "namespace-scoped: env var not set",
			watchNamespacesEnv:    "",
			expectClusterRole:     false,
			expectManagerRoleInNS: []string{testNamespace},
		},
		{
			name:                  "namespace-scoped: env var set to whitespace",
			watchNamespacesEnv:    "  ",
			expectClusterRole:     false,
			expectManagerRoleInNS: []string{testNamespace},
		},
		{
			name:                  "exact list: two namespaces",
			watchNamespacesEnv:    "ns1,ns2",
			clusterConfigNS:       testNamespace,
			clusterNamespaces:     []string{"ns1", "ns2", "other"},
			expectClusterRole:     false,
			expectManagerRoleInNS: []string{"ns1", "ns2"},
		},
		{
			name:                  "exact list: single namespace",
			watchNamespacesEnv:    "ns1",
			clusterConfigNS:       testNamespace,
			clusterNamespaces:     []string{"ns1", "other"},
			expectClusterRole:     false,
			expectManagerRoleInNS: []string{"ns1"},
		},
		{
			// IMAGE_UPDATER_WATCH_NAMESPACES="ns1,ns2" without the ArgoCD instance being in a
			// cluster-config namespace, and with neither namespace consenting: like "*", a
			// per-namespace watch list is normally an apps-in-any-namespace feature, but a
			// non-consenting entry is skipped leniently rather than failing the whole
			// reconciliation -- so no manager RBAC is granted anywhere.
			name:                  "exact list: namespaces skipped (not granted RBAC) when not a cluster-config namespace",
			watchNamespacesEnv:    "ns1,ns2",
			clusterNamespaces:     []string{"ns1", "ns2", "other"},
			expectClusterRole:     false,
			expectManagerRoleInNS: []string{},
		},
		{
			// Every matched namespace already consented to being managed by this instance
			// (e.g. via the "argocd.argoproj.io/managed-by" label or a NamespaceManagement
			// CR), so the cluster-config-namespace restriction is waived: no new privilege
			// is being granted beyond what that consent already allows.
			name:                  "exact list: allowed when all matched namespaces already consent via managed-by",
			watchNamespacesEnv:    "ns1,ns2",
			clusterNamespaces:     []string{"ns1", "ns2", "other"},
			managedNamespaces:     []string{"ns1", "ns2"},
			expectClusterRole:     false,
			expectManagerRoleInNS: []string{"ns1", "ns2"},
		},
		{
			// Only one of the two matched namespaces consented; the other would receive RBAC
			// it never agreed to, so it is skipped -- but ns1 still gets its manager RBAC
			// rather than the whole configuration being rejected.
			name:                  "exact list: only the consenting namespace gets RBAC when some matched namespaces don't consent",
			watchNamespacesEnv:    "ns1,ns2",
			clusterNamespaces:     []string{"ns1", "ns2", "other"},
			managedNamespaces:     []string{"ns1"},
			expectClusterRole:     false,
			expectManagerRoleInNS: []string{"ns1"},
		},
		{
			// Wildcard suffix — the typical Apps-in-Any-Namespace tenant pattern.
			name:                  "glob wildcard: suffix pattern matches subset of namespaces",
			watchNamespacesEnv:    "*-argocd",
			clusterConfigNS:       testNamespace,
			clusterNamespaces:     []string{"team-a-argocd", "team-b-argocd", "unrelated"},
			expectClusterRole:     false,
			expectManagerRoleInNS: []string{"team-a-argocd", "team-b-argocd"},
		},
		{
			// Multiple patterns — one glob and one exact name.
			name:                  "glob wildcard: multiple patterns",
			watchNamespacesEnv:    "*-argocd,staging",
			clusterConfigNS:       testNamespace,
			clusterNamespaces:     []string{"team-a-argocd", "staging", "prod"},
			expectClusterRole:     false,
			expectManagerRoleInNS: []string{"team-a-argocd", "staging"},
		},
		{
			// A namespace that exists in the cluster but is not matched by the pattern must
			// not receive any RBAC objects.
			name:                  "glob wildcard: non-matching namespaces get no RBAC",
			watchNamespacesEnv:    "team-*",
			clusterConfigNS:       testNamespace,
			clusterNamespaces:     []string{"team-a", "other"},
			expectClusterRole:     false,
			expectManagerRoleInNS: []string{"team-a"},
		},
		{
			name:                  "cluster-scoped: watch namespaces set to *",
			watchNamespacesEnv:    "*",
			clusterConfigNS:       testNamespace,
			expectClusterRole:     true,
			expectClusterRB:       true,
			expectManagerRoleInNS: []string{},
		},
		{
			// IMAGE_UPDATER_WATCH_NAMESPACES="*" without the ArgoCD instance being in a
			// cluster-config namespace must be rejected to prevent privilege escalation.
			name:               "cluster-scoped: * rejected when not a cluster-config namespace",
			watchNamespacesEnv: "*",
			expectError:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.clusterConfigNS != "" {
				t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", tt.clusterConfigNS)
			}

			envVars := []v1.EnvVar{}
			if tt.watchNamespacesEnv != "" {
				envVars = append(envVars, v1.EnvVar{
					Name:  "IMAGE_UPDATER_WATCH_NAMESPACES",
					Value: tt.watchNamespacesEnv,
				})
			}

			a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
				a.Spec.ImageUpdater.Enabled = true
				a.Spec.ImageUpdater.Env = envVars
			})

			resObjs := []client.Object{a}
			for _, ns := range tt.clusterNamespaces {
				resObjs = append(resObjs, &v1.Namespace{
					Name:   ns,
					Labels: map[string]string{common.ArgoCDManagedByLabel: a.Namespace}})
			}
			subresObjs := []client.Object{a}
			runtimeObjs := []runtime.Object{}
			sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
			cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
			r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

			if len(tt.managedNamespaces) > 0 {
				r.ManagedNamespaces = &v1.NamespaceList{}
				for _, ns := range tt.managedNamespaces {
					r.ManagedNamespaces.Items = append(r.ManagedNamespaces.Items, v1.Namespace{Name: ns})
				}
			}

			sa := &v1.ServiceAccount{Name: "sa", Namespace: a.Namespace}

			ws, expanded := testResolveWatchNamespaces(t, r, a)
			_, err := r.reconcileImageUpdaterRBAC(a, sa, ws, expanded)
			if tt.expectError {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)

			for _, ns := range tt.expectManagerRoleInNS {
				if ns == testNamespace {
					// Namespace-scoped mode: base + manager rules merged into a single role in cr.Namespace.
					role := &rbacv1.Role{}
					assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
						Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
						Namespace: ns,
					}, role), "expected combined role in namespace %s", ns)
					assert.NotEmpty(t, role.Rules)
				} else {
					// Pattern-list mode: per-namespace manager role.
					role := &rbacv1.Role{}
					assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
						Name:      imageUpdaterRoleNameForNamespace(ns, a),
						Namespace: ns,
					}, role), "expected manager role in namespace %s", ns)
					assert.Equal(t, policyRuleForRoleManagerRoleForImageUpdaterController(), role.Rules)

					rb := &rbacv1.RoleBinding{}
					assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
						Name:      imageUpdaterRoleNameForNamespace(ns, a),
						Namespace: ns,
					}, rb), "expected manager role binding in namespace %s", ns)
					assert.Equal(t, role.Name, rb.RoleRef.Name)
					assert.Equal(t, a.Namespace, rb.Subjects[0].Namespace)
				}
			}

			// Assert namespaces that exist in the cluster but were NOT matched get no RBAC.
			allMatched := make(map[string]struct{}, len(tt.expectManagerRoleInNS))
			for _, ns := range tt.expectManagerRoleInNS {
				allMatched[ns] = struct{}{}
			}
			for _, ns := range tt.clusterNamespaces {
				if _, expected := allMatched[ns]; expected {
					continue
				}
				err := r.Get(context.TODO(), types.NamespacedName{
					Name:      imageUpdaterRoleNameForNamespace(ns, a),
					Namespace: ns,
				}, &rbacv1.Role{})
				assert.True(t, errors.IsNotFound(err), "namespace %s should not have a manager role, got error: %v", ns, err)
			}

			clusterRBACName := GenerateUniqueResourceName(common.ArgoCDImageUpdaterControllerComponent, a)

			clusterRoleErr := r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACName}, &rbacv1.ClusterRole{})
			if tt.expectClusterRole {
				assert.NoError(t, clusterRoleErr, "expected ClusterRole to exist")
			} else {
				assert.True(t, errors.IsNotFound(clusterRoleErr), "expected ClusterRole to be absent")
			}

			clusterRBErr := r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACName}, &rbacv1.ClusterRoleBinding{})
			if tt.expectClusterRB {
				assert.NoError(t, clusterRBErr, "expected ClusterRoleBinding to exist")
			} else {
				assert.True(t, errors.IsNotFound(clusterRBErr), "expected ClusterRoleBinding to be absent")
			}
		})
	}
}

func TestReconcileImageUpdater_testEnvVars(t *testing.T) {
	envMap := []v1.EnvVar{
		{
			Name:  "foo",
			Value: "bar",
		},
	}
	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
		a.Spec.ImageUpdater.Env = envMap
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	sa := v1.ServiceAccount{}
	assert.NoError(t, r.reconcileImageUpdaterDeployment(a, &sa, "", nil))

	deployment := &appsv1.Deployment{}
	assert.NoError(t, r.Get(
		context.TODO(),
		types.NamespacedName{
			Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
			Namespace: a.Namespace,
		},
		deployment))

	if diff := cmp.Diff(envMap, deployment.Spec.Template.Spec.Containers[0].Env); diff != "" {
		t.Fatalf("failed to reconcile image-updater-controller deployment env:\n%s", diff)
	}

	// Verify any manual updates to the env vars should be overridden by the operator.
	unwantedEnv := []v1.EnvVar{
		{
			Name:  "foo",
			Value: "bar",
		},
		{
			Name:  "ping",
			Value: "pong",
		},
	}

	deployment.Spec.Template.Spec.Containers[0].Env = unwantedEnv
	assert.NoError(t, r.Update(context.TODO(), deployment))

	// Reconcile back
	assert.NoError(t, r.reconcileImageUpdaterDeployment(a, &sa, "", nil))

	// Get the updated deployment
	assert.NoError(t, r.Get(
		context.TODO(),
		types.NamespacedName{
			Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
			Namespace: a.Namespace,
		},
		deployment))

	if diff := cmp.Diff(envMap, deployment.Spec.Template.Spec.Containers[0].Env); diff != "" {
		t.Fatalf("operator failed to override the manual changes to image updater controller:\n%s", diff)
	}
}

func TestPruneImageUpdaterNamespaceRBAC(t *testing.T) {
	logf.SetLogger(ZapLogger(true))

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	rules := policyRuleForRoleManagerRoleForImageUpdaterController()
	sa := &v1.ServiceAccount{Name: "sa", Namespace: a.Namespace}

	// Create roles and bindings in ns1, ns2, ns3.
	for _, ns := range []string{"ns1", "ns2", "ns3"} {
		role, err := r.reconcileImageUpdaterRoleForNamespace(ns, a, rules)
		assert.NoError(t, err)
		assert.NotNil(t, role)
		assert.NoError(t, r.reconcileImageUpdaterRoleBindingForNamespace(ns, a, role, sa))
	}

	// Verify label is present on the created role.
	roleNs1 := &rbacv1.Role{}
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("ns1", a),
		Namespace: "ns1",
	}, roleNs1))
	assert.Equal(t, "true", roleNs1.Labels[imageUpdaterManagedNamespaceLabel])

	t.Run("prune removes roles not in the desired set", func(t *testing.T) {
		// Keep only ns1; ns2 and ns3 should be pruned.
		desired := map[string]any{"ns1": nil}
		assert.NoError(t, r.pruneImageUpdaterNamespaceRBAC(a, desired))

		// ns1 must still exist.
		assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
			Name:      imageUpdaterRoleNameForNamespace("ns1", a),
			Namespace: "ns1",
		}, &rbacv1.Role{}))
		assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
			Name:      imageUpdaterRoleNameForNamespace("ns1", a),
			Namespace: "ns1",
		}, &rbacv1.RoleBinding{}))

		// ns2 and ns3 must be gone.
		for _, ns := range []string{"ns2", "ns3"} {
			err := r.Get(context.TODO(), types.NamespacedName{
				Name:      imageUpdaterRoleNameForNamespace(ns, a),
				Namespace: ns,
			}, &rbacv1.Role{})
			assert.True(t, errors.IsNotFound(err), "expected role in %s to be deleted", ns)

			err = r.Get(context.TODO(), types.NamespacedName{
				Name:      imageUpdaterRoleNameForNamespace(ns, a),
				Namespace: ns,
			}, &rbacv1.RoleBinding{})
			assert.True(t, errors.IsNotFound(err), "expected role binding in %s to be deleted", ns)
		}
	})

	t.Run("prune with empty set removes all remaining namespace RBAC", func(t *testing.T) {
		assert.NoError(t, r.pruneImageUpdaterNamespaceRBAC(a, map[string]any{}))

		err := r.Get(context.TODO(), types.NamespacedName{
			Name:      imageUpdaterRoleNameForNamespace("ns1", a),
			Namespace: "ns1",
		}, &rbacv1.Role{})
		assert.True(t, errors.IsNotFound(err))

		err = r.Get(context.TODO(), types.NamespacedName{
			Name:      imageUpdaterRoleNameForNamespace("ns1", a),
			Namespace: "ns1",
		}, &rbacv1.RoleBinding{})
		assert.True(t, errors.IsNotFound(err))
	})

	t.Run("prune is idempotent on empty cluster", func(t *testing.T) {
		assert.NoError(t, r.pruneImageUpdaterNamespaceRBAC(a, map[string]any{}))
	})
}

// TestPruneImageUpdaterNamespaceRBAC_ScopedByOwnerNamespace is a regression test for
// GITOPS-11825: two ArgoCD CRs that share the same name but live in different namespaces must
// not be able to prune each other's Image Updater Roles/RoleBindings. common.ArgoCDKeyName alone
// (cr.Name) is not a unique instance identifier, so pruning must also confirm ownership via the
// RoleBinding's ServiceAccount subject namespace, which is always set to the owning instance's
// namespace.
func TestPruneImageUpdaterNamespaceRBAC_ScopedByOwnerNamespace(t *testing.T) {
	logf.SetLogger(ZapLogger(true))

	// Two distinct ArgoCD instances with the same name, in different namespaces.
	instanceA := makeTestArgoCDInNamespace("instance-a", func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})
	instanceB := makeTestArgoCDInNamespace("instance-b", func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})
	require.Equal(t, instanceA.Name, instanceB.Name, "test requires both instances to share a name")

	resObjs := []client.Object{instanceA, instanceB}
	subresObjs := []client.Object{instanceA, instanceB}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	rules := policyRuleForRoleManagerRoleForImageUpdaterController()
	saA := &v1.ServiceAccount{Name: "sa", Namespace: instanceA.Namespace}
	saB := &v1.ServiceAccount{Name: "sa", Namespace: instanceB.Namespace}

	// Each instance watches its own distinct target namespace.
	roleA, err := r.reconcileImageUpdaterRoleForNamespace("ns-for-a", instanceA, rules)
	require.NoError(t, err)
	require.NotNil(t, roleA)
	require.NoError(t, r.reconcileImageUpdaterRoleBindingForNamespace("ns-for-a", instanceA, roleA, saA))

	roleB, err := r.reconcileImageUpdaterRoleForNamespace("ns-for-b", instanceB, rules)
	require.NoError(t, err)
	require.NotNil(t, roleB)
	require.NoError(t, r.reconcileImageUpdaterRoleBindingForNamespace("ns-for-b", instanceB, roleB, saB))

	// Pruning for instance A with an empty desired set (e.g. a rejected watch scope) must only
	// remove instance A's Role/RoleBinding in ns-for-a, leaving instance B's Role/RoleBinding in
	// ns-for-b untouched, even though both carry the same common.ArgoCDKeyName label value.
	require.NoError(t, r.pruneImageUpdaterNamespaceRBAC(instanceA, map[string]any{}))

	errA := r.Get(context.TODO(), types.NamespacedName{Name: roleA.Name, Namespace: "ns-for-a"}, &rbacv1.Role{})
	assert.True(t, errors.IsNotFound(errA), "instance A's role should have been pruned")

	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: roleB.Name, Namespace: "ns-for-b"}, &rbacv1.Role{}),
		"instance B's role must survive pruning triggered by instance A")
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("ns-for-b", instanceB),
		Namespace: "ns-for-b",
	}, &rbacv1.RoleBinding{}), "instance B's role binding must survive pruning triggered by instance A")
}

// TestPruneImageUpdaterNamespaceRBAC_RoleRetryableAfterRoleBindingDeleted is a regression test
// for GITOPS-11825: ownedRoleNames (derived from the RoleBinding list) is only populated while
// the matching RoleBinding still exists. If a previous reconcile deleted the RoleBinding but
// failed before deleting the Role it referenced (or before this call runs again), the stale
// Role must still be confirmed as owned and pruned via imageUpdaterOwnerNamespaceLabel, which is
// set on the Role itself and does not depend on the RoleBinding being present. Another
// same-named instance's Role in a different namespace must remain untouched.
func TestPruneImageUpdaterNamespaceRBAC_RoleRetryableAfterRoleBindingDeleted(t *testing.T) {
	logf.SetLogger(ZapLogger(true))

	instanceA := makeTestArgoCDInNamespace("instance-a", func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})
	instanceB := makeTestArgoCDInNamespace("instance-b", func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})
	require.Equal(t, instanceA.Name, instanceB.Name, "test requires both instances to share a name")

	resObjs := []client.Object{instanceA, instanceB}
	subresObjs := []client.Object{instanceA, instanceB}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	rules := policyRuleForRoleManagerRoleForImageUpdaterController()
	saA := &v1.ServiceAccount{Name: "sa", Namespace: instanceA.Namespace}
	saB := &v1.ServiceAccount{Name: "sa", Namespace: instanceB.Namespace}

	roleA, err := r.reconcileImageUpdaterRoleForNamespace("ns-for-a", instanceA, rules)
	require.NoError(t, err)
	require.NotNil(t, roleA)
	require.NoError(t, r.reconcileImageUpdaterRoleBindingForNamespace("ns-for-a", instanceA, roleA, saA))

	roleB, err := r.reconcileImageUpdaterRoleForNamespace("ns-for-b", instanceB, rules)
	require.NoError(t, err)
	require.NotNil(t, roleB)
	require.NoError(t, r.reconcileImageUpdaterRoleBindingForNamespace("ns-for-b", instanceB, roleB, saB))

	// Simulate a previous reconcile that deleted instance A's RoleBinding but failed/stopped
	// before the Role itself was pruned.
	rbA := &rbacv1.RoleBinding{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("ns-for-a", instanceA),
		Namespace: "ns-for-a",
	}, rbA))
	require.NoError(t, r.Delete(context.TODO(), rbA))

	// Retrying the prune with instance A's RoleBinding already gone must still remove the
	// now-orphaned Role, because it carries imageUpdaterOwnerNamespaceLabel = instanceA.Namespace.
	require.NoError(t, r.pruneImageUpdaterNamespaceRBAC(instanceA, map[string]any{}))

	errA := r.Get(context.TODO(), types.NamespacedName{Name: roleA.Name, Namespace: "ns-for-a"}, &rbacv1.Role{})
	assert.True(t, errors.IsNotFound(errA), "instance A's orphaned role should have been pruned on retry")

	// Instance B's Role/RoleBinding, in a different namespace, must survive.
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: roleB.Name, Namespace: "ns-for-b"}, &rbacv1.Role{}),
		"instance B's role must survive pruning triggered by instance A")
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("ns-for-b", instanceB),
		Namespace: "ns-for-b",
	}, &rbacv1.RoleBinding{}), "instance B's role binding must survive pruning triggered by instance A")
}

// TestPruneImageUpdaterNamespaceRBAC_LegacyRoleRetryAfterFailedDelete is a regression test for
// GITOPS-11825: a legacy Role (created before imageUpdaterOwnerNamespaceLabel existed) has no
// ownership evidence of its own -- it can only be confirmed owned via the RoleBinding that
// references it. If the Role is deleted before its RoleBinding and that Role deletion fails, the
// RoleBinding must survive so a retry can re-confirm ownership and try deleting the Role again.
// (Had the RoleBinding been deleted first, a retry could never again confirm ownership of the
// orphaned legacy Role, leaving it stuck forever.) Another same-named instance's Role/RoleBinding
// in a different namespace must remain untouched throughout.
func TestPruneImageUpdaterNamespaceRBAC_LegacyRoleRetryAfterFailedDelete(t *testing.T) {
	logf.SetLogger(ZapLogger(true))

	instanceA := makeTestArgoCDInNamespace("instance-a", func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})
	instanceB := makeTestArgoCDInNamespace("instance-b", func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})
	require.Equal(t, instanceA.Name, instanceB.Name, "test requires both instances to share a name")

	resObjs := []client.Object{instanceA, instanceB}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)

	deleteRoleErr := fmt.Errorf("simulated API error deleting role")
	roleDeleteCalls := 0
	cl := fake.NewClientBuilder().WithScheme(sch).WithObjects(resObjs...).WithStatusSubresource(resObjs...).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if _, ok := obj.(*rbacv1.Role); ok {
					roleDeleteCalls++
					if roleDeleteCalls == 1 {
						return deleteRoleErr
					}
				}
				return c.Delete(ctx, obj, opts...)
			},
		}).Build()
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	rules := policyRuleForRoleManagerRoleForImageUpdaterController()
	saA := &v1.ServiceAccount{Name: "sa", Namespace: instanceA.Namespace}
	saB := &v1.ServiceAccount{Name: "sa", Namespace: instanceB.Namespace}

	roleA, err := r.reconcileImageUpdaterRoleForNamespace("ns-for-a", instanceA, rules)
	require.NoError(t, err)
	require.NotNil(t, roleA)
	require.NoError(t, r.reconcileImageUpdaterRoleBindingForNamespace("ns-for-a", instanceA, roleA, saA))

	// Simulate a legacy Role created before imageUpdaterOwnerNamespaceLabel existed by stripping
	// the label: its only ownership evidence is now the RoleBinding created above.
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: roleA.Name, Namespace: "ns-for-a"}, roleA))
	delete(roleA.Labels, imageUpdaterOwnerNamespaceLabel)
	require.NoError(t, r.Update(context.TODO(), roleA))

	roleB, err := r.reconcileImageUpdaterRoleForNamespace("ns-for-b", instanceB, rules)
	require.NoError(t, err)
	require.NoError(t, r.reconcileImageUpdaterRoleBindingForNamespace("ns-for-b", instanceB, roleB, saB))

	// First attempt: Role deletion fails. The RoleBinding must survive so ownership can be
	// re-confirmed on retry.
	err = r.pruneImageUpdaterNamespaceRBAC(instanceA, map[string]any{})
	require.ErrorIs(t, err, deleteRoleErr)

	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: roleA.Name, Namespace: "ns-for-a"}, &rbacv1.Role{}),
		"legacy role must survive a failed delete attempt")
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("ns-for-a", instanceA),
		Namespace: "ns-for-a",
	}, &rbacv1.RoleBinding{}), "role binding must survive so it can serve as ownership evidence on retry")

	// Retry: Role deletion now succeeds, so both the Role and its RoleBinding must be pruned.
	require.NoError(t, r.pruneImageUpdaterNamespaceRBAC(instanceA, map[string]any{}))

	errA := r.Get(context.TODO(), types.NamespacedName{Name: roleA.Name, Namespace: "ns-for-a"}, &rbacv1.Role{})
	assert.True(t, errors.IsNotFound(errA), "legacy role should have been pruned on retry")
	rbErrA := r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("ns-for-a", instanceA),
		Namespace: "ns-for-a",
	}, &rbacv1.RoleBinding{})
	assert.True(t, errors.IsNotFound(rbErrA), "role binding should have been pruned on retry")

	// Instance B's Role/RoleBinding, in a different namespace, must survive throughout.
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: roleB.Name, Namespace: "ns-for-b"}, &rbacv1.Role{}),
		"instance B's role must survive instance A's pruning")
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("ns-for-b", instanceB),
		Namespace: "ns-for-b",
	}, &rbacv1.RoleBinding{}), "instance B's role binding must survive instance A's pruning")
}

// TestReconcileImageUpdaterRBAC_PrunesStaleNamespaces verifies that when the
// watch-namespace list shrinks, reconcileImageUpdaterRBAC removes roles and bindings
// for the dropped namespaces without touching the remaining ones.
func TestReconcileImageUpdaterRBAC_PrunesStaleNamespaces(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	// Per-namespace watch lists are an apps-in-any-namespace feature and require the
	// instance to live in a cluster-config namespace.
	t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", testNamespace)

	// Start with ns1 and ns2 in the watch list.
	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
		a.Spec.ImageUpdater.Env = []v1.EnvVar{
			{Name: "IMAGE_UPDATER_WATCH_NAMESPACES", Value: "ns1,ns2"},
		}
	})

	resObjs := []client.Object{
		a,
		&v1.Namespace{Name: "ns1", Labels: map[string]string{common.ArgoCDManagedByLabel: a.Namespace}},
		&v1.Namespace{Name: "ns2", Labels: map[string]string{common.ArgoCDManagedByLabel: a.Namespace}},
		&v1.Namespace{Name: "other", Labels: map[string]string{common.ArgoCDManagedByLabel: a.Namespace}}, // decoy: keeps patterns from matching the full cluster
	}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	sa := &v1.ServiceAccount{Name: "sa", Namespace: a.Namespace}

	// First reconcile: both namespaces get roles.
	ws, expanded := testResolveWatchNamespaces(t, r, a)
	_, err := r.reconcileImageUpdaterRBAC(a, sa, ws, expanded)
	assert.NoError(t, err)

	for _, ns := range []string{"ns1", "ns2"} {
		assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
			Name:      imageUpdaterRoleNameForNamespace(ns, a),
			Namespace: ns,
		}, &rbacv1.Role{}), "expected role in %s after first reconcile", ns)
	}

	// Shrink to ns1 only.
	a.Spec.ImageUpdater.Env = []v1.EnvVar{
		{Name: "IMAGE_UPDATER_WATCH_NAMESPACES", Value: "ns1"},
	}

	// Second reconcile: ns2 role and binding should be pruned.
	ws, expanded = testResolveWatchNamespaces(t, r, a)
	_, err = r.reconcileImageUpdaterRBAC(a, sa, ws, expanded)
	assert.NoError(t, err)

	// ns1 still exists.
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("ns1", a),
		Namespace: "ns1",
	}, &rbacv1.Role{}))

	// ns2 is gone.
	err = r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("ns2", a),
		Namespace: "ns2",
	}, &rbacv1.Role{})
	assert.True(t, errors.IsNotFound(err), "stale role in ns2 should have been pruned")

	err = r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("ns2", a),
		Namespace: "ns2",
	}, &rbacv1.RoleBinding{})
	assert.True(t, errors.IsNotFound(err), "stale role binding in ns2 should have been pruned")
}

// TestReconcileImageUpdaterRBAC_RevokesStaleNamespacesWhenScopeRejected is a regression test:
// if a namespace-scoped instance already has per-namespace manager
// Roles/RoleBindings from an earlier reconcile (e.g. created before the cluster-scope
// restriction existed, or because the instance's cluster-config-namespace status changed),
// a later reconcile where none of those namespaces consent and the instance is no longer
// cluster-scoped must still revoke those existing grants (they are filtered out of the desired
// set) rather than leaving them in place indefinitely -- without failing the whole reconcile,
// since a non-consenting watch namespace should not be treated as a fatal error.
func TestReconcileImageUpdaterRBAC_RevokesStaleNamespacesWhenScopeRejected(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", testNamespace)

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
		a.Spec.ImageUpdater.Env = []v1.EnvVar{
			{Name: "IMAGE_UPDATER_WATCH_NAMESPACES", Value: "ns1,ns2"},
		}
	})

	resObjs := []client.Object{
		a,
		&v1.Namespace{Name: "ns1", Labels: map[string]string{common.ArgoCDManagedByLabel: a.Namespace}},
		&v1.Namespace{Name: "ns2", Labels: map[string]string{common.ArgoCDManagedByLabel: a.Namespace}},
		&v1.Namespace{Name: "other", Labels: map[string]string{common.ArgoCDManagedByLabel: a.Namespace}}, // decoy: keeps the pattern from matching every managed namespace
	}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	sa := &v1.ServiceAccount{Name: "sa", Namespace: a.Namespace}

	// First reconcile while cluster-scoped: both namespaces get manager Roles/RoleBindings.
	ws, expanded := testResolveWatchNamespaces(t, r, a)
	_, err := r.reconcileImageUpdaterRBAC(a, sa, ws, expanded)
	require.NoError(t, err)
	for _, ns := range []string{"ns1", "ns2"} {
		assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
			Name:      imageUpdaterRoleNameForNamespace(ns, a),
			Namespace: ns,
		}, &rbacv1.Role{}), "expected role in %s after first reconcile", ns)
	}

	// The instance stops being cluster-scoped (e.g. ARGOCD_CLUSTER_CONFIG_NAMESPACES changes),
	// but the pattern-list env var is unchanged. Neither ns1 nor ns2 consents, so the next
	// reconcile must not grant them RBAC -- but, being lenient, it must not fail either...
	os.Unsetenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES")
	ws, expanded = testResolveWatchNamespaces(t, r, a)
	_, err = r.reconcileImageUpdaterRBAC(a, sa, ws, expanded)
	require.NoError(t, err)

	// ...but must still revoke the previously-granted per-namespace RBAC rather than leaving
	// it in place indefinitely just because those namespaces no longer qualify.
	for _, ns := range []string{"ns1", "ns2"} {
		roleErr := r.Get(context.TODO(), types.NamespacedName{
			Name:      imageUpdaterRoleNameForNamespace(ns, a),
			Namespace: ns,
		}, &rbacv1.Role{})
		assert.True(t, errors.IsNotFound(roleErr), "stale role in %s should have been revoked, got: %v", ns, roleErr)

		rbErr := r.Get(context.TODO(), types.NamespacedName{
			Name:      imageUpdaterRoleNameForNamespace(ns, a),
			Namespace: ns,
		}, &rbacv1.RoleBinding{})
		assert.True(t, errors.IsNotFound(rbErr), "stale role binding in %s should have been revoked, got: %v", ns, rbErr)
	}
}

// TestReconcileImageUpdaterRBAC_RevokesClusterRBACWhenScopeRejected is a regression test
// if a cluster-scoped instance already created a ClusterRole/ClusterRoleBinding
// for IMAGE_UPDATER_WATCH_NAMESPACES="*", and later loses cluster-config eligibility (e.g.
// ARGOCD_CLUSTER_CONFIG_NAMESPACES changes) while "*" is still configured, the reconcile that
// rejects the now-invalid "*" config must still revoke the existing cluster-wide RBAC rather
// than leaving it in place indefinitely just because the reconcile errored.
func TestReconcileImageUpdaterRBAC_RevokesClusterRBACWhenScopeRejected(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", testNamespace)

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
		a.Spec.ImageUpdater.Env = []v1.EnvVar{
			{Name: "IMAGE_UPDATER_WATCH_NAMESPACES", Value: "*"},
		}
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	sa := &v1.ServiceAccount{Name: "sa", Namespace: a.Namespace}
	clusterRBACName := GenerateUniqueResourceName(common.ArgoCDImageUpdaterControllerComponent, a)

	// First reconcile while cluster-scoped: ClusterRole/ClusterRoleBinding get created.
	_, err := r.reconcileImageUpdaterRBAC(a, sa, "*", nil)
	require.NoError(t, err)
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACName}, &rbacv1.ClusterRole{}))
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACName}, &rbacv1.ClusterRoleBinding{}))

	// The instance stops being cluster-scoped, but "*" is unchanged. The next reconcile must
	// reject the config...
	os.Unsetenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES")
	_, err = r.reconcileImageUpdaterRBAC(a, sa, "*", nil)
	require.Error(t, err)

	// ...but must still revoke the previously-granted cluster-wide RBAC.
	roleErr := r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACName}, &rbacv1.ClusterRole{})
	assert.True(t, errors.IsNotFound(roleErr), "stale cluster role should have been revoked, got: %v", roleErr)

	rbErr := r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACName}, &rbacv1.ClusterRoleBinding{})
	assert.True(t, errors.IsNotFound(rbErr), "stale cluster role binding should have been revoked, got: %v", rbErr)
}

// TestReconcileImageUpdaterControllerEnabled_RevokesRBACOnInvalidWatchNamespaces is a regression
// test for GITOPS-11825: an invalid IMAGE_UPDATER_WATCH_NAMESPACES value (e.g. "*,team-a", which
// normalizeWatchNamespaces rejects) must not make reconcileImageUpdaterControllerEnabled return
// before revoking RBAC granted by a previous, valid configuration -- otherwise those grants
// remain active indefinitely across every subsequent reconcile. A same-named Argo CD instance in
// a different namespace must keep its own RBAC untouched by this cleanup.
func TestReconcileImageUpdaterControllerEnabled_RevokesRBACOnInvalidWatchNamespaces(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", "instance-a")

	instanceA := makeTestArgoCDInNamespace("instance-a", func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})
	instanceB := makeTestArgoCDInNamespace("instance-b", func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})
	require.Equal(t, instanceA.Name, instanceB.Name, "test requires both instances to share a name")

	resObjs := []client.Object{instanceA, instanceB}
	subresObjs := []client.Object{instanceA, instanceB}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	saA := &v1.ServiceAccount{Name: "sa", Namespace: instanceA.Namespace}
	saB := &v1.ServiceAccount{Name: "sa", Namespace: instanceB.Namespace}
	clusterRBACNameA := GenerateUniqueResourceName(common.ArgoCDImageUpdaterControllerComponent, instanceA)

	// Grant instance A cluster-wide RBAC under a previously valid "*" configuration, and grant
	// instance B its own per-namespace RBAC that must never be touched by instance A's cleanup.
	_, err := r.reconcileImageUpdaterRBAC(instanceA, saA, "*", nil)
	require.NoError(t, err)
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACNameA}, &rbacv1.ClusterRole{}))

	rules := policyRuleForRoleManagerRoleForImageUpdaterController()
	roleB, err := r.reconcileImageUpdaterRoleForNamespace("ns-for-b", instanceB, rules)
	require.NoError(t, err)
	require.NoError(t, r.reconcileImageUpdaterRoleBindingForNamespace("ns-for-b", instanceB, roleB, saB))

	// The env var now holds an ambiguous value that normalizeWatchNamespaces rejects.
	instanceA.Spec.ImageUpdater.Env = []v1.EnvVar{
		{Name: "IMAGE_UPDATER_WATCH_NAMESPACES", Value: "*,team-a"},
	}

	err = r.reconcileImageUpdaterControllerEnabled(instanceA)
	require.Error(t, err)

	// Instance A's previously-granted cluster RBAC must be revoked, not left stale forever.
	roleErr := r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACNameA}, &rbacv1.ClusterRole{})
	assert.True(t, errors.IsNotFound(roleErr), "instance A's stale cluster role should have been revoked, got: %v", roleErr)
	rbErr := r.Get(context.TODO(), types.NamespacedName{Name: clusterRBACNameA}, &rbacv1.ClusterRoleBinding{})
	assert.True(t, errors.IsNotFound(rbErr), "instance A's stale cluster role binding should have been revoked, got: %v", rbErr)

	// Instance B's RBAC, in a different namespace, must survive instance A's cleanup.
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: roleB.Name, Namespace: "ns-for-b"}, &rbacv1.Role{}),
		"instance B's role must survive instance A's cleanup")
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("ns-for-b", instanceB),
		Namespace: "ns-for-b",
	}, &rbacv1.RoleBinding{}), "instance B's role binding must survive instance A's cleanup")
}

// TestReconcileImageUpdaterDeployment_WatchNamespacesExpanded verifies that glob/regex patterns
// in IMAGE_UPDATER_WATCH_NAMESPACES are resolved to concrete namespace names before being
// injected into the pod env, because the image-updater controller itself does not understand patterns.
func TestReconcileImageUpdaterDeployment_WatchNamespacesExpanded(t *testing.T) {
	logf.SetLogger(ZapLogger(true))

	tests := []struct {
		name            string
		clusterNS       []string
		watchNamespaces string
		wantEnvValue    string // expected value of IMAGE_UPDATER_WATCH_NAMESPACES in the pod, empty means env var should not be set
		wantEnvSet      bool   // whether IMAGE_UPDATER_WATCH_NAMESPACES should be present in the pod env
	}{
		{
			name:            "glob pattern is expanded to concrete names",
			clusterNS:       []string{"team-a-argocd", "team-b-argocd", "unrelated"},
			watchNamespaces: "*-argocd",
			wantEnvValue:    "team-a-argocd,team-b-argocd",
			wantEnvSet:      true,
		},
		{
			name:            "exact names are passed through unchanged",
			clusterNS:       []string{"ns1", "ns2", "other"},
			watchNamespaces: "ns1,ns2",
			wantEnvValue:    "ns1,ns2",
			wantEnvSet:      true,
		},
		{
			name:            "* is explicitly set to ensure cluster-scoped mode",
			watchNamespaces: "*",
			wantEnvValue:    "*",
			wantEnvSet:      true,
		},
		{
			name:            "empty string does not set IMAGE_UPDATER_WATCH_NAMESPACES (namespace-scoped mode uses default)",
			watchNamespaces: "",
			wantEnvSet:      false,
		},
		{
			// When the pattern matches no existing namespaces (or nothing consented), the raw
			// pattern must never be passed through: no RBAC was granted for it, so the pod
			// would end up watching a scope it has no permissions for.
			name:            "no-match pattern is set to empty in the pod",
			clusterNS:       []string{"unrelated"},
			watchNamespaces: "app-*",
			wantEnvValue:    "",
			wantEnvSet:      true,
		},
		{
			// Mixed list where one pattern has matches and another does not.
			// expandImageUpdaterWatchNamespaces returns only concrete matches, so
			// the unmatched "future-*" is dropped from the deployment env var.
			// The concrete names are sorted.
			name:            "mixed-match: matched patterns expanded, unmatched pattern dropped",
			clusterNS:       []string{"team-a", "team-b", "unrelated"},
			watchNamespaces: "team-*,future-*",
			wantEnvValue:    "team-a,team-b",
			wantEnvSet:      true,
		},
		{
			// Exact name alongside an unmatched glob: exact name expands normally,
			// unmatched glob is dropped from the env var.
			name:            "exact name expands, unmatched glob dropped",
			clusterNS:       []string{"ns1", "other"},
			watchNamespaces: "ns1,app-*",
			wantEnvValue:    "ns1",
			wantEnvSet:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
				a.Spec.ImageUpdater.Enabled = true
				a.Spec.ImageUpdater.Env = []v1.EnvVar{
					{Name: "IMAGE_UPDATER_WATCH_NAMESPACES", Value: tt.watchNamespaces},
				}
			})

			resObjs := []client.Object{a}
			for _, ns := range tt.clusterNS {
				resObjs = append(resObjs, &v1.Namespace{
					Name:   ns,
					Labels: map[string]string{common.ArgoCDManagedByLabel: a.Namespace}})
			}
			sch := makeTestReconcilerScheme(argoproj.AddToScheme)
			cl := makeTestReconcilerClient(sch, resObjs, resObjs, []runtime.Object{})
			r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

			sa := &v1.ServiceAccount{Name: "sa", Namespace: a.Namespace}
			ws, expanded := testResolveWatchNamespaces(t, r, a)
			assert.NoError(t, r.reconcileImageUpdaterDeployment(a, sa, ws, expanded))

			deployment := &appsv1.Deployment{}
			assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
				Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
				Namespace: a.Namespace,
			}, deployment))

			var gotValue string
			var found bool
			for _, e := range deployment.Spec.Template.Spec.Containers[0].Env {
				if e.Name == "IMAGE_UPDATER_WATCH_NAMESPACES" {
					gotValue = e.Value
					found = true
					break
				}
			}
			if tt.wantEnvSet {
				assert.True(t, found, "IMAGE_UPDATER_WATCH_NAMESPACES should be set")
				assert.Equal(t, tt.wantEnvValue, gotValue)
			} else {
				assert.False(t, found, "IMAGE_UPDATER_WATCH_NAMESPACES should not be set")
			}
		})
	}
}

// TestReconcileImageUpdaterControllerEnabled_DeploymentEnvMatchesGrantedRBAC verifies that the
// namespaces the image-updater pod actually watches (per IMAGE_UPDATER_WATCH_NAMESPACES in the
// Deployment, as interpreted by the image-updater binary) always have the manager RBAC it needs:
//   - env set to a list: every listed namespace has a manager Role + RoleBinding. In particular,
//     when every matched namespace is filtered out, the raw pattern must not be passed through.
//   - env unset: the binary watches only its own namespace, so the Role in cr.Namespace must
//     carry the manager rules too (base rules alone are not enough).
//
// It also verifies that namespaces that did not consent never receive RBAC.
func TestReconcileImageUpdaterControllerEnabled_DeploymentEnvMatchesGrantedRBAC(t *testing.T) {
	logf.SetLogger(ZapLogger(true))

	tests := []struct {
		name            string
		clusterConfig   bool // cr.Namespace is in ARGOCD_CLUSTER_CONFIG_NAMESPACES
		watchNamespaces string
		consented       []string // namespaces labelled managed-by=<cr.Namespace>
		wantNoRBACIn    []string // namespaces that must not receive a manager Role/RoleBinding
	}{
		{
			name:            "namespace-scoped: no matched namespace consented",
			watchNamespaces: "team-b",
			wantNoRBACIn:    []string{"team-b"},
		},
		{
			name:            "namespace-scoped: only some matched namespaces consented",
			watchNamespaces: "team-a,team-b",
			consented:       []string{"team-a"},
			wantNoRBACIn:    []string{"team-b"},
		},
		{
			name:            "namespace-scoped: glob, no matched namespace consented",
			watchNamespaces: "team-*",
			wantNoRBACIn:    []string{"team-a", "team-b"},
		},
		{
			name:            "namespace-scoped: own namespace listed alongside a non-consented one",
			watchNamespaces: testNamespace + ",team-b",
			wantNoRBACIn:    []string{"team-b"},
		},
		{
			// Pattern matches no existing namespace (e.g. tenants not created yet).
			name:            "cluster-scoped: pattern matches no namespace",
			clusterConfig:   true,
			watchNamespaces: "future-*",
		},
		{
			name:            "cluster-scoped: pattern matches without consent",
			clusterConfig:   true,
			watchNamespaces: "team-*",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.clusterConfig {
				t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", testNamespace)
			} else {
				t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", "")
			}
			a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
				a.Spec.ImageUpdater.Enabled = true
				a.Spec.ImageUpdater.Env = []v1.EnvVar{{Name: "IMAGE_UPDATER_WATCH_NAMESPACES", Value: tt.watchNamespaces}}
			})
			resObjs := []client.Object{a, &v1.Namespace{Name: a.Namespace}}
			for _, ns := range []string{"team-a", "team-b"} {
				nsObj := &v1.Namespace{Name: ns, Labels: map[string]string{}}
				if slices.Contains(tt.consented, ns) {
					nsObj.Labels[common.ArgoCDManagedByLabel] = a.Namespace
				}
				resObjs = append(resObjs, nsObj)
			}
			sch := makeTestReconcilerScheme(argoproj.AddToScheme)
			cl := makeTestReconcilerClient(sch, resObjs, []client.Object{a}, []runtime.Object{})
			r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())
			require.NoError(t, r.setManagedNamespaces(a))

			require.NoError(t, r.reconcileImageUpdaterControllerEnabled(a))

			deployment := &appsv1.Deployment{}
			require.NoError(t, r.Get(context.TODO(), types.NamespacedName{
				Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
				Namespace: a.Namespace,
			}, deployment))
			managerRules := policyRuleForRoleManagerRoleForImageUpdaterController()
			env := argoutil.EnvGet(deployment.Spec.Template.Spec.Containers[0].Env, "IMAGE_UPDATER_WATCH_NAMESPACES")
			if env == nil || env.Value == "" {
				// Unset or explicitly empty => the binary falls back to watching only its own
				// namespace, so the Role in cr.Namespace must grant the manager rules
				// (namespace-scoped "" mode), not just the base rules.
				role := &rbacv1.Role{}
				require.NoError(t, r.Get(context.TODO(), types.NamespacedName{
					Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
					Namespace: a.Namespace,
				}, role))
				assert.Subset(t, role.Rules, managerRules,
					"IMAGE_UPDATER_WATCH_NAMESPACES is unset/empty, so the pod watches %q, but its Role there lacks the manager rules", a.Namespace)
			} else {
				for _, ns := range splitAndFilterPatterns(env.Value) {
					role := &rbacv1.Role{}
					err := r.Get(context.TODO(), types.NamespacedName{
						Name:      imageUpdaterRoleNameForNamespace(ns, a),
						Namespace: ns,
					}, role)
					if !assert.NoError(t, err, "pod env IMAGE_UPDATER_WATCH_NAMESPACES=%q names namespace %q, which has no image-updater manager Role", env.Value, ns) {
						continue
					}
					assert.Equal(t, managerRules, role.Rules, "manager Role in %q has unexpected rules", ns)
					assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{
						Name:      imageUpdaterRoleNameForNamespace(ns, a),
						Namespace: ns,
					}, &rbacv1.RoleBinding{}), "pod env names namespace %q, which has no image-updater manager RoleBinding", ns)
				}
			}

			// Namespaces that did not consent must never receive RBAC, whatever the env fallback is.
			for _, ns := range tt.wantNoRBACIn {
				err := r.Get(context.TODO(), types.NamespacedName{
					Name:      imageUpdaterRoleNameForNamespace(ns, a),
					Namespace: ns,
				}, &rbacv1.Role{})
				assert.True(t, errors.IsNotFound(err), "non-consenting namespace %q must not get a manager Role, got: %v", ns, err)
				err = r.Get(context.TODO(), types.NamespacedName{
					Name:      imageUpdaterRoleNameForNamespace(ns, a),
					Namespace: ns,
				}, &rbacv1.RoleBinding{})
				assert.True(t, errors.IsNotFound(err), "non-consenting namespace %q must not get a manager RoleBinding, got: %v", ns, err)
			}
		})
	}
}

func TestFilterImageUpdaterConsentedNamespaces(t *testing.T) {
	tests := []struct {
		name              string
		clusterConfig     bool     // whether cr.Namespace is a cluster-config namespace
		managedNamespaces []string // nil means r.ManagedNamespaces stays nil (unpopulated)
		namespaces        []string
		want              []string
	}{
		{name: "cluster-config namespace: every namespace is authorized regardless of consent", clusterConfig: true, namespaces: []string{"ns1", "ns2"}, want: []string{"ns1", "ns2"}},
		{name: "empty namespaces list stays empty", namespaces: nil, want: nil},
		{name: "empty namespaces list stays empty, even with populated ManagedNamespaces", managedNamespaces: []string{"ns1"}, namespaces: nil, want: nil},
		{name: "nil ManagedNamespaces excludes every namespace", managedNamespaces: nil, namespaces: []string{"ns1"}, want: nil},
		{name: "single namespace present in ManagedNamespaces is kept", managedNamespaces: []string{"ns1", "ns2"}, namespaces: []string{"ns1"}, want: []string{"ns1"}},
		{name: "all namespaces present in ManagedNamespaces are kept", managedNamespaces: []string{"ns1", "ns2", "ns3"}, namespaces: []string{"ns1", "ns2"}, want: []string{"ns1", "ns2"}},
		{name: "only the consenting namespace is kept when one is missing from ManagedNamespaces", managedNamespaces: []string{"ns1"}, namespaces: []string{"ns1", "ns2"}, want: []string{"ns1"}},
		{name: "no namespaces present in ManagedNamespaces excludes all", managedNamespaces: []string{"other"}, namespaces: []string{"ns1", "ns2"}, want: nil},
		{name: "empty ManagedNamespaces.Items excludes all", managedNamespaces: []string{}, namespaces: []string{"ns1"}, want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.clusterConfig {
				t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", testNamespace)
			}
			r := &ReconcileArgoCD{}
			if tt.managedNamespaces != nil {
				r.ManagedNamespaces = &v1.NamespaceList{}
				for _, ns := range tt.managedNamespaces {
					r.ManagedNamespaces.Items = append(r.ManagedNamespaces.Items, v1.Namespace{Name: ns})
				}
			}
			a := makeTestArgoCD(func(a *argoproj.ArgoCD) {})
			assert.Equal(t, tt.want, r.filterImageUpdaterConsentedNamespaces(a, tt.namespaces))
		})
	}
}

func TestNormalizeWatchNamespaces(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		// Canonical sentinels pass through unchanged.
		{name: "empty string (namespace-scoped)", raw: "", want: ""},
		{name: "bare * (cluster-scoped)", raw: "*", want: "*"},

		// Trailing/leading commas around sole *.
		{name: "trailing comma on *", raw: "*,", want: "*"},
		{name: "leading comma on *", raw: ",*", want: "*"},
		{name: "* surrounded by commas", raw: ",*,", want: "*"},

		// Only commas collapse to namespace-scoped.
		{name: "only commas", raw: ",,,", want: ""},

		// * mixed with other patterns is rejected.
		{name: "* mixed with pattern", raw: "*,team-a", wantErr: true},
		{name: "pattern then *", raw: "team-a,*", wantErr: true},
		{name: "* in the middle of a list", raw: "app-*,*,team-b", wantErr: true},

		// Valid pattern lists are returned unchanged.
		{name: "single glob pattern", raw: "app-*", want: "app-*"},
		{name: "multiple patterns", raw: "app-*,team-b", want: "app-*,team-b"},
		{name: "regex pattern", raw: "/^app-[a-z]+$/", want: "/^app-[a-z]+$/"},
		{name: "pattern with trailing comma (raw unchanged)", raw: "app-*,", want: "app-*,"},

		// Patterns naming only the CR's own namespace are not a privilege escalation,
		// so they collapse to the namespace-scoped sentinel.
		{name: "exact match of own namespace", raw: testNamespace, want: ""},
		{name: "own namespace repeated", raw: testNamespace + "," + testNamespace, want: ""},
		{name: "own namespace with trailing comma", raw: testNamespace + ",", want: ""},
		{name: "own namespace alongside another namespace is not collapsed", raw: testNamespace + ",team-a", want: testNamespace + ",team-a"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeWatchNamespaces(tt.raw, testNamespace)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestExpandImageUpdaterWatchNamespaces(t *testing.T) {
	logf.SetLogger(ZapLogger(true))

	tests := []struct {
		name            string
		clusterNS       []string // Namespace objects to pre-create in the fake client
		terminatingNS   []string // Namespaces to mark as terminating (DeletionTimestamp != nil)
		watchNamespaces string   // raw value passed to expandImageUpdaterWatchNamespaces
		want            []string // expected result, must be sorted
		wantErr         bool     // true when an error is expected instead of a result
	}{
		{
			name:            "exact match: single namespace",
			clusterNS:       []string{"ns1", "ns2"},
			watchNamespaces: "ns1",
			want:            []string{"ns1"},
		},
		{
			name:            "exact match: multiple namespaces",
			clusterNS:       []string{"ns1", "ns2", "ns3"},
			watchNamespaces: "ns1,ns2",
			want:            []string{"ns1", "ns2"},
		},
		{
			name:            "glob: suffix wildcard",
			clusterNS:       []string{"team-a-argocd", "team-b-argocd", "unrelated"},
			watchNamespaces: "*-argocd",
			want:            []string{"team-a-argocd", "team-b-argocd"},
		},
		{
			name:            "glob: prefix wildcard",
			clusterNS:       []string{"argocd-east", "argocd-west", "other"},
			watchNamespaces: "argocd-*",
			want:            []string{"argocd-east", "argocd-west"},
		},
		{
			name:            "glob: multiple patterns, one glob and one exact",
			clusterNS:       []string{"team-a-argocd", "staging", "prod"},
			watchNamespaces: "*-argocd,staging",
			want:            []string{"staging", "team-a-argocd"},
		},
		{
			// Regex patterns must be wrapped in "/" to be treated as a true regular expression;
			// without the slashes the pattern falls through to glob matching.
			name:            "regex: slash-delimited pattern matches numeric suffix",
			clusterNS:       []string{"tenant-001", "tenant-002", "tenant-abc", "not-tenant"},
			watchNamespaces: "/tenant-[0-9]+/",
			want:            []string{"tenant-001", "tenant-002"},
		},
		{
			// Glob character classes work without regex delimiters.
			name:            "glob: character class in pattern",
			clusterNS:       []string{"tenant-001", "tenant-002", "tenant-abc"},
			watchNamespaces: "tenant-[0-9][0-9][0-9]",
			want:            []string{"tenant-001", "tenant-002"},
		},
		{
			name:            "whitespace trimmed from each pattern",
			clusterNS:       []string{"ns1", "ns2", "unrelated"},
			watchNamespaces: " ns1 , ns2 ",
			want:            []string{"ns1", "ns2"},
		},
		{
			name:            "result is sorted regardless of cluster order",
			clusterNS:       []string{"z-ns", "a-ns", "m-ns", "not-a-match"},
			watchNamespaces: "*-ns",
			want:            []string{"a-ns", "m-ns", "z-ns"},
		},
		{
			name:            "namespace matched by two patterns is returned only once",
			clusterNS:       []string{"ns1", "other"},
			watchNamespaces: "ns1,ns*",
			want:            []string{"ns1"},
		},
		{
			name:            "pattern matches no namespaces",
			clusterNS:       []string{"ns1", "ns2"},
			watchNamespaces: "nonexistent",
			want:            nil,
		},
		{
			name:            "no cluster namespaces",
			clusterNS:       []string{},
			watchNamespaces: "ns1",
			want:            nil,
		},
		{
			name:            "trailing comma does not produce an empty match-all pattern",
			clusterNS:       []string{"app-ns", "other-ns"},
			watchNamespaces: "app-ns,",
			want:            []string{"app-ns"},
		},
		{
			name:            "leading and trailing commas are stripped",
			clusterNS:       []string{"app-ns", "other-ns"},
			watchNamespaces: ",app-ns,",
			want:            []string{"app-ns"},
		},
		{
			name:            "only commas returns nil (no valid patterns)",
			clusterNS:       []string{"app-ns"},
			watchNamespaces: ",,,",
			want:            nil,
		},
		// Patterns that expand to every active cluster namespace are legitimate: the comma-list
		// mode is itself gated by reconcileImageUpdaterRBAC requiring cr.Namespace to be a
		// cluster-config namespace before it is allowed at all. Unlike "*", matching everything
		// here does not bypass that restriction.
		{
			// cr.Namespace (testNamespace, "argocd") is a real Namespace object in the fake
			// client (see the test loop below) and is deliberately not excluded from matching,
			// so a match-everything pattern picks it up too.
			name:            "double-star glob matches all cluster namespaces, including cr.Namespace",
			clusterNS:       []string{"ns1", "ns2", "ns3"},
			watchNamespaces: "**",
			want:            []string{testNamespace, "ns1", "ns2", "ns3"},
		},
		{
			name:            "question-star glob matches all cluster namespaces, including cr.Namespace",
			clusterNS:       []string{"ns1", "ns2"},
			watchNamespaces: "?*",
			want:            []string{testNamespace, "ns1", "ns2"},
		},
		{
			name:            "match-all regex matches all cluster namespaces, including cr.Namespace",
			clusterNS:       []string{"ns1", "ns2"},
			watchNamespaces: "/.*/",
			want:            []string{testNamespace, "ns1", "ns2"},
		},
		{
			name:            "pattern that matches a strict subset is allowed",
			clusterNS:       []string{"app-ns-1", "app-ns-2", "other-ns"},
			watchNamespaces: "app-ns-*",
			want:            []string{"app-ns-1", "app-ns-2"},
		},
		{
			name:            "terminating namespace is excluded from matches",
			clusterNS:       []string{"ns1", "ns2-terminating", "other"},
			terminatingNS:   []string{"ns2-terminating"},
			watchNamespaces: "ns*",
			want:            []string{"ns1"},
		},
		{
			name:            "terminating namespace does not prevent valid pattern matches",
			clusterNS:       []string{"app-a", "app-b", "app-term", "other-ns"},
			terminatingNS:   []string{"app-term"},
			watchNamespaces: "app-*",
			want:            []string{"app-a", "app-b"},
		},
		{
			name:            "pattern matching all active cluster namespaces (with terminating ones present) is allowed",
			clusterNS:       []string{"ns1", "ns2", "ns-term"},
			terminatingNS:   []string{"ns-term"},
			watchNamespaces: "ns*",
			want:            []string{"ns1", "ns2"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
				a.Spec.ImageUpdater.Enabled = true
			})

			// cr.Namespace is a real Namespace in any actual cluster, so it must exist as a
			// real object here too for expandImageUpdaterWatchNamespaces (which now lists
			// every Namespace in the cluster) to be able to match it.
			resObjs := []client.Object{a, &v1.Namespace{Name: a.Namespace}}
			terminatingSet := make(map[string]struct{})
			for _, ns := range tt.terminatingNS {
				terminatingSet[ns] = struct{}{}
			}
			for _, ns := range tt.clusterNS {
				nsObj := &v1.Namespace{Name: ns}
				if _, isTerminating := terminatingSet[ns]; isTerminating {
					// Mark namespace as terminating by setting DeletionTimestamp and Finalizers
					// (fake client requires finalizers when DeletionTimestamp is set)
					now := metav1.Now()
					nsObj.DeletionTimestamp = &now
					nsObj.Finalizers = []string{"kubernetes"}
				}
				resObjs = append(resObjs, nsObj)
			}
			sch := makeTestReconcilerScheme(argoproj.AddToScheme)
			cl := makeTestReconcilerClient(sch, resObjs, resObjs, []runtime.Object{})
			r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

			got, err := r.expandImageUpdaterWatchNamespaces(tt.watchNamespaces)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

// TestReconcileImageUpdaterRBAC_PreservesCRNamespaceInWatchList is a regression test for
// GITOPS-11825: when an authorized (cluster-scoped) instance in namespace A explicitly lists
// its own namespace alongside another ("A,B"), expansion must not silently drop A. Dropping it
// would make the deployed controller watch only B, while A would receive just the base Role
// (configmaps/secrets/leases/events) and never the manager Role (applications/imageupdaters),
// leaving the controller unable to manage Applications in its own namespace despite the admin
// explicitly asking for it.
func TestReconcileImageUpdaterRBAC_PreservesCRNamespaceInWatchList(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", testNamespace)

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
		a.Spec.ImageUpdater.Env = []v1.EnvVar{
			// testNamespace (cr.Namespace) is explicitly listed alongside team-b.
			{Name: "IMAGE_UPDATER_WATCH_NAMESPACES", Value: testNamespace + ",team-b"},
		}
	})

	resObjs := []client.Object{
		a,
		// cr.Namespace is a real Namespace in any actual cluster, so it must exist as a real
		// object here too for expandImageUpdaterWatchNamespaces to be able to match it.
		&v1.Namespace{Name: a.Namespace},
		&v1.Namespace{Name: "team-b"},
	}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	ws, expanded := testResolveWatchNamespaces(t, r, a)
	assert.Equal(t, []string{testNamespace, "team-b"}, expanded, "cr.Namespace must be preserved when explicitly listed, not silently dropped")

	sa := &v1.ServiceAccount{Name: "sa", Namespace: a.Namespace}
	_, err := r.reconcileImageUpdaterRBAC(a, sa, ws, expanded)
	require.NoError(t, err)

	// cr.Namespace must receive the manager Role/RoleBinding in addition to the base Role,
	// so the controller can actually manage Applications/ImageUpdaters in its own namespace.
	managerRole := &rbacv1.Role{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace(testNamespace, a),
		Namespace: testNamespace,
	}, managerRole), "expected a manager role for cr.Namespace")
	assert.Equal(t, policyRuleForRoleManagerRoleForImageUpdaterController(), managerRole.Rules)

	managerRB := &rbacv1.RoleBinding{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace(testNamespace, a),
		Namespace: testNamespace,
	}, managerRB), "expected a manager role binding for cr.Namespace")
	assert.Equal(t, managerRole.Name, managerRB.RoleRef.Name)

	// team-b gets the same treatment.
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      imageUpdaterRoleNameForNamespace("team-b", a),
		Namespace: "team-b",
	}, &rbacv1.Role{}))

	// cr.Namespace must still also have the base role, unaffected.
	baseRole := &rbacv1.Role{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
		Namespace: testNamespace,
	}, baseRole))
	assert.Equal(t, policyRuleForRoleForImageUpdaterController(), baseRole.Rules)

	// Deployment env var must preserve cr.Namespace in the watch list too.
	assert.NoError(t, r.reconcileImageUpdaterDeployment(a, sa, ws, expanded))
	deployment := &appsv1.Deployment{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{
		Name:      generateResourceName(common.ArgoCDImageUpdaterControllerComponent, a),
		Namespace: a.Namespace,
	}, deployment))
	env := argoutil.EnvGet(deployment.Spec.Template.Spec.Containers[0].Env, "IMAGE_UPDATER_WATCH_NAMESPACES")
	require.NotNil(t, env)
	assert.Equal(t, testNamespace+",team-b", env.Value)
}

func TestReconcileImageUpdaterDeployment_TLSArgs(t *testing.T) {
	tests := []struct {
		name           string
		centralTLS     tlsProfile.TLSConfigProfile
		expectedArgs   []string
		unexpectedArgs []string
		wantErr        bool
	}{
		{
			name: "central tls profile",
			centralTLS: tlsProfile.TLSConfigProfile{
				DisableClusterTLSProfile: false,
				MinVersion:               configv1.VersionTLS12,
				Ciphers: []string{
					"ECDHE-RSA-AES128-GCM-SHA256",
					"ECDHE-RSA-AES256-GCM-SHA384",
				},
			},
			expectedArgs: []string{
				"--tlsminversion",
				"1.2",
				"--tlsciphers",
				"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256:TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384",
			},
		},
		{
			name: "central tls profile with curve preferences",
			centralTLS: tlsProfile.TLSConfigProfile{
				DisableClusterTLSProfile: false,
				MinVersion:               configv1.VersionTLS12,
				Ciphers: []string{
					"ECDHE-RSA-AES128-GCM-SHA256",
				},
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519MLKEM768,
					configv1.TLSGroupX25519,
					configv1.TLSGroupSecP256r1,
				},
			},
			expectedArgs: []string{
				"--tlsminversion",
				"1.2",
				"--tlsciphers",
				"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256",
				"--tlscurvepreferences",
				"X25519MLKEM768:X25519:CurveP256",
			},
		},
		{
			name: "Disable cluster tls profile",
			centralTLS: tlsProfile.TLSConfigProfile{
				DisableClusterTLSProfile: true,
			},
			expectedArgs:   []string{},
			unexpectedArgs: []string{"--tlsminversion", "--tlsciphers", "--tlscurvepreferences"},
		},
		{
			name: "forwards hybrid PQC curve preferences",
			centralTLS: tlsProfile.TLSConfigProfile{
				DisableClusterTLSProfile: false,
				MinVersion:               configv1.VersionTLS12,
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupSecP256r1MLKEM768,
					configv1.TLSGroupSecP384r1MLKEM1024,
				},
			},
			expectedArgs: []string{
				"--tlsminversion",
				"1.2",
				"--tlscurvepreferences",
				"SecP256r1MLKEM768:SecP384r1MLKEM1024",
			},
		},
		{
			name: "omits curve preferences when all groups are unsupported",
			centralTLS: tlsProfile.TLSConfigProfile{
				DisableClusterTLSProfile: false,
				MinVersion:               configv1.VersionTLS12,
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroup("UnknownGroup"),
				},
			},
			expectedArgs: []string{
				"--tlsminversion",
				"1.2",
			},
			unexpectedArgs: []string{"--tlscurvepreferences"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()

			_ = appsv1.AddToScheme(scheme)
			_ = v1.AddToScheme(scheme)
			_ = argoproj.AddToScheme(scheme)
			cr := makeTestArgoCD()
			cr.Spec.ImageUpdater.Enabled = true
			sa := &v1.ServiceAccount{Name: "test-sa", Namespace: cr.Namespace}
			client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cr, sa).Build()
			r := &ReconcileArgoCD{
				Client:                  client,
				Scheme:                  scheme,
				CentralTLSConfigProfile: tt.centralTLS,
			}
			err := r.reconcileImageUpdaterDeployment(cr, sa, "", nil)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			deployment := &appsv1.Deployment{}
			err = client.Get(context.TODO(), types.NamespacedName{Name: nameWithSuffix(common.ArgoCDImageUpdaterControllerComponent, cr), Namespace: cr.Namespace}, deployment)
			require.NoError(t, err)
			args := deployment.Spec.Template.Spec.Containers[0].Args
			for _, expected := range tt.expectedArgs {
				assert.Contains(t, args, expected)
			}
			for _, unexpected := range tt.unexpectedArgs {
				assert.NotContains(t, args, unexpected)
			}
		})
	}
}

func TestReconcileImageUpdaterDeployment_DisabledWithUnsupportedCurves(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = appsv1.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	_ = argoproj.AddToScheme(scheme)

	cr := makeTestArgoCD()
	cr.Spec.ImageUpdater.Enabled = false
	sa := &v1.ServiceAccount{Name: "test-sa", Namespace: cr.Namespace}
	existing := newDeploymentWithSuffix(common.ArgoCDImageUpdaterControllerComponent, "controller", cr)
	client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cr, sa, existing).Build()
	r := &ReconcileArgoCD{
		Client: client,
		Scheme: scheme,
		CentralTLSConfigProfile: tlsProfile.TLSConfigProfile{
			DisableClusterTLSProfile: false,
			MinVersion:               configv1.VersionTLS12,
			CurvePreferences: []configv1.TLSGroup{
				configv1.TLSGroup("UnknownGroup"),
			},
		},
	}

	require.NoError(t, r.reconcileImageUpdaterDeployment(cr, sa, "", nil))

	deployment := &appsv1.Deployment{}
	err := client.Get(context.TODO(), types.NamespacedName{Name: existing.Name, Namespace: cr.Namespace}, deployment)
	assert.True(t, errors.IsNotFound(err), "disabled Image Updater deployment should be deleted even when curve preferences are unsupported")
}

func TestSelectImageUpdaterImage(t *testing.T) {
	tests := []struct {
		name              string
		crImageOverride   string // .Spec.ImageUpdater.Image
		envImage          string // ARGOCD_IMAGE_UPDATER_IMAGE env var
		expectedImage     string // expected result
		envVarShouldExist bool   // whether the env var should be set for this test
	}{
		{
			name:              "CR Image takes priority over environment variable",
			crImageOverride:   "my-registry.io/custom-image-updater:custom-tag",
			envImage:          "env-registry.io/env-image-updater:env-tag",
			expectedImage:     "my-registry.io/custom-image-updater:custom-tag",
			envVarShouldExist: true,
		},
		{
			name:              "Environment variable is used when CR Image is empty",
			crImageOverride:   "",
			envImage:          "env-registry.io/env-image-updater:env-tag",
			expectedImage:     "env-registry.io/env-image-updater:env-tag",
			envVarShouldExist: true,
		},
		{
			name:              "Default image is used when both CR and env are empty",
			crImageOverride:   "",
			envImage:          "",
			expectedImage:     argoutil.CombineImageTag(DefaultImageUpdaterImage, DefaultImageUpdaterTag),
			envVarShouldExist: false,
		},
		{
			name:              "CR Image is used even with whitespace in env var",
			crImageOverride:   "cr-image:latest",
			envImage:          "  ",
			expectedImage:     "cr-image:latest",
			envVarShouldExist: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Save original env var value
			originalEnv, wasSet := os.LookupEnv(common.ArgoCDImageUpdaterImageEnvName)
			defer func() {
				if wasSet {
					os.Setenv(common.ArgoCDImageUpdaterImageEnvName, originalEnv)
				} else {
					os.Unsetenv(common.ArgoCDImageUpdaterImageEnvName)
				}
			}()

			// Set or unset the env var
			if tt.envVarShouldExist {
				os.Setenv(common.ArgoCDImageUpdaterImageEnvName, tt.envImage)
			} else {
				os.Unsetenv(common.ArgoCDImageUpdaterImageEnvName)
			}

			// Create test ArgoCD CR
			cr := makeTestArgoCD(func(a *argoproj.ArgoCD) {
				a.Spec.ImageUpdater.Enabled = true
				a.Spec.ImageUpdater.Image = tt.crImageOverride
			})

			// Test the function
			result := selectImageUpdaterImage(cr)

			// Verify the result matches expected image
			assert.Equal(t, tt.expectedImage, result, "selectImageUpdaterImage returned unexpected image")
		})
	}
}

// TestImageUpdaterRBAC_CoexistsWithSourceNamespaces is a regression test for GITOPS-12032: when a
// namespace is both a sourceNamespace (apps-in-any-namespace, reconciled by reconcileRoles/
// reconcileRoleBindings for argocd-server/argocd-application-controller) and watched by Image
// Updater (IMAGE_UPDATER_WATCH_NAMESPACES), the two features used to collide on a single shared
// Role/RoleBinding named "<cr.Name>_<namespace>". Image Updater's per-namespace RBAC now uses its
// own name (imageUpdaterRoleNameForNamespace), so both Role/RoleBinding pairs must coexist,
// independently and with stable rules/subjects, across repeated reconciles of either feature.
func TestImageUpdaterRBAC_CoexistsWithSourceNamespaces(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const sharedNamespace = "team-b"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
		a.Spec.ImageUpdater.Env = []v1.EnvVar{{Name: "IMAGE_UPDATER_WATCH_NAMESPACES", Value: sharedNamespace}}
	})
	a.Spec.SourceNamespaces = []string{sharedNamespace}
	allowClusterConfigNamespaces(t, a.Namespace)

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	require.NoError(t, createNamespace(r, a.Namespace, ""))
	require.NoError(t, createNamespaceManagedByClusterArgoCDLabel(r, sharedNamespace, a.Namespace))

	sa, err := r.reconcileImageUpdaterServiceAccount(a)
	require.NoError(t, err)
	require.NotNil(t, sa)

	reconcileBoth := func() {
		require.NoError(t, r.reconcileRoles(a))
		require.NoError(t, r.reconcileRoleBindings(a))
		_, err := r.reconcileImageUpdaterRBAC(a, sa, sharedNamespace, []string{sharedNamespace})
		require.NoError(t, err)
	}

	// Reconcile both features twice to prove stability, not just a one-shot creation.
	reconcileBoth()
	reconcileBoth()

	sourceNSRoleName := getRoleNameForApplicationSourceNamespaces(sharedNamespace, a)
	sourceNSRole := &rbacv1.Role{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: sourceNSRoleName, Namespace: sharedNamespace}, sourceNSRole))
	assert.Equal(t, policyRuleForServerApplicationSourceNamespaces(), sourceNSRole.Rules)
	assert.NotEqual(t, "true", sourceNSRole.Labels[imageUpdaterManagedNamespaceLabel])

	sourceNSRoleBindingName := getRoleBindingNameForSourceNamespaces(a.Name, sharedNamespace)
	sourceNSRoleBinding := &rbacv1.RoleBinding{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: sourceNSRoleBindingName, Namespace: sharedNamespace}, sourceNSRoleBinding))
	require.Len(t, sourceNSRoleBinding.Subjects, 2)
	assert.Equal(t, getServiceAccountName(a.Name, common.ArgoCDServerComponent), sourceNSRoleBinding.Subjects[0].Name)
	assert.Equal(t, getServiceAccountName(a.Name, common.ArgoCDApplicationControllerComponent), sourceNSRoleBinding.Subjects[1].Name)

	imageUpdaterRoleName := imageUpdaterRoleNameForNamespace(sharedNamespace, a)
	require.NotEqual(t, sourceNSRoleName, imageUpdaterRoleName, "Image Updater and sourceNamespaces Roles must not share a name")
	imageUpdaterRole := &rbacv1.Role{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: imageUpdaterRoleName, Namespace: sharedNamespace}, imageUpdaterRole))
	assert.Equal(t, policyRuleForRoleManagerRoleForImageUpdaterController(), imageUpdaterRole.Rules)
	assert.Equal(t, "true", imageUpdaterRole.Labels[imageUpdaterManagedNamespaceLabel])

	imageUpdaterRoleBinding := &rbacv1.RoleBinding{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: imageUpdaterRoleName, Namespace: sharedNamespace}, imageUpdaterRoleBinding))
	require.Len(t, imageUpdaterRoleBinding.Subjects, 1)
	assert.Equal(t, sa.Name, imageUpdaterRoleBinding.Subjects[0].Name)
}

// TestSourceNamespaceRBAC_RecreatedAfterImageUpdaterMigrationInSamePass is a regression test for
// GITOPS-12032: when the sourceNamespaces Role/RoleBinding pass defers to a legacy-named,
// Image-Updater-labeled object, and the Image Updater RBAC pass immediately afterwards deletes
// that same object as part of migrating the namespace off the legacy name (see
// deleteLegacyImageUpdaterRBACForNamespace in image_updater.go), the source-namespace grant must
// not stay missing until some unrelated event triggers another reconcile. reconcileResources
// (util.go) re-runs reconcileRoles/reconcileRoleBindings once more immediately after
// reconcileImageUpdaterController specifically to close this gap; this test exercises that same
// three-step sequence directly.
func TestSourceNamespaceRBAC_RecreatedAfterImageUpdaterMigrationInSamePass(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	// This migration requires the Image Updater API to be present. Earlier reconciles may
	// have cached its absence, which makes sourceNamespaces reclaim the legacy RBAC instead.
	origFound, origChecked := imageUpdaterAPIFound, imageUpdaterAPIChecked
	t.Cleanup(func() {
		imageUpdaterAPIFound, imageUpdaterAPIChecked = origFound, origChecked
	})
	imageUpdaterAPIFound, imageUpdaterAPIChecked = true, true

	const sharedNamespace = "team-c"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
		a.Spec.ImageUpdater.Env = []v1.EnvVar{{Name: "IMAGE_UPDATER_WATCH_NAMESPACES", Value: sharedNamespace}}
	})
	a.Spec.SourceNamespaces = []string{sharedNamespace}
	allowClusterConfigNamespaces(t, a.Namespace)

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	require.NoError(t, createNamespace(r, a.Namespace, ""))
	require.NoError(t, createNamespaceManagedByClusterArgoCDLabel(r, sharedNamespace, a.Namespace))

	sa, err := r.reconcileImageUpdaterServiceAccount(a)
	require.NoError(t, err)
	require.NotNil(t, sa)

	// Simulate a namespace that still has pre-migration Image Updater RBAC under the legacy,
	// shared name that sourceNamespaces also uses.
	legacyRoleName := getRoleNameForApplicationSourceNamespaces(sharedNamespace, a)
	legacyRole := newRoleForApplicationSourceNamespaces(sharedNamespace, policyRuleForRoleManagerRoleForImageUpdaterController(), a)
	legacyRole.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRole.Labels[imageUpdaterOwnerNamespaceLabel] = a.Namespace
	require.NoError(t, r.Create(context.TODO(), legacyRole))

	legacyRoleBindingName := getRoleBindingNameForSourceNamespaces(a.Name, sharedNamespace)
	legacyRoleBinding := newRoleBindingForSupportNamespaces(a, sharedNamespace)
	legacyRoleBinding.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRoleBinding.RoleRef = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: legacyRoleName}
	legacyRoleBinding.Subjects = []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: sa.Name, Namespace: sa.Namespace}}
	require.NoError(t, r.Create(context.TODO(), legacyRoleBinding))

	// Exercise the exact sequence reconcileResources (util.go) now runs in a single pass: the
	// sourceNamespaces pass defers to the legacy object, the Image Updater RBAC pass migrates the
	// namespace off it (deleting the legacy Role/RoleBinding), and the sourceNamespaces pass runs
	// again to recreate its grant under that now-freed name.
	require.NoError(t, r.reconcileRoles(a))
	require.NoError(t, r.reconcileRoleBindings(a))
	_, err = r.reconcileImageUpdaterRBAC(a, sa, sharedNamespace, []string{sharedNamespace})
	require.ErrorIs(t, err, errSourceNamespaceRBACHandoffPending,
		"reconcileImageUpdaterRBAC must signal the sourceNamespaces handoff so the caller forces a follow-up reconcile")
	require.NoError(t, r.reconcileRoles(a))
	require.NoError(t, r.reconcileRoleBindings(a))

	sourceNSRole := &rbacv1.Role{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: legacyRoleName, Namespace: sharedNamespace}, sourceNSRole),
		"sourceNamespaces Role must be recreated in the same pass, not left missing")
	assert.Equal(t, policyRuleForServerApplicationSourceNamespaces(), sourceNSRole.Rules)
	assert.NotEqual(t, "true", sourceNSRole.Labels[imageUpdaterManagedNamespaceLabel])

	sourceNSRoleBinding := &rbacv1.RoleBinding{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: legacyRoleBindingName, Namespace: sharedNamespace}, sourceNSRoleBinding),
		"sourceNamespaces RoleBinding must be recreated in the same pass, not left missing")
	require.Len(t, sourceNSRoleBinding.Subjects, 2)
	assert.Equal(t, getServiceAccountName(a.Name, common.ArgoCDServerComponent), sourceNSRoleBinding.Subjects[0].Name)
	assert.Equal(t, getServiceAccountName(a.Name, common.ArgoCDApplicationControllerComponent), sourceNSRoleBinding.Subjects[1].Name)
	assert.NotEqual(t, "true", sourceNSRoleBinding.Labels[imageUpdaterManagedNamespaceLabel])

	imageUpdaterRoleName := imageUpdaterRoleNameForNamespace(sharedNamespace, a)
	require.NotEqual(t, legacyRoleName, imageUpdaterRoleName, "Image Updater and sourceNamespaces Roles must not share a name")
	imageUpdaterRole := &rbacv1.Role{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: imageUpdaterRoleName, Namespace: sharedNamespace}, imageUpdaterRole))
	assert.Equal(t, "true", imageUpdaterRole.Labels[imageUpdaterManagedNamespaceLabel])
}

// TestPruneImageUpdaterNamespaceRBAC_MigratesLegacyName is a regression test for GITOPS-12032:
// Image Updater's per-namespace Role/RoleBinding used to share a name with the sourceNamespaces
// (apps-in-any-namespace) feature. pruneImageUpdaterNamespaceRBAC must delete a legacy-named,
// Image-Updater-labeled Role/RoleBinding even when its namespace is still desired, since the
// current reconcile pass already created the new-named replacement.
func TestDeleteLegacyImageUpdaterRBACForNamespace_MigratesLegacyName(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const targetNS = "target-ns"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	rules := policyRuleForRoleManagerRoleForImageUpdaterController()
	sa := &v1.ServiceAccount{Name: "sa", Namespace: a.Namespace}

	// Simulate a pre-fix object created under the legacy shared name, carrying the ownership
	// labels a real legacy Image Updater object would have.
	legacyRole := newRoleForApplicationSourceNamespaces(targetNS, rules, a)
	legacyRole.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRole.Labels[imageUpdaterOwnerNamespaceLabel] = a.Namespace
	require.NoError(t, r.Create(context.TODO(), legacyRole))

	legacyRoleBinding := newRoleBindingForSupportNamespaces(a, targetNS)
	legacyRoleBinding.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRoleBinding.RoleRef = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: legacyRole.Name}
	legacyRoleBinding.Subjects = []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: sa.Name, Namespace: sa.Namespace}}
	require.NoError(t, r.Create(context.TODO(), legacyRoleBinding))

	// Reconcile the namespace normally: this creates the new-named Role/RoleBinding...
	newRole, err := r.reconcileImageUpdaterRoleForNamespace(targetNS, a, rules)
	require.NoError(t, err)
	require.NotNil(t, newRole)
	require.NoError(t, r.reconcileImageUpdaterRoleBindingForNamespace(targetNS, a, newRole, sa))
	require.NotEqual(t, legacyRole.Name, newRole.Name)

	// ...and the per-namespace migration step, run only after the replacement exists, must remove
	// the legacy-named objects even though targetNS is still desired.
	migrated, err := r.deleteLegacyImageUpdaterRBACForNamespace(targetNS, a)
	require.NoError(t, err)
	assert.True(t, migrated, "deleteLegacyImageUpdaterRBACForNamespace must report that it deleted the legacy objects")

	err = r.Get(context.TODO(), types.NamespacedName{Name: legacyRole.Name, Namespace: targetNS}, &rbacv1.Role{})
	assert.True(t, errors.IsNotFound(err), "legacy-named role should have been migrated away")
	err = r.Get(context.TODO(), types.NamespacedName{Name: legacyRoleBinding.Name, Namespace: targetNS}, &rbacv1.RoleBinding{})
	assert.True(t, errors.IsNotFound(err), "legacy-named role binding should have been migrated away")

	// The new-named objects must survive.
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: newRole.Name, Namespace: targetNS}, &rbacv1.Role{}))
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: newRole.Name, Namespace: targetNS}, &rbacv1.RoleBinding{}))
}

// TestDeleteLegacyImageUpdaterRBACForNamespace_KeepsRoleReferencedByOtherInstanceBinding is a
// regression test for GITOPS-12032: two same-named Argo CD instances (same cr.Name, different
// cr.Namespace) watching the same target namespace share the legacy Role and RoleBinding names,
// since those names are keyed only by cr.Name and the target namespace (see
// getRoleNameForApplicationSourceNamespaces / getRoleBindingNameForSourceNamespaces). If a
// previous partial write left the legacy Role's owner label pointing at this instance while the
// legacy RoleBinding's subjects still belong to the other instance, deleting the Role here would
// leave that still-live binding pointing at a Role that no longer exists, breaking the other
// instance's Image Updater grant until its own reconcile replaces it. The Role must be kept until
// that binding no longer references it.
func TestDeleteLegacyImageUpdaterRBACForNamespace_KeepsRoleReferencedByOtherInstanceBinding(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const targetNS = "shared-target-ns"
	const otherInstanceNamespace = "other-argocd-ns"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	rules := policyRuleForRoleManagerRoleForImageUpdaterController()

	// The legacy Role's owner label points at this instance (a.Namespace)...
	legacyRole := newRoleForApplicationSourceNamespaces(targetNS, rules, a)
	legacyRole.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRole.Labels[imageUpdaterOwnerNamespaceLabel] = a.Namespace
	require.NoError(t, r.Create(context.TODO(), legacyRole))

	// ...but the legacy RoleBinding (same shared name) still grants the OTHER, same-named
	// instance's ServiceAccount, simulating a previous partial write that updated the Role's
	// owner label but failed before the RoleBinding's subjects were updated to match.
	legacyRoleBinding := newRoleBindingForSupportNamespaces(a, targetNS)
	legacyRoleBinding.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRoleBinding.RoleRef = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: legacyRole.Name}
	legacyRoleBinding.Subjects = []rbacv1.Subject{
		{Kind: rbacv1.ServiceAccountKind, Name: "argocd-image-updater-controller", Namespace: otherInstanceNamespace},
	}
	require.NoError(t, r.Create(context.TODO(), legacyRoleBinding))

	migrated, err := r.deleteLegacyImageUpdaterRBACForNamespace(targetNS, a)
	require.NoError(t, err)
	assert.False(t, migrated, "nothing should be deleted while the other instance's binding still references the Role")

	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: legacyRole.Name, Namespace: targetNS}, &rbacv1.Role{}),
		"legacy Role must be kept: deleting it would leave the other instance's RoleBinding dangling")
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: legacyRoleBinding.Name, Namespace: targetNS}, &rbacv1.RoleBinding{}),
		"the other instance's RoleBinding must not be touched")
}

// TestDeleteLegacyImageUpdaterRBACForNamespace_KeepsRoleReferencedByDifferentlyNamedBinding is a
// regression test for a CodeRabbit follow-up on GITOPS-12032: deleteLegacyImageUpdaterRBACForNamespace
// must check every RoleBinding in the namespace for a reference to the legacy Role, not just the
// one under the legacy shared name. A RoleBinding under a different name can still set its RoleRef
// to the legacy Role and grant another, same-named instance's ServiceAccount; deleting the Role
// without checking for that reference would leave it dangling.
func TestDeleteLegacyImageUpdaterRBACForNamespace_KeepsRoleReferencedByDifferentlyNamedBinding(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const targetNS = "shared-target-ns-2"
	const otherInstanceNamespace = "other-argocd-ns-2"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	rules := policyRuleForRoleManagerRoleForImageUpdaterController()

	// The legacy Role's owner label points at this instance (a.Namespace), and there is no
	// RoleBinding under the legacy shared name at all.
	legacyRole := newRoleForApplicationSourceNamespaces(targetNS, rules, a)
	legacyRole.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRole.Labels[imageUpdaterOwnerNamespaceLabel] = a.Namespace
	require.NoError(t, r.Create(context.TODO(), legacyRole))

	// A differently named, Image-Updater-managed RoleBinding still references the legacy Role via
	// its RoleRef and grants the OTHER, same-named instance's ServiceAccount.
	foreignBinding := &rbacv1.RoleBinding{
		Name:      "some-other-name-entirely",
		Namespace: targetNS,
		Labels:    map[string]string{imageUpdaterManagedNamespaceLabel: "true"},
		RoleRef:   rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: legacyRole.Name},
		Subjects: []rbacv1.Subject{
			{Kind: rbacv1.ServiceAccountKind, Name: "argocd-image-updater-controller", Namespace: otherInstanceNamespace},
		},
	}
	require.NoError(t, r.Create(context.TODO(), foreignBinding))

	migrated, err := r.deleteLegacyImageUpdaterRBACForNamespace(targetNS, a)
	require.NoError(t, err)
	assert.False(t, migrated, "nothing should be deleted while a differently named binding still references the Role")

	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: legacyRole.Name, Namespace: targetNS}, &rbacv1.Role{}),
		"legacy Role must be kept: deleting it would leave the differently named RoleBinding dangling")
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: foreignBinding.Name, Namespace: targetNS}, &rbacv1.RoleBinding{}),
		"the other instance's RoleBinding must not be touched")
}

// TestDeleteLegacyImageUpdaterRBACForNamespace_KeepsRoleReferencedByUnlabeledBinding is a
// regression test for a second CodeRabbit follow-up on GITOPS-12032:
// legacyRoleReferencedByOtherInstanceBinding must not require the Image Updater label to
// recognize a referencing RoleBinding. A binding a previous partial write left unlabeled, or
// whose managing instance predates the label, must still protect the Role it references.
func TestDeleteLegacyImageUpdaterRBACForNamespace_KeepsRoleReferencedByUnlabeledBinding(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const targetNS = "shared-target-ns-3"
	const otherInstanceNamespace = "other-argocd-ns-3"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	rules := policyRuleForRoleManagerRoleForImageUpdaterController()

	legacyRole := newRoleForApplicationSourceNamespaces(targetNS, rules, a)
	legacyRole.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRole.Labels[imageUpdaterOwnerNamespaceLabel] = a.Namespace
	require.NoError(t, r.Create(context.TODO(), legacyRole))

	// This RoleBinding references the legacy Role and grants the OTHER instance's ServiceAccount,
	// but carries no Image Updater label at all.
	unlabeledBinding := &rbacv1.RoleBinding{
		Name:      "unlabeled-binding",
		Namespace: targetNS,
		RoleRef:   rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: legacyRole.Name},
		Subjects: []rbacv1.Subject{
			{Kind: rbacv1.ServiceAccountKind, Name: "argocd-image-updater-controller", Namespace: otherInstanceNamespace},
		},
	}
	require.NoError(t, r.Create(context.TODO(), unlabeledBinding))

	migrated, err := r.deleteLegacyImageUpdaterRBACForNamespace(targetNS, a)
	require.NoError(t, err)
	assert.False(t, migrated, "nothing should be deleted while an unlabeled binding still references the Role")

	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: legacyRole.Name, Namespace: targetNS}, &rbacv1.Role{}),
		"legacy Role must be kept: deleting it would leave the unlabeled RoleBinding dangling")
}

// TestDeleteLegacyImageUpdaterRBACForNamespace_KeepsRoleReferencedByNonFirstSubject is a
// regression test for a second CodeRabbit follow-up on GITOPS-12032:
// legacyRoleReferencedByOtherInstanceBinding must check every Subject on a referencing
// RoleBinding, not just the first. A binding whose first Subject belongs to this instance but
// whose second Subject belongs to a different instance must still protect the Role.
func TestDeleteLegacyImageUpdaterRBACForNamespace_KeepsRoleReferencedByNonFirstSubject(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const targetNS = "shared-target-ns-4"
	const otherInstanceNamespace = "other-argocd-ns-4"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	rules := policyRuleForRoleManagerRoleForImageUpdaterController()

	legacyRole := newRoleForApplicationSourceNamespaces(targetNS, rules, a)
	legacyRole.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRole.Labels[imageUpdaterOwnerNamespaceLabel] = a.Namespace
	require.NoError(t, r.Create(context.TODO(), legacyRole))

	// The first Subject belongs to this instance (would look "owned" if only Subjects[0] were
	// checked), but the second belongs to a different instance.
	multiSubjectBinding := &rbacv1.RoleBinding{
		Name:      "multi-subject-binding",
		Namespace: targetNS,
		Labels:    map[string]string{imageUpdaterManagedNamespaceLabel: "true"},
		RoleRef:   rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: legacyRole.Name},
		Subjects: []rbacv1.Subject{
			{Kind: rbacv1.ServiceAccountKind, Name: "argocd-image-updater-controller", Namespace: a.Namespace},
			{Kind: rbacv1.ServiceAccountKind, Name: "argocd-image-updater-controller", Namespace: otherInstanceNamespace},
		},
	}
	require.NoError(t, r.Create(context.TODO(), multiSubjectBinding))

	migrated, err := r.deleteLegacyImageUpdaterRBACForNamespace(targetNS, a)
	require.NoError(t, err)
	assert.False(t, migrated, "nothing should be deleted while any subject of a referencing binding belongs to another instance")

	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: legacyRole.Name, Namespace: targetNS}, &rbacv1.Role{}),
		"legacy Role must be kept: deleting it would leave the multi-subject RoleBinding dangling for the other instance")
}

// TestDeleteLegacyImageUpdaterRBACForNamespace_KeepsBindingWithForeignSubject is a regression test
// for a CodeRabbit follow-up on GITOPS-12032: bindingOwned (which gates deletion of the
// legacy-named RoleBinding itself, as opposed to the Role it points at) must require every Subject
// to belong to cr.Namespace, not just the first. A legacy-named binding whose first Subject is this
// instance's ServiceAccount but whose second Subject belongs to a different, same-named instance
// must not be deleted: doing so would drop that other instance's grant too.
func TestDeleteLegacyImageUpdaterRBACForNamespace_KeepsBindingWithForeignSubject(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const targetNS = "shared-target-ns-5"
	const otherInstanceNamespace = "other-argocd-ns-5"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	// The legacy-named RoleBinding's first Subject belongs to this instance (would look "owned" if
	// only Subjects[0] were checked), but its second Subject belongs to a different instance.
	legacyRoleBinding := newRoleBindingForSupportNamespaces(a, targetNS)
	legacyRoleBinding.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRoleBinding.RoleRef = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "some-role"}
	legacyRoleBinding.Subjects = []rbacv1.Subject{
		{Kind: rbacv1.ServiceAccountKind, Name: "argocd-image-updater-controller", Namespace: a.Namespace},
		{Kind: rbacv1.ServiceAccountKind, Name: "argocd-image-updater-controller", Namespace: otherInstanceNamespace},
	}
	require.NoError(t, r.Create(context.TODO(), legacyRoleBinding))

	migrated, err := r.deleteLegacyImageUpdaterRBACForNamespace(targetNS, a)
	require.NoError(t, err)
	assert.False(t, migrated, "the legacy binding must not be deleted while one of its subjects belongs to another instance")

	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: legacyRoleBinding.Name, Namespace: targetNS}, &rbacv1.RoleBinding{}),
		"legacy RoleBinding must be kept: deleting it would drop the other instance's grant")
}

// TestLegacyBindingSubjectsExclusivelyOwnedBy exercises legacyBindingSubjectsExclusivelyOwnedBy
// directly, including the branch deleteLegacyImageUpdaterRBACForNamespace's own test coverage
// never exercises: a non-ServiceAccount Subject (e.g. User/Group), which must be skipped rather
// than counted toward exclusive ownership.
func TestLegacyBindingSubjectsExclusivelyOwnedBy(t *testing.T) {
	const ns = "argocd"
	const otherNS = "other-ns"

	tests := []struct {
		name     string
		subjects []rbacv1.Subject
		want     bool
	}{
		{
			name:     "no subjects",
			subjects: nil,
			want:     false,
		},
		{
			name: "only non-ServiceAccount subjects are ignored, leaving none found",
			subjects: []rbacv1.Subject{
				{Kind: rbacv1.UserKind, Name: "some-user", Namespace: ns},
				{Kind: rbacv1.GroupKind, Name: "some-group"},
			},
			want: false,
		},
		{
			name: "all ServiceAccount subjects belong to namespace",
			subjects: []rbacv1.Subject{
				{Kind: rbacv1.ServiceAccountKind, Name: "sa-one", Namespace: ns},
				{Kind: rbacv1.ServiceAccountKind, Name: "sa-two", Namespace: ns},
			},
			want: true,
		},
		{
			name: "a non-ServiceAccount subject is skipped while ServiceAccount subjects still match",
			subjects: []rbacv1.Subject{
				{Kind: rbacv1.UserKind, Name: "some-user", Namespace: otherNS},
				{Kind: rbacv1.ServiceAccountKind, Name: "sa-one", Namespace: ns},
			},
			want: true,
		},
		{
			name: "a ServiceAccount subject from another namespace breaks exclusive ownership",
			subjects: []rbacv1.Subject{
				{Kind: rbacv1.ServiceAccountKind, Name: "sa-one", Namespace: ns},
				{Kind: rbacv1.ServiceAccountKind, Name: "sa-two", Namespace: otherNS},
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			binding := &rbacv1.RoleBinding{Subjects: tt.subjects}
			assert.Equal(t, tt.want, legacyBindingSubjectsExclusivelyOwnedBy(binding, ns))
		})
	}
}

// TestReconcileImageUpdaterRBAC_DefersLegacyMigrationUntilReplacementBindingExists is a regression
// test for a CodeRabbit follow-up on GITOPS-12032: reconcileImageUpdaterRoleBindingForNamespace
// (via reconcileRoleBindingHelper) can delete an existing RoleBinding whose RoleRef no longer
// matches and return nil without recreating it in the same call -- recreation only happens on a
// later reconcile, once the Get there finds it missing. The per-namespace legacy-RBAC migration
// must not run in that same pass: doing so would delete the legacy Role/RoleBinding too, leaving
// the namespace with neither grant until the next reconcile recreates the replacement.
func TestReconcileImageUpdaterRBAC_DefersLegacyMigrationUntilReplacementBindingExists(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const targetNS = "stale-roleref-ns"

	a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
		a.Spec.ImageUpdater.Enabled = true
	})
	allowClusterConfigNamespaces(t, a.Namespace)

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	require.NoError(t, createNamespace(r, a.Namespace, ""))
	require.NoError(t, createNamespaceManagedByClusterArgoCDLabel(r, targetNS, a.Namespace))

	sa, err := r.reconcileImageUpdaterServiceAccount(a)
	require.NoError(t, err)
	require.NotNil(t, sa)

	// Simulate a namespace that still has pre-migration Image Updater RBAC under the legacy,
	// shared name.
	legacyRole := newRoleForApplicationSourceNamespaces(targetNS, policyRuleForRoleManagerRoleForImageUpdaterController(), a)
	legacyRole.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRole.Labels[imageUpdaterOwnerNamespaceLabel] = a.Namespace
	require.NoError(t, r.Create(context.TODO(), legacyRole))

	legacyRoleBinding := newRoleBindingForSupportNamespaces(a, targetNS)
	legacyRoleBinding.Labels[imageUpdaterManagedNamespaceLabel] = "true"
	legacyRoleBinding.RoleRef = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: legacyRole.Name}
	legacyRoleBinding.Subjects = []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: sa.Name, Namespace: sa.Namespace}}
	require.NoError(t, r.Create(context.TODO(), legacyRoleBinding))

	// Simulate an out-of-band replacement RoleBinding, already present under the new name, whose
	// RoleRef points at a Role that no longer exists -- reconcileImageUpdaterRoleBindingForNamespace
	// will delete it this pass but, per the known limitation, won't recreate it until the next one.
	newName := imageUpdaterRoleNameForNamespace(targetNS, a)
	staleReplacementBinding := &rbacv1.RoleBinding{
		Name:      newName,
		Namespace: targetNS,
		Labels:    map[string]string{imageUpdaterManagedNamespaceLabel: "true"},
		RoleRef:   rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "stale-role-name"},
		Subjects:  []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: sa.Name, Namespace: sa.Namespace}},
	}
	require.NoError(t, r.Create(context.TODO(), staleReplacementBinding))

	_, err = r.reconcileImageUpdaterRBAC(a, sa, targetNS, []string{targetNS})
	require.ErrorIs(t, err, errSourceNamespaceRBACHandoffPending,
		"reconcileImageUpdaterRBAC must signal a pending retry when the replacement binding isn't visible yet, since it has no owner reference to guarantee a follow-up reconcile on its own")

	// Confirm the premise: the stale replacement binding was deleted, not recreated, in this pass.
	err = r.Get(context.TODO(), types.NamespacedName{Name: newName, Namespace: targetNS}, &rbacv1.RoleBinding{})
	assert.True(t, errors.IsNotFound(err), "the stale-RoleRef replacement binding should have been deleted without being recreated yet")

	// The legacy Role/RoleBinding must survive: migrating them away now would leave the namespace
	// with no Image Updater RBAC at all until the next reconcile recreates the replacement.
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: legacyRole.Name, Namespace: targetNS}, &rbacv1.Role{}),
		"legacy Role must be kept until the replacement RoleBinding is confirmed to exist")
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: legacyRoleBinding.Name, Namespace: targetNS}, &rbacv1.RoleBinding{}),
		"legacy RoleBinding must be kept until the replacement RoleBinding is confirmed to exist")
}
