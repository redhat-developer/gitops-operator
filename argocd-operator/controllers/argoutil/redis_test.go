package argoutil

import (
	"maps"
	"regexp"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	configv1 "github.com/openshift/api/config/v1"
	"github.com/stretchr/testify/assert"

	argoproj "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/argocd-operator/pkg/tlsprofile"
)

// TestGetRedisHAProxyConfigRenderedTLSValues verifies that TLS minVersion, ciphers,
// and curve preferences are correctly rendered in the final HAProxy configuration.
func TestGetRedisHAProxyConfigRenderedTLSValues(t *testing.T) {
	tests := []struct {
		name                    string
		useTLS                  bool
		fipsEnabled             bool
		centralTLSConfigProfile tlsprofile.TLSConfigProfile
		expectedInOutput        []string
		notExpectedInOutput     []string
		validatePattern         *regexp.Regexp
	}{
		{
			name:   "TLS 1.2 with two cipher suites",
			useTLS: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				MinVersion: configv1.VersionTLS12,
				Ciphers: []string{
					"ECDHE-RSA-AES256-GCM-SHA384",
					"ECDHE-RSA-AES128-GCM-SHA256",
				},
			},
			expectedInOutput: []string{
				"ssl-default-bind-options ssl-min-ver TLSv1.2",
				"ssl-default-server-options ssl-min-ver TLSv1.2",
				"ssl-default-bind-ciphers ECDHE-RSA-AES256-GCM-SHA384:ECDHE-RSA-AES128-GCM-SHA256",
				"ssl-default-server-ciphers ECDHE-RSA-AES256-GCM-SHA384:ECDHE-RSA-AES128-GCM-SHA256",
				"ssl-default-bind-ciphersuites ECDHE-RSA-AES256-GCM-SHA384:ECDHE-RSA-AES128-GCM-SHA256",
				"ssl-default-server-ciphersuites ECDHE-RSA-AES256-GCM-SHA384:ECDHE-RSA-AES128-GCM-SHA256",
			},
			notExpectedInOutput: []string{
				"ssl-default-bind-curves",
				"ssl-default-server-curves",
			},
			validatePattern: regexp.MustCompile(`ssl-min-ver\s+TLSv1\.2`),
		},
		{
			name:   "TLS 1.3 with modern cipher suites",
			useTLS: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				MinVersion: configv1.VersionTLS13,
				Ciphers: []string{
					"TLS_AES_256_GCM_SHA384",
					"TLS_CHACHA20_POLY1305_SHA256",
					"TLS_AES_128_GCM_SHA256",
				},
			},
			expectedInOutput: []string{
				"ssl-default-bind-options ssl-min-ver TLSv1.3",
				"ssl-default-server-options ssl-min-ver TLSv1.3",
				"ssl-default-bind-ciphersuites TLS_AES_256_GCM_SHA384:TLS_CHACHA20_POLY1305_SHA256:TLS_AES_128_GCM_SHA256",
				"ssl-default-server-ciphersuites TLS_AES_256_GCM_SHA384:TLS_CHACHA20_POLY1305_SHA256:TLS_AES_128_GCM_SHA256",
			},
			notExpectedInOutput: []string{
				"ssl-default-bind-ciphers ",
				"ssl-default-server-ciphers ",
			},
			validatePattern: regexp.MustCompile(`ssl-min-ver\s+TLSv1\.3`),
		},
		{
			name:   "TLS enabled with minimum version only",
			useTLS: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				MinVersion: configv1.VersionTLS13,
			},
			expectedInOutput: []string{
				"ssl-default-bind-options ssl-min-ver TLSv1.3",
				"ssl-default-server-options ssl-min-ver TLSv1.3",
			},
			notExpectedInOutput: []string{
				"ssl-default-bind-ciphers ",
				"ssl-default-server-ciphers ",
				"ssl-default-bind-ciphersuites",
				"ssl-default-server-ciphersuites",
				"ssl-default-bind-curves",
				"ssl-default-server-curves",
			},
		},
		{
			name:   "TLS with curve preferences including PQC OpenSSL groups",
			useTLS: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				MinVersion: configv1.VersionTLS12,
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519MLKEM768,
					configv1.TLSGroupX25519,
					configv1.TLSGroupSecP256r1,
					configv1.TLSGroupSecP384r1,
				},
			},
			expectedInOutput: []string{
				"ssl-default-bind-options ssl-min-ver TLSv1.2",
				"ssl-default-server-options ssl-min-ver TLSv1.2",
				"ssl-default-bind-curves X25519MLKEM768:X25519:secp256r1:secp384r1",
				"ssl-default-server-curves X25519MLKEM768:X25519:secp256r1:secp384r1",
			},
			notExpectedInOutput: []string{
				"ssl-default-bind-ciphers ",
				"ssl-default-server-ciphers ",
				"ssl-default-bind-ciphersuites",
				"ssl-default-server-ciphersuites",
			},
		},
		{
			name:   "TLS 1.3 with ciphers and curve preferences",
			useTLS: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				MinVersion: configv1.VersionTLS13,
				Ciphers: []string{
					"TLS_AES_128_GCM_SHA256",
					"TLS_AES_256_GCM_SHA384",
				},
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519,
					configv1.TLSGroupSecP256r1,
				},
			},
			expectedInOutput: []string{
				"ssl-default-bind-options ssl-min-ver TLSv1.3",
				"ssl-default-server-options ssl-min-ver TLSv1.3",
				"ssl-default-bind-ciphersuites TLS_AES_128_GCM_SHA256:TLS_AES_256_GCM_SHA384",
				"ssl-default-server-ciphersuites TLS_AES_128_GCM_SHA256:TLS_AES_256_GCM_SHA384",
				"ssl-default-bind-curves X25519:secp256r1",
				"ssl-default-server-curves X25519:secp256r1",
			},
			notExpectedInOutput: []string{
				"ssl-default-bind-ciphers ",
				"ssl-default-server-ciphers ",
			},
		},
		{
			name:        "FIPS mode filters non-compliant OpenSSL curve preferences",
			useTLS:      true,
			fipsEnabled: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				MinVersion: configv1.VersionTLS12,
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519MLKEM768,
					configv1.TLSGroupX25519,
					configv1.TLSGroupSecP256r1,
					configv1.TLSGroupSecP384r1,
				},
			},
			expectedInOutput: []string{
				"ssl-default-bind-options ssl-min-ver TLSv1.2",
				"ssl-default-server-options ssl-min-ver TLSv1.2",
				"ssl-default-bind-curves secp256r1:secp384r1",
				"ssl-default-server-curves secp256r1:secp384r1",
			},
			notExpectedInOutput: []string{
				"ssl-default-bind-curves X25519",
				"ssl-default-server-curves X25519",
				"X25519MLKEM768",
			},
		},
		{
			name:        "FIPS mode omits curves when all preferences are non-compliant",
			useTLS:      true,
			fipsEnabled: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				MinVersion: configv1.VersionTLS13,
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519MLKEM768,
					configv1.TLSGroupX25519,
				},
			},
			expectedInOutput: []string{
				"ssl-default-bind-options ssl-min-ver TLSv1.3",
				"ssl-default-server-options ssl-min-ver TLSv1.3",
			},
			notExpectedInOutput: []string{
				"ssl-default-bind-curves",
				"ssl-default-server-curves",
			},
		},
		{
			name:                    "TLS disabled",
			useTLS:                  false,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{},
			notExpectedInOutput: []string{
				"ca-base",
				"ssl-default-bind-options",
				"ssl-default-server-options",
				"ssl-default-bind-ciphers",
				"ssl-default-server-ciphers",
				"ssl-default-bind-ciphersuites",
				"ssl-default-server-ciphersuites",
				"ssl-default-bind-curves",
				"ssl-default-server-curves",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cr := &argoproj.ArgoCD{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "argocd",
					Namespace: "argocd",
				},
			}

			var capturedVars map[string]string
			original := loadTemplateFile
			defer func() {
				loadTemplateFile = original
			}()
			loadTemplateFile = func(path string, vars map[string]string) (string, error) {
				capturedVars = maps.Clone(vars)
				return original(path, vars)
			}
			result := GetRedisHAProxyConfig(cr, tt.useTLS, tt.centralTLSConfigProfile, tt.fipsEnabled)
			t.Logf("Rendered HAProxy config:\n%s", result)
			for _, expected := range tt.expectedInOutput {
				assert.Contains(t, result, expected)
			}
			for _, unexpected := range tt.notExpectedInOutput {
				assert.NotContains(t, result, unexpected)
			}
			if tt.validatePattern != nil {
				assert.Regexp(t, tt.validatePattern, result)
			}
			if tt.useTLS {
				expectedVersion := TLSProtocolVersionString(tt.centralTLSConfigProfile.MinVersion)
				if expectedVersion != "" {
					assert.Equal(t, expectedVersion, capturedVars["TLSMinVersion"])
				}
				if len(tt.centralTLSConfigProfile.Ciphers) > 0 {
					assert.Equal(
						t,
						strings.Join(tt.centralTLSConfigProfile.Ciphers, ":"),
						capturedVars["TLSCiphers"],
					)
				} else {
					assert.Empty(t, capturedVars["TLSCiphers"])
				}
				expectedCurves := MapOpenShiftTLSGroupsToOpenSSL(tt.centralTLSConfigProfile.CurvePreferences, "Redis HAProxy", tt.fipsEnabled)
				if expectedCurves != "" {
					assert.Equal(t, expectedCurves, capturedVars["TLSCurves"])
				} else {
					assert.Empty(t, capturedVars["TLSCurves"])
				}
			}
		})
	}
}

