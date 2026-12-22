package vmdistributed

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"

	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/k8stools"
)

func TestGetZones(t *testing.T) {
	type opts struct {
		cr                *vmv1alpha1.VMDistributed
		validate          func(*vmv1alpha1.VMDistributed, *zones)
		predefinedObjects []runtime.Object
	}
	f := func(o opts) {
		t.Helper()
		rclient := k8stools.GetTestClientWithObjects(o.predefinedObjects)
		ctx := context.Background()
		got, err := getZones(ctx, rclient, o.cr)
		assert.NoError(t, err)
		assert.Len(t, got.backends, len(o.cr.Spec.Zones))
		assert.Len(t, got.vmagents, len(o.cr.Spec.Zones))
		o.validate(o.cr, got)
	}

	// override cluster version
	f(opts{
		cr: &vmv1alpha1.VMDistributed{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "ns",
			},
			Spec: vmv1alpha1.VMDistributedSpec{
				ZoneCommon: vmv1alpha1.VMDistributedZoneCommon{
					VMCluster: vmv1alpha1.VMDistributedZoneCluster{
						Spec: vmv1beta1.VMClusterSpec{
							ClusterVersion: "v0.2.0",
						},
					},
				},
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						VMCluster: vmv1alpha1.VMDistributedZoneCluster{
							Name: "external",
						},
					},
					{
						VMCluster: vmv1alpha1.VMDistributedZoneCluster{
							Name: "inline",
							Spec: vmv1beta1.VMClusterSpec{
								ClusterVersion: "v0.1.0",
							},
						},
					},
				},
			},
		},
		validate: func(cr *vmv1alpha1.VMDistributed, zs *zones) {
			clusters := zs.clusterObjects()
			assert.Equal(t, "external", clusters[0].Name)
			assert.Equal(t, "inline", clusters[1].Name)
			assert.Equal(t, cr.Spec.Zones[1].VMCluster.Spec.ClusterVersion, clusters[1].Spec.ClusterVersion)
			assert.Equal(t, cr.Spec.ZoneCommon.VMCluster.Spec.ClusterVersion, clusters[0].Spec.ClusterVersion)
		},
	})

	// add component specs from common
	f(opts{
		cr: &vmv1alpha1.VMDistributed{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "ns",
			},
			Spec: vmv1alpha1.VMDistributedSpec{
				ZoneCommon: vmv1alpha1.VMDistributedZoneCommon{
					VMCluster: vmv1alpha1.VMDistributedZoneCluster{
						Spec: vmv1beta1.VMClusterSpec{
							ClusterVersion: "v0.2.0",
							VMStorage: &vmv1beta1.VMStorage{
								VMInsertPort: "9999",
							},
						},
					},
				},
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						VMCluster: vmv1alpha1.VMDistributedZoneCluster{
							Name: "external",
						},
					},
					{
						VMCluster: vmv1alpha1.VMDistributedZoneCluster{
							Name: "inline",
							Spec: vmv1beta1.VMClusterSpec{
								ClusterVersion: "v0.1.0",
							},
						},
					},
				},
			},
		},
		validate: func(cr *vmv1alpha1.VMDistributed, zs *zones) {
			clusters := zs.clusterObjects()
			assert.NotNil(t, clusters[0].Spec.VMStorage)
			assert.Equal(t, cr.Spec.ZoneCommon.VMCluster.Spec.VMStorage.VMInsertPort, clusters[0].Spec.VMStorage.VMInsertPort)
		},
	})

	// zones with a new VMSingle are sorted before zones with an existing one, regardless of traffic mode
	f(opts{
		cr: &vmv1alpha1.VMDistributed{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "dist",
				Namespace: "ns",
			},
			Spec: vmv1alpha1.VMDistributedSpec{
				BackendType: vmv1alpha1.VMDistributedBackendTypeVMSingle,
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						Name:        "zone-a",
						TrafficMode: vmv1alpha1.VMDistributedTrafficModeMaintenance,
					},
					{
						Name:        "zone-b",
						TrafficMode: vmv1alpha1.VMDistributedTrafficModeReadWrite,
					},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			// zone-a VMSingle already exists (non-zero CreationTimestamp)
			&vmv1beta1.VMSingle{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "dist-zone-a",
					Namespace:         "ns",
					CreationTimestamp: metav1.Now(),
				},
			},
			// zone-b VMSingle does not exist yet (will be created by operator)
		},
		validate: func(cr *vmv1alpha1.VMDistributed, zs *zones) {
			// After sorting: zone-b (zero TS, new) sorts before zone-a (existing).
			assert.Equal(t, "dist-zone-b", zs.backends[0].obj.GetName())
			assert.True(t, zs.backends[0].obj.GetCreationTimestamp().Time.IsZero(), "zone-b VMSingle must be new")
			assert.Equal(t, "dist-zone-a", zs.backends[1].obj.GetName())
			assert.False(t, zs.backends[1].obj.GetCreationTimestamp().Time.IsZero(), "zone-a VMSingle must exist")
		},
	})

	// use VMSingle as zone backend (backendType=VMSingle applies to all zones)
	f(opts{
		cr: &vmv1alpha1.VMDistributed{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "dist",
				Namespace: "ns",
			},
			Spec: vmv1alpha1.VMDistributedSpec{
				BackendType: vmv1alpha1.VMDistributedBackendTypeVMSingle,
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						Name: "zone-a",
					},
					{
						Name: "zone-b",
						VMSingle: &vmv1alpha1.VMDistributedZoneSingle{
							Spec: &vmv1beta1.VMSingleSpec{
								RetentionPeriod: "14d",
							},
						},
					},
				},
			},
		},
		validate: func(cr *vmv1alpha1.VMDistributed, zs *zones) {
			singles := zs.singleObjects()
			assert.Equal(t, "dist-zone-a", singles[0].Name)
			assert.Equal(t, "dist-zone-b", singles[1].Name)
			assert.Equal(t, "14d", singles[1].Spec.RetentionPeriod)
			assert.Equal(t, singles[1].GetRemoteWriteURL(), zs.vmagents[0].Spec.RemoteWrite[1].URL)
		},
	})
}

