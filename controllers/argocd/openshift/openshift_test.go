package openshift

import (
	"context"
	"sort"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"

	argoapp "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/argocd-operator/controllers/argoutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestReconcileArgoCD_reconcileApplicableClusterRole(t *testing.T) {

	setClusterConfigNamespaces(t)

	a := makeTestArgoCDForClusterConfig()
	testClusterRole := &rbacv1.ClusterRole{
		Name:  a.Name + "-" + a.Namespace + "-" + testApplicationController,
		Rules: makeTestPolicyRules(),
	}
	assert.NoError(t, ReconcilerHook(a, testClusterRole, ""))

	want := policyRulesForClusterConfig()
	assert.Equal(t, want, testClusterRole.Rules)
}

func TestReconcileArgoCD_reconcileNotApplicableClusterRole(t *testing.T) {

	setClusterConfigNamespaces(t)

	a := makeTestArgoCDForClusterConfig()
	testClusterRole := makeTestClusterRole()

	assert.NoError(t, ReconcilerHook(a, testClusterRole, ""))
	assert.Equal(t, makeTestPolicyRules(), testClusterRole.Rules)
}

func TestReconcileArgoCD_reconcileMultipleClusterRoles(t *testing.T) {

	setClusterConfigNamespaces(t)

	a := makeTestArgoCDForClusterConfig()
	testApplicableClusterRole := &rbacv1.ClusterRole{
		Name:  a.Name + "-" + a.Namespace + "-" + testApplicationController,
		Rules: makeTestPolicyRules(),
	}

	testNotApplicableClusterRole := makeTestClusterRole()

	assert.NoError(t, ReconcilerHook(a, testApplicableClusterRole, ""))
	want := policyRulesForClusterConfig()
	assert.Equal(t, want, testApplicableClusterRole.Rules)

	assert.NoError(t, ReconcilerHook(a, testNotApplicableClusterRole, ""))
	assert.Equal(t, makeTestPolicyRules(), testNotApplicableClusterRole.Rules)
}

func TestReconcileArgoCD_testDeployment(t *testing.T) {

	setClusterConfigNamespaces(t)

	a := makeTestArgoCDForClusterConfig()
	testDeployment := makeTestDeployment()
	// ReconcilerHook should not error on a Deployment resource
	assert.NoError(t, ReconcilerHook(a, testDeployment, ""))
}

func TestReconcileArgoCD_notInClusterConfigNamespaces(t *testing.T) {

	setClusterConfigNamespaces(t)

	a := makeTestArgoCD()
	testClusterRole := &rbacv1.ClusterRole{
		Name:  a.Name + a.Namespace + "-" + testApplicationController,
		Rules: makeTestPolicyRules(),
	}
	assert.NoError(t, ReconcilerHook(a, testClusterRole, ""))

	want := makeTestPolicyRules()
	assert.Equal(t, want, testClusterRole.Rules)
}

// Test that nonResourceURLs are stripped from rules in namespaced roles
func TestPolicyRulesForNamespacedRole(t *testing.T) {
	resourceRule := rbacv1.PolicyRule{
		APIGroups: []string{"apps"},
		Resources: []string{"deployments"},
		Verbs:     []string{"get", "list"},
	}
	nonResourceRule := rbacv1.PolicyRule{
		NonResourceURLs: []string{"*"},
		Verbs:           []string{"get"},
	}
	metricsNonResourceRule := rbacv1.PolicyRule{
		NonResourceURLs: []string{"/metrics"},
		Verbs:           []string{"get"},
	}
	mixedRule := rbacv1.PolicyRule{
		APIGroups:       []string{"test.com"},
		Resources:       []string{"tests"},
		NonResourceURLs: []string{"/healthz"},
		Verbs:           []string{"get"},
	}

	t.Run("drops rules that only grant nonResourceURLs", func(t *testing.T) {
		got := policyRulesForNamespacedRole([]rbacv1.PolicyRule{resourceRule, nonResourceRule, metricsNonResourceRule})
		assert.Equal(t, []rbacv1.PolicyRule{resourceRule}, got)
	})

	t.Run("strips nonResourceURLs from mixed rules and keeps resource fields", func(t *testing.T) {
		got := policyRulesForNamespacedRole([]rbacv1.PolicyRule{mixedRule})
		assert.Equal(t, []rbacv1.PolicyRule{{
			APIGroups: []string{"test.com"},
			Resources: []string{"tests"},
			Verbs:     []string{"get"},
		}}, got)
	})

	t.Run("returns empty slice when every rule is nonResourceURLs only", func(t *testing.T) {
		got := policyRulesForNamespacedRole([]rbacv1.PolicyRule{nonResourceRule})
		assert.Empty(t, got)
		assert.NotNil(t, got)
	})

	t.Run("keeps resource rules unchanged", func(t *testing.T) {
		got := policyRulesForNamespacedRole([]rbacv1.PolicyRule{resourceRule})
		assert.Equal(t, []rbacv1.PolicyRule{resourceRule}, got)
	})
}