// TestGetRedisConfRenderedTLSProfile verifies that cluster TLS profile settings
// (protocols, ciphers, groups) are rendered in the Redis HA configuration when TLS is enabled.
func TestGetRedisConfRenderedTLSProfile(t *testing.T) {
	tests := []struct {
		name                    string
		useTLS                  bool
		fipsEnabled             bool
		centralTLSConfigProfile tlsprofile.TLSConfigProfile
		expectedInOutput        []string
		notExpectedInOutput     []string
	}{
		{
			name:   "TLS with PQC curve preferences",
			useTLS: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519MLKEM768,
					configv1.TLSGroupX25519,
					configv1.TLSGroupSecP256r1,
					configv1.TLSGroupSecP384r1,
				},
			},
			expectedInOutput: []string{
				"tls-port 6379",
				"tls-groups X25519MLKEM768:X25519:secp256r1:secp384r1",
			},
		},
		{
			name:   "TLS with min version and ciphers",
			useTLS: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				MinVersion: configv1.VersionTLS12,
				Ciphers: []string{
					"ECDHE-RSA-AES128-GCM-SHA256",
					"TLS_AES_128_GCM_SHA256",
				},
			},
			expectedInOutput: []string{
				"tls-port 6379",
				"tls-protocols TLSv1.2",
				"tls-ciphers ",
				"tls-ciphersuites ",
			},
			notExpectedInOutput: []string{
				"tls-groups",
			},
		},
		{
			name:   "TLS 1.3 only emits ciphersuites",
			useTLS: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				MinVersion: configv1.VersionTLS13,
				Ciphers: []string{
					"TLS_AES_128_GCM_SHA256",
				},
			},
			expectedInOutput: []string{
				"tls-port 6379",
				"tls-protocols TLSv1.3",
				"tls-ciphersuites TLS_AES_128_GCM_SHA256",
			},
			notExpectedInOutput: []string{
				"tls-ciphers ",
				"tls-groups",
			},
		},
		{
			name:        "FIPS mode filters non-compliant OpenSSL curve preferences",
			useTLS:      true,
			fipsEnabled: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519MLKEM768,
					configv1.TLSGroupX25519,
					configv1.TLSGroupSecP256r1,
					configv1.TLSGroupSecP384r1,
				},
			},
			expectedInOutput: []string{
				"tls-port 6379",
				"tls-groups secp256r1:secp384r1",
			},
			notExpectedInOutput: []string{
				"X25519MLKEM768",
				"tls-groups X25519",
			},
		},
		{
			name:        "FIPS mode omits tls-groups when all preferences are non-compliant",
			useTLS:      true,
			fipsEnabled: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519MLKEM768,
					configv1.TLSGroupX25519,
				},
			},
			expectedInOutput: []string{
				"tls-port 6379",
			},
			notExpectedInOutput: []string{
				"tls-groups",
			},
		},
		{
			name:   "TLS with only min version omits ciphers and groups",
			useTLS: true,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				MinVersion: configv1.VersionTLS12,
			},
			expectedInOutput: []string{
				"tls-port 6379",
				"tls-protocols TLSv1.2",
			},
			notExpectedInOutput: []string{
				"tls-ciphers",
				"tls-ciphersuites",
				"tls-groups",
			},
		},
		{
			name:   "TLS disabled omits profile TLS settings",
			useTLS: false,
			centralTLSConfigProfile: tlsprofile.TLSConfigProfile{
				MinVersion: configv1.VersionTLS12,
				Ciphers:    []string{"TLS_AES_128_GCM_SHA256"},
				CurvePreferences: []configv1.TLSGroup{
					configv1.TLSGroupX25519MLKEM768,
				},
			},
			expectedInOutput: []string{
				"port 6379",
			},
			notExpectedInOutput: []string{
				"tls-protocols",
				"tls-ciphers",
				"tls-groups",
				"tls-port",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var capturedVars map[string]string
			original := loadTemplateFile
			defer func() {
				loadTemplateFile = original
			}()
			loadTemplateFile = func(path string, vars map[string]string) (string, error) {
				capturedVars = maps.Clone(vars)
				return original(path, vars)
			}

			result := GetRedisConf(tt.useTLS, tt.centralTLSConfigProfile, tt.fipsEnabled)
			t.Logf("Rendered redis.conf:\n%s", result)
			for _, expected := range tt.expectedInOutput {
				assert.Contains(t, result, expected)
			}
			for _, unexpected := range tt.notExpectedInOutput {
				assert.NotContains(t, result, unexpected)
			}
			expectedGroups := MapOpenShiftTLSGroupsToOpenSSL(tt.centralTLSConfigProfile.CurvePreferences, "Redis", tt.fipsEnabled)
			if tt.useTLS && expectedGroups != "" {
				assert.Equal(t, expectedGroups, capturedVars["TLSGroups"])
			} else {
				assert.Empty(t, capturedVars["TLSGroups"])
			}
			expectedProtocol := RedisTLSProtocolVersionString(tt.centralTLSConfigProfile.MinVersion)
			if tt.useTLS && expectedProtocol != "" {
				assert.Equal(t, expectedProtocol, capturedVars["TLSProtocols"])
			} else {
				assert.Empty(t, capturedVars["TLSProtocols"])
			}
		})
	}
}
