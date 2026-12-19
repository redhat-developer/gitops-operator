package controllers

import (
	"context"
	"fmt"
	"strings"
	"testing"

	configv1 "github.com/openshift/api/config/v1"
	consolev1 "github.com/openshift/api/console/v1"
	pipelinesv1alpha1 "github.com/redhat-developer/gitops-operator/api/v1alpha1"
	argocommon "github.com/redhat-developer/gitops-operator/argocd-operator/common"
	argocdutil "github.com/redhat-developer/gitops-operator/argocd-operator/controllers/argoutil"
	"github.com/redhat-developer/gitops-operator/argocd-operator/pkg/tlsprofile"
	"github.com/redhat-developer/gitops-operator/common"
	"gotest.tools/assert"
	"gotest.tools/assert/cmp"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/scheme"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestPlugin(t *testing.T) {
	testConsolePlugin := consolePlugin(serviceNamespace)

	testDisplayName := displayName
	assert.Equal(t, testConsolePlugin.Spec.DisplayName, testDisplayName)

	testPluginService := &consolev1.ConsolePluginService{
		Name:      gitopsPluginName,
		Namespace: serviceNamespace,
		Port:      servicePort,
		BasePath:  "/",
	}
	assert.DeepEqual(t, testConsolePlugin.Spec.I18n.LoadType, consolev1.Preload)
	assert.DeepEqual(t, testConsolePlugin.Spec.Backend.Type, consolev1.Service)
	assert.DeepEqual(t, testConsolePlugin.Spec.Backend.Service, testPluginService)
}

func TestPlugin_reconcileDeployment_changedLabels(t *testing.T) {
	tests := []struct {
		name   string
		labels map[string]string
	}{
		{
			name: "default labels",
			labels: map[string]string{
				kubeAppLabelApp:              gitopsPluginName,
				kubeAppLabelComponent:        gitopsPluginName,
				kubeAppLabelInstance:         gitopsPluginName,
				kubeAppLabelPartOf:           gitopsPluginName,
				kubeAppLabelRuntimeNamespace: serviceNamespace,
			},
		},
		{
			name: "changed labels",
			labels: map[string]string{
				kubeAppLabelApp:              "wrong name",
				kubeAppLabelComponent:        "wrong name",
				kubeAppLabelInstance:         "wrong name",
				kubeAppLabelPartOf:           "wrong name",
				kubeAppLabelRuntimeNamespace: "wrong namespace",
			},
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}
	var replicas int32 = 1

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      gitopsPluginName,
					Namespace: serviceNamespace,
					Labels:    test.labels,
				},
				Spec: appsv1.DeploymentSpec{
					Replicas: &replicas,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							kubeAppLabelName: gitopsPluginName,
						},
					},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{
								kubeAppLabelApp: gitopsPluginName,
							},
						},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{
								{
									Name:            gitopsPluginName,
									Image:           "fake-image-repo-rul",
									ImagePullPolicy: corev1.PullAlways,
									Ports: []corev1.ContainerPort{
										{
											Name:          "http",
											Protocol:      corev1.ProtocolTCP,
											ContainerPort: servicePort,
										},
									},
									VolumeMounts: []corev1.VolumeMount{
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/certs/tls.crt",
											SubPath:   "tls.crt",
										},
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/private/tls.key",
											SubPath:   "tls.key",
										},
										{
											Name:      httpdConfigMapName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-cfg/httpd.conf",
											SubPath:   "httpd.conf",
										},
									},
									Resources: corev1.ResourceRequirements{
										Requests: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("128Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("250m"),
										},
										Limits: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("256Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("500m"),
										},
									},
								},
							},
							Volumes: []corev1.Volume{
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										Secret: &corev1.SecretVolumeSource{
											SecretName:  pluginServingCertName,
											DefaultMode: new(int32(420)),
										},
									},
								},
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										ConfigMap: &corev1.ConfigMapVolumeSource{
											LocalObjectReference: corev1.LocalObjectReference{
												Name: httpdConfigMapName,
											},
											DefaultMode: new(int32(420)),
										},
									},
								},
							},
							RestartPolicy: corev1.RestartPolicyAlways,
							DNSPolicy:     corev1.DNSClusterFirst,
						},
					},
				},
			}

			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), d)
				assert.NilError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			deployment := &appsv1.Deployment{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
			assertNoError(t, err)

			assert.Equal(t, deployment.Labels[kubeAppLabelApp], "gitops-plugin")
			assert.Equal(t, deployment.Labels[kubeAppLabelComponent], "gitops-plugin")
			assert.Equal(t, deployment.Labels[kubeAppLabelInstance], "gitops-plugin")
			assert.Equal(t, deployment.Labels[kubeAppLabelPartOf], "gitops-plugin")
			assert.Equal(t, deployment.Labels[kubeAppLabelRuntimeNamespace], "openshift-gitops")
		})
	}
}

func TestPlugin_reconcileDeployment_changedReplicas(t *testing.T) {
	var replicas int32 = 1
	var wrongReplicas int32 = 2
	tests := []struct {
		name     string
		replicas int32
	}{
		{
			name:     "default replicas",
			replicas: replicas,
		},
		{
			name:     "changed replicas",
			replicas: wrongReplicas,
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      gitopsPluginName,
					Namespace: serviceNamespace,
					Labels: map[string]string{
						kubeAppLabelApp:              gitopsPluginName,
						kubeAppLabelComponent:        gitopsPluginName,
						kubeAppLabelInstance:         gitopsPluginName,
						kubeAppLabelPartOf:           gitopsPluginName,
						kubeAppLabelRuntimeNamespace: serviceNamespace,
					},
				},
				Spec: appsv1.DeploymentSpec{
					Replicas: &test.replicas,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							kubeAppLabelName: gitopsPluginName,
						},
					},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{
								kubeAppLabelApp: gitopsPluginName,
							},
						},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{
								{
									Name:            gitopsPluginName,
									Image:           "fake-image-repo-rul",
									ImagePullPolicy: corev1.PullAlways,
									Ports: []corev1.ContainerPort{
										{
											Name:          "http",
											Protocol:      corev1.ProtocolTCP,
											ContainerPort: servicePort,
										},
									},
									VolumeMounts: []corev1.VolumeMount{
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/certs/tls.crt",
											SubPath:   "tls.crt",
										},
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/private/tls.key",
											SubPath:   "tls.key",
										},
										{
											Name:      httpdConfigMapName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-cfg/httpd.conf",
											SubPath:   "httpd.conf",
										},
									},
									Resources: corev1.ResourceRequirements{
										Requests: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("128Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("250m"),
										},
										Limits: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("256Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("500m"),
										},
									},
								},
							},
							Volumes: []corev1.Volume{
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										Secret: &corev1.SecretVolumeSource{
											SecretName:  pluginServingCertName,
											DefaultMode: new(int32(420)),
										},
									},
								},
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										ConfigMap: &corev1.ConfigMapVolumeSource{
											LocalObjectReference: corev1.LocalObjectReference{
												Name: httpdConfigMapName,
											},
											DefaultMode: new(int32(420)),
										},
									},
								},
							},
							RestartPolicy: corev1.RestartPolicyAlways,
							DNSPolicy:     corev1.DNSClusterFirst,
						},
					},
				},
			}
			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), d)
				assertNoError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			deployment := &appsv1.Deployment{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
			assertNoError(t, err)
			assert.Equal(t, *deployment.Spec.Replicas, replicas)
		})
	}
}

