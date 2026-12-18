package argocd

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"testing"

	argopass "github.com/argoproj/argo-cd/v3/util/password"
	configv1 "github.com/openshift/api/config/v1"
	routev1 "github.com/openshift/api/route/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	testclient "k8s.io/client-go/kubernetes/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	promoter "github.com/argoproj-labs/gitops-promoter/api/v1alpha1"
	apiregistrationv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"

	argoproj "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/argocd-operator/common"
	"github.com/redhat-developer/gitops-operator/argocd-operator/controllers/argoutil"
)

func Test_newCASecret(t *testing.T) {
	cr := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-argocd",
			Namespace: "argocd",
		},
	}

	s, err := newCASecret(cr)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		corev1.ServiceAccountRootCAKey,
		corev1.TLSCertKey,
		corev1.TLSPrivateKeyKey,
	}
	if k := byteMapKeys(s.Data); !reflect.DeepEqual(want, k) {
		t.Fatalf("got %#v, want %#v", k, want)
	}
}

func TestReconcileArgoCD_reconcileClusterCASecret(t *testing.T) {
	logf.SetLogger(ZapLogger(true))

	t.Run("returns error when spec.tls.ca.secretName collides with the cluster TLS secret name", func(t *testing.T) {
		a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
			// testArgoCDName is "argocd", so the TLS secret name is "argocd-tls".
			// Setting secretName to that value must be rejected.
			a.Spec.TLS.CA.SecretName = argoutil.GetSecretNameWithSuffix(a, "tls")
		})

		resObjs := []client.Object{a}
		subresObjs := []client.Object{a}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		err := r.reconcileClusterCASecret(a)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "conflicts with the operator-managed cluster TLS secret")
	})

	t.Run("creates CA secret with default name when spec.tls.ca.secretName is not set", func(t *testing.T) {
		a := makeTestArgoCD()

		resObjs := []client.Object{a}
		subresObjs := []client.Object{a}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		err := r.reconcileClusterCASecret(a)
		require.NoError(t, err)

		secret := &corev1.Secret{}
		err = r.Get(context.TODO(), types.NamespacedName{
			Name:      getCASecretName(a), // "argocd-ca"
			Namespace: a.Namespace,
		}, secret)
		require.NoError(t, err)
		assert.Equal(t, corev1.SecretTypeTLS, secret.Type)
		assert.NotEmpty(t, secret.Data[corev1.TLSCertKey])
		assert.NotEmpty(t, secret.Data[corev1.TLSPrivateKeyKey])
	})

	t.Run("creates CA secret with custom name when spec.tls.ca.secretName is set", func(t *testing.T) {
		const customName = "my-custom-ca"
		a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
			a.Spec.TLS.CA.SecretName = customName
		})

		resObjs := []client.Object{a}
		subresObjs := []client.Object{a}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		err := r.reconcileClusterCASecret(a)
		require.NoError(t, err)

		secret := &corev1.Secret{}
		err = r.Get(context.TODO(), types.NamespacedName{Name: customName, Namespace: a.Namespace}, secret)
		require.NoError(t, err, "secret must be created under the custom name")
		assert.Equal(t, corev1.SecretTypeTLS, secret.Type)

		// Default-named secret must NOT exist.
		defaultSecret := &corev1.Secret{}
		err = r.Get(context.TODO(), types.NamespacedName{
			Name:      argoutil.GetSecretNameWithSuffix(a, common.ArgoCDCASuffix),
			Namespace: a.Namespace,
		}, defaultSecret)
		assert.True(t, apierrors.IsNotFound(err), "default-named CA secret must not be created when a custom name is set; got err: %v", err)
	})

	t.Run("carries the password over from a pre-users.acl redis-initial-password secret", func(t *testing.T) {
		argocd := &argoproj.ArgoCD{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "argocd",
				Namespace: "argocd-operator",
			},
		}

		// The shape written by operators older than the auth/users.acl keys: admin.password only.
		oldRedisSecret := argoutil.NewSecretWithSuffix(argocd, "redis-initial-password")
		oldRedisSecret.Data = map[string][]byte{
			"immutable":                   []byte("true"),
			common.ArgoCDKeyAdminPassword: []byte("something"),
		}
		tlsSecret := argoutil.NewSecretWithSuffix(argocd, "tls")

		resObjs := []client.Object{argocd}
		subresObjs := []client.Object{argocd}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		err := r.Create(context.TODO(), oldRedisSecret)
		assert.NoError(t, err)
		err = r.Create(context.TODO(), tlsSecret)
		assert.NoError(t, err)

		err = r.reconcileRedisSecret(argocd)

		assert.NoError(t, err)

		oldSecretErr := r.Get(context.TODO(), types.NamespacedName{Name: oldRedisSecret.Name, Namespace: "argocd-operator"}, oldRedisSecret)
		assert.True(t, apierrors.IsNotFound(oldSecretErr))

		newRedisSecret := argoutil.NewSecretWithName(argocd, "argocd-redis")

		newSecretErr := r.Get(context.TODO(), types.NamespacedName{Name: newRedisSecret.Name, Namespace: "argocd-operator"}, newRedisSecret)
		assert.NoError(t, newSecretErr)
		// The legacy secret predates the auth/users.acl keys, but its password is still usable
		// and must survive the upgrade rather than being rotated.
		assert.Equal(t, "something", string(newRedisSecret.Data[common.ArgoCDKeyAdminPassword]),
			"the legacy password should be carried over, not regenerated")
		assert.Equal(t, "something", string(newRedisSecret.Data["auth"]))
		assert.Equal(t, "default", string(newRedisSecret.Data["auth_username"]))
		assert.Equal(t, "true", string(newRedisSecret.Data["immutable"]))
		assert.Contains(t, string(newRedisSecret.Data["users.acl"]), "something",
			"the missing keys should be derived from the carried-over password")
		assert.NotEmpty(t, newRedisSecret.OwnerReferences, "argocd-redis should be owned by the ArgoCD CR")
	})

	t.Run("skips creation when custom-named CA secret already exists", func(t *testing.T) {
		const customName = "my-custom-ca"
		a := makeTestArgoCD(func(a *argoproj.ArgoCD) {
			a.Spec.TLS.CA.SecretName = customName
		})

		existingSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: customName, Namespace: a.Namespace},
			Type:       corev1.SecretTypeTLS,
			Data: map[string][]byte{
				corev1.TLSCertKey:              []byte("existing-cert"),
				corev1.TLSPrivateKeyKey:        []byte("existing-key"),
				corev1.ServiceAccountRootCAKey: []byte("existing-ca"),
			},
		}

		resObjs := []client.Object{a, existingSecret}
		subresObjs := []client.Object{a}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		err := r.reconcileClusterCASecret(a)
		require.NoError(t, err)

		// Data must be unchanged — operator must not overwrite a pre-existing secret.
		secret := &corev1.Secret{}
		err = r.Get(context.TODO(), types.NamespacedName{Name: customName, Namespace: a.Namespace}, secret)
		require.NoError(t, err)
		assert.Equal(t, []byte("existing-cert"), secret.Data[corev1.TLSCertKey], "pre-existing cert must not be overwritten")
	})
}

func byteMapKeys(m map[string][]byte) []string {
	r := []string{}
	for k := range m {
		r = append(r, k)
	}
	sort.Strings(r)
	return r
}

