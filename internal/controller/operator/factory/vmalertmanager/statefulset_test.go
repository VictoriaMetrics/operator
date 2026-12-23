package vmalertmanager

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
)

func Test_addFeatureFlags(t *testing.T) {
	type opts struct {
		cr   *vmv1beta1.VMAlertmanager
		want []string
	}
	f := func(o opts) {
		t.Helper()
		assert.Equal(t, o.want, addFeatureFlags(nil, o.cr))
	}

	newCR := func(tag string, eventRecorder *vmv1beta1.VMAlertmanagerEventRecorder) *vmv1beta1.VMAlertmanager {
		return &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				CommonAppsParams: vmv1beta1.CommonAppsParams{
					Image: vmv1beta1.Image{Tag: tag},
				},
				EventRecorder: eventRecorder,
			},
		}
	}

	// version below utf8MinVersion, no eventRecorder: no flags
	f(opts{
		cr:   newCR("v0.27.0", nil),
		want: nil,
	})

	// version at utf8MinVersion, no eventRecorder: utf8-strict-mode only
	f(opts{
		cr:   newCR("v0.28.0", nil),
		want: []string{"--enable-feature=utf8-strict-mode"},
	})

	// eventRecorder configured, version below eventRecorderMinVersion: event-recorder must not
	// be emitted, since that alertmanager build doesn't understand the flag and would fail to start
	f(opts{
		cr:   newCR("v0.28.0", &vmv1beta1.VMAlertmanagerEventRecorder{StdoutOutput: true}),
		want: []string{"--enable-feature=utf8-strict-mode"},
	})

	// eventRecorder configured, version at eventRecorderMinVersion: both features
	f(opts{
		cr:   newCR("v0.33.0", &vmv1beta1.VMAlertmanagerEventRecorder{StdoutOutput: true}),
		want: []string{"--enable-feature=utf8-strict-mode,event-recorder"},
	})

	// unparseable tag, no eventRecorder: utf8-strict-mode cannot be determined, nothing is emitted
	f(opts{
		cr:   newCR("latest", nil),
		want: nil,
	})

	// unparseable tag with eventRecorder: treated as the newest version, so event-recorder is emitted
	f(opts{
		cr:   newCR("latest", &vmv1beta1.VMAlertmanagerEventRecorder{StdoutOutput: true}),
		want: []string{"--enable-feature=event-recorder"},
	})

	// prerelease of eventRecorderMinVersion
	f(opts{
		cr:   newCR("v0.33.0-rc.0", &vmv1beta1.VMAlertmanagerEventRecorder{StdoutOutput: true}),
		want: []string{"--enable-feature=utf8-strict-mode,event-recorder"},
	})
}

func Test_addClusterLabel(t *testing.T) {
	type opts struct {
		tag             string
		replicaCount    *int32
		additionalPeers []string
		extraArgs       map[string]string
		want            []string
	}
	f := func(o opts) {
		t.Helper()
		cr := &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "monitoring"},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				CommonAppsParams: vmv1beta1.CommonAppsParams{
					Image:        vmv1beta1.Image{Tag: o.tag},
					ReplicaCount: o.replicaCount,
					ExtraArgs:    o.extraArgs,
				},
				AdditionalPeers: o.additionalPeers,
			},
		}
		spec, err := makeStatefulSetSpec(cr)
		assert.NoError(t, err)
		var got []string
		for _, c := range spec.Template.Spec.Containers {
			if c.Name != "alertmanager" {
				continue
			}
			for _, arg := range c.Args {
				if strings.HasPrefix(arg, "--cluster.label=") {
					got = append(got, arg)
				}
			}
		}
		assert.Equal(t, o.want, got)
	}

	// multiple replicas, supported version: label is set
	f(opts{
		tag:          "v0.34.2",
		replicaCount: ptr.To[int32](2),
		want:         []string{"--cluster.label=monitoring/test-am"},
	})

	// first supported version
	f(opts{
		tag:          "v0.26.0",
		replicaCount: ptr.To[int32](2),
		want:         []string{"--cluster.label=monitoring/test-am"},
	})

	// unparseable tag is treated as the newest version
	f(opts{
		tag:          "latest",
		replicaCount: ptr.To[int32](3),
		want:         []string{"--cluster.label=monitoring/test-am"},
	})

	// version without --cluster.label support: flag would prevent alertmanager from starting
	f(opts{
		tag:          "v0.25.0",
		replicaCount: ptr.To[int32](2),
	})

	// single replica: gossip is disabled
	f(opts{
		tag:          "v0.34.2",
		replicaCount: ptr.To[int32](1),
	})

	// zero or unset replicas: no pods to gossip
	f(opts{
		tag:          "v0.34.2",
		replicaCount: ptr.To[int32](0),
	})
	f(opts{
		tag: "v0.34.2",
	})

	// additional peers may run without a label
	f(opts{
		tag:             "v0.34.2",
		replicaCount:    ptr.To[int32](2),
		additionalPeers: []string{"alertmanager-0.other:9094"},
	})

	// extraArgs overrides generated label
	f(opts{
		tag:          "v0.34.2",
		replicaCount: ptr.To[int32](2),
		extraArgs:    map[string]string{"cluster.label": "shared-cluster"},
		want:         []string{"--cluster.label=shared-cluster"},
	})

	// extraArgs with empty value disables label check
	f(opts{
		tag:          "v0.34.2",
		replicaCount: ptr.To[int32](2),
		extraArgs:    map[string]string{"cluster.label": ""},
		want:         []string{"--cluster.label="},
	})
}

