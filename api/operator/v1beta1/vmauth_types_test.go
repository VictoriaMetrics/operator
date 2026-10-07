package v1beta1

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"gopkg.in/yaml.v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
)

func TestVMAuthValidate(t *testing.T) {
	type opts struct {
		src     string
		wantErr string
	}
	f := func(o opts) {
		t.Helper()
		var amc VMAuth
		assert.NoError(t, yaml.Unmarshal([]byte(o.src), &amc))
		if len(o.wantErr) > 0 {
			assert.ErrorContains(t, amc.Validate(), o.wantErr)
		} else {
			assert.NoError(t, amc.Validate())
		}
	}

	// invalid ingress
	f(opts{
		src: `
apiVersion: v1
kind: VMAuth
metadata:
  name: must-fail
spec:
  ingress:
    tlsHosts:
      - host-1
      - host-2`,
		wantErr: `spec.ingress.tlsSecretName cannot be empty with non-empty spec.ingress.tlsHosts`,
	})

	// both configSecret and external config is defined at the same time
	f(opts{
		src: `
apiVersion: v1
kind: VMAuth
metadata:
  name: must-fail
spec:
  configSecret: some-value
  externalConfig:
    secretRef:
      key: secret
      name: access`,
		wantErr: `spec.configSecret and spec.externalConfig.secretRef cannot be used at the same time`,
	})

	// incorrect unauthorized access config, missing backends"
	f(opts{
		src: `
apiVersion: v1
kind: VMAuth
metadata:
  name: must-fail
spec:
  unauthorizedUserAccessSpec:
    default_url:
      - http://url-1`,
		wantErr: "incorrect cr.spec.UnauthorizedUserAccess syntax: at least one of `url_map`, `url_prefix`, `targetRefs` or `access_log` must be defined",
	})

	// incorrect unauthorized access config, bad metric_labels syntax
	f(opts{
		src: `
apiVersion: v1
kind: VMAuth
metadata:
  name: must-fail
spec:
  unauthorizedUserAccessSpec:
    metric_labels:
      124124asff: 12fsaf
    url_prefix: http://some-dst
    default_url:
      - http://url-1`,
		wantErr: `incorrect cr.spec.UnauthorizedUserAccess syntax: incorrect metricLabelName="124124asff", must match pattern="^[a-zA-Z_:.][a-zA-Z0-9_:.]*$"`,
	})

	// incorrect unauthorized access config url_map"
	f(opts{
		src: `
apiVersion: v1
kind: VMAuth
metadata:
  name: must-fail
spec:
  unauthorizedUserAccessSpec:
    metric_labels:
      label: 12fsaf-value
    url_map:
      - url_prefix: http://some-url
        src_paths: ["/path-1"]
      - url_prefix: http://some-url-2
    default_url:
      - http://url-1`,
		wantErr: `incorrect cr.spec.UnauthorizedUserAccess syntax: incorrect url_map at idx=1: incorrect url_map config at least of one src_paths,src_hosts,src_query_args or src_headers must be defined`,
	})

	// match_all without list in url_map
	f(opts{
		src: `
apiVersion: v1
kind: VMAuth
metadata:
  name: must-fail
spec:
  unauthorizedUserAccessSpec:
    url_map:
      - url_prefix: http://some-url
        src_paths: ["/path-1"]
        src_headers_match_all: true`,
		wantErr: `incorrect cr.spec.UnauthorizedUserAccess syntax: incorrect url_map at idx=0: src_headers_match_all cannot be used without src_headers`,
	})

	// match_all without list in unauthorizedAccessConfig
	f(opts{
		src: `
apiVersion: v1
kind: VMAuth
metadata:
  name: must-fail
spec:
  unauthorizedAccessConfig:
    - url_prefix: http://some-url
      src_paths: ["/path-1"]
      src_headers_match_all: true`,
		wantErr: `incorrect cr.spec.UnauthorizedAccessConfig: src_headers_match_all cannot be used without src_headers`,
	})

	// match_all with lists
	f(opts{
		src: `
apiVersion: v1
kind: VMAuth
metadata:
  name: must-pass
spec:
  unauthorizedUserAccessSpec:
    url_map:
      - url_prefix: http://some-url
        src_headers: ["AccountID: 1", "ProjectID: 2"]
        src_headers_match_all: true
        src_query_args: ["AccountID=1", "ProjectID=2"]
        src_query_args_match_all: true`,
	})

	// both unauthorizedUserAccessSpec and UnauthorizedUserAccess defined
	f(opts{
		src: `
apiVersion: v1
kind: VMAuth
metadata:
  name: must-fail
spec:
  unauthorizedAccessConfig:
    - url_prefix: http://some-url
      src_paths: ["/path-1"]
    - url_prefix: http://some-url-2
      src_paths: ["/path-1"]
  unauthorizedUserAccessSpec:
    metric_labels:
      label: 12fsaf-value
    url_map:
      - url_prefix: http://some-url
        src_paths: ["/path-1"]
    default_url:
      - http://url-1`,
		wantErr: "at most one option can be used `spec.unauthorizedAccessConfig` or `spec.unauthorizedUserAccessSpec`, got both",
	})

	// sso: issuer without a host cannot serve as an absolute OIDC issuer URL
	f(opts{
		src: `
apiVersion: v1
kind: VMAuth
metadata:
  name: must-fail
spec:
  sso:
    - src_host: 'sso\.example\.com'
      oidc:
        issuer: 'https:issuer'
        client_id: sso.example.com
        client_secret_ref:
          name: sso-secrets
          key: clientSecret
        cookie_secret_ref:
          name: sso-secrets
          key: cookieSecret`,
		wantErr: "incorrect cr.spec.sso[0]: oidc.issuer must be an absolute URL with a host",
	})

}