func Test_ReconcileArgoCD_ReconcileRepoTLSSecret(t *testing.T) {
	argocd := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd",
			Namespace: "argocd-operator",
			UID:       "abcd",
		},
	}
	crt := []byte("foo")
	key := []byte("bar")
	t.Run("Reconcile TLS secret", func(t *testing.T) {
		service := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "argocd-repo-server",
				Namespace: "argocd-operator",
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: "argoproj.io/v1alpha1",
						Kind:       "ArgoCD",
						Name:       "argocd",
						UID:        argocd.GetUID(),
					},
				},
				UID: "service-123",
			},
		}
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "argocd-repo-server-tls",
				Namespace: "argocd-operator",
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: "v1",
						Kind:       "Service",
						Name:       "argocd-repo-server",
						UID:        service.GetUID(),
					},
				},
			},
			Type: corev1.SecretTypeTLS,
			Data: map[string][]byte{
				corev1.TLSCertKey:       crt,
				corev1.TLSPrivateKeyKey: key,
			},
		}
		var sumOver []byte
		sumOver = append(sumOver, crt...)
		sumOver = append(sumOver, key...)
		shasum := fmt.Sprintf("%x", sha256.Sum256(sumOver))
		serverDepl := newDeploymentWithSuffix("server", "server", argocd)
		repoDepl := newDeploymentWithSuffix("repo-server", "repo-server", argocd)
		ctrlSts := newStatefulSetWithSuffix("application-controller", "application-controller", argocd)

		resObjs := []client.Object{
			argocd,
			secret,
			service,
			serverDepl,
			repoDepl,
			ctrlSts,
		}
		subresObjs := []client.Object{
			argocd,
			serverDepl,
			repoDepl,
			ctrlSts,
		}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme, configv1.Install, routev1.Install)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		argocdStatus := argoproj.ArgoCDStatus{}
		err := r.reconcileRepoServerTLSSecret(argocd, &argocdStatus)
		if err != nil {
			t.Errorf("Error should be nil, but is %v", err)
		}
		if shasum != argocdStatus.RepoTLSChecksum {
			t.Errorf("Error in SHA256 sum of secret, want=%s got=%s", shasum, argocdStatus.RepoTLSChecksum)
		}

		// Workloads should have been requested to re-rollout on a change
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-server", Namespace: "argocd-operator"}, serverDepl)
		assert.NoError(t, err)
		deplRollout, ok := serverDepl.Spec.Template.Labels["repo.tls.cert.changed"]
		if !ok {
			t.Errorf("Expected rollout of argocd-server, but it didn't happen: %v", serverDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-repo-server", Namespace: "argocd-operator"}, repoDepl)
		assert.NoError(t, err)
		repoRollout, ok := repoDepl.Spec.Template.Labels["repo.tls.cert.changed"]
		if !ok {
			t.Errorf("Expected rollout of argocd-repo-server, but it didn't happen: %v", repoDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: applicationControllerResourceName(argocd), Namespace: "argocd-operator"}, ctrlSts)
		assert.NoError(t, err)
		ctrlRollout, ok := ctrlSts.Spec.Template.Labels["repo.tls.cert.changed"]
		if !ok {
			t.Errorf("Expected rollout of argocd-application-server, but it didn't happen: %v", ctrlSts.Spec.Template.Labels)
		}

		argocd.Status = argocdStatus
		err = r.Status().Update(context.TODO(), argocd)
		assert.NoError(t, err)
		argocdStatus = argoproj.ArgoCDStatus{}

		// Second run - no change
		err = r.reconcileRepoServerTLSSecret(argocd, &argocdStatus)
		if err != nil {
			t.Errorf("Error should be nil, but is %v", err)
		}
		if shasum != argocd.Status.RepoTLSChecksum {
			t.Errorf("Error in SHA256 sum of secret, want=%s got=%s", shasum, argocd.Status.RepoTLSChecksum)
		}

		// This time, label should not have changed
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-server", Namespace: "argocd-operator"}, serverDepl)
		assert.NoError(t, err)
		deplRolloutNew, ok := serverDepl.Spec.Template.Labels["repo.tls.cert.changed"]
		if !ok || deplRollout != deplRolloutNew {
			t.Errorf("Did not expect rollout of argocd-server, but it did happen: %v", serverDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-repo-server", Namespace: "argocd-operator"}, repoDepl)
		assert.NoError(t, err)
		repoRolloutNew, ok := repoDepl.Spec.Template.Labels["repo.tls.cert.changed"]
		if !ok || repoRollout != repoRolloutNew {
			t.Errorf("Did not expect rollout of argocd-repo-server, but it did happen: %v", repoDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: applicationControllerResourceName(argocd), Namespace: "argocd-operator"}, ctrlSts)
		assert.NoError(t, err)
		ctrlRolloutNew, ok := ctrlSts.Spec.Template.Labels["repo.tls.cert.changed"]
		if !ok || ctrlRollout != ctrlRolloutNew {
			t.Errorf("Did not expect rollout of argocd-application-server, but it did happen: %v", ctrlSts.Spec.Template.Labels)
		}

		// Update certificate in the secret must trigger new rollout
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-repo-server-tls", Namespace: "argocd-operator"}, secret)
		assert.NoError(t, err)
		secret.Data["tls.crt"] = []byte("bar")
		err = r.Update(context.TODO(), secret)
		assert.NoError(t, err)

		sumOver = []byte{}
		sumOver = append(sumOver, []byte("bar")...)
		sumOver = append(sumOver, key...)
		shasum = fmt.Sprintf("%x", sha256.Sum256(sumOver))

		argocd.Status = argocdStatus
		err = r.Status().Update(context.TODO(), argocd)
		assert.NoError(t, err)
		argocdStatus = argoproj.ArgoCDStatus{}

		// Second run - no change
		err = r.reconcileRepoServerTLSSecret(argocd, &argocdStatus)
		if err != nil {
			t.Errorf("Error should be nil, but is %v", err)
		}
		if shasum != argocdStatus.RepoTLSChecksum {
			t.Errorf("Error in SHA256 sum of secret, want=%s got=%s", shasum, argocd.Status.RepoTLSChecksum)
		}

		// This time, label should have changed
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-server", Namespace: "argocd-operator"}, serverDepl)
		assert.NoError(t, err)
		deplRolloutNew, ok = serverDepl.Spec.Template.Labels["repo.tls.cert.changed"]
		if !ok || deplRollout == deplRolloutNew {
			t.Errorf("Expected rollout of argocd-server, but it didn't happen: %v", serverDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-repo-server", Namespace: "argocd-operator"}, repoDepl)
		assert.NoError(t, err)
		repoRolloutNew, ok = repoDepl.Spec.Template.Labels["repo.tls.cert.changed"]
		if !ok || repoRollout == repoRolloutNew {
			t.Errorf("Expected rollout of argocd-repo-server, but it didn't happen: %v", repoDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: applicationControllerResourceName(argocd), Namespace: "argocd-operator"}, ctrlSts)
		assert.NoError(t, err)
		ctrlRolloutNew, ok = ctrlSts.Spec.Template.Labels["repo.tls.cert.changed"]
		if !ok || ctrlRollout == ctrlRolloutNew {
			t.Errorf("Expected rollout of argocd-application-controller, but it didn't happen: %v", ctrlSts.Spec.Template.Labels)
		}
	})
}

func Test_ReconcileArgoCD_ReconcileExistingArgoSecret(t *testing.T) {
	argocd := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd",
			Namespace: "argocd-operator",
		},
	}

	clusterSecret := argoutil.NewSecretWithSuffix(argocd, "cluster")
	clusterSecret.Data = map[string][]byte{common.ArgoCDKeyAdminPassword: []byte("something")}
	tlsSecret := argoutil.NewSecretWithSuffix(argocd, "tls")

	resObjs := []client.Object{argocd}
	subresObjs := []client.Object{argocd}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	err := r.Create(context.TODO(), clusterSecret)
	assert.NoError(t, err)
	err = r.Create(context.TODO(), tlsSecret)
	assert.NoError(t, err)

	err = r.reconcileArgoSecret(argocd)

	assert.NoError(t, err)

	testSecret := &corev1.Secret{}
	secretErr := r.Get(context.TODO(), types.NamespacedName{Name: "argocd-secret", Namespace: "argocd-operator"}, testSecret)
	assert.NoError(t, secretErr)

	// if you remove the secret.Data it should come back, including the secretKey
	testSecret.Data = nil
	err = r.Update(context.TODO(), testSecret)
	assert.NoError(t, err)

	_ = r.reconcileExistingArgoSecret(argocd, testSecret, clusterSecret, tlsSecret)
	_ = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-secret", Namespace: "argocd-operator"}, testSecret)

	if testSecret.Data == nil {
		t.Errorf("Expected data for data.server but got nothing")
	}

	if testSecret.Data[common.ArgoCDKeyServerSecretKey] == nil {
		t.Errorf("Expected data for data.server.secretKey but got nothing")
	}
	assert.True(t, argoutil.IsTrackedByOperator(testSecret.Labels))
}

func Test_ReconcileArgoSecret_CreateIncludesDeclarativeWebhookSecrets(t *testing.T) {
	argocd := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd",
			Namespace: "argocd-operator",
		},
		Spec: argoproj.ArgoCDSpec{
			WebhookSecrets: &argoproj.ArgoCDWebhookSecretsSpec{
				GitHub: &argoproj.ArgoCDWebhookSecretsGitHub{
					WebhookSecretRef: &argoproj.WebhookSecretKeySelector{Name: "webhook-src", Key: "token"},
				},
			},
		},
	}

	srcSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "webhook-src", Namespace: "argocd-operator"},
		Data:       map[string][]byte{"token": []byte("declared-token")},
	}

	clusterSecret := argoutil.NewSecretWithSuffix(argocd, "cluster")
	clusterSecret.Data = map[string][]byte{common.ArgoCDKeyAdminPassword: []byte("something")}
	tlsSecret := argoutil.NewSecretWithSuffix(argocd, "tls")

	resObjs := []client.Object{argocd}
	subresObjs := []client.Object{argocd}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	require.NoError(t, r.Create(context.TODO(), clusterSecret))
	require.NoError(t, r.Create(context.TODO(), tlsSecret))
	require.NoError(t, r.Create(context.TODO(), srcSecret))

	require.NoError(t, r.reconcileArgoSecret(argocd))

	out := &corev1.Secret{}
	require.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: "argocd-secret", Namespace: "argocd-operator"}, out))
	require.Equal(t, []byte("declared-token"), out.Data[common.ArgoCDKeyGitHubWebhookSecret])
	assert.True(t, argoutil.IsTrackedByOperator(out.Labels))
}

