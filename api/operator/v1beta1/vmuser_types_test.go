package v1beta1

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

func TestVMUser_Validate(t *testing.T) {
	f := func(cr *VMUser, wantErr bool) {
		t.Helper()
		if wantErr {
			assert.Error(t, cr.Validate())
		} else {
			assert.NoError(t, cr.Validate())
		}
	}

	// invalid auths
	f(&VMUser{
		Spec: VMUserSpec{
			Username:    ptr.To("user"),
			BearerToken: ptr.To("bearer"),
		},
	}, true)

	// invalid ref
	f(&VMUser{
		Spec: VMUserSpec{
			Username: ptr.To("some-user"),
			TargetRefs: []TargetRef{
				{
					CRD: &CRDRef{
						NamespacedName: NamespacedName{Name: "sm"},
					},
					Static: &StaticRef{URL: "some"},
				},
			},
		},
	}, true)

	// invalid ref wo targets
	f(&VMUser{
		Spec: VMUserSpec{
			Username: ptr.To("some-user"),
			TargetRefs: []TargetRef{
				{
					Paths: []string{"/some-path"},
				},
			},
		},
	}, true)

	// invalid ref crd, bad empty ns
	f(&VMUser{
		Spec: VMUserSpec{
			Username: ptr.To("some-user"),
			TargetRefs: []TargetRef{
				{
					CRD: &CRDRef{
						Kind: "VMSingle",
						NamespacedName: NamespacedName{
							Name:      "some-1",
							Namespace: "",
						},
					},
					Paths: []string{"/some-path"},
				},
			},
		},
	}, true)

	// incorrect password
	f(&VMUser{
		Spec: VMUserSpec{
			Username: ptr.To("some-user"),
			Password: ptr.To("some-password"),
			PasswordRef: &corev1.SecretKeySelector{
				Key: "some-key",
				LocalObjectReference: corev1.LocalObjectReference{
					Name: "some-name",
				},
			},
		},
	}, true)

	// headers match_all without list
	f(&VMUser{
		Spec: VMUserSpec{
			TargetRefs: []TargetRef{
				{
					Static:       &StaticRef{URL: "http://some-url"},
					Paths:        []string{"/targets"},
					URLMapCommon: URLMapCommon{SrcHeadersMatchAll: ptr.To(true)},
				},
			},
		},
	}, true)

	// query args match_all without list
	f(&VMUser{
		Spec: VMUserSpec{
			TargetRefs: []TargetRef{
				{
					Static:       &StaticRef{URL: "http://some-url"},
					Paths:        []string{"/targets"},
					URLMapCommon: URLMapCommon{SrcQueryArgsMatchAll: ptr.To(true)},
				},
			},
		},
	}, true)

	// explicit false without lists
	f(&VMUser{
		Spec: VMUserSpec{
			TargetRefs: []TargetRef{
				{
					Static: &StaticRef{URL: "http://some-url"},
					Paths:  []string{"/targets"},
					URLMapCommon: URLMapCommon{
						SrcHeadersMatchAll:   ptr.To(false),
						SrcQueryArgsMatchAll: ptr.To(false),
					},
				},
			},
		},
	}, false)

	// match_all with lists
	f(&VMUser{
		Spec: VMUserSpec{
			TargetRefs: []TargetRef{
				{
					Static: &StaticRef{URL: "http://some-url"},
					Paths:  []string{"/targets"},
					URLMapCommon: URLMapCommon{
						SrcHeaders:           []string{"AccountID: 1", "ProjectID: 2"},
						SrcHeadersMatchAll:   ptr.To(true),
						SrcQueryArgs:         []string{"AccountID=1", "ProjectID=2"},
						SrcQueryArgsMatchAll: ptr.To(true),
					},
				},
			},
		},
	}, false)

	// named ref, lists may come from defaultTargetRefs
	f(&VMUser{
		Spec: VMUserSpec{
			TargetRefs: []TargetRef{
				{
					Name:         "default-ref",
					URLMapCommon: URLMapCommon{SrcHeadersMatchAll: ptr.To(true)},
				},
			},
		},
	}, false)

	// correct crd target
	f(&VMUser{
		Spec: VMUserSpec{
			TargetRefs: []TargetRef{
				{
					CRD: &CRDRef{
						Kind: "VMSingle",
						NamespacedName: NamespacedName{
							Name:      "some-1",
							Namespace: "some-ns",
						},
					},
					Paths: []string{"/"},
				},
				{
					Static: &StaticRef{
						URL: "http://some-url",
					},
					Paths: []string{"/targets"},
				},
			},
		},
	}, false)
}

