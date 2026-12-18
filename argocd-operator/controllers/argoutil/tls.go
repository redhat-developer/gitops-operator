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
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	certmanagerv1 "github.com/cert-manager/cert-manager/pkg/apis/certmanager/v1"

	configv1 "github.com/openshift/api/config/v1"
	"github.com/openshift/library-go/pkg/crypto"

	"github.com/redhat-developer/gitops-operator/argocd-operator/common"
)

// NewPrivateKey returns randomly generated RSA private key.
func NewPrivateKey() (*rsa.PrivateKey, error) {
	return rsa.GenerateKey(rand.Reader, common.ArgoCDDefaultRSAKeySize)
}

// EncodePrivateKeyPEM encodes the given private key pem and returns bytes (base64).
func EncodePrivateKeyPEM(key *rsa.PrivateKey) []byte {
	return pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
}

// EncodeCertificatePEM encodes the given certificate pem and returns bytes (base64).
func EncodeCertificatePEM(cert *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: cert.Raw,
	})
}

// ParsePEMEncodedCert parses a certificate from the given pemdata
func ParsePEMEncodedCert(pemdata []byte) (*x509.Certificate, error) {
	decoded, _ := pem.Decode(pemdata)
	if decoded == nil {
		return nil, errors.New("no PEM data found")
	}
	return x509.ParseCertificate(decoded.Bytes)
}

// ParsePEMEncodedPrivateKey parses a private key from given pemdata
func ParsePEMEncodedPrivateKey(pemdata []byte) (*rsa.PrivateKey, error) {
	decoded, _ := pem.Decode(pemdata)
	if decoded == nil {
		return nil, errors.New("no PEM data found")
	}
	return x509.ParsePKCS1PrivateKey(decoded.Bytes)
}

// NewSelfSignedCACertificate returns a self-signed CA certificate based on given configuration and private key.
// The certificate has one-year lease.
func NewSelfSignedCACertificate(name string, key *rsa.PrivateKey) (*x509.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).SetInt64(math.MaxInt64))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		NotBefore:             now.UTC(),
		NotAfter:              now.Add(common.ArgoCDDuration365Days).UTC(),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		Subject:               pkix.Name{CommonName: fmt.Sprintf("argocd-operator@%s", name)},
	}
	certDERBytes, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(certDERBytes)
}

// NewSignedCertificate signs a certificate using the given private key, CA and returns a signed certificate.
// The certificate could be used for both client and server auth.
// The certificate has one-year lease.
func NewSignedCertificate(cfg *certmanagerv1.CertificateSpec, dnsNames []string, key *rsa.PrivateKey, caCert *x509.Certificate, caKey *rsa.PrivateKey) (*x509.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).SetInt64(math.MaxInt64))
	if err != nil {
		return nil, err
	}
	eku := []x509.ExtKeyUsage{}
	eku = append(eku, x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth)
	certTmpl := x509.Certificate{
		Subject: pkix.Name{
			CommonName:   cfg.CommonName,
			Organization: cfg.Subject.Organizations,
		},
		DNSNames:     dnsNames,
		SerialNumber: serial,
		NotBefore:    caCert.NotBefore,
		NotAfter:     time.Now().Add(common.ArgoCDDuration365Days).UTC(),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  eku,
	}
	certDERBytes, err := x509.CreateCertificate(rand.Reader, &certTmpl, caCert, key.Public(), caKey)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(certDERBytes)
}

// -------------------- Redis TLS Args --------------------

func TLSProtocolVersionString(v configv1.TLSProtocolVersion) string {
	switch v {
	case configv1.VersionTLS10:
		return "1.0"
	case configv1.VersionTLS11:
		return "1.1"
	case configv1.VersionTLS12:
		return "1.2"
	case configv1.VersionTLS13:
		return "1.3"
	default:
		return ""
	}
}

func RedisTLSProtocolVersionString(v configv1.TLSProtocolVersion) string {
	version := TLSProtocolVersionString(v)
	if version == "" {
		return ""
	}
	if version == "1.0" {
		return "TLSv1"
	}
	return "TLSv" + version
}

var (
	goSupportedIANACiphersCache map[string]struct{}
	goSupportedIANACiphersOnce  sync.Once
)