func Test_ReconcileArgoCD_ReconcileShouldNotChangeWhenUpdatedAdminPass(t *testing.T) {
	argocd := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd",
			Namespace: "argocd-operator",
		},
	}

	clusterSecret := argoutil.NewSecretWithSuffix(argocd, "cluster")
	clusterSecret.Data = map[string][]byte{common.ArgoCDKeyAdminPassword: []byte("something")}
	tlsSecret := argoutil.NewSecretWithSuffix(argocd, "tls")

	resObjs := []client.Object{argocd}
	subresObjs := []client.Object{argocd}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	err := r.Create(context.TODO(), clusterSecret)
	assert.NoError(t, err)
	err = r.Create(context.TODO(), tlsSecret)
	assert.NoError(t, err)

	err = r.reconcileArgoSecret(argocd)

	assert.NoError(t, err)

	testSecret := &corev1.Secret{}
	secretErr := r.Get(context.TODO(), types.NamespacedName{Name: "argocd-secret", Namespace: "argocd-operator"}, testSecret)
	assert.NoError(t, secretErr)
	assert.True(t, argoutil.IsTrackedByOperator(testSecret.Labels))

	// simulating update of argo-cd Admin password from cli or argocd dashboard
	hashedPassword, _ := argopass.HashPassword("updated_password")
	testSecret.Data[common.ArgoCDKeyAdminPassword] = []byte(hashedPassword)
	mTime := nowBytes()
	testSecret.Data[common.ArgoCDKeyAdminPasswordMTime] = mTime
	err = r.Update(context.TODO(), testSecret)
	assert.NoError(t, err)

	_ = r.reconcileExistingArgoSecret(argocd, testSecret, clusterSecret, tlsSecret)
	_ = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-secret", Namespace: "argocd-operator"}, testSecret)

	// checking if reconciliation updates the ArgoCDKeyAdminPassword and ArgoCDKeyAdminPasswordMTime
	if string(testSecret.Data[common.ArgoCDKeyAdminPassword]) != hashedPassword {
		t.Errorf("Expected hashedPassword to reamin unchanged but got updated")
	}
	if string(testSecret.Data[common.ArgoCDKeyAdminPasswordMTime]) != string(mTime) {
		t.Errorf("Expected ArgoCDKeyAdminPasswordMTime to reamin unchanged but got updated")
	}

	// if you remove the secret.Data it should come back, including the secretKey
	testSecret.Data = nil
	err = r.Update(context.TODO(), testSecret)
	assert.NoError(t, err)

	_ = r.reconcileExistingArgoSecret(argocd, testSecret, clusterSecret, tlsSecret)
	_ = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-secret", Namespace: "argocd-operator"}, testSecret)

	if testSecret.Data == nil {
		t.Errorf("Expected data for data.server but got nothing")
	}

	if testSecret.Data[common.ArgoCDKeyServerSecretKey] == nil {
		t.Errorf("Expected data for data.server.secretKey but got nothing")
	}
	assert.True(t, argoutil.IsTrackedByOperator(testSecret.Labels))
}

func Test_ReconcileArgoCD_ReconcileRedisSecret(t *testing.T) {
	argocd := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd",
			Namespace: "argocd-operator",
		},
	}
	secretName := "argocd-redis"
	secretNN := types.NamespacedName{Name: secretName, Namespace: "argocd-operator"}

	resObjs := []client.Object{argocd}
	subresObjs := []client.Object{argocd}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	var actual corev1.Secret
	fetchSecret := func() error {
		return r.Get(t.Context(), secretNN, &actual)
	}
	assertSecretValid := func() string {
		assert.Equal(t, "true", string(actual.Data["immutable"]))
		assert.Equal(t, "default", string(actual.Data["auth_username"]))
		assert.Contains(t, string(actual.Data["users.acl"]), "user default on >")
		assert.Contains(t, string(actual.Data["users.acl"]), " allchannels allkeys allcommands")
		actualPwd := string(actual.Data["auth"])
		assert.NotEqual(t, "", actualPwd)
		assert.Contains(t, string(actual.Data["users.acl"]), actualPwd, "Password is mentioned in the ACL file")
		assert.NotEmpty(t, actual.OwnerReferences, "Secret is owned by the ArgoCD CR")
		return actualPwd
	}

	t.Run("Create when does not exist", func(t *testing.T) {
		require.ErrorContains(t, fetchSecret(), fmt.Sprintf(`secrets "%s" not found`, secretName))

		require.NoError(t, r.reconcileRedisSecret(argocd))

		require.NoError(t, fetchSecret())
		assertSecretValid()
	})

	t.Run("Update keys and regenerate on operator upgrade", func(t *testing.T) {
		const oldPwd = "asdfghjkl"
		secret := argoutil.NewSecretWithName(argocd, "argocd-redis")
		secret.Data = map[string][]byte{
			"immutable":                   []byte("true"),
			common.ArgoCDKeyAdminPassword: []byte(oldPwd),
		}
		require.NoError(t, r.Update(t.Context(), secret))

		require.NoError(t, r.reconcileRedisSecret(argocd))

		require.NoError(t, fetchSecret())
		actualPwd := assertSecretValid()
		assert.NotEqual(t, oldPwd, actualPwd)
	})

	t.Run("Keep untouched if healthy", func(t *testing.T) {
		require.NoError(t, fetchSecret())
		assertSecretValid()
		oldVersion := actual.ResourceVersion

		require.NoError(t, r.reconcileRedisSecret(argocd))

		require.NoError(t, fetchSecret())
		assertSecretValid()
		assert.Equal(t, oldVersion, actual.ResourceVersion, "Resource version should not change")
	})
}

func Test_secretReferencedByPodSpec(t *testing.T) {
	const secretName = "argocd-redis-initial-password"

	secretVolume := func(name string) corev1.Volume {
		return corev1.Volume{
			Name:         "redis-auth",
			VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: name}},
		}
	}

	tests := []struct {
		name     string
		spec     corev1.PodSpec
		expected bool
	}{
		{
			name: "no reference at all",
			spec: corev1.PodSpec{
				Volumes:    []corev1.Volume{secretVolume("argocd-redis")},
				Containers: []corev1.Container{{Name: "redis"}},
			},
			expected: false,
		},
		{
			name:     "mounted as a secret volume",
			spec:     corev1.PodSpec{Volumes: []corev1.Volume{secretVolume(secretName)}},
			expected: true,
		},
		{
			name: "mounted through a projected volume",
			spec: corev1.PodSpec{Volumes: []corev1.Volume{{
				Name: "redis-auth",
				VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
					Sources: []corev1.VolumeProjection{
						{ConfigMap: &corev1.ConfigMapProjection{}},
						{Secret: &corev1.SecretProjection{
							LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
						}},
					},
				}},
			}}},
			expected: true,
		},
		{
			name: "injected through a secretKeyRef",
			spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: "redis",
				Env: []corev1.EnvVar{{
					Name: "REDIS_PASSWORD",
					ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
						Key:                  "auth",
					}},
				}},
			}}},
			expected: true,
		},
		{
			name: "injected through envFrom",
			spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: "redis",
				EnvFrom: []corev1.EnvFromSource{{
					SecretRef: &corev1.SecretEnvSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
					},
				}},
			}}},
			expected: true,
		},
		{
			name: "referenced only by an init container",
			spec: corev1.PodSpec{
				InitContainers: []corev1.Container{{
					Name: "wait-for-redis",
					EnvFrom: []corev1.EnvFromSource{{
						SecretRef: &corev1.SecretEnvSource{
							LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
						},
					}},
				}},
				Containers: []corev1.Container{{Name: "redis"}},
			},
			expected: true,
		},
		{
			name: "volume of another kind with no secret set",
			spec: corev1.PodSpec{Volumes: []corev1.Volume{{
				Name:         "tmp",
				VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
			}}},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, secretReferencedByPodSpec(&tt.spec, secretName))
		})
	}
}

func Test_salvageRedisPassword(t *testing.T) {
	tests := []struct {
		name string
		data map[string][]byte
		want []byte
	}{
		{
			name: "nil data",
			data: nil,
			want: nil,
		},
		{
			name: "no password keys at all",
			data: map[string][]byte{"immutable": []byte("true")},
			want: nil,
		},
		{
			name: "admin.password only (pre-users.acl secret)",
			data: map[string][]byte{common.ArgoCDKeyAdminPassword: []byte("ancient")},
			want: []byte("ancient"),
		},
		{
			name: "auth only",
			data: map[string][]byte{"auth": []byte("from-auth")},
			want: []byte("from-auth"),
		},
		{
			name: "both present and equal, as every operator-written secret has them",
			data: argoutil.GetRedisSecretData([]byte("agreed")),
			want: []byte("agreed"),
		},
		{
			name: "empty admin.password falls through to auth",
			data: map[string][]byte{
				common.ArgoCDKeyAdminPassword: []byte(""),
				"auth":                        []byte("from-auth"),
			},
			want: []byte("from-auth"),
		},
		{
			name: "both empty",
			data: map[string][]byte{
				common.ArgoCDKeyAdminPassword: []byte(""),
				"auth":                        []byte(""),
			},
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := salvageRedisPassword(&corev1.Secret{Data: tt.data})
			assert.Equal(t, tt.want, got)
		})
	}
}