func TestPlugin_reconcileDeployment_changedSelector(t *testing.T) {
	var replicas int32 = 1
	tests := []struct {
		name                string
		selectorMatchLabels map[string]string
	}{
		{
			name: "default selector",
			selectorMatchLabels: map[string]string{
				kubeAppLabelName: gitopsPluginName,
			},
		},
		{
			name: "changed selector",
			selectorMatchLabels: map[string]string{
				kubeAppLabelName: "wrong name",
			},
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      gitopsPluginName,
					Namespace: serviceNamespace,
					Labels: map[string]string{
						kubeAppLabelApp:              gitopsPluginName,
						kubeAppLabelComponent:        gitopsPluginName,
						kubeAppLabelInstance:         gitopsPluginName,
						kubeAppLabelPartOf:           gitopsPluginName,
						kubeAppLabelRuntimeNamespace: serviceNamespace,
					},
				},
				Spec: appsv1.DeploymentSpec{
					Replicas: &replicas,
					Selector: &metav1.LabelSelector{
						MatchLabels: test.selectorMatchLabels,
					},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{
								kubeAppLabelApp: gitopsPluginName,
							},
						},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{
								{
									Name:            gitopsPluginName,
									Image:           "fake-image-repo-rul",
									ImagePullPolicy: corev1.PullAlways,
									Ports: []corev1.ContainerPort{
										{
											Name:          "http",
											Protocol:      corev1.ProtocolTCP,
											ContainerPort: servicePort,
										},
									},
									VolumeMounts: []corev1.VolumeMount{
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/certs/tls.crt",
											SubPath:   "tls.crt",
										},
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/private/tls.key",
											SubPath:   "tls.key",
										},
										{
											Name:      httpdConfigMapName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-cfg/httpd.conf",
											SubPath:   "httpd.conf",
										},
									},
									Resources: corev1.ResourceRequirements{
										Requests: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("128Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("250m"),
										},
										Limits: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("256Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("500m"),
										},
									},
								},
							},
							Volumes: []corev1.Volume{
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										Secret: &corev1.SecretVolumeSource{
											SecretName:  pluginServingCertName,
											DefaultMode: new(int32(420)),
										},
									},
								},
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										ConfigMap: &corev1.ConfigMapVolumeSource{
											LocalObjectReference: corev1.LocalObjectReference{
												Name: httpdConfigMapName,
											},
											DefaultMode: new(int32(420)),
										},
									},
								},
							},
							RestartPolicy: corev1.RestartPolicyAlways,
							DNSPolicy:     corev1.DNSClusterFirst,
						},
					},
				},
			}

			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), d)
				assertNoError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			deployment := &appsv1.Deployment{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
			assertNoError(t, err)
			assert.Equal(t, deployment.Spec.Selector.MatchLabels[kubeAppLabelName], "gitops-plugin")
		})
	}
}

func TestPlugin_reconcileDeployment_changedTemplateLabels(t *testing.T) {
	tests := []struct {
		name           string
		templateLabels map[string]string
	}{
		{
			name: "default template labels",
			templateLabels: map[string]string{
				kubeAppLabelApp: gitopsPluginName,
			},
		},
		{
			name: "changed template labels",
			templateLabels: map[string]string{
				kubeAppLabelApp: "wrong name",
			},
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	instance := &pipelinesv1alpha1.GitopsService{}
	var replicas int32 = 1

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      gitopsPluginName,
					Namespace: serviceNamespace,
					Labels: map[string]string{
						kubeAppLabelApp:              gitopsPluginName,
						kubeAppLabelComponent:        gitopsPluginName,
						kubeAppLabelInstance:         gitopsPluginName,
						kubeAppLabelPartOf:           gitopsPluginName,
						kubeAppLabelRuntimeNamespace: serviceNamespace,
					},
				},
				Spec: appsv1.DeploymentSpec{
					Replicas: &replicas,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							kubeAppLabelName: gitopsPluginName,
						},
					},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Labels: test.templateLabels,
						},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{
								{
									Name:            gitopsPluginName,
									Image:           "fake-image-repo-rul",
									ImagePullPolicy: corev1.PullAlways,
									Ports: []corev1.ContainerPort{
										{
											Name:          "http",
											Protocol:      corev1.ProtocolTCP,
											ContainerPort: servicePort,
										},
									},
									VolumeMounts: []corev1.VolumeMount{
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/certs/tls.crt",
											SubPath:   "tls.crt",
										},
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/private/tls.key",
											SubPath:   "tls.key",
										},
										{
											Name:      httpdConfigMapName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-cfg/httpd.conf",
											SubPath:   "httpd.conf",
										},
									},
									Resources: corev1.ResourceRequirements{
										Requests: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("128Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("250m"),
										},
										Limits: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("256Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("500m"),
										},
									},
								},
							},
							Volumes: []corev1.Volume{
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										Secret: &corev1.SecretVolumeSource{
											SecretName:  pluginServingCertName,
											DefaultMode: new(int32(420)),
										},
									},
								},
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										ConfigMap: &corev1.ConfigMapVolumeSource{
											LocalObjectReference: corev1.LocalObjectReference{
												Name: httpdConfigMapName,
											},
											DefaultMode: new(int32(420)),
										},
									},
								},
							},
							RestartPolicy: corev1.RestartPolicyAlways,
							DNSPolicy:     corev1.DNSClusterFirst,
						},
					},
				},
			}

			fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService(), d).Build()
			reconciler := newReconcileGitOpsService(fakeClient, s)

			_, err := reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
			assertNoError(t, err)

			deployment := &appsv1.Deployment{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
			assertNoError(t, err)

			assert.Equal(t, deployment.Spec.Template.Labels[kubeAppLabelApp], "gitops-plugin")
		})
	}
}

