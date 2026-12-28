package v1beta1

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestVMAlert_ValidateOk(t *testing.T) {
	f := func(spec VMAlertSpec) {
		t.Helper()
		cr := VMAlert{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-ok",
				Namespace: "default",
			},
			Spec: spec,
		}
		assert.NoError(t, cr.Validate())
	}
	f(VMAlertSpec{
		Datasource: VMAlertDatasourceSpec{URL: "http://some-url"},
		CommonAppsParams: CommonAppsParams{
			ExtraArgs: map[string]string{"notifier.blackhole": "true"},
		},
	})

	f(VMAlertSpec{
		Datasource: VMAlertDatasourceSpec{URL: "http://some-url"},
		Notifier: &VMAlertNotifierSpec{
			URL: "http://some",
		},
	})

	f(VMAlertSpec{
		Datasource: VMAlertDatasourceSpec{URL: "http://some-url"},
		Notifier: &VMAlertNotifierSpec{
			URL: "http://some",
		},

		Notifiers: []VMAlertNotifierSpec{
			{URL: "http://some-other"},
		},
	})

	f(VMAlertSpec{
		Datasource: VMAlertDatasourceSpec{URL: "http://some-url"},
		NotifierConfigRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "some-secret"},
			Key:                  "config.yaml",
		},
	})
}

func TestVMAlert_ValidateFail(t *testing.T) {
	f := func(spec VMAlertSpec) {
		t.Helper()
		cr := VMAlert{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-ok",
				Namespace: "default",
			},
			Spec: spec,
		}
		assert.Error(t, cr.Validate())
	}
	// no notifier config
	f(VMAlertSpec{Notifier: &VMAlertNotifierSpec{
		URL: "some-url",
	}})

	// notifier url is missing
	f(VMAlertSpec{
		Datasource: VMAlertDatasourceSpec{URL: "some-url"},
		Notifier:   &VMAlertNotifierSpec{},
	})

	// incorrect notifier url syntax
	f(VMAlertSpec{
		Datasource: VMAlertDatasourceSpec{URL: "some-url"},
		Notifier: &VMAlertNotifierSpec{
			URL: "httpps://some-Bad-Synax^$",
		},
	})

	// spec.notifier + spec.notifierConfig
	f(VMAlertSpec{
		Datasource: VMAlertDatasourceSpec{URL: "some-url"},
		Notifier: &VMAlertNotifierSpec{
			URL: "http://some",
		},
		NotifierConfigRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "some-secret"},
			Key:                  "config.yaml",
		},
	})

	// spec.notifiers + spec.notifierConfig
	f(VMAlertSpec{
		Datasource: VMAlertDatasourceSpec{URL: "some-url"},
		Notifiers: []VMAlertNotifierSpec{
			{URL: "http://some"},
		},
		NotifierConfigRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "some-secret"},
			Key:                  "config.yaml",
		},
	})
}

func TestVMAlert_PrefixedName(t *testing.T) {
	f := func(name string, omit bool, want string) {
		t.Helper()
		cr := &VMAlert{Spec: VMAlertSpec{UseLegacyNaming: omit}}
		cr.Name = name
		assert.Equal(t, want, cr.PrefixedName())
	}

	f("myapp", false, "vmalert-myapp")
	f("myapp", true, "myapp")
}

// TestVMAlert_IsUnmanaged: an unknown-fields-only ParsingSpecError (the operator's
// strict-unmarshal warning that every other ParsingSpecError check in the codebase treats
// as non-fatal) must not make an otherwise fully-configured VMAlert unmanaged, or rule
// selection silently never runs.
func TestVMAlert_IsUnmanaged(t *testing.T) {
	f := func(cr VMAlert, want bool) {
		t.Helper()
		assert.Equal(t, want, cr.IsUnmanaged())
	}

	f(VMAlert{Spec: VMAlertSpec{SelectAllByDefault: true}}, false)
	f(VMAlert{}, true)
	f(VMAlert{
		Status: VMAlertStatus{ParsingSpecError: `json: unknown field "foo"`},
		Spec:   VMAlertSpec{SelectAllByDefault: true},
	}, false)
	f(VMAlert{
		Status: VMAlertStatus{ParsingSpecError: "some other unrelated parse failure"},
		Spec:   VMAlertSpec{SelectAllByDefault: true},
	}, true)
}

func TestVMAlert_HasRemoteWriteConfigured(t *testing.T) {
	f := func(spec VMAlertSpec, want bool) {
		t.Helper()
		cr := &VMAlert{Spec: spec}
		assert.Equal(t, want, cr.HasRemoteWriteConfigured())
	}

	// not configured
	f(VMAlertSpec{}, false)

	// remoteRead only
	f(VMAlertSpec{RemoteRead: &VMAlertRemoteReadSpec{URL: "http://vmsingle:8428"}}, false)

	// unrelated args and envs
	f(VMAlertSpec{CommonAppsParams: CommonAppsParams{
		ExtraArgs: map[string]string{"remoteWrite.maxQueueSize": "10"},
		ExtraEnvs: []corev1.EnvVar{{Name: "TZ", Value: "UTC"}},
	}}, false)

	// spec.remoteWrite
	f(VMAlertSpec{RemoteWrite: &VMAlertRemoteWriteSpec{URL: "http://vmsingle:8428"}}, true)

	// extraArgs
	f(VMAlertSpec{CommonAppsParams: CommonAppsParams{
		ExtraArgs: map[string]string{"remoteWrite.url": "http://vmsingle:8428"},
	}}, true)

	// extraEnvs
	f(VMAlertSpec{CommonAppsParams: CommonAppsParams{
		ExtraEnvs: []corev1.EnvVar{{Name: "remoteWrite_url", Value: "http://vmsingle:8428"}},
	}}, true)

	// extraEnvs with envflag.prefix
	f(VMAlertSpec{CommonAppsParams: CommonAppsParams{
		ExtraArgs: map[string]string{"envflag.prefix": "VM_"},
		ExtraEnvs: []corev1.EnvVar{{Name: "VM_remoteWrite_url", Value: "http://vmsingle:8428"}},
	}}, true)

	// extraEnvsFrom content is unknown
	f(VMAlertSpec{CommonAppsParams: CommonAppsParams{
		ExtraEnvsFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{}}},
	}}, true)
}