func Test_ReconcileArgoCD_ReconcileRedisSecret_LegacyMigration(t *testing.T) {
	const legacyPwd = "legacy-password"
	const namespace = "argocd-operator"

	newArgoCD := func() *argoproj.ArgoCD {
		return &argoproj.ArgoCD{
			ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: namespace},
		}
	}

	newReconciler := func(cr *argoproj.ArgoCD, objs ...client.Object) *ReconcileArgoCD {
		sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
		cl := makeTestReconcilerClient(sch, append([]client.Object{cr}, objs...), []client.Object{cr}, []runtime.Object{})
		return makeTestReconciler(cl, sch, testclient.NewSimpleClientset())
	}

	// A legacy secret holding every key the redis components expect.
	newLegacySecret := func(cr *argoproj.ArgoCD) *corev1.Secret {
		legacy := argoutil.NewSecretWithSuffix(cr, "redis-initial-password")
		legacy.Data = argoutil.GetRedisSecretData([]byte(legacyPwd))
		return legacy
	}

	getSecret := func(t *testing.T, r *ReconcileArgoCD, name string) (*corev1.Secret, error) {
		t.Helper()
		secret := &corev1.Secret{}
		err := r.Get(t.Context(), types.NamespacedName{Name: name, Namespace: namespace}, secret)
		return secret, err
	}

	t.Run("carries the password over from a healthy legacy secret", func(t *testing.T) {
		argocd := newArgoCD()
		legacy := newLegacySecret(argocd)
		r := newReconciler(argocd, legacy)

		require.NoError(t, r.reconcileRedisSecret(argocd))

		actual, err := getSecret(t, r, common.ArgoCDRedisSecretKey)
		require.NoError(t, err)
		assert.Equal(t, legacyPwd, string(actual.Data[common.ArgoCDKeyAdminPassword]), "password should be carried over, not regenerated")
		assert.Equal(t, legacyPwd, string(actual.Data["auth"]))
		assert.Equal(t, "default", string(actual.Data["auth_username"]))
		assert.Equal(t, "true", string(actual.Data["immutable"]), "keys derived by GetRedisSecretData must be present")
		assert.Contains(t, string(actual.Data["users.acl"]), legacyPwd, "the ACL file must match the carried-over password")

		assert.NotEmpty(t, actual.OwnerReferences, "argocd-redis should be owned by the ArgoCD CR")

		_, err = getSecret(t, r, legacy.Name)
		assert.True(t, apierrors.IsNotFound(err), "legacy secret should be deleted once nothing references it")
	})

	t.Run("salvages the password from the auth key when admin.password is absent", func(t *testing.T) {
		argocd := newArgoCD()
		legacy := argoutil.NewSecretWithSuffix(argocd, "redis-initial-password")
		legacy.Data = map[string][]byte{
			"immutable":     []byte("true"),
			"auth":          []byte(legacyPwd),
			"auth_username": []byte("default"),
		}
		r := newReconciler(argocd, legacy)

		require.NoError(t, r.reconcileRedisSecret(argocd))

		actual, err := getSecret(t, r, common.ArgoCDRedisSecretKey)
		require.NoError(t, err)
		assert.Equal(t, legacyPwd, string(actual.Data["auth"]), "auth should be used when admin.password is missing")
		assert.Equal(t, legacyPwd, string(actual.Data[common.ArgoCDKeyAdminPassword]))
		assert.Contains(t, string(actual.Data["users.acl"]), legacyPwd)
		assert.NotEmpty(t, actual.OwnerReferences, "argocd-redis should be owned by the ArgoCD CR")
	})

	t.Run("generates a fresh password when the legacy secret holds nothing salvageable", func(t *testing.T) {
		argocd := newArgoCD()
		legacy := argoutil.NewSecretWithSuffix(argocd, "redis-initial-password")
		legacy.Data = map[string][]byte{"immutable": []byte("true")} // no admin.password, no auth
		r := newReconciler(argocd, legacy)

		require.NoError(t, r.reconcileRedisSecret(argocd))

		// There is no password to carry over, but argocd-redis must still come out complete
		// and owned - not an empty secret.
		actual, err := getSecret(t, r, common.ArgoCDRedisSecretKey)
		require.NoError(t, err)
		pwd := string(actual.Data["auth"])
		assert.NotEmpty(t, pwd, "a password must be generated when none can be salvaged")
		assert.Equal(t, pwd, string(actual.Data[common.ArgoCDKeyAdminPassword]))
		assert.Equal(t, "default", string(actual.Data["auth_username"]))
		assert.Equal(t, "true", string(actual.Data["immutable"]))
		assert.Contains(t, string(actual.Data["users.acl"]), pwd)
		assert.NotEmpty(t, actual.OwnerReferences, "argocd-redis should be owned by the ArgoCD CR")
	})

	t.Run("deletes the legacy secret when argocd-redis is already healthy", func(t *testing.T) {
		argocd := newArgoCD()
		existing := argoutil.NewSecretWithName(argocd, common.ArgoCDRedisSecretKey)
		existing.Data = argoutil.GetRedisSecretData([]byte("current-password"))
		legacy := newLegacySecret(argocd)
		r := newReconciler(argocd, existing, legacy)

		require.NoError(t, r.reconcileRedisSecret(argocd))

		actual, err := getSecret(t, r, common.ArgoCDRedisSecretKey)
		require.NoError(t, err)
		assert.Equal(t, "current-password", string(actual.Data[common.ArgoCDKeyAdminPassword]), "a healthy argocd-redis must be left alone")

		_, err = getSecret(t, r, legacy.Name)
		assert.True(t, apierrors.IsNotFound(err), "legacy secret should still be cleaned up on the healthy path")
	})

	t.Run("keeps the legacy secret while a pod still mounts it", func(t *testing.T) {
		argocd := newArgoCD()
		legacy := newLegacySecret(argocd)
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "argocd-redis-0", Namespace: namespace},
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{
					Name:         argoutil.RedisAuthVolumeName,
					VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: legacy.Name}},
				}},
				Containers: []corev1.Container{{Name: "redis", Image: "redis"}},
			},
		}
		r := newReconciler(argocd, legacy, pod)

		require.NoError(t, r.reconcileRedisSecret(argocd))

		_, err := getSecret(t, r, legacy.Name)
		assert.NoError(t, err, "legacy secret must survive while a running pod still mounts it")

		// The new secret is still created, so the rollout has something to switch onto.
		actual, err := getSecret(t, r, common.ArgoCDRedisSecretKey)
		require.NoError(t, err)
		assert.Equal(t, legacyPwd, string(actual.Data[common.ArgoCDKeyAdminPassword]))
	})

	t.Run("keeps the legacy secret while a scaled-to-zero deployment references it", func(t *testing.T) {
		argocd := newArgoCD()
		legacy := newLegacySecret(argocd)
		replicas := int32(0)
		deployment := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "argocd-redis", Namespace: namespace},
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas,
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Volumes: []corev1.Volume{{
							Name:         argoutil.RedisAuthVolumeName,
							VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: legacy.Name}},
						}},
						Containers: []corev1.Container{{Name: "redis", Image: "redis"}},
					},
				},
			},
		}
		r := newReconciler(argocd, legacy, deployment)

		require.NoError(t, r.reconcileRedisSecret(argocd))

		_, err := getSecret(t, r, legacy.Name)
		assert.NoError(t, err, "a workload with no pods would still fail on scale-up, so the secret must survive")
	})
}