func TestPlugin_reconcileDeployment_changedContainers(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	assertPluginDeploymentSpec := func(t *testing.T, deployment *appsv1.Deployment) {
		t.Helper()

		consoleImage := common.DefaultConsoleImage + ":" + common.DefaultConsoleVersion
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Name, "gitops-plugin")
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Image, consoleImage)
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].ImagePullPolicy, corev1.PullIfNotPresent)
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Ports[0].Name, "http")
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Ports[0].Protocol, corev1.ProtocolTCP)
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Ports[0].ContainerPort, int32(9001))
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].VolumeMounts[0].Name, "console-serving-cert")
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].VolumeMounts[0].ReadOnly, true)
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].VolumeMounts[0].MountPath, "/etc/httpd-ssl/certs/tls.crt")
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].VolumeMounts[1].MountPath, "/etc/httpd-ssl/private/tls.key")
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].VolumeMounts[2].Name, "httpd-cfg")
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].VolumeMounts[1].ReadOnly, true)
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].VolumeMounts[2].MountPath, "/etc/httpd-cfg/httpd.conf")
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].VolumeMounts[2].SubPath, "httpd.conf")
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Requests["memory"], resourcev1.MustParse("128Mi"))
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Requests["cpu"], resourcev1.MustParse("250m"))
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Limits["memory"], resourcev1.MustParse("256Mi"))
		assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Limits["cpu"], resourcev1.MustParse("500m"))
		assert.DeepEqual(t, deployment.Spec.Template.Spec.Containers[0].SecurityContext, securityContextForPlugin())
	}

	_, err := reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	// There should be a new console plugin deployment created
	deployment := &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)

	assertPluginDeploymentSpec(t, deployment)

	// Update the deployment with new containers
	deployment.Spec.Template.Spec.Containers = []corev1.Container{
		{
			Name:  "wrong name",
			Image: "wrong image",
			SecurityContext: &corev1.SecurityContext{
				Privileged: new(true),
			},
		},
	}

	err = fakeClient.Update(context.TODO(), deployment)
	assertNoError(t, err)

	// Verify if the containers are reconciled back to the default values
	_, err = reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	deployment = &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)

	assertPluginDeploymentSpec(t, deployment)
}

func TestPlugin_reconcileDeployment_changedRestartPolicy(t *testing.T) {
	var replicas int32 = 1
	tests := []struct {
		name          string
		restartPolicy corev1.RestartPolicy
	}{
		{
			name:          "default restartPolicy",
			restartPolicy: corev1.RestartPolicyAlways,
		},
		{
			name:          "changed restartPolicy",
			restartPolicy: corev1.RestartPolicyOnFailure,
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      gitopsPluginName,
					Namespace: serviceNamespace,
					Labels: map[string]string{
						kubeAppLabelApp:              gitopsPluginName,
						kubeAppLabelComponent:        gitopsPluginName,
						kubeAppLabelInstance:         gitopsPluginName,
						kubeAppLabelPartOf:           gitopsPluginName,
						kubeAppLabelRuntimeNamespace: serviceNamespace,
					},
				},
				Spec: appsv1.DeploymentSpec{
					Replicas: &replicas,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							kubeAppLabelName: gitopsPluginName,
						},
					},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{
								kubeAppLabelApp: gitopsPluginName,
							},
						},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{
								{
									Name:            gitopsPluginName,
									Image:           "fake-image-repo-rul",
									ImagePullPolicy: corev1.PullAlways,
									Ports: []corev1.ContainerPort{
										{
											Name:          "http",
											Protocol:      corev1.ProtocolTCP,
											ContainerPort: servicePort,
										},
									},
									VolumeMounts: []corev1.VolumeMount{
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/certs/tls.crt",
											SubPath:   "tls.crt",
										},
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/private/tls.key",
											SubPath:   "tls.key",
										},
										{
											Name:      httpdConfigMapName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-cfg/httpd.conf",
											SubPath:   "httpd.conf",
										},
									},
									Resources: corev1.ResourceRequirements{
										Requests: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("128Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("250m"),
										},
										Limits: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("256Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("500m"),
										},
									},
								},
							},
							Volumes: []corev1.Volume{
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										Secret: &corev1.SecretVolumeSource{
											SecretName:  pluginServingCertName,
											DefaultMode: new(int32(420)),
										},
									},
								},
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										ConfigMap: &corev1.ConfigMapVolumeSource{
											LocalObjectReference: corev1.LocalObjectReference{
												Name: httpdConfigMapName,
											},
											DefaultMode: new(int32(420)),
										},
									},
								},
							},
							RestartPolicy: test.restartPolicy,
							DNSPolicy:     corev1.DNSClusterFirst,
						},
					},
				},
			}

			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), d)
				assertNoError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			deployment := &appsv1.Deployment{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
			assertNoError(t, err)
			assert.Equal(t, deployment.Spec.Template.Spec.RestartPolicy, corev1.RestartPolicyAlways)
		})
	}
}

func TestPlugin_reconcileDeployment_changedDNSPolicy(t *testing.T) {
	var replicas int32 = 1
	tests := []struct {
		name      string
		dnsPolicy corev1.DNSPolicy
	}{
		{
			name:      "default DNSPolicy",
			dnsPolicy: corev1.DNSClusterFirst,
		},
		{
			name:      "changed DNSPolicy",
			dnsPolicy: corev1.DNSDefault,
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      gitopsPluginName,
					Namespace: serviceNamespace,
					Labels: map[string]string{
						kubeAppLabelApp:              gitopsPluginName,
						kubeAppLabelComponent:        gitopsPluginName,
						kubeAppLabelInstance:         gitopsPluginName,
						kubeAppLabelPartOf:           gitopsPluginName,
						kubeAppLabelRuntimeNamespace: serviceNamespace,
					},
				},
				Spec: appsv1.DeploymentSpec{
					Replicas: &replicas,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							kubeAppLabelName: gitopsPluginName,
						},
					},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{
								kubeAppLabelApp: gitopsPluginName,
							},
						},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{
								{
									Name:            gitopsPluginName,
									Image:           "fake-image-repo-rul",
									ImagePullPolicy: corev1.PullAlways,
									Ports: []corev1.ContainerPort{
										{
											Name:          "http",
											Protocol:      corev1.ProtocolTCP,
											ContainerPort: servicePort,
										},
									},
									VolumeMounts: []corev1.VolumeMount{
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/certs/tls.crt",
											SubPath:   "tls.crt",
										},
										{
											Name:      pluginServingCertName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-ssl/private/tls.key",
											SubPath:   "tls.key",
										},
										{
											Name:      httpdConfigMapName,
											ReadOnly:  true,
											MountPath: "/etc/httpd-cfg/httpd.conf",
											SubPath:   "httpd.conf",
										},
									},
									Resources: corev1.ResourceRequirements{
										Requests: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("128Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("250m"),
										},
										Limits: corev1.ResourceList{
											corev1.ResourceMemory: resourcev1.MustParse("256Mi"),
											corev1.ResourceCPU:    resourcev1.MustParse("500m"),
										},
									},
								},
							},
							Volumes: []corev1.Volume{
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										Secret: &corev1.SecretVolumeSource{
											SecretName:  pluginServingCertName,
											DefaultMode: new(int32(420)),
										},
									},
								},
								{
									Name: pluginServingCertName,
									VolumeSource: corev1.VolumeSource{
										ConfigMap: &corev1.ConfigMapVolumeSource{
											LocalObjectReference: corev1.LocalObjectReference{
												Name: httpdConfigMapName,
											},
											DefaultMode: new(int32(420)),
										},
									},
								},
							},
							RestartPolicy: corev1.RestartPolicyAlways,
							DNSPolicy:     test.dnsPolicy,
						},
					},
				},
			}

			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), d)
				assertNoError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			deployment := &appsv1.Deployment{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
			assertNoError(t, err)
			assert.Equal(t, deployment.Spec.Template.Spec.DNSPolicy, corev1.DNSClusterFirst)
		})
	}
}