// A VMAgent whose shardCount was server-defaulted must not be perpetually reported as changed.
func TestGetZones_PreservesExistingShardCount(t *testing.T) {
	ctx := context.Background()
	cr := &vmv1alpha1.VMDistributed{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "dist",
			Namespace: "ns",
		},
		Spec: vmv1alpha1.VMDistributedSpec{
			BackendType: vmv1alpha1.VMDistributedBackendTypeVMSingle,
			Zones: []vmv1alpha1.VMDistributedZone{
				{Name: "zone-a"},
			},
		},
	}

	rclient := k8stools.GetTestClientWithObjects(nil)
	zs1, err := getZones(ctx, rclient, cr)
	assert.NoError(t, err)

	// persist zs1's already-defaulted backend and agent so a second pass sees no changes
	// there either, isolating the check below to the VMAgent shardCount handling.
	persistedBackend := zs1.backends[0].obj.(*vmv1beta1.VMSingle).DeepCopy()
	persistedBackend.ResourceVersion = ""
	persistedAgent := zs1.vmagents[0].DeepCopy()
	persistedAgent.Spec.ShardCount = ptr.To[int32](1)
	persistedAgent.ResourceVersion = ""

	rclient2 := k8stools.GetTestClientWithObjects([]runtime.Object{persistedBackend, persistedAgent})
	zs2, err := getZones(ctx, rclient2, cr)
	assert.NoError(t, err)

	assert.False(t, zs2.hasChanges(0), "defaulted shardCount must not be reported as a spec change")
	assert.Equal(t, ptr.To[int32](1), zs2.vmagents[0].Spec.ShardCount, "existing shardCount must be preserved, not reset to nil")
}