func TestAllowedNamespaces(t *testing.T) {

	argocdNamespace := testNamespace
	clusterConfigNamespaces := "foo,bar,argocd"
	assert.Equal(t, true, allowedNamespace(argocdNamespace, clusterConfigNamespaces))

	clusterConfigNamespaces = "foo, bar, argocd"
	assert.Equal(t, true, allowedNamespace(argocdNamespace, clusterConfigNamespaces))

	clusterConfigNamespaces = "*"
	assert.Equal(t, true, allowedNamespace(argocdNamespace, clusterConfigNamespaces))

	clusterConfigNamespaces = "foo,bar"
	assert.Equal(t, false, allowedNamespace(argocdNamespace, clusterConfigNamespaces))
}

func TestReconcileArgoCD_reconcileRedisDeployment(t *testing.T) {
	a := makeTestArgoCD()
	testDeployment := makeTestDeployment()

	testDeployment.Name = a.Name + "-" + "redis"
	want := append(getArgsForRedhatRedis(), testDeployment.Spec.Template.Spec.Containers[0].Args...)

	assert.NoError(t, ReconcilerHook(a, testDeployment, ""))
	assert.Equal(t, testDeployment.Spec.Template.Spec.Containers[0].Args, want)

	testDeployment.Name = a.Name + "-" + "not-redis"
	want = testDeployment.Spec.Template.Spec.Containers[0].Args

	assert.NoError(t, ReconcilerHook(a, testDeployment, ""))
	assert.Equal(t, testDeployment.Spec.Template.Spec.Containers[0].Args, want)
}

func TestReconcileArgoCD_reconcileRedisHaProxyDeployment(t *testing.T) {
	a := makeTestArgoCD()
	testDeployment := makeTestDeployment()

	testDeployment.Name = a.Name + "-redis-ha-haproxy"
	testDeployment.Spec.Template.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{
		Capabilities: &corev1.Capabilities{},
	}
	want := append(getCommandForRedhatRedisHaProxy(), testDeployment.Spec.Template.Spec.Containers[0].Command...)
	wantc := corev1.Capabilities{
		Add: []corev1.Capability{
			"NET_BIND_SERVICE",
		},
	}

	assert.NoError(t, ReconcilerHook(a, testDeployment, "4.11.0"))
	assert.Equal(t, testDeployment.Spec.Template.Spec.Containers[0].Command, want)
	assert.Equal(t, 0, len(testDeployment.Spec.Template.Spec.Containers[0].Args))
	assert.Equal(t, wantc, *testDeployment.Spec.Template.Spec.Containers[0].SecurityContext.Capabilities)

	testDeployment = makeTestDeployment()
	testDeployment.Name = a.Name + "-redis-ha-haproxy"
	testDeployment.Spec.Template.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{
		Capabilities: &corev1.Capabilities{},
	}

	assert.NoError(t, ReconcilerHook(a, testDeployment, "4.10.0"))
	assert.Nil(t, testDeployment.Spec.Template.Spec.Containers[0].SecurityContext.Capabilities)

	testDeployment = makeTestDeployment()
	testDeployment.Name = a.Name + "-" + "not-redis-ha-haproxy"
	want = testDeployment.Spec.Template.Spec.Containers[0].Command

	assert.NoError(t, ReconcilerHook(a, testDeployment, ""))
	assert.Equal(t, testDeployment.Spec.Template.Spec.Containers[0].Command, want)
}