func TestPlugin_reconcileDeployment_infraNodeSelectorNotInPodSpec(t *testing.T) {

	gitopsService := &pipelinesv1alpha1.GitopsService{
		ObjectMeta: metav1.ObjectMeta{
			Name: serviceName,
		},
		Spec: pipelinesv1alpha1.GitopsServiceSpec{
			RunOnInfra:  true,
			Tolerations: deploymentDefaultTolerations(),
		},
	}
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(gitopsService).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)

	_, err := reconciler.reconcileDeployment(gitopsService, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	deployment := &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)

	// RunOnInfra no longer sets infra NodeSelector on pod spec — namespace annotation handles it
	assert.DeepEqual(t, deployment.Spec.Template.Spec.NodeSelector, argocommon.DefaultNodeSelector())
	assert.DeepEqual(t, deployment.Spec.Template.Spec.Tolerations, deploymentDefaultTolerations())
}

func TestPlugin_reconcileDeployment(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	_, err := reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	deployment := &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)
}

// Test to verify if the resource values are updated when the resource values are changed in the CR
func TestPlugin_reconcileDeployment_ChangedResources(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{
		Spec: pipelinesv1alpha1.GitopsServiceSpec{},
	}
	Resources := &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceMemory: resourcev1.MustParse("123Mi"),
			corev1.ResourceCPU:    resourcev1.MustParse("234m"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resourcev1.MustParse("456Mi"),
			corev1.ResourceCPU:    resourcev1.MustParse("5"),
		},
	}
	instance.Spec.ConsolePlugin = &pipelinesv1alpha1.ConsolePluginStruct{
		Backend: &pipelinesv1alpha1.BackendStruct{
			Resources: Resources,
		},
		GitopsPlugin: &pipelinesv1alpha1.GitopsPluginStruct{
			Resources: Resources,
		},
	}

	_, err := reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	deployment := &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Requests["memory"], resourcev1.MustParse("123Mi"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Requests["cpu"], resourcev1.MustParse("234m"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Limits["memory"], resourcev1.MustParse("456Mi"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Limits["cpu"], resourcev1.MustParse("5"))
}

// Test to verify if the default resource values are set when no resource values are provided in the CR
func TestPlugin_ReconcileDeployment_DefaultResourceValues(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}
	_, err := reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	deployment := &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Requests["memory"], resourcev1.MustParse("128Mi"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Requests["cpu"], resourcev1.MustParse("250m"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Limits["memory"], resourcev1.MustParse("256Mi"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Limits["cpu"], resourcev1.MustParse("500m"))
}

// Test to verify if the resource values are updated when the resource values are changed in the CR
func TestPlugin_ReconcileDeployment_ChangeExistingResourceValues(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{
		Spec: pipelinesv1alpha1.GitopsServiceSpec{},
	}
	Resources := &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceMemory: resourcev1.MustParse("123Mi"),
			corev1.ResourceCPU:    resourcev1.MustParse("234m"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resourcev1.MustParse("456Mi"),
			corev1.ResourceCPU:    resourcev1.MustParse("5"),
		},
	}
	instance.Spec.ConsolePlugin = &pipelinesv1alpha1.ConsolePluginStruct{
		Backend: &pipelinesv1alpha1.BackendStruct{
			Resources: Resources,
		},
		GitopsPlugin: &pipelinesv1alpha1.GitopsPluginStruct{
			Resources: Resources,
		},
	}
	_, err := reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	deployment := &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Requests["memory"], resourcev1.MustParse("123Mi"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Requests["cpu"], resourcev1.MustParse("234m"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Limits["memory"], resourcev1.MustParse("456Mi"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Limits["cpu"], resourcev1.MustParse("5"))

	// Update the resource values again
	updatedResources := &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceMemory: resourcev1.MustParse("100Mi"),
			corev1.ResourceCPU:    resourcev1.MustParse("200m"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resourcev1.MustParse("300Mi"),
			corev1.ResourceCPU:    resourcev1.MustParse("400m"),
		},
	}
	instance.Spec.ConsolePlugin.Backend.Resources, instance.Spec.ConsolePlugin.GitopsPlugin.Resources = updatedResources, updatedResources

	_, err = reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	deployment = &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Requests["memory"], resourcev1.MustParse("100Mi"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Requests["cpu"], resourcev1.MustParse("200m"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Limits["memory"], resourcev1.MustParse("300Mi"))
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Resources.Limits["cpu"], resourcev1.MustParse("400m"))

}

func TestPlugin_reconcileService(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)

	instance := &pipelinesv1alpha1.GitopsService{}
	_, err := reconciler.reconcileService(instance, newRequest(serviceNamespace, gitopsPluginName))
	assertNoError(t, err)

	service := &corev1.Service{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, service)
	assertNoError(t, err)
}

func TestPlugin_reconcileService_changedAnnotations(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
	}{
		{
			name: "default annotations",
			annotations: map[string]string{
				"service.beta.openshift.io/serving-cert-secret-name": pluginServingCertName,
			},
		},
		{
			name: "changed annotations",
			annotations: map[string]string{
				"service.beta.openshift.io/serving-cert-secret-name": "wrong name",
			},
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			svc := &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      gitopsPluginName,
					Namespace: serviceNamespace,
					Labels: map[string]string{
						kubeAppLabelApp:       gitopsPluginName,
						kubeAppLabelComponent: gitopsPluginName,
						kubeAppLabelInstance:  gitopsPluginName,
						kubeAppLabelPartOf:    gitopsPluginName,
					},
					Annotations: map[string]string{
						"service.beta.openshift.io/serving-cert-secret-name": pluginServingCertName,
					},
				},
				Spec: corev1.ServiceSpec{
					Selector: map[string]string{
						kubeAppLabelApp: gitopsPluginName,
					},
					Ports: []corev1.ServicePort{{
						Port:       servicePort,
						Protocol:   corev1.ProtocolTCP,
						Name:       "tcp-9001",
						TargetPort: intstr.FromInt(int(servicePort)),
					}},
				},
			}

			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), svc)
				assertNoError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			service := &corev1.Service{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, service)
			assertNoError(t, err)

			assert.Equal(t, service.Annotations["service.beta.openshift.io/serving-cert-secret-name"], "console-serving-cert")
		})
	}
}

func TestPlugin_reconcileService_changedLabels(t *testing.T) {
	tests := []struct {
		name   string
		labels map[string]string
	}{
		{
			name: "default labels",
			labels: map[string]string{
				kubeAppLabelApp:       gitopsPluginName,
				kubeAppLabelComponent: gitopsPluginName,
				kubeAppLabelInstance:  gitopsPluginName,
				kubeAppLabelPartOf:    gitopsPluginName,
			},
		},
		{
			name: "changed labels",
			labels: map[string]string{
				kubeAppLabelApp:       "wrong name",
				kubeAppLabelComponent: "wrong name",
				kubeAppLabelInstance:  "wrong name",
				kubeAppLabelPartOf:    "wrong name",
			},
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			svc := &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      gitopsPluginName,
					Namespace: serviceNamespace,
					Labels:    test.labels,
					Annotations: map[string]string{
						"service.beta.openshift.io/serving-cert-secret-name": pluginServingCertName,
					},
				},
				Spec: corev1.ServiceSpec{
					Selector: map[string]string{
						kubeAppLabelApp: gitopsPluginName,
					},
					Ports: []corev1.ServicePort{{
						Port:       servicePort,
						Protocol:   corev1.ProtocolTCP,
						Name:       "tcp-9001",
						TargetPort: intstr.FromInt(int(servicePort)),
					}},
				},
			}
			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), svc)
				assertNoError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			service := &corev1.Service{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, service)
			assertNoError(t, err)

			assert.Equal(t, service.Labels[kubeAppLabelApp], "gitops-plugin")
			assert.Equal(t, service.Labels[kubeAppLabelComponent], "gitops-plugin")
			assert.Equal(t, service.Labels[kubeAppLabelInstance], "gitops-plugin")
			assert.Equal(t, service.Labels[kubeAppLabelPartOf], "gitops-plugin")
		})
	}
}