// goSupportedIANACiphers is built dynamically from Go's crypto/tls package,
// so it automatically tracks whatever cipher suites the Go runtime actually
// supports — no manual list to keep in sync as Go versions change.
// Only tls.CipherSuites() (secure suites) are included; InsecureCipherSuites()
// are intentionally excluded so weak ciphers are never accepted, even if Go
// is technically capable of negotiating them.
func goSupportedIANACiphers() map[string]struct{} {
	goSupportedIANACiphersOnce.Do(func() {
		goSupportedIANACiphersCache = make(map[string]struct{})
		for _, cs := range tls.CipherSuites() {
			goSupportedIANACiphersCache[cs.Name] = struct{}{}
		}
	})
	return goSupportedIANACiphersCache
}

// MapCipherSuites converts OpenSSL-style cipher names to their IANA
// equivalents (via library-go's canonical mapping), keeping only ciphers
// that Go's crypto/tls considers secure and can actually negotiate.
// TLS 1.3 ciphers are always included since Go negotiates them
// automatically and they aren't independently configurable.
func MapCipherSuites(names []string) []string {
	supported := goSupportedIANACiphers()
	// library-go does the OpenSSL -> IANA name translation for the whole batch
	ianaNames := crypto.OpenSSLToIANACipherSuites(names)
	out := make([]string, 0, len(ianaNames))
	for _, iana := range ianaNames {
		if _, ok := supported[iana]; !ok {
			continue
		}
		out = append(out, iana)
	}
	return out
}

// openShiftTLSGroupToGoCurve maps OpenShift TLSGroup names to crypto/tls CurveID
// String() values accepted by Go-based components (e.g. gitops-backend).
// Only OpenShift TLSGroups that have a matching crypto/tls CurveID are listed;
// pure-PQ CurveIDs such as MLKEM1024 are omitted because OpenShift has no TLSGroup for them.
var openShiftTLSGroupToGoCurve = map[configv1.TLSGroup]string{
	configv1.TLSGroupX25519:             tls.X25519.String(),
	configv1.TLSGroupSecP256r1:          tls.CurveP256.String(),
	configv1.TLSGroupSecP384r1:          tls.CurveP384.String(),
	configv1.TLSGroupSecP521r1:          tls.CurveP521.String(),
	configv1.TLSGroupX25519MLKEM768:     tls.X25519MLKEM768.String(),
	configv1.TLSGroupSecP256r1MLKEM768:  tls.SecP256r1MLKEM768.String(),
	configv1.TLSGroupSecP384r1MLKEM1024: tls.SecP384r1MLKEM1024.String(),
}

// MapOpenShiftTLSGroupsToGoCurves converts OpenShift TLS groups to a
// colon-separated list of Go crypto/tls curve names (e.g. CurveP256, X25519)
// for Go-based components (gitops-backend, argocd-agent principal, etc.).
// Callers that need a different separator (e.g. commas for the agent principal
// ARGOCD_PRINCIPAL_TLS_CURVE_PREFERENCES) should replace ":" as needed.
// Unsupported groups are skipped and logged. If groups is non-empty but none
// are supported by Go, an error is returned so callers do not treat an
// incompatible profile as an absent preference.
func MapOpenShiftTLSGroupsToGoCurves(groups []configv1.TLSGroup, component string) (string, error) {
	if len(groups) == 0 {
		return "", nil
	}
	names := make([]string, 0, len(groups))
	skipped := make([]configv1.TLSGroup, 0)
	for _, group := range groups {
		if name, ok := openShiftTLSGroupToGoCurve[group]; ok {
			names = append(names, name)
			continue
		}
		skipped = append(skipped, group)
	}
	if len(names) == 0 {
		return "", fmt.Errorf("TLS curve preference profile is incompatible with %s: none of the configured groups are supported by Go crypto/tls: %v", component, groups)
	}
	if len(skipped) > 0 {
		log.Info("skipping unsupported TLS curve preference groups", "component", component, "groups", skipped)
	}
	return strings.Join(names, ":"), nil
}

// openShiftTLSGroupToGoCurveID maps OpenShift TLSGroup names to numeric
// crypto/tls CurveID values accepted by gitops-promoter's
// --tls-curve-preferences flag. Kept in sync with openShiftTLSGroupToGoCurve.
var openShiftTLSGroupToGoCurveID = map[configv1.TLSGroup]tls.CurveID{
	configv1.TLSGroupX25519:             tls.X25519,
	configv1.TLSGroupSecP256r1:          tls.CurveP256,
	configv1.TLSGroupSecP384r1:          tls.CurveP384,
	configv1.TLSGroupSecP521r1:          tls.CurveP521,
	configv1.TLSGroupX25519MLKEM768:     tls.X25519MLKEM768,
	configv1.TLSGroupSecP256r1MLKEM768:  tls.SecP256r1MLKEM768,
	configv1.TLSGroupSecP384r1MLKEM1024: tls.SecP384r1MLKEM1024,
}

