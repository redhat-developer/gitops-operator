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

package sequential

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	argov1beta1api "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/argocd-operator/controllers/argoutil"
	"github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture"
	argocdFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/argocd"
	configmapFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/configmap"
	deplFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/deployment"
	k8sFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/k8s"
	nodeFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/node"
	osFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/os"
	statefulsetFixture "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/statefulset"
	fixtureUtils "github.com/redhat-developer/gitops-operator/test/openshift/e2e/ginkgo/fixture/utils"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var _ = Describe("GitOps Operator Sequential E2E Tests", func() {

	Context("1-067_validate_redis_secure_comm_no_autotls_ha", func() {

		var (
			k8sClient client.Client
			ctx       context.Context
		)

		BeforeEach(func() {
			fixture.EnsureSequentialCleanSlate()
			// - Was previously in parallel, moved to sequential due to it requiring a large resource (memory/cpu) commitment for pods

			k8sClient, _ = fixtureUtils.GetE2ETestKubeClient()
			ctx = context.Background()
		})

		It("ensures that redis HA can be enabled with tls with generated certificate", Label("HA"), func() {
			By("verifying we are running on a cluster with at least 3 nodes. This is required for Redis HA")
			nodeFixture.ExpectHasAtLeastXNodes(3)

			// Note: Redis HA requires a cluster which contains multiple nodes

			By("creating simple namespace-scoped Argo CD instance")
			ns := fixture.CreatePerTestNs()

			argoCD := &argov1beta1api.ArgoCD{
				ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: ns.Name},
				Spec: argov1beta1api.ArgoCDSpec{
					HA: argov1beta1api.ArgoCDHASpec{
						Enabled: true,
					},
				},
			}
			Expect(k8sClient.Create(ctx, argoCD)).To(Succeed())

			expectComponentsAreRunning := func() {

				// In BeAvailable() we wait 10 seconds for ArgoCD CR to be reconciled, this SHOULD be enough time.

				By("waiting for ArgoCD CR to be reconciled and the instance to be ready")
				Eventually(argoCD, "10m", "10s").Should(argocdFixture.BeAvailable())

				deploymentsShouldExist := []string{"argocd-redis-ha-haproxy", "argocd-server", "argocd-repo-server"}
				for _, deplName := range deploymentsShouldExist {
					replicas := 1
					if deplName == "argocd-redis-ha-haproxy" {
						replicas = 3
					}

					depl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: deplName, Namespace: ns.Name}}
					Eventually(depl, "2m", "5s").Should(k8sFixture.ExistByName(), "Deployment "+deplName+" did not exist within timeout")
					Eventually(depl, "6m", "10s").Should(deplFixture.HaveReadyReplicas(replicas), "Deployment "+deplName+" did not have ready replicas within timeout")
				}

				statefulsetsShouldExist := []string{"argocd-redis-ha-server", "argocd-application-controller"}
				for _, ss := range statefulsetsShouldExist {

					replicas := 1
					if ss == "argocd-redis-ha-server" {
						replicas = 3
					}

					statefulSet := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: ss, Namespace: ns.Name}}
					Eventually(statefulSet, "2m", "5s").Should(k8sFixture.ExistByName(), "StatefulSet "+ss+" did not exist within timeout")
					Eventually(statefulSet, "3m", "5s").Should(statefulsetFixture.HaveReplicas(replicas), "StatefulSet "+ss+" did not have correct replicas within timeout")
					//ready replicas can still be the old pods while a rollout is in flight
					Eventually(statefulSet, "6m", "10s").Should(statefulsetFixture.HaveCompletedRollout(replicas), "ss "+ss+" never finished rolling out")
				}

			}

			expectComponentsAreRunning()

			By("generating a test certificate to use with redis, using openssl")

			redis_crt_File, err := os.CreateTemp("", "redis.crt")
			Expect(err).ToNot(HaveOccurred())

			redis_key_File, err := os.CreateTemp("", "redis.key")
			Expect(err).ToNot(HaveOccurred())

			openssl_test_File, err := os.CreateTemp("", "openssl_test.cnf")
			Expect(err).ToNot(HaveOccurred())

			opensslTestCNFContents := "\n[SAN]\nsubjectAltName=DNS:argocd-redis." + ns.Name + ".svc.cluster.local\n[req]\ndistinguished_name=req"

			err = os.WriteFile(openssl_test_File.Name(), ([]byte)(opensslTestCNFContents), 0666)
			Expect(err).ToNot(HaveOccurred())

			_, err = osFixture.ExecCommandWithOutputParam(false, true, "openssl", "req", "-new", "-x509", "-sha256",
				"-subj", "/C=XX/ST=XX/O=Testing/CN=redis",
				"-reqexts", "SAN",
				"-extensions", "SAN",
				"-config", openssl_test_File.Name(),
				"-keyout", redis_key_File.Name(),
				"-out", redis_crt_File.Name(),
				"-newkey", "rsa:4096",
				"-nodes",
				"-days", "10",
			)
			Expect(err).ToNot(HaveOccurred())

			By("creating argocd-operator-redis-tls secret from that cert")

			_, err = osFixture.ExecCommand("kubectl", "create", "secret", "tls", "argocd-operator-redis-tls", "--key="+redis_key_File.Name(), "--cert="+redis_crt_File.Name(), "-n", ns.Name)
			Expect(err).ToNot(HaveOccurred())

			expectComponentsAreRunning()

			By("adding argo cd label to argocd-operator-redis-tls secret")
			redisHAStatefulSet := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "argocd-redis-ha-server", Namespace: ns.Name}}
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(redisHAStatefulSet), redisHAStatefulSet)).To(Succeed())
			ssUIDBeforeTLS := redisHAStatefulSet.UID

			oldServer0 := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "argocd-redis-ha-server-0", Namespace: ns.Name}}
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(oldServer0), oldServer0)).To(Succeed())
			server0UIDBeforeTLS := oldServer0.UID

			haproxyDepl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "argocd-redis-ha-haproxy", Namespace: ns.Name}}
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(haproxyDepl), haproxyDepl)).To(Succeed())
			haproxyGenerationBeforeTLS := haproxyDepl.Generation

			_, err = osFixture.ExecCommand("kubectl", "annotate", "secret", "argocd-operator-redis-tls", "argocds.argoproj.io/name=argocd", "-n", ns.Name)
			Expect(err).ToNot(HaveOccurred())

			//operator recreates the ha configmap with tls, then deletes the ss (a rollout would mix tls and non-tls pods)
			By("wait until redis ha configmap has tls")
			redisHAConfigMap := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "argocd-redis-ha-configmap", Namespace: ns.Name}}
			Eventually(redisHAConfigMap, "2m", "5s").Should(configmapFixture.HaveStringDataKeyValueContainsSubstring("redis.conf", "tls-port 6379"))

			By("wait until redis ha statefulset is recreated")
			Eventually(func() bool {
				if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(redisHAStatefulSet), redisHAStatefulSet); err != nil {
					return false
				}
				return redisHAStatefulSet.UID != ssUIDBeforeTLS
			}, "2m", "5s").Should(BeTrue(), "redis ha ss was never recreated after tls")

			// The HAProxy pods only get the TLS configuration in a new rollout. Until it completes, the old
			// non-TLS pods keep the ready count up, so checking ready replicas alone passes even when the new
			// pods cannot start (e.g. a haproxy.cfg keyword the HAProxy image does not support).
			By("wait until the redis ha haproxy deployment has rolled out with tls")
			Eventually(func() int64 {
				if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(haproxyDepl), haproxyDepl); err != nil {
					return 0
				}
				return haproxyDepl.Generation
			}, "2m", "5s").Should(BeNumerically(">", haproxyGenerationBeforeTLS), "redis ha haproxy deployment was never updated for tls")
			Eventually(haproxyDepl, "5m", "10s").Should(deplFixture.HaveCompletedRollout(3), "redis ha haproxy pods with the tls configuration never became ready")

			expectComponentsAreRunning()

			By("wait until server-0 is the new pod")
			Eventually(func() bool {
				if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(redisHAStatefulSet), redisHAStatefulSet); err != nil {
					return false
				}
				pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "argocd-redis-ha-server-0", Namespace: ns.Name}}
				if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pod), pod); err != nil {
					return false
				}
				if pod.UID == server0UIDBeforeTLS || pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodRunning {
					return false
				}
				if redisHAStatefulSet.Status.UpdateRevision != "" && pod.Labels["controller-revision-hash"] != redisHAStatefulSet.Status.UpdateRevision {
					return false
				}
				for _, cs := range pod.Status.ContainerStatuses {
					if cs.Name == "redis" && cs.Ready {
						return true
					}
				}
				return false
			}, "2m", "5s").Should(BeTrue(), "server-0 still isn't the post-tls pod")

			By("extracting the contents of /data/conf/redis.conf and checking it contains expected values")
			expectedRedisConfig := []string{
				"port 0",
				"tls-port 6379",
				"tls-cert-file /app/config/redis/tls/tls.crt",
				"tls-ca-cert-file /app/config/redis/tls/tls.crt",
				"tls-key-file /app/config/redis/tls/tls.key",
				"tls-replication yes",
				"tls-auth-clients no",
			}
			if fixture.RunningOnOpenShift() {
				expectedRedisConfig = append(expectedRedisConfig,
					"tls-protocols TLSv1.2",
					"tls-ciphers TLS_AES_128_GCM_SHA256:TLS_AES_256_GCM_SHA384:TLS_CHACHA20_POLY1305_SHA256:TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256:TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256:TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384:TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384:TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256:TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256",
					"tls-ciphersuites TLS_AES_128_GCM_SHA256:TLS_AES_256_GCM_SHA384:TLS_CHACHA20_POLY1305_SHA256:TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256:TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256:TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384:TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384:TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256:TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256",
					"tls-groups X25519MLKEM768:X25519:secp256r1:secp384r1",
				)
			}

			// redisConfHasExpectedValues extracts the contents of /data/conf/redis.conf and
			// returns an error if any of the expected values are missing.
			redisConfHasExpectedValues := func() error {
				redisConf, err := osFixture.ExecCommandWithOutputParam(false, true, "kubectl", "exec", "-i", "pod/argocd-redis-ha-server-0", "-n", ns.Name, "-c", "redis", "--", "cat", "/data/conf/redis.conf")
				if err != nil {
					return err
				}

				fmt.Println("redis conf has length:", len(redisConf))

				for _, line := range expectedRedisConfig {
					if !strings.Contains(redisConf, line) {
						return fmt.Errorf("redis.conf does not contain expected value: %s", line)
					}
				}
				return nil
			}

			Eventually(redisConfHasExpectedValues, "2m", "5s").Should(Succeed())
			Consistently(redisConfHasExpectedValues, "30s", "5s").Should(Succeed())

			By("extracting the contents of /data/conf/sentinel.conf and checking it contains expected values")
			expectedSentinelConfig := []string{
				"port 0",
				"tls-port 26379",
				// Dynamic changes to the config file can result in doublequotes added unpredictably
				`tls-cert-file "?/app/config/redis/tls/tls.crt"?`,
				`tls-ca-cert-file "?/app/config/redis/tls/tls.crt"?`,
				`tls-key-file "?/app/config/redis/tls/tls.key"?`,
				"tls-replication yes",
				"tls-auth-clients no",
			}
			if fixture.RunningOnOpenShift() {
				// Sentinel rewrites /data/conf/sentinel.conf and may quote values
				// (e.g. tls-protocols "TLSv1.2"), same as the cert-file lines above.
				// Patterns are matched with regexp.MatchString; escape '.' in TLSv1.2.
				expectedSentinelConfig = append(expectedSentinelConfig,
					`tls-protocols "?TLSv1\.2"?`,
					`tls-ciphers "?TLS_AES_128_GCM_SHA256:TLS_AES_256_GCM_SHA384:TLS_CHACHA20_POLY1305_SHA256:TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256:TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256:TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384:TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384:TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256:TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256"?`,
					`tls-ciphersuites "?TLS_AES_128_GCM_SHA256:TLS_AES_256_GCM_SHA384:TLS_CHACHA20_POLY1305_SHA256:TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256:TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256:TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384:TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384:TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256:TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256"?`,
					`tls-groups "?X25519MLKEM768:X25519:secp256r1:secp384r1"?`,
				)
			}

			// sentinelConfHasExpectedValues extracts the contents of /data/conf/sentinel.conf
			// and returns an error if any of the expected values are missing.
			sentinelConfHasExpectedValues := func() error {
				sentinelConf, err := osFixture.ExecCommandWithOutputParam(
					false, true,
					"kubectl", "exec", "-i", "pod/argocd-redis-ha-server-0", "-n", ns.Name, "-c", "redis",
					"--", "cat", "/data/conf/sentinel.conf",
				)
				if err != nil {
					return err
				}

				fmt.Println("sentinel conf has length:", len(sentinelConf))

				for _, line := range expectedSentinelConfig {
					matched, err := regexp.MatchString(line, sentinelConf)
					if err != nil {
						return err
					}
					if !matched {
						return fmt.Errorf("sentinel.conf does not contain expected value: %s", line)
					}
				}
				return nil
			}

			Eventually(sentinelConfHasExpectedValues, "2m", "5s").Should(Succeed())
			Consistently(sentinelConfHasExpectedValues, "30s", "5s").Should(Succeed())

			fqdnSuffix := ".svc.cluster.local.:"

			repoServerDepl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "argocd-repo-server", Namespace: ns.Name}}
			Eventually(repoServerDepl, "2m", "5s").Should(k8sFixture.ExistByName(), "Repo server deployment did not exist within timeout")

			By("expecting repo-server to have desired container process command/arguments")
			Expect(repoServerDepl).To(deplFixture.HaveContainerCommandSubstring("uid_entrypoint.sh argocd-repo-server --redis argocd-redis-ha-haproxy."+ns.Name+fqdnSuffix+"6379 --redis-use-tls --redis-ca-certificate /app/config/reposerver/tls/redis/tls.crt --loglevel info --logformat text", 0),
				"TLS .spec.template.spec.containers.command for argocd-repo-server deployment is wrong")

			argocdServerDepl := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "argocd-server", Namespace: ns.Name}}
			Eventually(argocdServerDepl, "2m", "5s").Should(k8sFixture.ExistByName(), "ArgoCD server deployment did not exist within timeout")

			By("expecting argocd-server to have desired container process command/arguments")
			Expect(argocdServerDepl).To(deplFixture.HaveContainerCommandSubstring("argocd-server --staticassets /shared/app --dex-server https://argocd-dex-server."+ns.Name+fqdnSuffix+"5556 --repo-server argocd-repo-server."+ns.Name+fqdnSuffix+"8081 --redis argocd-redis-ha-haproxy."+ns.Name+fqdnSuffix+"6379 --redis-use-tls --redis-ca-certificate /app/config/server/tls/redis/tls.crt --loglevel info --logformat text", 0),
				"TLS .spec.template.spec.containers.command for argocd-server deployment is wrong")

			By("expecting application-controller to have desired container process command/arguments")
			applicationControllerSS := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "argocd-application-controller", Namespace: ns.Name}}
			Eventually(applicationControllerSS, "2m", "5s").Should(k8sFixture.ExistByName(), "Application controller StatefulSet did not exist within timeout")

			Expect(applicationControllerSS).To(statefulsetFixture.HaveContainerCommandSubstring("argocd-application-controller --operation-processors 10 --redis argocd-redis-ha-haproxy."+ns.Name+fqdnSuffix+"6379 --redis-use-tls --redis-ca-certificate /app/config/controller/tls/redis/tls.crt --repo-server argocd-repo-server."+ns.Name+fqdnSuffix+"8081 --status-processors 20 --kubectl-parallelism-limit 10 --loglevel info --logformat text", 0),
				"TLS .spec.template.spec.containers.command for argocd-application-controller statefulsets is wrong")
		})

		It("verify redis HA credential distribution", Label("HA"), func() {
			By("verifying we are running on a cluster with at least 3 nodes. This is required for Redis HA")
			nodeFixture.ExpectHasAtLeastXNodes(3)

			By("creating simple Argo CD instance")
			ns := fixture.CreatePerTestNs()

			argoCD := &argov1beta1api.ArgoCD{
				ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: ns.Name},
				Spec: argov1beta1api.ArgoCDSpec{
					HA: argov1beta1api.ArgoCDHASpec{
						Enabled: true,
					},
				},
			}
			Expect(k8sClient.Create(ctx, argoCD)).To(Succeed())

			By("waiting for ArgoCD CR to be reconciled and the instance to be ready")
			Eventually(argoCD, "10m", "10s").Should(argocdFixture.BeAvailable())

			By("verify redis creds are correctly passed to pods")
			const expectedMsg = "Loading Redis credentials from mounted directory: /app/config/redis-auth/"
			expectedComponents := []string{
				"statefulset/" + argoCD.Name + "-" + "application-controller",
				"deployment/" + argoCD.Name + "-" + "repo-server",
				"deployment/" + argoCD.Name + "-" + "server",
			}
			for _, component := range expectedComponents {
				logOutput, err := osFixture.ExecCommandWithOutputParam(false, true,
					"kubectl", "logs", component, "-n", ns.Name,
				)
				Expect(err).ToNot(HaveOccurred(), "Output: "+logOutput)
				Expect(logOutput).To(ContainSubstring(expectedMsg))
				// This is how redis disconnect manifests
				Expect(logOutput).ToNot(ContainSubstring("manifest cache error"))
				Expect(logOutput).ToNot(ContainSubstring("WRONGPASS"))

				mountedFiles, err := osFixture.ExecCommandWithOutputParam(false, true,
					"kubectl", "exec", component, "-n", ns.Name, "--", "ls", "-1", argoutil.RedisAuthMountPath,
				)
				Expect(err).ToNot(HaveOccurred(), "Output: "+logOutput)
				Expect(mountedFiles).ToNot(ContainSubstring("users.acl"))
			}

			By("verifying redis password is correct")
			redisInitialSecret := &corev1.Secret{}
			redisPwdSecretKey := client.ObjectKey{
				Name:      argoutil.GetSecretNameWithSuffix(argoCD, "redis-initial-password"),
				Namespace: ns.Name,
			}
			Expect(k8sClient.Get(ctx, redisPwdSecretKey, redisInitialSecret)).Should(Succeed())
			expectedRedisPwd := string(redisInitialSecret.Data["auth"])
			Expect(expectedRedisPwd).ShouldNot(Equal(""))

			redisPingOut, err := osFixture.ExecCommandWithOutputParam(false, false,
				"kubectl", "exec", "-n", ns.Name, "-c", "redis", "pod/argocd-redis-ha-server-0", "--",
				"redis-cli", "-a", expectedRedisPwd, "--no-auth-warning", "ping",
			)

			Expect(err).ToNot(HaveOccurred(), "Output: "+redisPingOut)
			Expect(redisPingOut).NotTo(ContainSubstring("NOAUTH Authentication required"))
			Expect(redisPingOut).To(ContainSubstring("PONG"))

			By("verifying redis rejects unauthenticated requests")
			redisPingOut, err = osFixture.ExecCommandWithOutputParam(false, false,
				"kubectl", "exec", "-n", ns.Name, "-c", "redis", "pod/argocd-redis-ha-server-0", "--",
				"redis-cli", "ping", // no auth provided
			)

			Expect(err).ToNot(HaveOccurred(), "Output: "+redisPingOut)
			Expect(redisPingOut).To(ContainSubstring("NOAUTH Authentication required"))
			Expect(redisPingOut).NotTo(ContainSubstring("PONG"))
		})
	})
})