func Test_ReconcileArgoCD_ReconcileRedisTLSSecret(t *testing.T) {
	argocd := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd",
			Namespace: "argocd-operator",
			UID:       "abcd",
		},
	}
	crt := []byte("foo")
	key := []byte("bar")
	t.Run("Reconcile TLS secret", func(t *testing.T) {
		service := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "argocd-redis",
				Namespace: "argocd-operator",
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: "argoproj.io/v1alpha1",
						Kind:       "ArgoCD",
						Name:       "argocd",
						UID:        argocd.GetUID(),
					},
				},
				UID: "service-123",
			},
		}
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "argocd-operator-redis-tls",
				Namespace: "argocd-operator",
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: "v1",
						Kind:       "Service",
						Name:       "argocd-redis",
						UID:        service.GetUID(),
					},
				},
			},
			Type: corev1.SecretTypeTLS,
			Data: map[string][]byte{
				corev1.TLSCertKey:       crt,
				corev1.TLSPrivateKeyKey: key,
			},
		}
		var sumOver []byte
		sumOver = append(sumOver, crt...)
		sumOver = append(sumOver, key...)
		shasum := fmt.Sprintf("%x", sha256.Sum256(sumOver))
		serverDepl := newDeploymentWithSuffix("server", "server", argocd)
		repoDepl := newDeploymentWithSuffix("repo-server", "repo-server", argocd)
		redisDepl := newDeploymentWithSuffix("redis", "redis", argocd)
		ctrlSts := newStatefulSetWithSuffix("application-controller", "application-controller", argocd)

		resObjs := []client.Object{
			argocd,
			secret,
			service,
			serverDepl,
			repoDepl,
			ctrlSts,
			redisDepl,
		}
		subresObjs := []client.Object{
			argocd,
			serverDepl,
			repoDepl,
			ctrlSts,
			redisDepl,
		}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme, configv1.Install, routev1.Install)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		argocdStatus := &argoproj.ArgoCDStatus{}
		err := r.reconcileRedisTLSSecret(argocd, true, argocdStatus)
		if err != nil {
			t.Errorf("Error should be nil, but is %v", err)
		}
		if shasum != argocdStatus.RedisTLSChecksum {
			t.Errorf("Error in SHA256 sum of secret, want=%s got=%s", shasum, argocdStatus.RedisTLSChecksum)
		}

		certChangedLabel := "redis.tls.cert.changed"

		// Workloads should have been requested to re-rollout on a change
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-server", Namespace: "argocd-operator"}, serverDepl)
		assert.NoError(t, err)
		deplRollout, ok := serverDepl.Spec.Template.Labels[certChangedLabel]
		if !ok {
			t.Errorf("Expected rollout of argocd-server, but it didn't happen: %v", serverDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-repo-server", Namespace: "argocd-operator"}, repoDepl)
		assert.NoError(t, err)
		repoRollout, ok := repoDepl.Spec.Template.Labels[certChangedLabel]
		if !ok {
			t.Errorf("Expected rollout of argocd-repo-server, but it didn't happen: %v", repoDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-redis", Namespace: "argocd-operator"}, redisDepl)
		assert.NoError(t, err)
		redisRollout, ok := redisDepl.Spec.Template.Labels[certChangedLabel]
		if !ok {
			t.Errorf("Expected rollout of argocd-redis, but it didn't happen: %v", redisDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: applicationControllerResourceName(argocd), Namespace: "argocd-operator"}, ctrlSts)
		assert.NoError(t, err)
		ctrlRollout, ok := ctrlSts.Spec.Template.Labels[certChangedLabel]
		if !ok {
			t.Errorf("Expected rollout of argocd-application-server, but it didn't happen: %v", ctrlSts.Spec.Template.Labels)
		}

		argocd.Status = *argocdStatus
		err = r.Status().Update(context.TODO(), argocd)
		assert.NoError(t, err)
		argocdStatus = &argoproj.ArgoCDStatus{}

		// Second run - no change
		err = r.reconcileRedisTLSSecret(argocd, true, argocdStatus)
		if err != nil {
			t.Errorf("Error should be nil, but is %v", err)
		}
		if argocdStatus.RedisTLSChecksum != "" { // The checksum should be "" because it has not changed.
			t.Errorf("Error in SHA256 sum of secret, want='%s' got='%s'", "", argocdStatus.RedisTLSChecksum)
		}

		// This time, label should not have changed
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-server", Namespace: "argocd-operator"}, serverDepl)
		assert.NoError(t, err)
		deplRolloutNew, ok := serverDepl.Spec.Template.Labels[certChangedLabel]
		if !ok || deplRollout != deplRolloutNew {
			t.Errorf("Did not expect rollout of argocd-server, but it did happen: %v", serverDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-repo-server", Namespace: "argocd-operator"}, repoDepl)
		assert.NoError(t, err)
		repoRolloutNew, ok := repoDepl.Spec.Template.Labels[certChangedLabel]
		if !ok || repoRollout != repoRolloutNew {
			t.Errorf("Did not expect rollout of argocd-repo-server, but it did happen: %v", repoDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-redis", Namespace: "argocd-operator"}, redisDepl)
		assert.NoError(t, err)
		redisRolloutNew, ok := redisDepl.Spec.Template.Labels[certChangedLabel]
		if !ok || redisRollout != redisRolloutNew {
			t.Errorf("Did not expect rollout of argocd-redis, but it did happen: %v", redisDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: applicationControllerResourceName(argocd), Namespace: "argocd-operator"}, ctrlSts)
		assert.NoError(t, err)
		ctrlRolloutNew, ok := ctrlSts.Spec.Template.Labels[certChangedLabel]
		if !ok || ctrlRollout != ctrlRolloutNew {
			t.Errorf("Did not expect rollout of argocd-application-server, but it did happen: %v", ctrlSts.Spec.Template.Labels)
		}

		// Update certificate in the secret must trigger new rollout
		_ = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-repo-server-tls", Namespace: "argocd-operator"}, secret)
		secret.Data["tls.crt"] = []byte("bar")
		err = r.Update(context.TODO(), secret)
		assert.NoError(t, err)

		sumOver = []byte{}
		sumOver = append(sumOver, []byte("bar")...)
		sumOver = append(sumOver, key...)
		shasum = fmt.Sprintf("%x", sha256.Sum256(sumOver))

		argocd.Status = *argocdStatus
		err = r.Status().Update(context.TODO(), argocd)
		assert.NoError(t, err)
		argocdStatus = &argoproj.ArgoCDStatus{}

		// Second run - no change
		err = r.reconcileRedisTLSSecret(argocd, true, argocdStatus)
		if err != nil {
			t.Errorf("Error should be nil, but is %v", err)
		}
		if shasum != argocdStatus.RedisTLSChecksum {
			t.Errorf("Error in SHA256 sum of secret, want=%s got=%s", shasum, argocdStatus.RedisTLSChecksum)
		}

		// This time, label should have changed
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-server", Namespace: "argocd-operator"}, serverDepl)
		assert.NoError(t, err)
		deplRolloutNew, ok = serverDepl.Spec.Template.Labels[certChangedLabel]
		if !ok || deplRollout == deplRolloutNew {
			t.Errorf("Expected rollout of argocd-server, but it didn't happen: %v", serverDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-repo-server", Namespace: "argocd-operator"}, repoDepl)
		assert.NoError(t, err)
		repoRolloutNew, ok = repoDepl.Spec.Template.Labels[certChangedLabel]
		if !ok || repoRollout == repoRolloutNew {
			t.Errorf("Expected rollout of argocd-repo-server, but it didn't happen: %v", repoDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: "argocd-redis", Namespace: "argocd-operator"}, redisDepl)
		assert.NoError(t, err)
		redisRolloutNew, ok = repoDepl.Spec.Template.Labels[certChangedLabel]
		if !ok || redisRollout == redisRolloutNew {
			t.Errorf("Expected rollout of argocd-redis, but it didn't happen: %v", redisDepl.Spec.Template.Labels)
		}
		err = r.Get(context.TODO(), types.NamespacedName{Name: applicationControllerResourceName(argocd), Namespace: "argocd-operator"}, ctrlSts)
		assert.NoError(t, err)
		ctrlRolloutNew, ok = ctrlSts.Spec.Template.Labels[certChangedLabel]
		if !ok || ctrlRollout == ctrlRolloutNew {
			t.Errorf("Expected rollout of argocd-application-controller, but it didn't happen: %v", ctrlSts.Spec.Template.Labels)
		}
	})
}

func Test_ReconcileArgoCD_ClusterPermissionsSecret(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	a := makeTestArgoCDInNamespace("argocd-cluster-permissions-test")

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	assert.NoError(t, createNamespace(r, a.Namespace, ""))

	testSecret := argoutil.NewSecretWithSuffix(a, "default-cluster-config")
	// assert.ErrorContains(t, r.Client.Get(context.TODO(), types.NamespacedName{Name: testSecret.Name, Namespace: testSecret.Namespace}, testSecret), "not found")
	// TODO: https://github.com/stretchr/testify/pull/1022 introduced ErrorContains, but is not yet available in a tagged release. Revert to ErrorContains once this becomes available
	assert.Error(t, r.Get(context.TODO(), types.NamespacedName{Name: testSecret.Name, Namespace: testSecret.Namespace}, testSecret))
	assert.Contains(t, r.Client.Get(context.TODO(), types.NamespacedName{Name: testSecret.Name, Namespace: testSecret.Namespace}, testSecret).Error(), "not found")

	assert.NoError(t, r.reconcileClusterPermissionsSecret(a))
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: testSecret.Name, Namespace: testSecret.Namespace}, testSecret))
	assert.Equal(t, string(testSecret.Data["namespaces"]), a.Namespace)

	want := "argocd-cluster-permissions-test,someRandomNamespace"
	testSecret.Data["namespaces"] = []byte("someRandomNamespace")
	err := r.Update(context.TODO(), testSecret)
	assert.NoError(t, err)

	// reconcile to check namespace with the label gets added
	assert.NoError(t, r.reconcileClusterPermissionsSecret(a))
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: testSecret.Name, Namespace: testSecret.Namespace}, testSecret))
	assert.Equal(t, string(testSecret.Data["namespaces"]), want)

	assert.NoError(t, createNamespace(r, "xyz", a.Namespace))
	want = "argocd-cluster-permissions-test,someRandomNamespace,xyz"
	// reconcile to check namespace with the label gets added
	assert.NoError(t, r.reconcileClusterPermissionsSecret(a))
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: testSecret.Name, Namespace: testSecret.Namespace}, testSecret))
	assert.Equal(t, string(testSecret.Data["namespaces"]), want)

	t.Setenv("ARGOCD_CLUSTER_CONFIG_NAMESPACES", a.Namespace)

	assert.NoError(t, r.reconcileClusterPermissionsSecret(a))
	// assert.ErrorContains(t, r.Client.Get(context.TODO(), types.NamespacedName{Name: testSecret.Name, Namespace: testSecret.Namespace}, testSecret), "not found")
	// TODO: https://github.com/stretchr/testify/pull/1022 introduced ErrorContains, but is not yet available in a tagged release. Revert to ErrorContains once this becomes available
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: testSecret.Name, Namespace: testSecret.Namespace}, testSecret))
	assert.Nil(t, r.Get(context.TODO(), types.NamespacedName{Name: testSecret.Name, Namespace: testSecret.Namespace}, testSecret))
	assert.True(t, argoutil.IsTrackedByOperator(testSecret.Labels))
}

