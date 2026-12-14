/*
Copyright 2021.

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

package util

import (
	"testing"

	configv1 "github.com/openshift/api/config/v1"
	routev1 "github.com/openshift/api/route/v1"
	"github.com/redhat-developer/gitops-operator/argocd-operator/controllers/argoutil"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestGetClusterVersion(t *testing.T) {
	s := scheme.Scheme
	addKnownTypesToScheme(s)

	t.Run("Valid Cluster Version", func(t *testing.T) {
		version := "4.7.1"
		fakeClient := fake.NewFakeClient(NewClusterVersion(version))
		clusterVersion, err := GetClusterVersion(fakeClient)
		assertNoError(t, err)
		if clusterVersion != version {
			t.Fatalf("got %s, want %s", clusterVersion, version)
		}
	})
	t.Run("Cluster Version not found", func(t *testing.T) {
		fakeClient := fake.NewFakeClient()
		clusterVersion, err := GetClusterVersion(fakeClient)
		assertNoError(t, err)
		if clusterVersion != "" {
			t.Fatalf("got %s, want %s", clusterVersion, "")
		}
	})
}

// GetClusterVersion reads a typed configv1.ClusterVersion. A scheme without the
// Config API fails the read with an error that is not NotFound, which the
// caller in cmd/main.go treats as "cannot determine the version" and uses to
// switch AI features off. DISABLE_CLUSTER_TLS_PROFILE=true skips the earlier
// configv1 registration, so the AI version check has to register the type
// itself before reading.
func TestGetClusterVersion_RequiresConfigAPIInScheme(t *testing.T) {
	version := "4.19.0"

	withoutConfigAPI := runtime.NewScheme()
	fakeClient := fake.NewClientBuilder().WithScheme(withoutConfigAPI).Build()
	if _, err := GetClusterVersion(fakeClient); err == nil {
		t.Fatal("expected an error when the Config API is absent from the scheme")
	}

	// What the AI version check now does before reading the version.
	withConfigAPI := runtime.NewScheme()
	if err := configv1.AddToScheme(withConfigAPI); err != nil {
		t.Fatal(err)
	}
	fakeClient = fake.NewClientBuilder().
		WithScheme(withConfigAPI).
		WithObjects(NewClusterVersion(version)).
		Build()
	got, err := GetClusterVersion(fakeClient)
	assertNoError(t, err)
	if got != version {
		t.Fatalf("got %s, want %s", got, version)
	}
}

func TestInspectCluster_RouteDetectedWithoutConfigAPI(t *testing.T) {
	// Save and restore package-level state so this test is hermetic.
	origRoute := routeAPIFound
	origConfig := configAPIFound
	origOLM := olmAPIFound
	origMonitoring := monitoringAPIFound
	origAdmissionPolicy := admissionPolicyAPIFound
	t.Cleanup(func() {
		routeAPIFound = origRoute
		configAPIFound = origConfig
		olmAPIFound = origOLM
		monitoringAPIFound = origMonitoring
		admissionPolicyAPIFound = origAdmissionPolicy
		verifyAPI = argoutil.VerifyAPI             // restore default
		verifyAPIResource = serverSupportsResource // restore default
	})

	// Reset all flags before the test.
	routeAPIFound = false
	configAPIFound = false
	olmAPIFound = false
	monitoringAPIFound = false
	admissionPolicyAPIFound = false

	// Mock resource-level verification so the test never reaches the network.
	verifyAPIResource = func(group, version, resource string) (bool, error) {
		return false, nil
	}

	// Mock API verification: route.openshift.io is present, config.openshift.io is not.
	verifyAPI = func(group, version string) (bool, error) {
		if group == routev1.GroupName {
			return true, nil
		}
		if group == configv1.GroupName {
			return false, nil
		}
		// All other API groups are absent.
		return false, nil
	}

	err := InspectCluster()
	assertNoError(t, err)

	// The bug: before the fix, verifyRouteAPI was gated behind configAPIFound,
	// so on xKS clusters with Route but without Config, Route was never detected.
	if !IsRouteAPIFound() {
		t.Fatal("IsRouteAPIFound() = false; want true when route.openshift.io is available without config.openshift.io")
	}
	if IsConfigAPIFound() {
		t.Fatal("IsConfigAPIFound() = true; want false because config.openshift.io is absent")
	}
}

func addKnownTypesToScheme(scheme *runtime.Scheme) {
	scheme.AddKnownTypes(configv1.GroupVersion, &configv1.ClusterVersion{})
}

func assertNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestInspectCluster_DetectsValidatingAdmissionPolicy(t *testing.T) {
	origAdmissionPolicy := admissionPolicyAPIFound
	t.Cleanup(func() {
		admissionPolicyAPIFound = origAdmissionPolicy
		verifyAPI = argoutil.VerifyAPI
		verifyAPIResource = serverSupportsResource
	})

	verifyAPI = func(group, version string) (bool, error) { return false, nil }

	// The resource, not the group/version, decides: admissionregistration.k8s.io/v1 is served by
	// every supported cluster for admission webhooks, but ValidatingAdmissionPolicy only reached
	// v1 in Kubernetes 1.30.
	var gotGroup, gotVersion, gotResource string
	verifyAPIResource = func(group, version, resource string) (bool, error) {
		gotGroup, gotVersion, gotResource = group, version, resource
		return true, nil
	}

	admissionPolicyAPIFound = false
	assertNoError(t, InspectCluster())

	if !IsValidatingAdmissionPolicyAPIFound() {
		t.Fatal("IsValidatingAdmissionPolicyAPIFound() = false; want true")
	}
	if gotGroup != "admissionregistration.k8s.io" || gotVersion != "v1" || gotResource != "validatingadmissionpolicies" {
		t.Fatalf("checked %s/%s %s; want admissionregistration.k8s.io/v1 validatingadmissionpolicies",
			gotGroup, gotVersion, gotResource)
	}

	// A cluster that does not serve the resource must be reported as absent, not as an error.
	verifyAPIResource = func(group, version, resource string) (bool, error) { return false, nil }
	assertNoError(t, InspectCluster())
	if IsValidatingAdmissionPolicyAPIFound() {
		t.Fatal("IsValidatingAdmissionPolicyAPIFound() = true; want false when the resource is absent")
	}
}