func TestPlugin_reconcileService_changedSelector(t *testing.T) {
	tests := []struct {
		name     string
		selector map[string]string
	}{
		{
			name: "default selector",
			selector: map[string]string{
				kubeAppLabelApp: gitopsPluginName,
			},
		},
		{
			name: "changed selector",
			selector: map[string]string{
				kubeAppLabelApp: "wrong name",
			},
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			svc := &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      gitopsPluginName,
					Namespace: serviceNamespace,
					Labels: map[string]string{
						kubeAppLabelApp:       gitopsPluginName,
						kubeAppLabelComponent: gitopsPluginName,
						kubeAppLabelInstance:  gitopsPluginName,
						kubeAppLabelPartOf:    gitopsPluginName,
					},
					Annotations: map[string]string{
						"service.beta.openshift.io/serving-cert-secret-name": pluginServingCertName,
					},
				},
				Spec: corev1.ServiceSpec{
					Selector: test.selector,
					Ports: []corev1.ServicePort{{
						Port:       servicePort,
						Protocol:   corev1.ProtocolTCP,
						Name:       "tcp-9001",
						TargetPort: intstr.FromInt(int(servicePort)),
					}},
				},
			}
			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), svc)
				assertNoError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			service := &corev1.Service{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, service)
			assertNoError(t, err)

			assert.Equal(t, service.Spec.Selector[kubeAppLabelApp], "gitops-plugin")
		})
	}
}

func TestPlugin_reconcileService_changedPorts(t *testing.T) {
	tests := []struct {
		name  string
		ports []corev1.ServicePort
	}{
		{
			name: "default port",
			ports: []corev1.ServicePort{{
				Port:       servicePort,
				Protocol:   corev1.ProtocolTCP,
				Name:       "tcp-9001",
				TargetPort: intstr.FromInt(int(servicePort)),
			}},
		},
		{
			name: "changed port",
			ports: []corev1.ServicePort{{
				Port:       servicePort,
				Protocol:   corev1.ProtocolTCP,
				Name:       "tcp-9001",
				TargetPort: intstr.FromInt(int(servicePort)),
			}},
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			svc := &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      gitopsPluginName,
					Namespace: serviceNamespace,
					Labels: map[string]string{
						kubeAppLabelApp:       gitopsPluginName,
						kubeAppLabelComponent: gitopsPluginName,
						kubeAppLabelInstance:  gitopsPluginName,
						kubeAppLabelPartOf:    gitopsPluginName,
					},
					Annotations: map[string]string{
						"service.beta.openshift.io/serving-cert-secret-name": pluginServingCertName,
					},
				},
				Spec: corev1.ServiceSpec{
					Selector: map[string]string{
						kubeAppLabelApp: gitopsPluginName,
					},
					Ports: []corev1.ServicePort{{
						Port:       servicePort,
						Protocol:   corev1.ProtocolTCP,
						Name:       "tcp-9001",
						TargetPort: intstr.FromInt(int(servicePort)),
					}},
				},
			}
			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), svc)
				assertNoError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			service := &corev1.Service{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, service)
			assertNoError(t, err)

			assert.Equal(t, service.Spec.Ports[0].Port, int32(9001))
			assert.Equal(t, service.Spec.Ports[0].Protocol, corev1.ProtocolTCP)
			assert.Equal(t, service.Spec.Ports[0].Name, "tcp-9001")
			assert.Equal(t, service.Spec.Ports[0].TargetPort, intstr.FromInt(int(servicePort)))
		})
	}
}

func TestPlugin_reconcileConsolePlugin(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)

	instance := &pipelinesv1alpha1.GitopsService{}

	_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
	assertNoError(t, err)

	consolePlugin := &consolev1.ConsolePlugin{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName}, consolePlugin)
	assertNoError(t, err)
}

func TestPlugin_reconcileConsolePlugin_changedDisplayName(t *testing.T) {
	tests := []struct {
		name        string
		displayName string
	}{
		{
			name:        "default displayName",
			displayName: displayName,
		},
		{
			name:        "changed displayName",
			displayName: "fake displayName",
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cp := &consolev1.ConsolePlugin{
				ObjectMeta: metav1.ObjectMeta{
					Name: gitopsPluginName,
				},
				Spec: consolev1.ConsolePluginSpec{
					DisplayName: test.displayName,
					Backend: consolev1.ConsolePluginBackend{
						Type: consolev1.Service,
						Service: &consolev1.ConsolePluginService{
							Name:      gitopsPluginName,
							Namespace: serviceNamespace,
							Port:      servicePort,
							BasePath:  "/",
						},
					},
				},
			}
			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), cp)
				assertNoError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			consolePlugin := &consolev1.ConsolePlugin{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName}, consolePlugin)
			assertNoError(t, err)

			assert.Equal(t, consolePlugin.Spec.DisplayName, displayName)
		})
	}
}
func TestPlugin_reconcileConsolePlugin_changedService(t *testing.T) {
	tests := []struct {
		name    string
		service consolev1.ConsolePluginService
	}{
		{
			name: "default service",
			service: consolev1.ConsolePluginService{
				Name:      gitopsPluginName,
				Namespace: serviceNamespace,
				Port:      servicePort,
				BasePath:  "/",
			},
		},
		{
			name: "changed service",
			service: consolev1.ConsolePluginService{
				Name:      "wrong name",
				Namespace: "wrong namespace",
				Port:      int32(9002),
				BasePath:  "/root",
			},
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cp := &consolev1.ConsolePlugin{
				ObjectMeta: metav1.ObjectMeta{
					Name: gitopsPluginName,
				},
				Spec: consolev1.ConsolePluginSpec{
					DisplayName: displayName,
					Backend: consolev1.ConsolePluginBackend{
						Type:    consolev1.Service,
						Service: &test.service,
					},
				},
			}
			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), cp)
				assertNoError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			consolePlugin := &consolev1.ConsolePlugin{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName}, consolePlugin)
			assertNoError(t, err)

			assert.Equal(t, consolePlugin.Spec.Backend.Service.Name, "gitops-plugin")
			assert.Equal(t, consolePlugin.Spec.Backend.Service.Namespace, "openshift-gitops")
			assert.Equal(t, consolePlugin.Spec.Backend.Service.Port, int32(9001))
			assert.Equal(t, consolePlugin.Spec.Backend.Service.BasePath, "/")
		})
	}
}