func TestGenerateSortedManagedNamespaceListForArgoCDCR(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	a := makeTestArgoCD(func(cr *argoproj.ArgoCD) {
		cr.Spec.NamespaceManagement = []argoproj.ManagedNamespaces{
			{
				Name:           "aaaa-second-when-sorted-nm",
				AllowManagedBy: true,
			},
			{
				Name:           "bbbb-third-when-sorted-nm",
				AllowManagedBy: true,
			},
		}
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	assert.NoError(t, createNamespace(r, a.Namespace, ""))

	t.Run("should return default and managedBy namespaces", func(t *testing.T) {
		ns := corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "my-managed-namespace",
				Labels: map[string]string{common.ArgoCDManagedByLabel: a.Namespace},
			},
		}
		err := cl.Create(context.Background(), &ns)
		assert.NoError(t, err)

		res, err := generateSortedManagedNamespaceListForArgoCDCR(a, r.Client)
		assert.NoError(t, err)
		assert.Equal(t, res, []string{a.Namespace, ns.Name})
	})

	t.Run("should return sorted managedBy namespaces", func(t *testing.T) {
		err := cl.Delete(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "my-managed-namespace"}})
		assert.NoError(t, err)

		ns := corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "aaaa-first-when-sorted",
				Labels: map[string]string{common.ArgoCDManagedByLabel: a.Namespace},
			},
		}
		err = cl.Create(context.Background(), &ns)
		assert.NoError(t, err)

		res, err := generateSortedManagedNamespaceListForArgoCDCR(a, r.Client)
		assert.NoError(t, err)
		assert.Equal(t, res, []string{ns.Name, a.Namespace})
	})

	t.Run("should ignore NamespaceManagement when feature is disabled", func(t *testing.T) {
		nsMgmt1 := argoproj.NamespaceManagement{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "namespace-mgmt-1",
				Namespace: "aaaa-second-when-sorted-nm",
			},
			Spec: argoproj.NamespaceManagementSpec{
				ManagedBy: a.Namespace,
			},
		}
		nsMgmt2 := argoproj.NamespaceManagement{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "namespace-mgmt-2",
				Namespace: "bbbb-third-when-sorted-nm",
			},
			Spec: argoproj.NamespaceManagementSpec{
				ManagedBy: a.Namespace,
			},
		}
		err := cl.Create(context.Background(), &nsMgmt1)
		assert.NoError(t, err)
		err = cl.Create(context.Background(), &nsMgmt2)
		assert.NoError(t, err)

		res, err := generateSortedManagedNamespaceListForArgoCDCR(a, r.Client)
		assert.NoError(t, err)
		assert.NotContains(t, res, nsMgmt1.Namespace)
		assert.NotContains(t, res, nsMgmt2.Namespace)
	})

	t.Run("should ignore NamespaceManagement CRs with different managedBy", func(t *testing.T) {
		nsMgmtOther := argoproj.NamespaceManagement{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "namespace-mgmt-other",
				Namespace: "zzzz-should-not-be-included",
			},
			Spec: argoproj.NamespaceManagementSpec{
				ManagedBy: "some-other-namespace",
			},
		}
		err := cl.Create(context.Background(), &nsMgmtOther)
		assert.NoError(t, err)

		os.Setenv(common.EnableManagedNamespace, "true")
		defer os.Unsetenv(common.EnableManagedNamespace)

		res, err := generateSortedManagedNamespaceListForArgoCDCR(a, r.Client)
		assert.NoError(t, err)
		assert.NotContains(t, res, nsMgmtOther.Namespace)
	})

	t.Run("should return all sorted namespaces including NamespaceManagement when feature enabled", func(t *testing.T) {
		os.Setenv(common.EnableManagedNamespace, "true")
		defer os.Unsetenv(common.EnableManagedNamespace)

		res, err := generateSortedManagedNamespaceListForArgoCDCR(a, r.Client)
		assert.NoError(t, err)
		assert.Equal(t, res, []string{
			"aaaa-first-when-sorted",     // from label
			"aaaa-second-when-sorted-nm", // from nsMgmt1
			a.Namespace,                  // default
			"bbbb-third-when-sorted-nm",  // from nsMgmt2
		})
	})
}

func TestCombineClusterSecretNamespacesWithManagedNamespaces(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	a := makeTestArgoCD()

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme, promoter.AddToScheme, apiregistrationv1.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	assert.NoError(t, createNamespace(r, a.Namespace, ""))

	// 1) Namespaces already listed in the cluster secret should be preserved
	res := combineClusterSecretNamespacesWithManagedNamespaces(corev1.Secret{
		Data: map[string][]byte{
			"namespaces": ([]byte)("a,b"),
		},
	}, []string{})
	assert.Equal(t, "a,b", res)

	// 2) Duplicates between managed namespaces and existing namespaces should be removed
	res = combineClusterSecretNamespacesWithManagedNamespaces(corev1.Secret{
		Data: map[string][]byte{
			"namespaces": ([]byte)("a,b"),
		},
	}, []string{"b", "c"})
	assert.Equal(t, "a,b,c", res)

	// 3) Namespace list should be fully sorted by name
	res = combineClusterSecretNamespacesWithManagedNamespaces(corev1.Secret{
		Data: map[string][]byte{
			"namespaces": ([]byte)("b,a"),
		},
	}, []string{"a", "d", "c", "b"})
	assert.Equal(t, "a,b,c,d", res)

	// 4) Remove duplicates in Secret
	res = combineClusterSecretNamespacesWithManagedNamespaces(corev1.Secret{
		Data: map[string][]byte{
			"namespaces": ([]byte)("b,a,b,a"),
		},
	}, []string{"c", "d"})
	assert.Equal(t, "a,b,c,d", res)

	// 5) Remove duplicates in string list
	res = combineClusterSecretNamespacesWithManagedNamespaces(corev1.Secret{
		Data: map[string][]byte{
			"namespaces": ([]byte)("a,b"),
		},
	}, []string{"c", "d", "e", "c", "d"})
	assert.Equal(t, "a,b,c,d,e", res)
}