func TestVMUser_AsKey(t *testing.T) {
	f := func(cr *VMUser, hide bool, want string) {
		t.Helper()
		assert.Equal(t, want, cr.AsKey(hide))
	}

	// bearerToken
	f(&VMUser{
		ObjectMeta: metav1.ObjectMeta{Name: "user-1", Namespace: "ns"},
		Spec:       VMUserSpec{BearerToken: ptr.To("some-token")},
	}, false, "ns/bearerToken:some-token")

	// basicAuth with username
	f(&VMUser{
		ObjectMeta: metav1.ObjectMeta{Name: "user-1", Namespace: "ns"},
		Spec:       VMUserSpec{Username: ptr.To("some-user")},
	}, false, "ns/basicAuth:some-user")

	// basicAuth without username falls back to cr.Name
	f(&VMUser{
		ObjectMeta: metav1.ObjectMeta{Name: "user-1", Namespace: "ns"},
	}, false, "ns/basicAuth:user-1")

	// jwt users with different names must produce different keys
	f(&VMUser{
		ObjectMeta: metav1.ObjectMeta{Name: "awesome-team-logs-user", Namespace: "harbor"},
		Spec:       VMUserSpec{JWT: &VMUserJWT{}},
	}, false, "harbor/jwt:awesome-team-logs-user")

	f(&VMUser{
		ObjectMeta: metav1.ObjectMeta{Name: "custom-access-user", Namespace: "harbor"},
		Spec:       VMUserSpec{JWT: &VMUserJWT{}},
	}, false, "harbor/jwt:custom-access-user")

	// hide has no effect on jwt key, since it's based on the CR name, not a secret
	f(&VMUser{
		ObjectMeta: metav1.ObjectMeta{Name: "awesome-team-logs-user", Namespace: "harbor"},
		Spec:       VMUserSpec{JWT: &VMUserJWT{}},
	}, true, "harbor/jwt:awesome-team-logs-user")

	passwordRef := &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "client-a"},
		Key:                  "password",
	}

	// passwordRef is not loaded yet, secret reference must be a part of the key
	f(&VMUser{
		ObjectMeta: metav1.ObjectMeta{Name: "user-1", Namespace: "ns"},
		Spec:       VMUserSpec{Username: ptr.To("some-user"), PasswordRef: passwordRef},
	}, false, "ns/basicAuth:some-user:passwordRef:ns/client-a/password")

	// password loaded from passwordRef replaces secret reference
	f(&VMUser{
		ObjectMeta: metav1.ObjectMeta{Name: "user-1", Namespace: "ns"},
		Spec:       VMUserSpec{Username: ptr.To("some-user"), PasswordRef: passwordRef, Password: ptr.To("some-password")},
	}, false, "ns/basicAuth:some-user:some-password")

	// hide masks username and password
	f(&VMUser{
		ObjectMeta: metav1.ObjectMeta{Name: "user-1", Namespace: "ns"},
		Spec:       VMUserSpec{Username: ptr.To("some-user"), PasswordRef: passwordRef, Password: ptr.To("some-password")},
	}, true, "ns/basicAuth:*****:*****")
}

func TestVMUser_PrefixedName(t *testing.T) {
	f := func(name string, omit bool, want string) {
		t.Helper()
		cr := &VMUser{Spec: VMUserSpec{UseLegacyNaming: omit}}
		cr.Name = name
		assert.Equal(t, want, cr.PrefixedName())
	}

	f("myapp", false, "vmuser-myapp")
	f("myapp", true, "myapp")
}