func TestPlug_reconcileConfigMap(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)

	instance := &pipelinesv1alpha1.GitopsService{}
	_, err := reconciler.reconcileConfigMap(instance, newRequest(serviceNamespace, httpdConfigMapName), reconciler.pluginConfigMap(serviceNamespace))
	assertNoError(t, err)

	configMap := &corev1.ConfigMap{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: httpdConfigMapName, Namespace: serviceNamespace}, configMap)
	assertNoError(t, err)
}

func TestPlug_reconcileConfigMap_changedLabels(t *testing.T) {
	tests := []struct {
		name   string
		labels map[string]string
	}{
		{
			name: "default Labels",
			labels: map[string]string{
				kubeAppLabelApp:    gitopsPluginName,
				kubeAppLabelPartOf: gitopsPluginName,
			},
		},
		{
			name: "changed Labels",
			labels: map[string]string{
				kubeAppLabelApp:    "wrong name",
				kubeAppLabelPartOf: "wrong name",
			},
		},
	}

	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	for x, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cm := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      httpdConfigMapName,
					Namespace: serviceNamespace,
					Labels:    test.labels,
				},
				Data: map[string]string{
					"httpd.conf": reconciler.buildHttpdConfig(),
				},
			}
			if x == 0 {
				err := reconciler.Client.Create(context.TODO(), cm)
				assertNoError(t, err)
			}

			_, err := reconciler.reconcileConsolePlugin(instance, newRequest(serviceNamespace, gitopsPluginName))
			assertNoError(t, err)

			configMap := &corev1.ConfigMap{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: httpdConfigMapName, Namespace: serviceNamespace}, configMap)
			assertNoError(t, err)

			assert.Equal(t, configMap.Labels[kubeAppLabelApp], "gitops-plugin")
			assert.Equal(t, configMap.Labels[kubeAppLabelPartOf], "gitops-plugin")
		})
	}
}

// Tests that reconciliation does NOT trigger an update when containers are returned in different order from etcd.
func TestReconcileDeployment_NoUpdateWhenContainersOrderDiffers(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	// Create deployment
	_, err := reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	// Get the deployment and capture initial ResourceVersion and Generation
	deployment := &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)
	initialRV := deployment.ResourceVersion
	initialGen := deployment.Generation

	// Simulate etcd returning containers in different order
	if len(deployment.Spec.Template.Spec.Containers) >= 2 {
		containers := deployment.Spec.Template.Spec.Containers
		reversedContainers := make([]corev1.Container, len(containers))
		for i := range containers {
			reversedContainers[len(containers)-1-i] = containers[i]
		}
		deployment.Spec.Template.Spec.Containers = reversedContainers
		err = fakeClient.Update(context.TODO(), deployment)
		assertNoError(t, err)
	}

	// Reconcile again - should NOT trigger an update
	_, err = reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	// Verify no update was triggered
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)

	assert.Equal(t, deployment.ResourceVersion, initialRV,
		"ResourceVersion should NOT change when only container order differs")
	assert.Equal(t, deployment.Generation, initialGen,
		"Generation should NOT change when only container order differs")
}

// Tests that reconciliation does NOT trigger an update when volumes are returned in different order from etcd.
func TestReconcileDeployment_NoUpdateWhenVolumesOrderDiffers(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	// Create deployment
	_, err := reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	// Get the deployment
	deployment := &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)

	// Simulate etcd returning volumes in different order
	if len(deployment.Spec.Template.Spec.Volumes) >= 2 {
		volumes := deployment.Spec.Template.Spec.Volumes
		reversedVolumes := make([]corev1.Volume, len(volumes))
		for i := range volumes {
			reversedVolumes[len(volumes)-1-i] = volumes[i]
		}
		deployment.Spec.Template.Spec.Volumes = reversedVolumes
		err = fakeClient.Update(context.TODO(), deployment)
		assertNoError(t, err)

		err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
		assertNoError(t, err)
		rvAfterManualUpdate := deployment.ResourceVersion
		genAfterManualUpdate := deployment.Generation

		// Reconcile again - should NOT trigger an update
		_, err = reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
		assertNoError(t, err)

		// Verify no update was triggered
		err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
		assertNoError(t, err)

		assert.Equal(t, deployment.ResourceVersion, rvAfterManualUpdate,
			"ResourceVersion should NOT change when only volume order differs")
		assert.Equal(t, deployment.Generation, genAfterManualUpdate,
			"Generation should NOT change when only volume order differs")
	} else {
		t.Skip("Skipping test: deployment has less than 2 volumes, cannot test order difference")
	}
}

// Tests that reconciliation does NOT trigger an update when tolerations are returned in different order from etcd.
func TestReconcileDeployment_NoUpdateWhenTolerationsOrderDiffers(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	// Create GitopsService with tolerations
	gitopsService := &pipelinesv1alpha1.GitopsService{
		ObjectMeta: metav1.ObjectMeta{
			Name: serviceName,
		},
		Spec: pipelinesv1alpha1.GitopsServiceSpec{
			Tolerations: []corev1.Toleration{
				{
					Key:      "key-a",
					Operator: corev1.TolerationOpEqual,
					Effect:   corev1.TaintEffectNoSchedule,
				},
				{
					Key:      "key-b",
					Operator: corev1.TolerationOpEqual,
					Effect:   corev1.TaintEffectNoSchedule,
				},
			},
		},
	}

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(gitopsService).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)

	// Create deployment
	_, err := reconciler.reconcileDeployment(gitopsService, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	// Get the deployment
	deployment := &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)

	// Simulate etcd returning tolerations in different order
	if len(deployment.Spec.Template.Spec.Tolerations) >= 2 {
		tolerations := deployment.Spec.Template.Spec.Tolerations
		reversedTolerations := make([]corev1.Toleration, len(tolerations))
		for i := range tolerations {
			reversedTolerations[len(tolerations)-1-i] = tolerations[i]
		}
		deployment.Spec.Template.Spec.Tolerations = reversedTolerations
		err = fakeClient.Update(context.TODO(), deployment)
		assertNoError(t, err)

		err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
		assertNoError(t, err)
		rvAfterManualUpdate := deployment.ResourceVersion
		genAfterManualUpdate := deployment.Generation

		// Reconcile again - should NOT trigger an update
		_, err = reconciler.reconcileDeployment(gitopsService, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
		assertNoError(t, err)

		// Verify no update was triggered
		err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
		assertNoError(t, err)

		assert.Equal(t, deployment.ResourceVersion, rvAfterManualUpdate,
			"ResourceVersion should NOT change when only toleration order differs")
		assert.Equal(t, deployment.Generation, genAfterManualUpdate,
			"Generation should NOT change when only toleration order differs")
	} else {
		t.Skip("Skipping test: deployment has less than 2 tolerations, cannot test order difference")
	}
}