// Test_applyWebhookSecretFromRef covers applyWebhookSecretFromRef for all single-ref webhook provider
func Test_applyWebhookSecretFromRef(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	assert.NoError(t, clientgoscheme.AddToScheme(scheme))
	assert.NoError(t, argoproj.AddToScheme(scheme))

	refSrcToken := func() *argoproj.WebhookSecretKeySelector {
		return &argoproj.WebhookSecretKeySelector{Name: "src", Key: "token"}
	}

	providers := []struct {
		name          string
		destKey       string
		logName       string
		withSecretRef func(ws *argoproj.ArgoCDWebhookSecretsSpec)
		getRef        func(cr *argoproj.ArgoCD) *argoproj.WebhookSecretKeySelector
		clearRefName  func(cr *argoproj.ArgoCD)
	}{
		{
			name: "GitHub", destKey: common.ArgoCDKeyGitHubWebhookSecret, logName: "GitHub",
			withSecretRef: func(ws *argoproj.ArgoCDWebhookSecretsSpec) {
				ws.GitHub = &argoproj.ArgoCDWebhookSecretsGitHub{WebhookSecretRef: refSrcToken()}
			},
			getRef: func(cr *argoproj.ArgoCD) *argoproj.WebhookSecretKeySelector {
				if cr.Spec.WebhookSecrets == nil || cr.Spec.WebhookSecrets.GitHub == nil {
					return nil
				}
				return cr.Spec.WebhookSecrets.GitHub.WebhookSecretRef
			},
			clearRefName: func(cr *argoproj.ArgoCD) {
				cr.Spec.WebhookSecrets.GitHub.WebhookSecretRef.Name = ""
			},
		},
		{
			name: "GitLab", destKey: common.ArgoCDKeyGitLabWebhookSecret, logName: "GitLab",
			withSecretRef: func(ws *argoproj.ArgoCDWebhookSecretsSpec) {
				ws.GitLab = &argoproj.ArgoCDWebhookSecretsGitLab{WebhookSecretRef: refSrcToken()}
			},
			getRef: func(cr *argoproj.ArgoCD) *argoproj.WebhookSecretKeySelector {
				if cr.Spec.WebhookSecrets == nil || cr.Spec.WebhookSecrets.GitLab == nil {
					return nil
				}
				return cr.Spec.WebhookSecrets.GitLab.WebhookSecretRef
			},
			clearRefName: func(cr *argoproj.ArgoCD) {
				cr.Spec.WebhookSecrets.GitLab.WebhookSecretRef.Name = ""
			},
		},
		{
			name: "BitbucketCloud", destKey: common.ArgoCDKeyBitbucketCloudWebhookSecret, logName: "Bitbucket Cloud",
			withSecretRef: func(ws *argoproj.ArgoCDWebhookSecretsSpec) {
				ws.Bitbucket = &argoproj.ArgoCDWebhookSecretsBitbucket{WebhookUUIDSecretRef: refSrcToken()}
			},
			getRef: func(cr *argoproj.ArgoCD) *argoproj.WebhookSecretKeySelector {
				if cr.Spec.WebhookSecrets == nil || cr.Spec.WebhookSecrets.Bitbucket == nil {
					return nil
				}
				return cr.Spec.WebhookSecrets.Bitbucket.WebhookUUIDSecretRef
			},
			clearRefName: func(cr *argoproj.ArgoCD) {
				cr.Spec.WebhookSecrets.Bitbucket.WebhookUUIDSecretRef.Name = ""
			},
		},
		{
			name: "BitbucketServer", destKey: common.ArgoCDKeyBitbucketServerWebhookSecret, logName: "Bitbucket Server",
			withSecretRef: func(ws *argoproj.ArgoCDWebhookSecretsSpec) {
				ws.BitbucketServer = &argoproj.ArgoCDWebhookSecretsBitbucketServer{WebhookSecretRef: refSrcToken()}
			},
			getRef: func(cr *argoproj.ArgoCD) *argoproj.WebhookSecretKeySelector {
				if cr.Spec.WebhookSecrets == nil || cr.Spec.WebhookSecrets.BitbucketServer == nil {
					return nil
				}
				return cr.Spec.WebhookSecrets.BitbucketServer.WebhookSecretRef
			},
			clearRefName: func(cr *argoproj.ArgoCD) {
				cr.Spec.WebhookSecrets.BitbucketServer.WebhookSecretRef.Name = ""
			},
		},
		{
			name: "Gogs", destKey: common.ArgoCDKeyGogsWebhookSecret, logName: "Gogs",
			withSecretRef: func(ws *argoproj.ArgoCDWebhookSecretsSpec) {
				ws.Gogs = &argoproj.ArgoCDWebhookSecretsGogs{WebhookSecretRef: refSrcToken()}
			},
			getRef: func(cr *argoproj.ArgoCD) *argoproj.WebhookSecretKeySelector {
				if cr.Spec.WebhookSecrets == nil || cr.Spec.WebhookSecrets.Gogs == nil {
					return nil
				}
				return cr.Spec.WebhookSecrets.Gogs.WebhookSecretRef
			},
			clearRefName: func(cr *argoproj.ArgoCD) {
				cr.Spec.WebhookSecrets.Gogs.WebhookSecretRef.Name = ""
			},
		},
	}

	newCRWithWebhookRef := func(withSecretRef func(ws *argoproj.ArgoCDWebhookSecretsSpec)) *argoproj.ArgoCD {
		cr := &argoproj.ArgoCD{
			ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "ns-a"},
			Spec: argoproj.ArgoCDSpec{
				WebhookSecrets: &argoproj.ArgoCDWebhookSecretsSpec{},
			},
		}
		withSecretRef(cr.Spec.WebhookSecrets)
		return cr
	}

	t.Run("success copies value", func(t *testing.T) {
		for _, p := range providers {
			t.Run(p.name, func(t *testing.T) {
				cr := newCRWithWebhookRef(p.withSecretRef)
				src := &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: "src", Namespace: "ns-a"},
					Data:       map[string][]byte{"token": []byte("supersecret")},
				}
				cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(src).Build()
				argocd := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "argocd-secret", Namespace: "ns-a"}, Data: map[string][]byte{}}
				changed, err := applyWebhookSecretFromRef(ctx, cl, cr, argocd, p.getRef(cr), p.destKey, p.logName)
				require.NoError(t, err)
				assert.True(t, changed)
				assert.Equal(t, []byte("supersecret"), argocd.Data[p.destKey])
			})
		}
	})

	t.Run("unchanged when value already matches", func(t *testing.T) {
		for _, p := range providers {
			t.Run(p.name, func(t *testing.T) {
				cr := newCRWithWebhookRef(p.withSecretRef)
				src := &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: "src", Namespace: "ns-a"},
					Data:       map[string][]byte{"token": []byte("same")},
				}
				cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(src).Build()
				argocd := &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: "argocd-secret", Namespace: "ns-a"},
					Data: map[string][]byte{
						p.destKey: []byte("same"),
					},
				}
				changed, err := applyWebhookSecretFromRef(ctx, cl, cr, argocd, p.getRef(cr), p.destKey, p.logName)
				require.NoError(t, err)
				assert.False(t, changed)
			})
		}
	})

	t.Run("source secret missing", func(t *testing.T) {
		for _, p := range providers {
			t.Run(p.name, func(t *testing.T) {
				cr := newCRWithWebhookRef(p.withSecretRef)
				cl := fake.NewClientBuilder().WithScheme(scheme).Build()
				argocd := &corev1.Secret{Data: map[string][]byte{
					p.destKey: []byte("stale"),
				}}
				changed, err := applyWebhookSecretFromRef(ctx, cl, cr, argocd, p.getRef(cr), p.destKey, p.logName)
				require.NoError(t, err)
				assert.True(t, changed)
				assert.Empty(t, argocd.Data[p.destKey])
			})
		}
	})

	t.Run("key missing in source secret", func(t *testing.T) {
		for _, p := range providers {
			t.Run(p.name, func(t *testing.T) {
				cr := newCRWithWebhookRef(p.withSecretRef)
				src := &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: "src", Namespace: "ns-a"},
					Data:       map[string][]byte{"other": []byte("x")},
				}
				cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(src).Build()
				argocd := &corev1.Secret{Data: map[string][]byte{
					p.destKey: []byte("stale"),
				}}
				changed, err := applyWebhookSecretFromRef(ctx, cl, cr, argocd, p.getRef(cr), p.destKey, p.logName)
				require.NoError(t, err)
				assert.True(t, changed)
				assert.Empty(t, argocd.Data[p.destKey])
			})
		}
	})

	t.Run("get returns non-NotFound error", func(t *testing.T) {
		for _, p := range providers {
			t.Run(p.name, func(t *testing.T) {
				cr := newCRWithWebhookRef(p.withSecretRef)
				want := errors.New("simulated API failure")
				cl := &getAlwaysErrClient{Client: fake.NewClientBuilder().WithScheme(scheme).Build(), getErr: want}
				argocd := &corev1.Secret{Data: map[string][]byte{}}
				changed, err := applyWebhookSecretFromRef(ctx, cl, cr, argocd, p.getRef(cr), p.destKey, p.logName)
				assert.ErrorIs(t, err, want)
				assert.False(t, changed)
			})
		}
	})

	t.Run("get returns non-NotFound error preserves stale webhook secret", func(t *testing.T) {
		for _, p := range providers {
			t.Run(p.name, func(t *testing.T) {
				cr := newCRWithWebhookRef(p.withSecretRef)
				want := errors.New("simulated API failure")
				cl := &getAlwaysErrClient{Client: fake.NewClientBuilder().WithScheme(scheme).Build(), getErr: want}
				stale := []byte("stale")
				argocd := &corev1.Secret{Data: map[string][]byte{
					p.destKey: stale,
				}}
				changed, err := applyWebhookSecretFromRef(ctx, cl, cr, argocd, p.getRef(cr), p.destKey, p.logName)
				assert.ErrorIs(t, err, want)
				assert.False(t, changed)
				assert.Equal(t, stale, argocd.Data[p.destKey])
			})
		}
	})

	t.Run("no webhook spec", func(t *testing.T) {
		for _, p := range providers {
			t.Run(p.name, func(t *testing.T) {
				cr := &argoproj.ArgoCD{ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "ns-a"}}
				cl := fake.NewClientBuilder().WithScheme(scheme).Build()
				argocd := &corev1.Secret{Data: map[string][]byte{
					p.destKey: []byte("stale"),
				}}
				changed, err := applyWebhookSecretFromRef(ctx, cl, cr, argocd, nil, p.destKey, p.logName)
				require.NoError(t, err)
				assert.True(t, changed)
				assert.Empty(t, argocd.Data[p.destKey])
			})
		}
	})

	t.Run("empty secret ref name removes stale value", func(t *testing.T) {
		for _, p := range providers {
			t.Run(p.name, func(t *testing.T) {
				cr := newCRWithWebhookRef(p.withSecretRef)
				p.clearRefName(cr)
				cl := fake.NewClientBuilder().WithScheme(scheme).Build()
				argocd := &corev1.Secret{Data: map[string][]byte{
					p.destKey: []byte("stale"),
				}}
				changed, err := applyWebhookSecretFromRef(ctx, cl, cr, argocd, p.getRef(cr), p.destKey, p.logName)
				require.NoError(t, err)
				assert.True(t, changed)
				assert.Empty(t, argocd.Data[p.destKey])
			})
		}
	})
}