func TestWaitForEmptyPQ(t *testing.T) {
	const queueMetrics = `vm_persistentqueue_bytes_pending{path="/tmp/vmagent-remotewrite-data/persistent-queue/1_A8B2BF7E0893847A", name="1:secret-url"} %d
vm_persistentqueue_bytes_pending{path="/tmp/vmagent-remotewrite-data/persistent-queue/2_0123456789ABCDEF", name="2:secret-url"} 100
`

	type opts struct {
		handler  http.HandlerFunc
		timeout  time.Duration
		validate func()
		errMsg   string
		prevSpec *vmv1beta1.VMAgentSpec
	}

	f := func(o opts) {
		t.Helper()
		mux := http.NewServeMux()
		mux.HandleFunc("/metrics", o.handler)
		ts := httptest.NewServer(mux)
		defer ts.Close()
		tsURL, err := url.Parse(ts.URL)
		assert.NoError(t, err)
		tsHost, tsPortStr, err := net.SplitHostPort(tsURL.Host)
		if err != nil {
			assert.NoError(t, err)
		}
		tsPort, err := strconv.ParseInt(tsPortStr, 10, 32)
		if err != nil {
			assert.NoError(t, err)
		}
		objMeta := metav1.ObjectMeta{
			Name:              "test",
			Namespace:         "default",
			CreationTimestamp: metav1.Now(),
		}
		vmAgent := &vmv1beta1.VMAgent{
			ObjectMeta: objMeta,
			Status: vmv1beta1.VMAgentStatus{
				StatusMetadata: vmv1beta1.StatusMetadata{
					UpdateStatus: vmv1beta1.UpdateStatusOperational,
				},
			},
		}
		endpointSlice := discoveryv1.EndpointSlice{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "random-endpoint-name",
				Namespace: vmAgent.GetNamespace(),
				Labels:    map[string]string{discoveryv1.LabelServiceName: vmAgent.PrefixedName()},
			},
			Endpoints: []discoveryv1.Endpoint{
				{
					Addresses: []string{tsHost},
					Conditions: discoveryv1.EndpointConditions{
						Ready: ptr.To(true),
					},
				},
			},
			Ports: []discoveryv1.EndpointPort{
				{
					Name: ptr.To("http"),
					Port: ptr.To[int32](int32(tsPort)),
				},
			},
		}

		rclient := k8stools.GetTestClientWithObjects([]runtime.Object{
			&endpointSlice,
		})

		backend := &vmv1beta1.VMCluster{
			ObjectMeta: objMeta,
			Spec:       vmv1beta1.VMClusterSpec{VMInsert: &vmv1beta1.VMInsert{}},
		}
		zs := &zones{
			httpClient: &http.Client{
				Timeout: httpTimeout,
			},
			vmagents: []*vmv1beta1.VMAgent{vmAgent},
			backends: []vmBackend{{obj: backend}},
		}
		zs.prevAgentSpecs = []*vmv1beta1.VMAgentSpec{o.prevSpec}

		ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
		defer cancel()

		zs.waitForEmptyPQ(ctx, rclient, 1*time.Second, 0)
		err = ctx.Err()
		if len(o.errMsg) > 0 {
			assert.Error(t, err)
			assert.Contains(t, err.Error(), o.errMsg)
		} else {
			assert.NoError(t, err)
		}
		if o.validate != nil {
			o.validate()
		}
	}

	// VMAgent metrics return zero
	f(opts{
		handler: func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, queueMetrics, 0)
		},
		timeout: time.Second,
	})

	// VMAgent metrics return non-zero then zero
	var callCount int
	var mu sync.Mutex
	value := 100
	f(opts{
		handler: func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintf(w, queueMetrics, value)
			callCount++
			value = 0
		},
		timeout: 4 * time.Second,
		validate: func() {
			mu.Lock()
			defer mu.Unlock()
			assert.Greater(t, callCount, 1)
		},
	})

	// VMAgent metrics timeout
	f(opts{
		handler: func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(2 * time.Second) // Simulate a long response
			fmt.Fprintf(w, queueMetrics, 0)
		},
		timeout: 500 * time.Millisecond,
		errMsg:  "context deadline exceeded",
	})

	// -remoteWrite.queuePath is changed
	backendURL := (&vmv1beta1.VMCluster{
		ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"},
		Spec:       vmv1beta1.VMClusterSpec{VMInsert: &vmv1beta1.VMInsert{}},
	}).GetRemoteWriteURL()
	callCount, value = 0, 100
	f(opts{
		handler: func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintf(w, "vm_persistentqueue_bytes_pending{path=\"/data/old\", name=\"1:secret-url\"} %d\n", value)
			callCount++
			value = 0
		},
		timeout: 4 * time.Second,
		prevSpec: &vmv1beta1.VMAgentSpec{
			RemoteWrite: []vmv1beta1.VMAgentRemoteWriteSpec{{URL: backendURL}},
			ExtraArgs:   map[string]string{"remoteWrite.queuePath": "/data/old"},
		},
		validate: func() {
			mu.Lock()
			defer mu.Unlock()
			assert.Greater(t, callCount, 1)
		},
	})
}