// Tests that legitimate changes do trigger updates.
func TestReconcileDeployment_UpdateWhenActualChange(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
	reconciler := newReconcileGitOpsService(fakeClient, s)
	instance := &pipelinesv1alpha1.GitopsService{}

	// Create deployment
	_, err := reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	// Get the deployment and capture initial ResourceVersion and Generation
	deployment := &appsv1.Deployment{}
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)
	initialRV := deployment.ResourceVersion

	// Make an actual change
	deployment.Spec.Template.Spec.Containers[0].Image = "different-image:tag"
	err = fakeClient.Update(context.TODO(), deployment)
	assertNoError(t, err)

	// Reconcile again - should trigger an update
	_, err = reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), false)
	assertNoError(t, err)

	// Verify update was triggered
	err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assertNoError(t, err)

	assert.Assert(t, deployment.ResourceVersion != initialRV,
		"ResourceVersion SHOULD change when actual change is made")
}

type mockFipsChecker struct {
	enabled bool
	err     error
}

func (m *mockFipsChecker) IsFipsEnabled() (bool, error) {
	return m.enabled, m.err
}

func TestBuildHttpdConfig(t *testing.T) {
	tests := []struct {
		name              string
		CentralTLSProfile tlsprofile.TLSConfigProfile
		fipsChecker       argocdutil.FipsConfigChecker
		wantProtocol      bool
		wantCipherSuite   bool
		wantGroups        bool
		protocol          string
		cipherSuite       string
		groups            string
	}{
		{
			name: "no TLS version no ciphers",
			CentralTLSProfile: tlsprofile.TLSConfigProfile{
				MinVersion: "",
				Ciphers:    nil,
			},
			wantProtocol:    false,
			wantCipherSuite: false,
			wantGroups:      false,
		},
		{
			name: "TLS 1.2 with cipher suites",
			CentralTLSProfile: tlsprofile.TLSConfigProfile{
				MinVersion: "VersionTLS12",
				Ciphers:    []string{"ECDHE-RSA-AES256-GCM-SHA384", "ECDHE-RSA-AES128-GCM-SHA256"},
			},
			wantProtocol:    true,
			wantCipherSuite: true,
			wantGroups:      false,
			protocol:        "-all +TLSv1.2 +TLSv1.3",
			cipherSuite:     "ECDHE-RSA-AES256-GCM-SHA384:ECDHE-RSA-AES128-GCM-SHA256",
		},
		{
			name: "TLS 1.3 ignores cipher suites",
			CentralTLSProfile: tlsprofile.TLSConfigProfile{
				MinVersion: "VersionTLS13",
				Ciphers:    []string{"TLS_AES_128_GCM_SHA256"},
			},
			wantProtocol:    true,
			wantCipherSuite: false,
			wantGroups:      false,
			protocol:        "-all +TLSv1.3",
		},
		{
			name: "TLS 1.2 without cipher suites",
			CentralTLSProfile: tlsprofile.TLSConfigProfile{
				MinVersion: "VersionTLS12",
				Ciphers:    nil,
			},
			wantProtocol:    true,
			wantCipherSuite: false,
			wantGroups:      false,
			protocol:        "-all +TLSv1.2 +TLSv1.3",
		},
		{
			name: "invalid TLS version with cipher suites",
			CentralTLSProfile: tlsprofile.TLSConfigProfile{
				MinVersion: "invalid",
				Ciphers:    []string{"ECDHE-RSA-AES256-GCM-SHA384"},
			},
			wantProtocol:    false,
			wantCipherSuite: true,
			wantGroups:      false,
			cipherSuite:     "ECDHE-RSA-AES256-GCM-SHA384",
		},
		{
			name: "TLS groups configure SSLOpenSSLConfCmd Groups",
			CentralTLSProfile: tlsprofile.TLSConfigProfile{
				MinVersion: "VersionTLS12",
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519MLKEM768,
					configv1.TLSGroupX25519,
					configv1.TLSGroupSecP256r1,
					configv1.TLSGroupSecP384r1,
				},
			},
			wantProtocol:    true,
			wantCipherSuite: false,
			wantGroups:      true,
			protocol:        "-all +TLSv1.2 +TLSv1.3",
			groups:          "X25519MLKEM768:X25519:secp256r1:secp384r1",
		},
		{
			name: "TLS 1.3 with groups",
			CentralTLSProfile: tlsprofile.TLSConfigProfile{
				MinVersion: "VersionTLS13",
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519,
					configv1.TLSGroupSecP256r1,
				},
			},
			wantProtocol:    true,
			wantCipherSuite: false,
			wantGroups:      true,
			protocol:        "-all +TLSv1.3",
			groups:          "X25519:secp256r1",
		},
		{
			name: "unknown groups are filtered out",
			CentralTLSProfile: tlsprofile.TLSConfigProfile{
				MinVersion: "VersionTLS12",
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519,
					configv1.TLSGroup("UnknownGroup"),
					configv1.TLSGroupSecP384r1,
				},
			},
			wantProtocol:    true,
			wantCipherSuite: false,
			wantGroups:      true,
			protocol:        "-all +TLSv1.2 +TLSv1.3",
			groups:          "X25519:secp384r1",
		},
		{
			name: "only unknown groups omits SSLOpenSSLConfCmd",
			CentralTLSProfile: tlsprofile.TLSConfigProfile{
				MinVersion: "VersionTLS12",
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroup("UnknownGroup"),
				},
			},
			wantProtocol:    true,
			wantCipherSuite: false,
			wantGroups:      false,
			protocol:        "-all +TLSv1.2 +TLSv1.3",
		},
		{
			name: "FIPS mode filters non-compliant OpenSSL groups",
			CentralTLSProfile: tlsprofile.TLSConfigProfile{
				MinVersion: "VersionTLS12",
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519MLKEM768,
					configv1.TLSGroupX25519,
					configv1.TLSGroupSecP256r1,
					configv1.TLSGroupSecP384r1,
				},
			},
			fipsChecker:     &mockFipsChecker{enabled: true},
			wantProtocol:    true,
			wantCipherSuite: false,
			wantGroups:      true,
			protocol:        "-all +TLSv1.2 +TLSv1.3",
			groups:          "secp256r1:secp384r1",
		},
		{
			name: "FIPS mode omits Groups when all curves are non-compliant",
			CentralTLSProfile: tlsprofile.TLSConfigProfile{
				MinVersion: "VersionTLS13",
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519MLKEM768,
					configv1.TLSGroupX25519,
				},
			},
			fipsChecker:     &mockFipsChecker{enabled: true},
			wantProtocol:    true,
			wantCipherSuite: false,
			wantGroups:      false,
			protocol:        "-all +TLSv1.3",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &ReconcileGitopsService{
				CentralTLSProfile: tt.CentralTLSProfile,
				FipsConfigChecker: tt.fipsChecker,
			}

			cfg := r.buildHttpdConfig()

			// Base configuration
			assert.Assert(t, cmp.Contains(cfg, "LoadModule ssl_module modules/mod_ssl.so"))
			assert.Assert(t, cmp.Contains(cfg, fmt.Sprintf("Listen %d https", servicePort)))
			assert.Assert(t, cmp.Contains(cfg, fmt.Sprintf("<VirtualHost *:%d>", servicePort)))
			assert.Assert(t, cmp.Contains(cfg, `SSLCertificateFile "/etc/httpd-ssl/certs/tls.crt"`))
			assert.Assert(t, cmp.Contains(cfg, `SSLCertificateKeyFile "/etc/httpd-ssl/private/tls.key"`))
			assert.Assert(t, cmp.Contains(cfg, "</VirtualHost>"))

			// SSLProtocol
			if tt.wantProtocol {
				assert.Assert(t, cmp.Contains(cfg, "SSLProtocol "+tt.protocol))
			} else {
				assert.Assert(t, !strings.Contains(cfg, "SSLProtocol"))
			}

			// SSLCipherSuite
			if tt.wantCipherSuite {
				assert.Assert(t, cmp.Contains(cfg, "SSLCipherSuite "+tt.cipherSuite))
			} else {
				assert.Assert(t, !strings.Contains(cfg, "SSLCipherSuite"))
			}

			// SSLOpenSSLConfCmd Groups
			if tt.wantGroups {
				assert.Assert(t, cmp.Contains(cfg, "SSLOpenSSLConfCmd Groups "+tt.groups))
			} else {
				assert.Assert(t, !strings.Contains(cfg, "SSLOpenSSLConfCmd Groups"))
			}
		})
	}
}