func TestReconcileArgoCD_reconcileRedisHaServerStatefulSet(t *testing.T) {
	a := makeTestArgoCD()
	s := newStatefulSetWithSuffix("redis-ha-server", "redis", a)

	assert.NoError(t, ReconcilerHook(a, s, ""))

	// Check the name to ensure we're looking at the right container definition
	assert.Equal(t, s.Spec.Template.Spec.Containers[0].Name, "redis")
	assert.Equal(t, s.Spec.Template.Spec.Containers[0].Args, getArgsForRedhatHaRedisServer())
	assert.Equal(t, 0, len(s.Spec.Template.Spec.Containers[0].Command))

	// Check the name to ensure we're looking at the right container definition
	assert.Equal(t, s.Spec.Template.Spec.Containers[1].Name, "sentinel")
	assert.Equal(t, s.Spec.Template.Spec.Containers[1].Args, getArgsForRedhatHaRedisSentinel())
	assert.Equal(t, 0, len(s.Spec.Template.Spec.Containers[1].Command))

	assert.Equal(t, s.Spec.Template.Spec.InitContainers[0].Args, getArgsForRedhatHaRedisInitContainer())
	assert.Equal(t, 0, len(s.Spec.Template.Spec.InitContainers[0].Command))

	s = newStatefulSetWithSuffix("not-redis-ha-server", "redis", a)

	want0 := s.Spec.Template.Spec.Containers[0].Args
	want1 := s.Spec.Template.Spec.Containers[1].Args

	assert.NoError(t, ReconcilerHook(a, s, ""))
	assert.Equal(t, s.Spec.Template.Spec.Containers[0].Args, want0)
	assert.Equal(t, s.Spec.Template.Spec.Containers[1].Args, want1)
}

func TestReconcileArgoCD_reconcileSecrets(t *testing.T) {
	setClusterConfigNamespaces(t)

	a := makeTestArgoCDForClusterConfig()
	testSecret := &corev1.Secret{
		Data: map[string][]byte{
			"namespaces": []byte(testNamespace),
		},
	}
	assert.NoError(t, ReconcilerHook(a, testSecret, ""))
	assert.Equal(t, string(testSecret.Data["namespaces"]), "")

	a.Namespace = "someRandomNamespace"
	testSecret = &corev1.Secret{
		Data: map[string][]byte{
			"namespaces": []byte("someRandomNamespace"),
		},
	}
	assert.NoError(t, ReconcilerHook(a, testSecret, ""))
	assert.Equal(t, string(testSecret.Data["namespaces"]), "someRandomNamespace")
}

func TestAdminClusterRoleMapper(t *testing.T) {
	s := scheme.Scheme
	s.AddKnownTypes(argoapp.GroupVersion, &argoapp.ArgoCD{}, &argoapp.ArgoCDList{})

	t.Run("non-admin object returns empty result", func(t *testing.T) {
		fakeClient := fake.NewClientBuilder().WithScheme(s).Build()

		mapFunc := adminClusterRoleMapper(fakeClient)

		nonAdminClusterRole := &rbacv1.ClusterRole{
			Name: "not-admin",
		}

		result := mapFunc(context.TODO(), nonAdminClusterRole)

		assert.Empty(t, result)
	})

	t.Run("admin object with no Argo CD instances returns empty result", func(t *testing.T) {
		fakeClient := fake.NewClientBuilder().WithScheme(s).Build()

		mapFunc := adminClusterRoleMapper(fakeClient)

		// Create admin cluster role
		adminClusterRole := &rbacv1.ClusterRole{
			Name: "admin",
		}

		result := mapFunc(context.TODO(), adminClusterRole)

		assert.Empty(t, result)
	})

	t.Run("admin object with Argo CD instances returns reconcile requests", func(t *testing.T) {
		// Create test Argo CD instances
		argocd1 := &argoapp.ArgoCD{
			Name:      "argocd-1",
			Namespace: "namespace-1",
		}

		argocd2 := &argoapp.ArgoCD{
			Name:      "argocd-2",
			Namespace: "namespace-2",
		}

		// Create fake client with Argo CD instances
		fakeClient := fake.NewClientBuilder().
			WithScheme(s).
			WithObjects(argocd1, argocd2).
			Build()

		mapFunc := adminClusterRoleMapper(fakeClient)

		// Create admin cluster role
		adminClusterRole := &rbacv1.ClusterRole{
			Name: "admin",
		}

		result := mapFunc(context.TODO(), adminClusterRole)

		// Should return reconcile requests for both Argo CD instances
		assert.Len(t, result, 2)

		// Check that the reconcile requests contain the correct namespaced names
		expectedRequests := []reconcile.Request{
			{
				Name:      "argocd-1",
				Namespace: "namespace-1",
			},
			{
				Name:      "argocd-2",
				Namespace: "namespace-2",
			},
		}

		// Sort both slices to ensure consistent comparison
		sort.Slice(result, func(i, j int) bool {
			return result[i].Name < result[j].Name
		})
		sort.Slice(expectedRequests, func(i, j int) bool {
			return expectedRequests[i].Name < expectedRequests[j].Name
		})

		assert.Equal(t, expectedRequests, result)
	})
}

