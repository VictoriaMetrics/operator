package vmdistributed

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
)

func newTestLBZones(vmAgents []*vmv1beta1.VMAgent, vmClusters []*vmv1beta1.VMCluster, vmSingles []*vmv1beta1.VMSingle) *zones {
	zs := &zones{vmagents: vmAgents}
	for _, c := range vmClusters {
		zs.backends = append(zs.backends, vmBackend{obj: c})
	}
	for _, s := range vmSingles {
		zs.backends = append(zs.backends, vmBackend{obj: s})
	}
	return zs
}

func TestVMBackendTargetRef(t *testing.T) {
	now := metav1.Now()
	owner := metav1.OwnerReference{
		APIVersion: "operator.victoriametrics.com/v1alpha1",
		Kind:       "VMDistributed",
		Name:       "test-dist",
	}
	makeCluster := func(name string, gen int64) *vmv1beta1.VMCluster {
		return &vmv1beta1.VMCluster{
			ObjectMeta: metav1.ObjectMeta{
				Name:              name,
				Namespace:         "ns",
				CreationTimestamp: now,
				OwnerReferences:   []metav1.OwnerReference{owner},
			},
			Status: vmv1beta1.VMClusterStatus{
				StatusMetadata: vmv1beta1.StatusMetadata{
					UpdateStatus:       vmv1beta1.UpdateStatusOperational,
					ObservedGeneration: gen,
				},
			},
		}
	}

	type opts struct {
		clusters      []*vmv1beta1.VMCluster
		excludeIds    []int
		deprioritized []bool
		wantNames     []string
	}

	f := func(o opts) {
		t.Helper()
		backends := make([]vmBackend, len(o.clusters))
		for i, c := range o.clusters {
			backends[i] = vmBackend{obj: c}
		}
		ref := vmBackendTargetRef(backends, o.deprioritized, "VMCluster/vmselect", []string{"/select/.+", "/admin/tenants", "/flags", "/metrics"}, &owner, o.excludeIds...)
		var gotNames []string
		for _, nsn := range ref.CRD.Objects {
			gotNames = append(gotNames, nsn.Name)
		}
		assert.Equal(t, o.wantNames, gotNames)
	}

	// sort by ObservedGeneration (oldest first)
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			makeCluster("zone-gen5", 5),
			makeCluster("zone-gen3", 3),
			makeCluster("zone-gen1", 1),
		},
		wantNames: []string{"zone-gen1", "zone-gen3", "zone-gen5"},
	})

	// skip excluded zone indexes
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			makeCluster("zone-gen5", 5),
			makeCluster("zone-gen3", 3),
			makeCluster("zone-gen1", 1),
		},
		excludeIds: []int{0},
		wantNames:  []string{"zone-gen1", "zone-gen3"},
	})

	// deprioritized zones go last
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			makeCluster("zone-gen5", 5),
			makeCluster("zone-gen3", 3),
			makeCluster("zone-gen1", 1),
		},
		deprioritized: []bool{false, false, true},
		wantNames:     []string{"zone-gen3", "zone-gen5", "zone-gen1"},
	})

	// several deprioritized zones keep their relative order
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			makeCluster("zone-gen5", 5),
			makeCluster("zone-gen3", 3),
			makeCluster("zone-gen1", 1),
		},
		deprioritized: []bool{true, false, true},
		wantNames:     []string{"zone-gen3", "zone-gen1", "zone-gen5"},
	})

	// excluded ids refer to the original indexes of deprioritized zones
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			makeCluster("zone-gen5", 5),
			makeCluster("zone-gen3", 3),
			makeCluster("zone-gen1", 1),
		},
		deprioritized: []bool{false, false, true},
		excludeIds:    []int{0},
		wantNames:     []string{"zone-gen3", "zone-gen1"},
	})

	// all zones are deprioritized
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			makeCluster("zone-gen5", 5),
			makeCluster("zone-gen3", 3),
			makeCluster("zone-gen1", 1),
		},
		deprioritized: []bool{true, true, true},
		wantNames:     []string{"zone-gen1", "zone-gen3", "zone-gen5"},
	})

	// clusters with zero CreationTimestamp (not yet created) are skipped
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			makeCluster("zone-gen5", 5),
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:            "zone-new",
					Namespace:       "ns",
					OwnerReferences: []metav1.OwnerReference{owner},
				},
			},
			makeCluster("zone-gen1", 1),
		},
		wantNames: []string{"zone-gen1", "zone-gen5"},
	})

	// clusters without owner reference are skipped
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			makeCluster("zone-gen5", 5),
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "zone-no-owner",
					Namespace:         "ns",
					CreationTimestamp: now,
				},
			},
			makeCluster("zone-gen1", 1),
		},
		wantNames: []string{"zone-gen1", "zone-gen5"},
	})
}

