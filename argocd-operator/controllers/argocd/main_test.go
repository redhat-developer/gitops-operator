// Copyright 2025 ArgoCD Operator Developers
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

package argocd

import (
	"os"
	"testing"
)

// TestMain sets a default operator namespace for the package. The in-cluster
// namespace file is absent during unit tests, so GetOperatorNamespace (used by
// getImagePullSecretRefs) falls back to ARGOCD_OPERATOR_NAMESPACE. Individual
// tests can override this with t.Setenv.
func TestMain(m *testing.M) {
	os.Setenv("ARGOCD_OPERATOR_NAMESPACE", testNamespace)

	// Model a successful startup lookup with no Image Updater CRD installed.
	// Unit tests use fake clients and must not query a real cluster. Tests for
	// discovery failures explicitly override and restore this state.
	imageUpdaterAPIFound, imageUpdaterAPIChecked = false, true
	os.Exit(m.Run())
}
