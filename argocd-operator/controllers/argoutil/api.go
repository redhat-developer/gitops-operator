// Copyright 2019 ArgoCD Operator Developers
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// 	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package argoutil

import (
	"context"
	"fmt"

	routev1 "github.com/openshift/api/route/v1"
	apiextensions "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	aggregator "k8s.io/kube-aggregator/pkg/client/clientset_generated/clientset"
	"sigs.k8s.io/controller-runtime/pkg/client/config"
)

// VerifyAPI will verify that the given group/version is present in the cluster.
func VerifyAPI(group string, version string) (bool, error) {
	cfg, err := config.GetConfig()
	if err != nil {
		log.Error(err, "unable to get k8s config")
		return false, err
	}

	k8s, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		log.Error(err, "unable to create k8s client")
		return false, err
	}

	gv := schema.GroupVersion{
		Group:   group,
		Version: version,
	}

	if err = discovery.ServerSupportsVersion(k8s, gv); err != nil {
		// error, API not available, check if it is registered.
		log.Info(fmt.Sprintf("%s/%s API not available, checking if its registered", group, version))
		return IsAPIRegistered(group, version)
	}

	log.Info(fmt.Sprintf("%s/%s API verified", group, version))
	return true, nil
}

// IsAPIRegistered returns true if the API is registered irrespective of
// whether the API status is available or not.
func IsAPIRegistered(group string, version string) (bool, error) {
	cfg, err := config.GetConfig()
	if err != nil {
		log.Error(err, "unable to get k8s config")
		return false, err
	}

	client, err := aggregator.NewForConfig(cfg)
	if err != nil {
		log.Error(err, "unable to create a kube-aggregator client")
		return false, fmt.Errorf("unable to create a kube-aggregator client. error: %w", err)
	}

	_, err = client.ApiregistrationV1().APIServices().
		Get(context.TODO(), fmt.Sprintf("%s.%s", version, group), metav1.GetOptions{})
	if err != nil {
		if errors.IsNotFound(err) {
			log.Info(fmt.Sprintf("%s/%s API is not registered", group, version))
			return false, nil
		} else {
			message := fmt.Sprintf("%s/%s API registration check failed.", group, version)
			log.Error(err, message)
			return false, fmt.Errorf("%s error: %w", message, err)
		}
	}
	log.Info(fmt.Sprintf("%s/%s API is registered", group, version))
	return true, nil
}

// VerifyCRD returns true only if the CustomResourceDefinition with the given name (e.g.
// "imageupdaters.argocd-image-updater.argoproj.io") is installed in the cluster. Unlike VerifyAPI,
// it does not fall back to an APIService lookup on a discovery error: that fallback only applies
// to aggregated APIs, and a plain CRD never registers an APIService object at all, so the fallback
// would misreport a genuinely installed CRD as absent any time discovery itself has a transient
// hiccup. Checking the CRD object directly means a caller can tell a confirmed "not installed"
// (nil error, false) apart from "could not determine" (non-nil error) -- the latter must not be
// treated as confirmed absence by callers that would otherwise take a destructive action based on
// it (see IsImageUpdaterAPIConfirmedAbsent in controllers/argocd).
func VerifyCRD(name string) (bool, error) {
	cfg, err := config.GetConfig()
	if err != nil {
		log.Error(err, "unable to get k8s config")
		return false, err
	}

	client, err := apiextensions.NewForConfig(cfg)
	if err != nil {
		log.Error(err, "unable to create an apiextensions client")
		return false, fmt.Errorf("unable to create an apiextensions client. error: %w", err)
	}

	_, err = client.ApiextensionsV1().CustomResourceDefinitions().Get(context.TODO(), name, metav1.GetOptions{})
	if err != nil {
		if errors.IsNotFound(err) {
			log.Info(fmt.Sprintf("CustomResourceDefinition %s is not installed", name))
			return false, nil
		}
		message := fmt.Sprintf("CustomResourceDefinition %s lookup failed.", name)
		log.Error(err, message)
		return false, fmt.Errorf("%s error: %w", message, err)
	}
	log.Info(fmt.Sprintf("CustomResourceDefinition %s is installed", name))
	return true, nil
}

var routeAPIFound = false

// IsRouteAPIAvailable returns true if the Route API is present.
func IsRouteAPIAvailable() bool {
	return routeAPIFound
}

// VerifyRouteAPI will verify that the Route API is present.
func VerifyRouteAPI() error {
	found, err := VerifyAPI(routev1.GroupName, routev1.GroupVersion.Version)
	if err != nil {
		return err
	}
	routeAPIFound = found
	return nil
}

func SetRouteAPIFound(found bool) {
	routeAPIFound = found
}