func TestGetConfigMapHash(t *testing.T) {
	t.Run("same configmap returns same hash", func(t *testing.T) {
		cm1 := &corev1.ConfigMap{
			Data: map[string]string{
				"config": "value",
				"foo":    "bar",
			},
		}
		cm2 := &corev1.ConfigMap{
			Data: map[string]string{
				"config": "value",
				"foo":    "bar",
			},
		}
		hash1 := getConfigMapHash(cm1)
		hash2 := getConfigMapHash(cm2)
		assert.Equal(t, hash1, hash2)
	})
	t.Run("different configmaps return different hashes", func(t *testing.T) {
		cm1 := &corev1.ConfigMap{
			Data: map[string]string{
				"config": "value1",
			},
		}
		cm2 := &corev1.ConfigMap{
			Data: map[string]string{
				"config": "value2",
			},
		}
		hash1 := getConfigMapHash(cm1)
		hash2 := getConfigMapHash(cm2)
		assert.Assert(t, hash1 != hash2)
	})
	t.Run("empty configmap returns deterministic hash", func(t *testing.T) {
		cm := &corev1.ConfigMap{
			Data: map[string]string{},
		}
		hash := getConfigMapHash(cm)
		// SHA256 of an empty string.
		assert.Equal(t, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", hash)
	})
}

func TestReconcileDeployment_AddsHashAnnotation(t *testing.T) {
	gitopsService := "gitops-service"
	serviceNamespace := "openshift-gitops"
	scheme := runtime.NewScheme()
	assert.NilError(t, appsv1.AddToScheme(scheme))
	assert.NilError(t, corev1.AddToScheme(scheme))
	assert.NilError(t, pipelinesv1alpha1.AddToScheme(scheme))
	instance := &pipelinesv1alpha1.GitopsService{
		ObjectMeta: metav1.ObjectMeta{
			Name:      gitopsService,
			Namespace: serviceNamespace,
		},
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "plugin-config",
			Namespace: serviceNamespace,
		},
		Data: map[string]string{
			"httpd.conf": "config-v1",
		},
	}
	r := &ReconcileGitopsService{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(instance).Build(), Scheme: scheme, PluginNamespace: serviceNamespace}
	_, err := r.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsService), cm, false)
	assert.NilError(t, err)
	deployment := &appsv1.Deployment{}
	err = r.Client.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assert.NilError(t, err)
	expectedHash := getConfigMapHash(cm)
	assert.Equal(t, expectedHash, deployment.Spec.Template.Annotations["httpd-cfg-hash"])
}

func TestReconcileDeployment_UpdatesHashAnnotationWhenConfigChanges(t *testing.T) {
	scheme := runtime.NewScheme()
	gitopsService := "gitops-service"
	serviceNamespace := "openshift-gitops"
	assert.NilError(t, appsv1.AddToScheme(scheme))
	assert.NilError(t, corev1.AddToScheme(scheme))
	assert.NilError(t, pipelinesv1alpha1.AddToScheme(scheme))
	instance := &pipelinesv1alpha1.GitopsService{
		ObjectMeta: metav1.ObjectMeta{
			Name:      gitopsService,
			Namespace: serviceNamespace,
		},
	}
	cm1 := &corev1.ConfigMap{
		Data: map[string]string{
			"httpd.conf": "config-v1",
		},
	}
	cm2 := &corev1.ConfigMap{
		Data: map[string]string{
			"httpd.conf": "config-v2",
		},
	}
	r := &ReconcileGitopsService{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(instance).Build(), Scheme: scheme, PluginNamespace: serviceNamespace}
	_, err := r.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsService), cm1, false)
	assert.NilError(t, err)
	_, err = r.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsService), cm2, false)
	assert.NilError(t, err)
	deployment := &appsv1.Deployment{}
	err = r.Client.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
	assert.NilError(t, err)
	assert.Equal(t, getConfigMapHash(cm2), deployment.Spec.Template.Annotations["httpd-cfg-hash"])
}

func TestPlugin_reconcileDeployment_PluginImage(t *testing.T) {
	tests := []struct {
		name          string
		isPF5         bool
		envKey        string
		envValue      string
		expectedImage string
	}{
		{
			name:          "PF6 default image when env var is not set",
			isPF5:         false,
			expectedImage: common.DefaultConsoleImage + ":" + common.DefaultConsoleVersion,
		},
		{
			name:          "PF6 image from env var when set",
			isPF5:         false,
			envKey:        pluginImageEnv,
			envValue:      "custom-pf6-image:v1.2.3",
			expectedImage: "custom-pf6-image:v1.2.3",
		},
		{
			name:          "PF5 default image when env var is not set",
			isPF5:         true,
			expectedImage: common.DefaultConsoleImagePF5 + ":" + common.DefaultConsoleVersionPF5,
		},
		{
			name:          "PF5 image from env var when set",
			isPF5:         true,
			envKey:        pluginImageEnvPF5,
			envValue:      "custom-pf5-image:v1.2.3",
			expectedImage: "custom-pf5-image:v1.2.3",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.envKey != "" {
				t.Setenv(test.envKey, test.envValue)
			}

			s := scheme.Scheme
			addKnownTypesToScheme(s)

			fakeClient := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(newGitopsService()).Build()
			reconciler := newReconcileGitOpsService(fakeClient, s)
			instance := &pipelinesv1alpha1.GitopsService{}

			_, err := reconciler.reconcileDeployment(instance, newRequest(serviceNamespace, gitopsPluginName), reconciler.pluginConfigMap(serviceNamespace), test.isPF5)
			assertNoError(t, err)

			deployment := &appsv1.Deployment{}
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: gitopsPluginName, Namespace: serviceNamespace}, deployment)
			assertNoError(t, err)

			assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Image, test.expectedImage)
		})
	}
}