func Test_addClusterPeerName(t *testing.T) {
	type opts struct {
		tag             string
		replicaCount    *int32
		extraArgs       map[string]string
		additionalPeers []string
		want            []string
		wantEnv         bool
	}
	f := func(o opts) {
		t.Helper()
		cr := &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "monitoring"},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				CommonAppsParams: vmv1beta1.CommonAppsParams{
					Image:        vmv1beta1.Image{Tag: o.tag},
					ReplicaCount: o.replicaCount,
					ExtraArgs:    o.extraArgs,
				},
				AdditionalPeers: o.additionalPeers,
			},
		}
		spec, err := makeStatefulSetSpec(cr)
		assert.NoError(t, err)
		var got []string
		var gotEnv bool
		for _, c := range spec.Template.Spec.Containers {
			if c.Name != "alertmanager" {
				continue
			}
			for _, arg := range c.Args {
				if strings.HasPrefix(arg, "--cluster.peer-name=") {
					got = append(got, arg)
				}
			}
			for _, e := range c.Env {
				if e.Name == "POD_NAME" {
					gotEnv = true
					assert.Equal(t, "metadata.name", e.ValueFrom.FieldRef.FieldPath)
				}
			}
		}
		assert.Equal(t, o.want, got)
		assert.Equal(t, o.wantEnv, gotEnv)
	}

	// multiple replicas, supported version: peer name is the pod name
	f(opts{
		tag:          "v0.35.0",
		replicaCount: ptr.To[int32](2),
		want:         []string{"--cluster.peer-name=$(POD_NAME)"},
		wantEnv:      true,
	})

	// first supported version
	f(opts{
		tag:          "v0.30.0",
		replicaCount: ptr.To[int32](3),
		want:         []string{"--cluster.peer-name=$(POD_NAME)"},
		wantEnv:      true,
	})

	// unparseable tag is treated as the newest version
	f(opts{
		tag:          "latest",
		replicaCount: ptr.To[int32](2),
		want:         []string{"--cluster.peer-name=$(POD_NAME)"},
		wantEnv:      true,
	})

	// version without --cluster.peer-name support: flag would prevent alertmanager from starting
	f(opts{
		tag:          "v0.29.0",
		replicaCount: ptr.To[int32](2),
	})

	// bare digest: the version is unknown, and an older one would fail to start with the flag
	f(opts{
		tag:          "sha256:" + strings.Repeat("a", 64),
		replicaCount: ptr.To[int32](2),
	})

	// digest pinned with a supported version tag
	f(opts{
		tag:          "v0.30.0@sha256:" + strings.Repeat("a", 64),
		replicaCount: ptr.To[int32](2),
		want:         []string{"--cluster.peer-name=$(POD_NAME)"},
		wantEnv:      true,
	})

	// digest pinned with an unsupported version tag
	f(opts{
		tag:          "v0.29.0@sha256:" + strings.Repeat("a", 64),
		replicaCount: ptr.To[int32](2),
	})

	// single replica: gossip is disabled
	f(opts{
		tag:          "v0.35.0",
		replicaCount: ptr.To[int32](1),
	})

	// additional peers: skipped like --cluster.label
	f(opts{
		tag:             "v0.35.0",
		replicaCount:    ptr.To[int32](2),
		additionalPeers: []string{"am-external-0.monitoring:9094"},
	})

	// extraArgs overrides generated peer name
	f(opts{
		tag:          "v0.35.0",
		replicaCount: ptr.To[int32](2),
		extraArgs:    map[string]string{"cluster.peer-name": "custom"},
		want:         []string{"--cluster.peer-name=custom"},
		wantEnv:      true,
	})
}

func Test_alertmanagerAtLeast(t *testing.T) {
	newCR := func(tag string) *vmv1beta1.VMAlertmanager {
		return &vmv1beta1.VMAlertmanager{
			Spec: vmv1beta1.VMAlertmanagerSpec{
				CommonAppsParams: vmv1beta1.CommonAppsParams{
					Image: vmv1beta1.Image{Tag: tag},
				},
			},
		}
	}

	assert.False(t, alertmanagerAtLeast(newCR("v0.32.0"), eventRecorderMinVersion))
	assert.True(t, alertmanagerAtLeast(newCR("v0.33.0"), eventRecorderMinVersion))
	assert.True(t, alertmanagerAtLeast(newCR("v0.34.1"), eventRecorderMinVersion))
	assert.True(t, alertmanagerAtLeast(newCR("v0.33.0-rc.0"), eventRecorderMinVersion), "prerelease must be compared by its release version")
	assert.True(t, alertmanagerAtLeast(newCR("v0.34.0@sha256:abc"), stdoutOutputMinVersion), "digest must be ignored")
	assert.False(t, alertmanagerAtLeast(newCR("v0.33.1"), stdoutOutputMinVersion))
	assert.True(t, alertmanagerAtLeast(newCR("latest"), stdoutOutputMinVersion), "unparseable tag must be treated as the newest version")
}