const (
	testRepoServerImage = "quay.io/argoproj/argocd:test"
	testPluginImage     = "quay.io/example/plugin:test"
)

// makeTestCATrustArgoCD returns an ArgoCD CR with system CA trust configured.
func makeTestCATrustArgoCD(dropImageCertificates bool) *argoapp.ArgoCD {
	return &argoapp.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "argocd-ns"},
		Spec: argoapp.ArgoCDSpec{
			Repo: argoapp.ArgoCDRepoSpec{
				SystemCATrust: &argoapp.ArgoCDSystemCATrustSpec{DropImageCertificates: dropImageCertificates},
			},
		},
	}
}

// makeTestCATrustRepoServer returns a repo-server Deployment the way argocd-operator builds it
// with system CA trust: an Ubuntu init container that fills the target volume, and both trust
// volumes mounted at the Ubuntu paths in every container that uses the repo-server image.
func makeTestCATrustRepoServer(name string) *appsv1.Deployment {
	upstreamMounts := func() []corev1.VolumeMount {
		return []corev1.VolumeMount{
			{Name: "tmp", MountPath: "/tmp"},
			{Name: "argocd-ca-trust-source", ReadOnly: true, MountPath: "/usr/local/share/ca-certificates/"},
			{Name: "argocd-ca-trust-target", ReadOnly: true, MountPath: "/etc/ssl/certs/"},
		}
	}

	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{Name: "copyutil", Image: testRepoServerImage},
						{Name: "update-ca-certificates", Image: testRepoServerImage, Command: []string{"update-ca-certificates"}},
					},
					Containers: []corev1.Container{
						{Name: "argocd-repo-server", Image: testRepoServerImage, VolumeMounts: upstreamMounts()},
						{Name: "cmp-same-image", Image: testRepoServerImage, VolumeMounts: upstreamMounts()},
						// A user-configured sidecar with its own image that mounts the trust volume by name.
						{Name: "cmp-other-image", Image: testPluginImage, VolumeMounts: []corev1.VolumeMount{
							{Name: "argocd-ca-trust-target", ReadOnly: true, MountPath: "/etc/ssl/certs/"},
						}},
					},
					Volumes: []corev1.Volume{
						{Name: "argocd-ca-trust-source"},
						{Name: "argocd-ca-trust-target"},
					},
				},
			},
		},
	}
}

func findContainer(t *testing.T, containers []corev1.Container, name string) corev1.Container {
	t.Helper()

	for _, c := range containers {
		if c.Name == name {
			return c
		}
	}

	require.Failf(t, "container not found", "no container named %q", name)

	return corev1.Container{}
}