// MapOpenShiftTLSGroupsToGoCurveIDs converts OpenShift TLS groups to a
// comma-separated list of numeric Go crypto/tls CurveID values (e.g. "29,23,24")
// for components that accept Int32Slice CLI flags such as gitops-promoter.
// Unsupported groups are skipped and logged. If groups is non-empty but none
// are supported by Go, an error is returned so callers do not treat an
// incompatible profile as an absent preference.
func MapOpenShiftTLSGroupsToGoCurveIDs(groups []configv1.TLSGroup, component string) (string, error) {
	if len(groups) == 0 {
		return "", nil
	}
	ids := make([]string, 0, len(groups))
	skipped := make([]configv1.TLSGroup, 0)
	for _, group := range groups {
		if id, ok := openShiftTLSGroupToGoCurveID[group]; ok {
			ids = append(ids, strconv.FormatUint(uint64(id), 10))
			continue
		}
		skipped = append(skipped, group)
	}
	if len(ids) == 0 {
		return "", fmt.Errorf("TLS curve preference profile is incompatible with %s: none of the configured groups are supported by Go crypto/tls: %v", component, groups)
	}
	if len(skipped) > 0 {
		log.Info("skipping unsupported TLS curve preference groups", "component", component, "groups", skipped)
	}
	return strings.Join(ids, ","), nil
}

// supportedOpenSSLTLSGroups lists OpenShift TLS groups whose IANA names are
// accepted by OpenSSL 3.5+ (HAProxy alpine, Redis tls-groups, httpd
// SSLOpenSSLConfCmd Groups, etc.).
var supportedOpenSSLTLSGroups = map[configv1.TLSGroup]struct{}{
	configv1.TLSGroupX25519:             {},
	configv1.TLSGroupSecP256r1:          {},
	configv1.TLSGroupSecP384r1:          {},
	configv1.TLSGroupSecP521r1:          {},
	configv1.TLSGroupX25519MLKEM768:     {},
	configv1.TLSGroupSecP256r1MLKEM768:  {},
	configv1.TLSGroupSecP384r1MLKEM1024: {},
}

// openSSLFIPSCompliantTLSGroups lists OpenSSL TLS groups that remain usable when
// the host is in FIPS mode. Per RHEL OpenSSL (see Red Hat KB 7119430), only NIST
// curves and hybrids built on them work under the FIPS provider; X25519 and
// X25519MLKEM768 are rejected and cause httpd mod_ssl to fail with AH02407 when
// configured via SSLOpenSSLConfCmd Groups.
var openSSLFIPSCompliantTLSGroups = map[configv1.TLSGroup]struct{}{
	configv1.TLSGroupSecP256r1:          {},
	configv1.TLSGroupSecP384r1:          {},
	configv1.TLSGroupSecP521r1:          {},
	configv1.TLSGroupSecP256r1MLKEM768:  {},
	configv1.TLSGroupSecP384r1MLKEM1024: {},
}

// MapOpenShiftTLSGroupsToOpenSSL converts OpenShift TLS groups to a
// colon-separated OpenSSL Groups string. Unknown groups are skipped and logged.
// When fipsEnabled is true, groups that are not FIPS-compliant for OpenSSL are
// also skipped. component is included in the log message to identify the caller
// (e.g. "Redis HAProxy", "gitops-plugin httpd").
func MapOpenShiftTLSGroupsToOpenSSL(groups []configv1.TLSGroup, component string, fipsEnabled bool) string {
	if len(groups) == 0 {
		return ""
	}
	names := make([]string, 0, len(groups))
	skipped := make([]configv1.TLSGroup, 0)
	for _, group := range groups {
		if _, ok := supportedOpenSSLTLSGroups[group]; !ok {
			skipped = append(skipped, group)
			continue
		}
		if fipsEnabled {
			if _, ok := openSSLFIPSCompliantTLSGroups[group]; !ok {
				skipped = append(skipped, group)
				continue
			}
		}
		names = append(names, string(group))
	}
	if len(skipped) > 0 {
		log.Info("skipping unsupported TLS curve preference groups", "component", component, "fipsEnabled", fipsEnabled, "groups", skipped)
	}
	return strings.Join(names, ":")
}

func AgentTLSProtocolVersionString(v configv1.TLSProtocolVersion) string {
	version := TLSProtocolVersionString(v)
	//Agent will not support 1.0 tls version
	if version == "" || version == "1.0" {
		return ""
	}
	return "tls" + version
}