func TestVMAuthSSOConfigValidate(t *testing.T) {
	// valid entry must not error
	c := VMAuthSSOConfig{
		SrcHost: `sso\.example\.com`,
		OIDC: VMAuthSSOOIDC{
			Issuer:   "https://idp.example.com",
			ClientID: "sso.example.com",
			ClientSecretRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "sso-secrets"},
				Key:                  "clientSecret",
			},
			CookieSecretRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "sso-secrets"},
				Key:                  "cookieSecret",
			},
		},
	}
	assert.NoError(t, c.Validate())

	c.OIDC.AuthParams = map[string]string{"hd": "example.com", "prompt": "select_account"}
	assert.NoError(t, c.Validate())

	c.OIDC.AuthParams = map[string]string{"": "x"}
	assert.EqualError(t, c.Validate(), "oidc.auth_params must not contain empty keys")

	for _, k := range reservedSSOAuthParams {
		c.OIDC.AuthParams = map[string]string{k: "x"}
		assert.EqualError(t, c.Validate(), fmt.Sprintf("oidc.auth_params must not override %q; it is set by vmauth", k))
	}
}

func TestVMAuthValidateTargetRefsMatchAll(t *testing.T) {
	f := func(spec VMAuthSpec, wantErr string) {
		t.Helper()
		cr := VMAuth{Spec: spec}
		if len(wantErr) > 0 {
			assert.ErrorContains(t, cr.Validate(), wantErr)
		} else {
			assert.NoError(t, cr.Validate())
		}
	}

	// match_all without list in unauthorized targetRefs
	f(VMAuthSpec{
		UnauthorizedUserAccessSpec: &VMAuthUnauthorizedUserAccessSpec{
			TargetRefs: []TargetRef{{
				Static:       &StaticRef{URL: "http://some-url"},
				Paths:        []string{"/path-1"},
				URLMapCommon: URLMapCommon{SrcQueryArgsMatchAll: ptr.To(true)},
			}},
		},
	}, "targetRef validation failed: src_query_args_match_all cannot be used without src_query_args for unauthorized_user")

	// match_all without list in defaultTargetRefs
	f(VMAuthSpec{
		DefaultTargetRefs: []TargetRef{{
			Name:         "default-ref",
			Static:       &StaticRef{URL: "http://some-url"},
			URLMapCommon: URLMapCommon{SrcHeadersMatchAll: ptr.To(true)},
		}},
	}, "")
}

func TestVMAuth_PrefixedName(t *testing.T) {
	f := func(name string, omit bool, want string) {
		t.Helper()
		cr := &VMAuth{Spec: VMAuthSpec{UseLegacyNaming: omit}}
		cr.Name = name
		assert.Equal(t, want, cr.PrefixedName())
	}

	f("myapp", false, "vmauth-myapp")
	f("myapp", true, "myapp")
}

// TestVMAuth_IsUnmanaged is the VMAuth counterpart of TestVMAlert_IsUnmanaged.
func TestVMAuth_IsUnmanaged(t *testing.T) {
	f := func(cr VMAuth, want bool) {
		t.Helper()
		assert.Equal(t, want, cr.IsUnmanaged())
	}

	f(VMAuth{Spec: VMAuthSpec{SelectAllByDefault: true}}, false)
	f(VMAuth{}, true)
	f(VMAuth{
		Status: VMAuthStatus{ParsingSpecError: `json: unknown field "foo"`},
		Spec:   VMAuthSpec{SelectAllByDefault: true},
	}, false)
	f(VMAuth{
		Status: VMAuthStatus{ParsingSpecError: "some other unrelated parse failure"},
		Spec:   VMAuthSpec{SelectAllByDefault: true},
	}, true)
}
