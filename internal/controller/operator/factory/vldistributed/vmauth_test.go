package vldistributed

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/utils/ptr"

	vmv1 "github.com/VictoriaMetrics/operator/api/operator/v1"
	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
)

func newTestLBZones(vlAgents []*vmv1.VLAgent, vlClusters []*vmv1.VLCluster, vlSingles []*vmv1.VLSingle) *zones {
	zs := &zones{vlagents: vlAgents}
	for _, c := range vlClusters {
		zs.backends = append(zs.backends, vlBackend{obj: c})
	}
	for _, s := range vlSingles {
		zs.backends = append(zs.backends, vlBackend{obj: s})
	}
	return zs
}

func TestVLBackendTargetRef(t *testing.T) {
	now := metav1.Now()
	owner := metav1.OwnerReference{
		APIVersion: "operator.victoriametrics.com/v1alpha1",
		Kind:       "VLDistributed",
		Name:       "test-dist",
	}
	makeCluster := func(name string, gen int64) *vmv1.VLCluster {
		return &vmv1.VLCluster{
			ObjectMeta: metav1.ObjectMeta{
				Name:              name,
				Namespace:         "ns",
				CreationTimestamp: now,
				OwnerReferences:   []metav1.OwnerReference{owner},
			},
			Status: vmv1.VLClusterStatus{
				StatusMetadata: vmv1beta1.StatusMetadata{
					UpdateStatus:       vmv1beta1.UpdateStatusOperational,
					ObservedGeneration: gen,
				},
			},
		}
	}

	type opts struct {
		clusters   []*vmv1.VLCluster
		excludeIds []int
		wantNames  []string
	}

	f := func(o opts) {
		t.Helper()
		backends := make([]vlBackend, len(o.clusters))
		for i, c := range o.clusters {
			backends[i] = vlBackend{obj: c}
		}
		ref := vlBackendTargetRef(backends, "VLCluster/vlselect", []string{"/select/.+", "/flags", "/metrics"}, &owner, o.excludeIds...)
		var gotNames []string
		for _, nsn := range ref.CRD.Objects {
			gotNames = append(gotNames, nsn.Name)
		}
		assert.Equal(t, o.wantNames, gotNames)
	}

	// sort by ObservedGeneration (oldest first)
	f(opts{
		clusters: []*vmv1.VLCluster{
			makeCluster("zone-gen5", 5),
			makeCluster("zone-gen3", 3),
			makeCluster("zone-gen1", 1),
		},
		wantNames: []string{"zone-gen1", "zone-gen3", "zone-gen5"},
	})

	// skip excluded zone indexes
	f(opts{
		clusters: []*vmv1.VLCluster{
			makeCluster("zone-gen5", 5),
			makeCluster("zone-gen3", 3),
			makeCluster("zone-gen1", 1),
		},
		excludeIds: []int{0},
		wantNames:  []string{"zone-gen1", "zone-gen3"},
	})

	// clusters with zero CreationTimestamp (not yet created) are skipped
	f(opts{
		clusters: []*vmv1.VLCluster{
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
		clusters: []*vmv1.VLCluster{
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

	cr := &vmv1alpha1.VLDistributed{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "operator.victoriametrics.com/v1alpha1",
			Kind:       "VLDistributed",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-dist",
			Namespace: "ns",
		},
		Spec: vmv1alpha1.VLDistributedSpec{
			VMAuth: vmv1alpha1.VLDistributedAuth{
				Enabled: ptr.To(true),
			},
		},
	}
	owner := cr.AsOwner()

	makeCluster := func(name string, gen int64) *vmv1.VLCluster {
		return &vmv1.VLCluster{
			ObjectMeta: metav1.ObjectMeta{
				Name:              name,
				Namespace:         "ns",
				CreationTimestamp: now,
				OwnerReferences:   []metav1.OwnerReference{owner},
			},
			Status: vmv1.VLClusterStatus{
				StatusMetadata: vmv1beta1.StatusMetadata{
					ObservedGeneration: gen,
				},
			},
		}
	}
	makeAgent := func(name string) *vmv1.VLAgent {
		return &vmv1.VLAgent{
			ObjectMeta: metav1.ObjectMeta{
				Name:              name,
				Namespace:         "ns",
				CreationTimestamp: now,
				OwnerReferences:   []metav1.OwnerReference{owner},
			},
		}
	}

	type opts struct {
		clusters         []*vmv1.VLCluster
		agents           []*vmv1.VLAgent
		excludeIds       []int
		wantClusterNames []string
	}

	f := func(o opts) {
		t.Helper()
		vmAuth := buildVMAuthLB(cr, newTestLBZones(o.agents, o.clusters, nil), o.excludeIds...)
		assert.NotNil(t, vmAuth)
		assert.Len(t, vmAuth.Spec.DefaultTargetRefs, 2)

		readRef := vmAuth.Spec.DefaultTargetRefs[1]

		var gotClusterNames []string
		for _, nsn := range readRef.CRD.Objects {
			gotClusterNames = append(gotClusterNames, nsn.Name)
		}
		assert.Equal(t, o.wantClusterNames, gotClusterNames)
	}

	// clusters: oldest generations first
	f(opts{
		clusters: []*vmv1.VLCluster{
			makeCluster("zone-gen5", 5),
			makeCluster("zone-gen3", 3),
			makeCluster("zone-gen1", 1),
		},
		agents: []*vmv1.VLAgent{
			makeAgent("zone-gen5"),
			makeAgent("zone-gen3"),
			makeAgent("zone-gen1"),
		},
		wantClusterNames: []string{"zone-gen1", "zone-gen3", "zone-gen5"},
	})

	// exclude a zone
	f(opts{
		clusters: []*vmv1.VLCluster{
			makeCluster("zone-gen5", 5),
			makeCluster("zone-gen3", 3),
			makeCluster("zone-gen1", 1),
		},
		agents: []*vmv1.VLAgent{
			makeAgent("zone-gen5"),
			makeAgent("zone-gen3"),
			makeAgent("zone-gen1"),
		},
		excludeIds:       []int{1},
		wantClusterNames: []string{"zone-gen1", "zone-gen5"},
	})
}

func TestBuildVMAuthLBVLSingleBackend(t *testing.T) {
	now := metav1.Now()
	cr := &vmv1alpha1.VLDistributed{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "operator.victoriametrics.com/v1alpha1",
			Kind:       "VLDistributed",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-dist",
			Namespace: "ns",
		},
		Spec: vmv1alpha1.VLDistributedSpec{
			BackendType: vmv1alpha1.VLDistributedBackendTypeVLSingle,
		},
	}
	owner := cr.AsOwner()
	vmAuth := buildVMAuthLB(cr, newTestLBZones(
		[]*vmv1.VLAgent{
			{ObjectMeta: metav1.ObjectMeta{Name: "agent-a", Namespace: "ns", CreationTimestamp: now, OwnerReferences: []metav1.OwnerReference{owner}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "agent-b", Namespace: "ns", CreationTimestamp: now, OwnerReferences: []metav1.OwnerReference{owner}}},
		},
		nil,
		[]*vmv1.VLSingle{
			{ObjectMeta: metav1.ObjectMeta{Name: "single-a", Namespace: "ns", CreationTimestamp: now, OwnerReferences: []metav1.OwnerReference{owner}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "single-b", Namespace: "ns", CreationTimestamp: now, OwnerReferences: []metav1.OwnerReference{owner}}},
		},
	))

	assert.NotNil(t, vmAuth)
	assert.Len(t, vmAuth.Spec.DefaultTargetRefs, 2)
	assert.Equal(t, "write", vmAuth.Spec.DefaultTargetRefs[0].Name)
	assert.Equal(t, "VLAgent", vmAuth.Spec.DefaultTargetRefs[0].CRD.Kind)
	assert.Equal(t, "read", vmAuth.Spec.DefaultTargetRefs[1].Name)
	assert.Equal(t, "VLSingle", vmAuth.Spec.DefaultTargetRefs[1].CRD.Kind)
	assert.Equal(t, []vmv1beta1.NamespacedName{
		{Name: "single-b", Namespace: "ns"},
		{Name: "single-a", Namespace: "ns"},
	}, vmAuth.Spec.DefaultTargetRefs[1].CRD.Objects)
}

func TestBuildVMAuthLBStaleZones(t *testing.T) {
	now := metav1.Now()
	cr := &vmv1alpha1.VLDistributed{
		ObjectMeta: metav1.ObjectMeta{Name: "test-dist", Namespace: "ns"},
		Spec: vmv1alpha1.VLDistributedSpec{
			BackendType: vmv1alpha1.VLDistributedBackendTypeVLSingle,
		},
	}
	owner := cr.AsOwner()
	newSingle := func(name string) *vmv1.VLSingle {
		return &vmv1.VLSingle{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", CreationTimestamp: now, OwnerReferences: []metav1.OwnerReference{owner}}}
	}
	newAgent := func(name string) *vmv1.VLAgent {
		return &vmv1.VLAgent{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", CreationTimestamp: now, OwnerReferences: []metav1.OwnerReference{owner}}}
	}

	type opts struct {
		stale        []string
		uncreated    []string
		trafficModes []vmv1alpha1.DistributedTrafficMode
		excludeIds   []int
		wantRead     []string
		wantWrite    []string
	}
	f := func(o opts) {
		t.Helper()
		singles := []*vmv1.VLSingle{newSingle("single-a"), newSingle("single-b"), newSingle("single-c")}
		zs := newTestLBZones(
			[]*vmv1.VLAgent{newAgent("agent-a"), newAgent("agent-b"), newAgent("agent-c")},
			nil,
			singles,
		)
		zs.trafficModes = o.trafficModes
		for _, s := range singles {
			if slices.Contains(o.uncreated, s.Name) {
				s.CreationTimestamp = metav1.Time{}
			}
		}
		stale := sets.New[string]()
		for _, name := range o.stale {
			for _, s := range singles {
				if s.Name == name {
					stale.Insert(s.GetRemoteWriteURL())
				}
			}
		}
		zs.stale = func() sets.Set[string] { return stale }
		vmAuth := buildVMAuthLB(cr, zs, o.excludeIds...)
		assert.NotNil(t, vmAuth)
		names := func(ref vmv1beta1.TargetRef) []string {
			var result []string
			for _, nsn := range ref.CRD.Objects {
				result = append(result, nsn.Name)
			}
			return result
		}
		assert.ElementsMatch(t, o.wantWrite, names(vmAuth.Spec.DefaultTargetRefs[0]))
		assert.ElementsMatch(t, o.wantRead, names(vmAuth.Spec.DefaultTargetRefs[1]))
	}
	all := []string{"single-a", "single-b", "single-c"}
	allAgents := []string{"agent-a", "agent-b", "agent-c"}

	// no stale zones
	f(opts{wantRead: all, wantWrite: allAgents})

	// stale zone is excluded from reads only
	f(opts{stale: []string{"single-b"}, wantRead: []string{"single-a", "single-c"}, wantWrite: allAgents})

	// at least one zone stays readable
	f(opts{stale: all, wantRead: all, wantWrite: allAgents})

	// zones excluded by upgrade or traffic mode are not counted as readable
	f(opts{stale: []string{"single-a", "single-b"}, excludeIds: []int{2}, wantRead: []string{"single-a", "single-b"}, wantWrite: []string{"agent-a", "agent-b"}})

	// zones excluded by traffic mode are not re-added by the stale zones fallback
	rw, ro, wo := vmv1alpha1.DistributedTrafficModeReadWrite, vmv1alpha1.DistributedTrafficModeReadOnly, vmv1alpha1.DistributedTrafficModeWriteOnly
	f(opts{stale: []string{"single-a", "single-b"}, trafficModes: []vmv1alpha1.DistributedTrafficMode{rw, rw, wo}, wantRead: []string{"single-a", "single-b"}, wantWrite: allAgents})
	f(opts{stale: []string{"single-b"}, trafficModes: []vmv1alpha1.DistributedTrafficMode{ro, rw, rw}, wantRead: []string{"single-a", "single-c"}, wantWrite: []string{"agent-b", "agent-c"}})

	// zones, which are not created yet, are not counted as readable
	f(opts{stale: []string{"single-a"}, uncreated: []string{"single-b", "single-c"}, wantRead: []string{"single-a"}, wantWrite: allAgents})
	f(opts{stale: []string{"single-a"}, uncreated: []string{"single-c"}, wantRead: []string{"single-b"}, wantWrite: allAgents})
}