func TestBuildVMAuthLBZoneOrder(t *testing.T) {
	now := metav1.Now()

	cr := &vmv1alpha1.VMDistributed{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "operator.victoriametrics.com/v1alpha1",
			Kind:       "VMDistributed",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-dist",
			Namespace: "ns",
		},
		Spec: vmv1alpha1.VMDistributedSpec{
			VMAuth: vmv1alpha1.VMDistributedAuth{
				Enabled: ptr.To(true),
			},
		},
	}
	owner := cr.AsOwner()

	makeCluster := func(name string, gen int64) *vmv1beta1.VMCluster {
		return &vmv1beta1.VMCluster{
			ObjectMeta: metav1.ObjectMeta{
				Name:              name,
				Namespace:         "ns",
				CreationTimestamp: now,
				OwnerReferences:   []metav1.OwnerReference{owner},
			},
			Status: vmv1beta1.VMClusterStatus{
				StatusMetadata: vmv1beta1.StatusMetadata{
					ObservedGeneration: gen,
				},
			},
		}
	}
	makeAgent := func(name string) *vmv1beta1.VMAgent {
		return &vmv1beta1.VMAgent{
			ObjectMeta: metav1.ObjectMeta{
				Name:              name,
				Namespace:         "ns",
				CreationTimestamp: now,
				OwnerReferences:   []metav1.OwnerReference{owner},
			},
		}
	}

	type opts struct {
		clusters         []*vmv1beta1.VMCluster
		agents           []*vmv1beta1.VMAgent
		exclusions       []zoneExclusion
		wantClusterNames []string
		wantAgentNames   []string
	}

	f := func(o opts) {
		t.Helper()
		vmAuth := buildVMAuthLB(cr, newTestLBZones(o.agents, o.clusters, nil), o.exclusions...)
		assert.NotNil(t, vmAuth)
		assert.Len(t, vmAuth.Spec.DefaultTargetRefs, 2)

		writeRef, readRef := vmAuth.Spec.DefaultTargetRefs[0], vmAuth.Spec.DefaultTargetRefs[1]

		var gotClusterNames []string
		for _, nsn := range readRef.CRD.Objects {
			gotClusterNames = append(gotClusterNames, nsn.Name)
		}
		assert.Equal(t, o.wantClusterNames, gotClusterNames)

		var gotAgentNames []string
		for _, nsn := range writeRef.CRD.Objects {
			gotAgentNames = append(gotAgentNames, nsn.Name)
		}
		assert.Equal(t, o.wantAgentNames, gotAgentNames)
	}

	// clusters: oldest generations first
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			makeCluster("zone-gen5", 5),
			makeCluster("zone-gen3", 3),
			makeCluster("zone-gen1", 1),
		},
		agents: []*vmv1beta1.VMAgent{
			makeAgent("zone-gen5"),
			makeAgent("zone-gen3"),
			makeAgent("zone-gen1"),
		},
		wantClusterNames: []string{"zone-gen1", "zone-gen3", "zone-gen5"},
		wantAgentNames:   []string{"zone-gen5", "zone-gen3", "zone-gen1"},
	})

	clusters := []*vmv1beta1.VMCluster{
		makeCluster("zone-gen5", 5),
		makeCluster("zone-gen3", 3),
		makeCluster("zone-gen1", 1),
	}
	agents := []*vmv1beta1.VMAgent{
		makeAgent("zone-gen5"),
		makeAgent("zone-gen3"),
		makeAgent("zone-gen1"),
	}

	// exclude a zone from reads and writes
	f(opts{
		clusters:         clusters,
		agents:           agents,
		exclusions:       []zoneExclusion{{idx: 1, read: true, write: true}},
		wantClusterNames: []string{"zone-gen1", "zone-gen5"},
		wantAgentNames:   []string{"zone-gen5", "zone-gen1"},
	})

	// exclude a zone backend from reads only
	f(opts{
		clusters:         clusters,
		agents:           agents,
		exclusions:       []zoneExclusion{{idx: 1, read: true}},
		wantClusterNames: []string{"zone-gen1", "zone-gen5"},
		wantAgentNames:   []string{"zone-gen5", "zone-gen3", "zone-gen1"},
	})

	// exclude a zone VMAgent from writes only
	f(opts{
		clusters:         clusters,
		agents:           agents,
		exclusions:       []zoneExclusion{{idx: 1, write: true}},
		wantClusterNames: []string{"zone-gen1", "zone-gen3", "zone-gen5"},
		wantAgentNames:   []string{"zone-gen5", "zone-gen1"},
	})
}