func Test_applyAzureDevOpsWebhookSecretRefs(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	assert.NoError(t, clientgoscheme.AddToScheme(scheme))
	assert.NoError(t, argoproj.AddToScheme(scheme))
	cleanupBase := &argoproj.ArgoCD{ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "ns-a"}}

	t.Run("copies username and password from referenced Secret", func(t *testing.T) {
		ws := &argoproj.ArgoCDWebhookSecretsSpec{
			AzureDevOps: &argoproj.ArgoCDWebhookSecretsAzureDevOps{
				UsernameSecretRef: &argoproj.WebhookSecretKeySelector{Name: "ado", Key: "username"},
				PasswordSecretRef: &argoproj.WebhookSecretKeySelector{Name: "ado", Key: "password"},
			},
		}
		cr := &argoproj.ArgoCD{
			ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "ns-a"},
			Spec:       argoproj.ArgoCDSpec{WebhookSecrets: ws},
		}
		ado := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "ado", Namespace: "ns-a"},
			Data: map[string][]byte{
				"username": []byte("ado-user"),
				"password": []byte("ado-pass"),
			},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ado).Build()
		argocd := &corev1.Secret{Data: map[string][]byte{}}
		changed, err := applyAzureDevOpsWebhookSecretRefs(ctx, cl, cr, argocd, ws)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, []byte("ado-user"), argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookUsername])
		assert.Equal(t, []byte("ado-pass"), argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookPassword])
	})

	t.Run("nil webhook spec removes both managed keys", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		argocd := &corev1.Secret{Data: map[string][]byte{
			common.ArgoCDKeyAzureDevOpsWebhookUsername: []byte("u"),
			common.ArgoCDKeyAzureDevOpsWebhookPassword: []byte("p"),
		}}
		changed, err := applyAzureDevOpsWebhookSecretRefs(ctx, cl, cleanupBase, argocd, nil)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Empty(t, argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookUsername])
		assert.Empty(t, argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookPassword])
	})

	t.Run("invalid username ref clears both managed keys", func(t *testing.T) {
		ws := &argoproj.ArgoCDWebhookSecretsSpec{
			AzureDevOps: &argoproj.ArgoCDWebhookSecretsAzureDevOps{
				UsernameSecretRef: &argoproj.WebhookSecretKeySelector{Name: "", Key: "username"},
				PasswordSecretRef: &argoproj.WebhookSecretKeySelector{Name: "ado", Key: "password"},
			},
		}
		cr := &argoproj.ArgoCD{ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "ns-a"}, Spec: argoproj.ArgoCDSpec{WebhookSecrets: ws}}
		ado := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ado", Namespace: "ns-a"}, Data: map[string][]byte{"password": []byte("p-only")}}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ado).Build()
		argocd := &corev1.Secret{Data: map[string][]byte{
			common.ArgoCDKeyAzureDevOpsWebhookUsername: []byte("stale-user"),
		}}
		changed, err := applyAzureDevOpsWebhookSecretRefs(ctx, cl, cr, argocd, ws)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Empty(t, argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookUsername])
		assert.Empty(t, argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookPassword])
	})

	t.Run("unresolvable password ref clears both managed keys", func(t *testing.T) {
		ws := &argoproj.ArgoCDWebhookSecretsSpec{
			AzureDevOps: &argoproj.ArgoCDWebhookSecretsAzureDevOps{
				UsernameSecretRef: &argoproj.WebhookSecretKeySelector{Name: "ado", Key: "username"},
				PasswordSecretRef: &argoproj.WebhookSecretKeySelector{Name: "missing", Key: "password"},
			},
		}
		cr := &argoproj.ArgoCD{ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "ns-a"}, Spec: argoproj.ArgoCDSpec{WebhookSecrets: ws}}
		ado := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ado", Namespace: "ns-a"}, Data: map[string][]byte{"username": []byte("u-ok")}}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ado).Build()
		argocd := &corev1.Secret{Data: map[string][]byte{
			common.ArgoCDKeyAzureDevOpsWebhookUsername: []byte("old-u"),
			common.ArgoCDKeyAzureDevOpsWebhookPassword: []byte("old-p"),
		}}
		changed, err := applyAzureDevOpsWebhookSecretRefs(ctx, cl, cr, argocd, ws)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Empty(t, argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookUsername])
		assert.Empty(t, argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookPassword])
	})

	t.Run("get error on username ref preserves both stale values", func(t *testing.T) {
		want := errors.New("simulated API failure")
		ws := &argoproj.ArgoCDWebhookSecretsSpec{
			AzureDevOps: &argoproj.ArgoCDWebhookSecretsAzureDevOps{
				UsernameSecretRef: &argoproj.WebhookSecretKeySelector{Name: "missing", Key: "u"},
				PasswordSecretRef: &argoproj.WebhookSecretKeySelector{Name: "missing", Key: "p"},
			},
		}
		cr := &argoproj.ArgoCD{ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "ns-a"}, Spec: argoproj.ArgoCDSpec{WebhookSecrets: ws}}
		cl := &getAlwaysErrClient{Client: fake.NewClientBuilder().WithScheme(scheme).Build(), getErr: want}
		u, p := []byte("u-stale"), []byte("p-stale")
		argocd := &corev1.Secret{Data: map[string][]byte{
			common.ArgoCDKeyAzureDevOpsWebhookUsername: u,
			common.ArgoCDKeyAzureDevOpsWebhookPassword: p,
		}}
		changed, err := applyAzureDevOpsWebhookSecretRefs(ctx, cl, cr, argocd, ws)
		assert.ErrorIs(t, err, want)
		assert.False(t, changed)
		assert.Equal(t, u, argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookUsername])
		assert.Equal(t, p, argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookPassword])
	})
}

// Test_applyDeclarativeWebhookSecrets_multiProvider covers applyDeclarativeWebhookSecrets with GitHub+GitLab
// (orchestrates the single-ref loop, distinct from applyWebhookSecretFromRef in isolation).
func Test_applyDeclarativeWebhookSecrets_multiProvider(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	assert.NoError(t, clientgoscheme.AddToScheme(scheme))
	assert.NoError(t, argoproj.AddToScheme(scheme))
	cr := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "ns-a"},
		Spec: argoproj.ArgoCDSpec{
			WebhookSecrets: &argoproj.ArgoCDWebhookSecretsSpec{
				GitHub: &argoproj.ArgoCDWebhookSecretsGitHub{
					WebhookSecretRef: &argoproj.WebhookSecretKeySelector{Name: "gh", Key: "t"},
				},
				GitLab: &argoproj.ArgoCDWebhookSecretsGitLab{
					WebhookSecretRef: &argoproj.WebhookSecretKeySelector{Name: "gl", Key: "s"},
				},
			},
		},
	}
	gh := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "gh", Namespace: "ns-a"}, Data: map[string][]byte{"t": []byte("g")}}
	gl := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "gl", Namespace: "ns-a"}, Data: map[string][]byte{"s": []byte("l")}}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(gh, gl).Build()
	argocd := &corev1.Secret{Data: map[string][]byte{}}
	var changes []string
	require.NoError(t, applyDeclarativeWebhookSecrets(ctx, cl, cr, argocd, &changes))
	assert.Contains(t, changes, "GitHub webhook secret")
	assert.Contains(t, changes, "GitLab webhook secret")
	assert.Equal(t, []byte("g"), argocd.Data[common.ArgoCDKeyGitHubWebhookSecret])
	assert.Equal(t, []byte("l"), argocd.Data[common.ArgoCDKeyGitLabWebhookSecret])
}

// Test_applyDeclarativeWebhookSecrets_nilWebhookSecretsSpecPreservesManualKeys ensures we do not strip webhook.* data
// when declarative webhook management is not configured (spec.webhookSecrets unset).
func Test_applyDeclarativeWebhookSecrets_nilWebhookSecretsSpecPreservesManualKeys(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	assert.NoError(t, clientgoscheme.AddToScheme(scheme))
	assert.NoError(t, argoproj.AddToScheme(scheme))
	cr := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "ns-a"},
		Spec:       argoproj.ArgoCDSpec{},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	gh, gl := []byte("manual-github"), []byte("manual-gitlab")
	adoU, adoP := []byte("ado-u"), []byte("ado-p")
	argocd := &corev1.Secret{Data: map[string][]byte{
		common.ArgoCDKeyGitHubWebhookSecret:          gh,
		common.ArgoCDKeyGitLabWebhookSecret:          gl,
		common.ArgoCDKeyAzureDevOpsWebhookUsername:   adoU,
		common.ArgoCDKeyAzureDevOpsWebhookPassword:   adoP,
		common.ArgoCDKeyBitbucketCloudWebhookSecret:  []byte("bb"),
		common.ArgoCDKeyBitbucketServerWebhookSecret: []byte("bbs"),
		common.ArgoCDKeyGogsWebhookSecret:            []byte("gogs"),
	}}
	var changes []string
	require.NoError(t, applyDeclarativeWebhookSecrets(ctx, cl, cr, argocd, &changes))
	assert.Empty(t, changes)
	assert.Equal(t, gh, argocd.Data[common.ArgoCDKeyGitHubWebhookSecret])
	assert.Equal(t, gl, argocd.Data[common.ArgoCDKeyGitLabWebhookSecret])
	assert.Equal(t, adoU, argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookUsername])
	assert.Equal(t, adoP, argocd.Data[common.ArgoCDKeyAzureDevOpsWebhookPassword])
	assert.Equal(t, []byte("bb"), argocd.Data[common.ArgoCDKeyBitbucketCloudWebhookSecret])
	assert.Equal(t, []byte("bbs"), argocd.Data[common.ArgoCDKeyBitbucketServerWebhookSecret])
	assert.Equal(t, []byte("gogs"), argocd.Data[common.ArgoCDKeyGogsWebhookSecret])
}

// Test_applyDeclarativeWebhookSecrets_partialProviderClearsUnconfiguredKey verifies that when spec.webhookSecrets is set
// for GitHub only, a pre-existing webhook.gitlab.secret entry is removed (declarative semantics for omitted providers).
// suggested by @coderabbitai here https://github.com/argoproj-labs/argocd-operator/pull/2178/#:~:text=Consider%20adding%20a,to%20declarative%20management
func Test_applyDeclarativeWebhookSecrets_partialProviderClearsUnconfiguredKey(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	assert.NoError(t, clientgoscheme.AddToScheme(scheme))
	assert.NoError(t, argoproj.AddToScheme(scheme))
	cr := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "ns-a"},
		Spec: argoproj.ArgoCDSpec{
			WebhookSecrets: &argoproj.ArgoCDWebhookSecretsSpec{
				GitHub: &argoproj.ArgoCDWebhookSecretsGitHub{
					WebhookSecretRef: &argoproj.WebhookSecretKeySelector{Name: "gh", Key: "t"},
				},
				// GitLab deliberately omitted — operator must clear its managed key when declarative management is on.
			},
		},
	}
	gh := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "gh", Namespace: "ns-a"},
		Data:       map[string][]byte{"t": []byte("gh-val")},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(gh).Build()
	argocd := &corev1.Secret{Data: map[string][]byte{
		common.ArgoCDKeyGitHubWebhookSecret: []byte("old-gh"),
		common.ArgoCDKeyGitLabWebhookSecret: []byte("pre-existing-gitlab"),
	}}
	var changes []string
	require.NoError(t, applyDeclarativeWebhookSecrets(ctx, cl, cr, argocd, &changes))
	assert.Equal(t, []byte("gh-val"), argocd.Data[common.ArgoCDKeyGitHubWebhookSecret])
	assert.Empty(t, argocd.Data[common.ArgoCDKeyGitLabWebhookSecret])
	assert.Contains(t, changes, "GitHub webhook secret")
	assert.Contains(t, changes, "GitLab webhook secret")
}

// getAlwaysErrClient wraps a client.Client and always returns getErr from Get (for testing Secret read failures).
type getAlwaysErrClient struct {
	client.Client
	getErr error
}

func (c *getAlwaysErrClient) Get(ctx context.Context, key types.NamespacedName, obj client.Object, opts ...client.GetOption) error {
	return c.getErr
}