func TestNeedsDrainBeforeRestore(t *testing.T) {
	type opts struct {
		// zones present in VMAuth
		routed      []int
		skipVMAuth  bool
		disabled    bool
		hasChanges  []bool
		trafficMode vmv1alpha1.VMDistributedTrafficMode
		want        bool
	}
	f := func(o opts) {
		t.Helper()
		cr := &vmv1alpha1.VMDistributed{ObjectMeta: metav1.ObjectMeta{Name: "dist", Namespace: "default"}}
		cr.Spec.VMAuth.Enabled = ptr.To(!o.disabled)
		zs := &zones{
			backendChanges: []bool{false, false},
			agentChanges:   []bool{false, false},
			trafficModes:   []vmv1alpha1.VMDistributedTrafficMode{o.trafficMode, ""},
		}
		if o.hasChanges != nil {
			zs.backendChanges = o.hasChanges
		}
		for _, name := range []string{"zone-a", "zone-b"} {
			meta := metav1.ObjectMeta{
				Name:              name,
				Namespace:         "default",
				CreationTimestamp: metav1.Now(),
				OwnerReferences:   []metav1.OwnerReference{cr.AsOwner()},
			}
			zs.vmagents = append(zs.vmagents, &vmv1beta1.VMAgent{ObjectMeta: meta})
			zs.backends = append(zs.backends, vmBackend{obj: &vmv1beta1.VMCluster{ObjectMeta: meta}})
		}
		var objects []runtime.Object
		if !o.skipVMAuth && !o.disabled {
			var excluded []zoneExclusion
			for i := range zs.backends {
				if !slices.Contains(o.routed, i) {
					excluded = append(excluded, zoneExclusion{idx: i, read: true, write: true})
				}
			}
			objects = append(objects, buildVMAuthLB(cr, zs, excluded...))
		}
		got, err := zs.needsDrainBeforeRestore(context.Background(), k8stools.GetTestClientWithObjects(objects), cr)
		assert.NoError(t, err)
		assert.Equal(t, o.want, got)
	}

	// no changes, all zones receive traffic
	f(opts{routed: []int{0, 1}})

	// zone was excluded by the previous unfinished rollout
	f(opts{routed: []int{1}, want: true})

	// all zones were excluded
	f(opts{want: true})

	// zone has changes
	f(opts{routed: []int{0, 1}, hasChanges: []bool{false, true}, want: true})

	// zone is excluded by the traffic mode
	f(opts{routed: []int{0, 1}, trafficMode: vmv1alpha1.VMDistributedTrafficModeMaintenance})

	// VMAuth doesn't exist, it must be created without waiting
	f(opts{skipVMAuth: true})

	// VMAuth doesn't exist and zone has changes
	f(opts{skipVMAuth: true, hasChanges: []bool{false, true}, want: true})

	// VMAuth is disabled
	f(opts{disabled: true})
}