func TestBuildVMAuthLBLaggingZones(t *testing.T) {
	now := metav1.Now()
	type opts struct {
		laggingZones *vmv1alpha1.VMDistributedLaggingZones
		lagging      []bool
		trafficModes []vmv1alpha1.VMDistributedTrafficMode
		wantRead     []string
		wantStatic   bool
		wantWrite    []string
	}
	f := func(o opts) {
		t.Helper()
		cr := &vmv1alpha1.VMDistributed{
			TypeMeta:   metav1.TypeMeta{APIVersion: "operator.victoriametrics.com/v1alpha1", Kind: "VMDistributed"},
			ObjectMeta: metav1.ObjectMeta{Name: "test-dist", Namespace: "ns"},
			Spec: vmv1alpha1.VMDistributedSpec{
				ZoneCommon: vmv1alpha1.VMDistributedZoneCommon{LaggingZones: o.laggingZones},
			},
		}
		owner := cr.AsOwner()
		meta := func(name string) metav1.ObjectMeta {
			return metav1.ObjectMeta{Name: name, Namespace: "ns", CreationTimestamp: now, OwnerReferences: []metav1.OwnerReference{owner}}
		}
		zs := newTestLBZones(
			[]*vmv1beta1.VMAgent{{ObjectMeta: meta("a")}, {ObjectMeta: meta("b")}, {ObjectMeta: meta("c")}},
			[]*vmv1beta1.VMCluster{{ObjectMeta: meta("a")}, {ObjectMeta: meta("b")}, {ObjectMeta: meta("c")}},
			nil,
		)
		zs.lagging = o.lagging
		zs.trafficModes = o.trafficModes
		vmAuth := buildVMAuthLB(cr, zs)
		assert.NotNil(t, vmAuth)
		names := func(ref vmv1beta1.TargetRef) []string {
			if ref.CRD == nil {
				return nil
			}
			var result []string
			for _, nsn := range ref.CRD.Objects {
				result = append(result, nsn.Name)
			}
			return result
		}
		write, read := vmAuth.Spec.DefaultTargetRefs[0], vmAuth.Spec.DefaultTargetRefs[1]
		assert.Equal(t, o.wantWrite, names(write))
		assert.Equal(t, o.wantRead, names(read))
		if o.wantStatic {
			assert.Equal(t, &vmv1beta1.StaticRef{URL: defaultStubAddr}, read.Static)
		} else {
			assert.Nil(t, read.Static)
		}
	}

	// disabled: lagging state is ignored
	f(opts{
		laggingZones: &vmv1alpha1.VMDistributedLaggingZones{Mode: vmv1alpha1.VMDistributedLaggingZonesModeExclude},
		lagging:      []bool{false, false, true},
		wantRead:     []string{"c", "b", "a"},
		wantWrite:    []string{"a", "b", "c"},
	})

	// deprioritize: lagging zone is moved to the end of the read list, writes are not affected
	f(opts{
		laggingZones: &vmv1alpha1.VMDistributedLaggingZones{Enabled: true, Mode: vmv1alpha1.VMDistributedLaggingZonesModeDeprioritize},
		lagging:      []bool{false, false, true},
		wantRead:     []string{"b", "a", "c"},
		wantWrite:    []string{"a", "b", "c"},
	})

	// deprioritize all zones
	f(opts{
		laggingZones: &vmv1alpha1.VMDistributedLaggingZones{Enabled: true, Mode: vmv1alpha1.VMDistributedLaggingZonesModeDeprioritize},
		lagging:      []bool{true, true, true},
		wantRead:     []string{"c", "b", "a"},
		wantWrite:    []string{"a", "b", "c"},
	})

	// deprioritize respects traffic modes
	f(opts{
		laggingZones: &vmv1alpha1.VMDistributedLaggingZones{Enabled: true, Mode: vmv1alpha1.VMDistributedLaggingZonesModeDeprioritize},
		lagging:      []bool{true, false, false},
		trafficModes: []vmv1alpha1.VMDistributedTrafficMode{
			vmv1alpha1.VMDistributedTrafficModeReadWrite,
			vmv1alpha1.VMDistributedTrafficModeReadWrite,
			vmv1alpha1.VMDistributedTrafficModeWriteOnly,
		},
		wantRead:  []string{"b", "a"},
		wantWrite: []string{"a", "b", "c"},
	})

	// exclude: lagging zone is removed from the read list, writes are not affected
	f(opts{
		laggingZones: &vmv1alpha1.VMDistributedLaggingZones{Enabled: true, Mode: vmv1alpha1.VMDistributedLaggingZonesModeExclude},
		lagging:      []bool{true, false, false},
		wantRead:     []string{"c", "b"},
		wantWrite:    []string{"a", "b", "c"},
	})

	// exclude all zones: reads are routed to the stub
	f(opts{
		laggingZones: &vmv1alpha1.VMDistributedLaggingZones{Enabled: true, Mode: vmv1alpha1.VMDistributedLaggingZonesModeExclude},
		lagging:      []bool{true, true, true},
		wantStatic:   true,
		wantWrite:    []string{"a", "b", "c"},
	})
}