func TestReconcilerHook_RepoServerSystemCATrust(t *testing.T) {
	t.Run("replaces the Ubuntu init container with a RHEL one", func(t *testing.T) {
		t.Parallel()

		cr := makeTestCATrustArgoCD(false)
		deploy := makeTestCATrustRepoServer("argocd-repo-server")

		require.NoError(t, ReconcilerHook(cr, deploy, ""))

		inits := deploy.Spec.Template.Spec.InitContainers
		require.Len(t, inits, 2, "the upstream init container is replaced, not kept next to the new one")
		assert.Equal(t, "copyutil", inits[0].Name, "other init containers are kept")

		caInit := inits[1]
		assert.Equal(t, "update-ca-certificates", caInit.Name)
		assert.Equal(t, testRepoServerImage, caInit.Image)
		assert.Equal(t, []string{"/bin/bash", "-c"}, caInit.Command)
		require.Len(t, caInit.Args, 1)
		assert.Contains(t, caInit.Args[0], "update-ca-trust extract --output /etc/pki/ca-trust/extracted")
		assert.Equal(t, []corev1.VolumeMount{
			{Name: "argocd-ca-trust-source", MountPath: "/var/run/secrets/ca-trust-source", ReadOnly: true},
			{Name: "argocd-ca-trust-target", MountPath: "/etc/pki/ca-trust"},
		}, caInit.VolumeMounts)
		assert.Equal(t, argoutil.DefaultSecurityContext(), caInit.SecurityContext)
		assert.Equal(t, corev1.ResourceRequirements{}, caInit.Resources)
	})

	t.Run("mounts only the target volume, at the RHEL path, in containers with the repo-server image", func(t *testing.T) {
		t.Parallel()

		cr := makeTestCATrustArgoCD(false)
		deploy := makeTestCATrustRepoServer("argocd-repo-server")

		require.NoError(t, ReconcilerHook(cr, deploy, ""))

		want := []corev1.VolumeMount{
			{Name: "tmp", MountPath: "/tmp"},
			{Name: "argocd-ca-trust-target", ReadOnly: true, MountPath: "/etc/pki/ca-trust"},
		}
		containers := deploy.Spec.Template.Spec.Containers
		assert.Equal(t, want, findContainer(t, containers, "argocd-repo-server").VolumeMounts)
		assert.Equal(t, want, findContainer(t, containers, "cmp-same-image").VolumeMounts)

		assert.Equal(t, []corev1.VolumeMount{
			{Name: "argocd-ca-trust-target", ReadOnly: true, MountPath: "/etc/ssl/certs/"},
		}, findContainer(t, containers, "cmp-other-image").VolumeMounts, "a container with another image is left alone")
	})

	t.Run("replaces the image certificates with an empty volume when they are dropped", func(t *testing.T) {
		t.Parallel()

		cr := makeTestCATrustArgoCD(true)
		deploy := makeTestCATrustRepoServer("argocd-repo-server")

		require.NoError(t, ReconcilerHook(cr, deploy, ""))

		assert.Contains(t, deploy.Spec.Template.Spec.Volumes, corev1.Volume{
			Name:         "distro-ca-trust-source",
			VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
		})
		caInit := findContainer(t, deploy.Spec.Template.Spec.InitContainers, "update-ca-certificates")
		assert.Contains(t, caInit.VolumeMounts, corev1.VolumeMount{
			Name:      "distro-ca-trust-source",
			MountPath: "/usr/share/pki/ca-trust-source/",
		})
	})

	t.Run("keeps the image certificates by default", func(t *testing.T) {
		t.Parallel()

		cr := makeTestCATrustArgoCD(false)
		deploy := makeTestCATrustRepoServer("argocd-repo-server")

		require.NoError(t, ReconcilerHook(cr, deploy, ""))

		for _, v := range deploy.Spec.Template.Spec.Volumes {
			assert.NotEqual(t, "distro-ca-trust-source", v.Name)
		}
	})

	t.Run("gives the init container the repo-server resources", func(t *testing.T) {
		t.Parallel()

		resources := corev1.ResourceRequirements{
			Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
		}
		cr := makeTestCATrustArgoCD(false)
		cr.Spec.Repo.Resources = &resources
		deploy := makeTestCATrustRepoServer("argocd-repo-server")

		require.NoError(t, ReconcilerHook(cr, deploy, ""))

		caInit := findContainer(t, deploy.Spec.Template.Spec.InitContainers, "update-ca-certificates")
		assert.Equal(t, resources, caInit.Resources)
	})

	t.Run("changes nothing without system CA trust or on another Deployment", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name   string
			cr     *argoapp.ArgoCD
			deploy string
		}{
			{name: "no system CA trust", cr: &argoapp.ArgoCD{ObjectMeta: metav1.ObjectMeta{Name: "argocd"}}, deploy: "argocd-repo-server"},
			{name: "another Deployment", cr: makeTestCATrustArgoCD(true), deploy: "argocd-server"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				deploy := makeTestCATrustRepoServer(tt.deploy)

				require.NoError(t, ReconcilerHook(tt.cr, deploy, ""))

				assert.Equal(t, makeTestCATrustRepoServer(tt.deploy), deploy)
			})
		}
	})
}