func TestZonesSorting(t *testing.T) {
	now := metav1.Now()

	type opts struct {
		clusters       []*vmv1beta1.VMCluster
		backendChanges []bool
		agentChanges   []bool
		wantNames      []string
		validate       func(*zones)
	}

	f := func(o opts) {
		t.Helper()
		zs := &zones{
			backends:       make([]vmBackend, len(o.clusters)),
			vmagents:       make([]*vmv1beta1.VMAgent, len(o.clusters)),
			backendChanges: make([]bool, len(o.clusters)),
			agentChanges:   make([]bool, len(o.clusters)),
			trafficModes:   make([]vmv1alpha1.VMDistributedTrafficMode, len(o.clusters)),
		}
		zs.prevAgentSpecs = make([]*vmv1beta1.VMAgentSpec, len(o.clusters))
		for i, c := range o.clusters {
			zs.backends[i] = vmBackend{obj: c}
			zs.vmagents[i] = &vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{Name: c.Name},
			}
		}
		if o.backendChanges != nil {
			zs.backendChanges = o.backendChanges
		}
		if o.agentChanges != nil {
			zs.agentChanges = o.agentChanges
		}
		sort.Sort(zs)
		names := make([]string, len(zs.backends))
		for i, b := range zs.backends {
			names[i] = b.obj.GetName()
		}
		assert.Equal(t, o.wantNames, names)
		if o.validate != nil {
			o.validate(zs)
		}
	}

	// failed zones sort before operational
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-a", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational}},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-b", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusFailed}},
			},
		},
		wantNames: []string{"zone-b", "zone-a"},
	})

	// failed and expanding zones are both non-operational: fall through to next criteria (name)
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-b", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusFailed}},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-a", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusExpanding}},
			},
		},
		wantNames: []string{"zone-a", "zone-b"},
	})

	// expanding zones sort before operational
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-a", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational}},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-b", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusExpanding}},
			},
		},
		wantNames: []string{"zone-b", "zone-a"},
	})

	// new zones (zero CreationTimestamp) sort before existing
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-existing", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational}},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-new"},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational}},
			},
		},
		wantNames: []string{"zone-new", "zone-existing"},
	})

	// higher observedGeneration sorts first
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-low-gen", CreationTimestamp: now},
				Status: vmv1beta1.VMClusterStatus{
					StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational, ObservedGeneration: 1},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-high-gen", CreationTimestamp: now},
				Status: vmv1beta1.VMClusterStatus{
					StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational, ObservedGeneration: 5},
				},
			},
		},
		wantNames: []string{"zone-high-gen", "zone-low-gen"},
	})

	// equal status and generation sorts by name ascending
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-b", CreationTimestamp: now},
				Status: vmv1beta1.VMClusterStatus{
					StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational, ObservedGeneration: 3},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-a", CreationTimestamp: now},
				Status: vmv1beta1.VMClusterStatus{
					StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational, ObservedGeneration: 3},
				},
			},
		},
		wantNames: []string{"zone-a", "zone-b"},
	})

	// priority order: status > zero-timestamp > generation > name
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-operational-gen1", CreationTimestamp: now},
				Status: vmv1beta1.VMClusterStatus{
					StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational, ObservedGeneration: 1},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-operational-gen5", CreationTimestamp: now},
				Status: vmv1beta1.VMClusterStatus{
					StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational, ObservedGeneration: 5},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-new"},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational}},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-failed", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusFailed}},
			},
		},
		wantNames: []string{"zone-failed", "zone-new", "zone-operational-gen5", "zone-operational-gen1"},
	})

	// swap keeps vmagents and changes in sync
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-b", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational}},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-a", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational}},
			},
		},
		backendChanges: []bool{true, false},
		agentChanges:   []bool{false, true},
		wantNames:      []string{"zone-a", "zone-b"},
		validate: func(zs *zones) {
			assert.Equal(t, zs.backends[0].obj.GetName(), zs.vmagents[0].Name)
			assert.Equal(t, zs.backends[1].obj.GetName(), zs.vmagents[1].Name)
			assert.False(t, zs.backendChanges[0])
			assert.True(t, zs.backendChanges[1])
			assert.True(t, zs.agentChanges[0])
			assert.False(t, zs.agentChanges[1])
		},
	})

}
