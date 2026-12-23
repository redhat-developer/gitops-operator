package argocd

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	argoproj "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
)

func TestReconcileImageUpdaterDeployment_UserVolumes(t *testing.T) {
	sa := &corev1.ServiceAccount{Name: "sa", Namespace: testNamespace}
	deploymentKey := types.NamespacedName{Name: testArgoCDName + "-argocd-image-updater-controller", Namespace: testNamespace}

	scriptsVolume := corev1.Volume{
		Name: "scripts",
		VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "scripts"}},
		},
	}
	// A subdirectory of the operator-managed /app/config mount is allowed.
	scriptsMount := corev1.VolumeMount{Name: "scripts", MountPath: "/app/config/scripts"}

	reconcile := func(t *testing.T, r *ReconcileArgoCD, cr *argoproj.ArgoCD) *appsv1.Deployment {
		t.Helper()
		require.NoError(t, r.reconcileImageUpdaterDeployment(cr, sa, "", nil))
		d := &appsv1.Deployment{}
		require.NoError(t, r.Get(context.TODO(), deploymentKey, d))
		return d
	}
	// Compare names and paths: the API defaults fields such as defaultMode on some writes and not others.
	volumeNames := func(d *appsv1.Deployment) []string {
		var names []string
		for _, v := range d.Spec.Template.Spec.Volumes {
			names = append(names, v.Name)
		}
		return names
	}
	mountPaths := func(d *appsv1.Deployment) []string {
		var paths []string
		for _, m := range d.Spec.Template.Spec.Containers[0].VolumeMounts {
			paths = append(paths, m.Name+":"+m.MountPath)
		}
		return paths
	}
	conflict := func(cr *argoproj.ArgoCD) *metav1.Condition {
		return meta.FindStatusCondition(cr.Status.Conditions, argoproj.ArgoCDConditionImageUpdaterVolumeConfigurationError)
	}

	cr := makeTestArgoCD(func(a *argoproj.ArgoCD) { a.Spec.ImageUpdater.Enabled = true })
	r := makeImageUpdaterWebhookReconciler(t, cr)

	unset := reconcile(t, r, cr)
	managedVolumes := volumeNames(unset)
	managedMounts := mountPaths(unset)

	t.Run("user volumes are added after the managed ones", func(t *testing.T) {
		cr.Spec.ImageUpdater.Volumes = []corev1.Volume{scriptsVolume}
		cr.Spec.ImageUpdater.VolumeMounts = []corev1.VolumeMount{scriptsMount}
		d := reconcile(t, r, cr)
		assert.Equal(t, append(append([]string{}, managedVolumes...), "scripts"), volumeNames(d))
		assert.Equal(t, append(append([]string{}, managedMounts...), "scripts:/app/config/scripts"), mountPaths(d))
		assert.Nil(t, conflict(cr))
	})

	t.Run("conflicts are reported and the user volumes are not applied", func(t *testing.T) {
		cr.Spec.ImageUpdater.Volumes = []corev1.Volume{scriptsVolume, {Name: "tmp"}}
		cr.Spec.ImageUpdater.VolumeMounts = []corev1.VolumeMount{scriptsMount, {Name: "scripts", MountPath: "/app/config/"}}
		d := reconcile(t, r, cr)
		assert.Equal(t, managedVolumes, volumeNames(d))
		assert.Equal(t, managedMounts, mountPaths(d))
		c := conflict(cr)
		require.NotNil(t, c)
		assert.Equal(t, argoproj.ArgoCDConditionReasonImageUpdaterVolumeConflict, c.Reason)
		assert.Contains(t, c.Message, `volume name "tmp" is already in use`)
		assert.Contains(t, c.Message, `mount path "/app/config/" is already in use`)
		assert.NotContains(t, c.Message, "scripts\" is")
	})

	t.Run("a duplicate among the user entries is a conflict", func(t *testing.T) {
		cr.Spec.ImageUpdater.Volumes = []corev1.Volume{scriptsVolume, scriptsVolume}
		cr.Spec.ImageUpdater.VolumeMounts = []corev1.VolumeMount{scriptsMount}
		reconcile(t, r, cr)
		require.NotNil(t, conflict(cr))
		assert.Contains(t, conflict(cr).Message, `volume name "scripts" is already in use`)
	})

	t.Run("a duplicate mount path among the user entries is a conflict", func(t *testing.T) {
		cr.Spec.ImageUpdater.Volumes = []corev1.Volume{scriptsVolume}
		cr.Spec.ImageUpdater.VolumeMounts = []corev1.VolumeMount{scriptsMount, scriptsMount}
		reconcile(t, r, cr)
		require.NotNil(t, conflict(cr))
		assert.Contains(t, conflict(cr).Message, `mount path "/app/config/scripts" is already in use`)
		cr.Spec.ImageUpdater.VolumeMounts = []corev1.VolumeMount{scriptsMount}
	})

	t.Run("fixing the conflict applies the volumes and clears the condition", func(t *testing.T) {
		cr.Spec.ImageUpdater.Volumes = []corev1.Volume{scriptsVolume}
		d := reconcile(t, r, cr)
		assert.Contains(t, volumeNames(d), "scripts")
		assert.Nil(t, conflict(cr))
	})

	t.Run("removing the fields removes the volumes", func(t *testing.T) {
		cr.Spec.ImageUpdater.Volumes = nil
		cr.Spec.ImageUpdater.VolumeMounts = nil
		d := reconcile(t, r, cr)
		assert.Equal(t, managedVolumes, volumeNames(d))
		assert.Equal(t, managedMounts, mountPaths(d))
	})

	t.Run("no condition when Image Updater is disabled", func(t *testing.T) {
		cr.Spec.ImageUpdater.Volumes = []corev1.Volume{{Name: "tmp"}}
		reconcile(t, r, cr)
		require.NotNil(t, conflict(cr))
		cr.Spec.ImageUpdater.Enabled = false
		require.NoError(t, r.reconcileImageUpdaterDeployment(cr, sa, "", nil))
		assert.Nil(t, conflict(cr))
	})
}