func TestBuildVMAuthLBVMSingleBackend(t *testing.T) {
	now := metav1.Now()
	cr := &vmv1alpha1.VMDistributed{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "operator.victoriametrics.com/v1alpha1",
			Kind:       "VMDistributed",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-dist",
			Namespace: "ns",
		},
		Spec: vmv1alpha1.VMDistributedSpec{
			BackendType: vmv1alpha1.VMDistributedBackendTypeVMSingle,
		},
	}
	owner := cr.AsOwner()
	vmAuth := buildVMAuthLB(cr, newTestLBZones(
		[]*vmv1beta1.VMAgent{
			{ObjectMeta: metav1.ObjectMeta{Name: "agent-a", Namespace: "ns", CreationTimestamp: now, OwnerReferences: []metav1.OwnerReference{owner}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "agent-b", Namespace: "ns", CreationTimestamp: now, OwnerReferences: []metav1.OwnerReference{owner}}},
		},
		nil,
		[]*vmv1beta1.VMSingle{
			{ObjectMeta: metav1.ObjectMeta{Name: "single-a", Namespace: "ns", CreationTimestamp: now, OwnerReferences: []metav1.OwnerReference{owner}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "single-b", Namespace: "ns", CreationTimestamp: now, OwnerReferences: []metav1.OwnerReference{owner}}},
		},
	))

	assert.NotNil(t, vmAuth)
	assert.Len(t, vmAuth.Spec.DefaultTargetRefs, 2)
	assert.Equal(t, "write", vmAuth.Spec.DefaultTargetRefs[0].Name)
	assert.Equal(t, "VMAgent", vmAuth.Spec.DefaultTargetRefs[0].CRD.Kind)
	assert.Equal(t, "read", vmAuth.Spec.DefaultTargetRefs[1].Name)
	assert.Equal(t, "VMSingle", vmAuth.Spec.DefaultTargetRefs[1].CRD.Kind)
	assert.Equal(t, []vmv1beta1.NamespacedName{
		{Name: "single-b", Namespace: "ns"},
		{Name: "single-a", Namespace: "ns"},
	}, vmAuth.Spec.DefaultTargetRefs[1].CRD.Objects)
}

func TestBuildVMAuthLBForcesWaitForConfigReload(t *testing.T) {
	cr := &vmv1alpha1.VMDistributed{
		ObjectMeta: metav1.ObjectMeta{Name: "test-dist", Namespace: "ns"},
		Spec: vmv1alpha1.VMDistributedSpec{
			VMAuth: vmv1alpha1.VMDistributedAuth{
				Spec: vmv1beta1.VMAuthSpec{
					WaitForConfigReload: ptr.To(false),
				},
			},
		},
	}
	vmAuth := buildVMAuthLB(cr, &zones{})
	assert.NotNil(t, vmAuth)
	assert.Equal(t, ptr.To(true), vmAuth.Spec.WaitForConfigReload)
}
