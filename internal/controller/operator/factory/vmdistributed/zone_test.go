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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cespare/xxhash/v2"
	"github.com/stretchr/testify/assert"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"

	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/build"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/k8stools"
	"github.com/VictoriaMetrics/operator/internal/podutil"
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

func TestWaitForPendingAtOrBelow(t *testing.T) {
	const queueMetrics = `vm_persistentqueue_bytes_pending{path="/tmp/vmagent-remotewrite-data/persistent-queue/1_A8B2BF7E0893847A", name="1:secret-url"} %d
vm_persistentqueue_bytes_pending{path="/tmp/vmagent-remotewrite-data/persistent-queue/2_0123456789ABCDEF", name="2:secret-url"} 100
`

	type opts struct {
		handler   http.HandlerFunc
		timeout   time.Duration
		validate  func()
		errMsg    string
		prevSpec  *vmv1beta1.VMAgentSpec
		threshold int64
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

		zs.waitForPendingAtOrBelow(ctx, rclient, 1*time.Second, 0, o.threshold)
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

	// pending data at the threshold
	f(opts{
		handler: func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, queueMetrics, 100)
		},
		timeout:   time.Second,
		threshold: 100,
	})

	// pending data above the threshold
	f(opts{
		handler: func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, queueMetrics, 101)
		},
		timeout:   1500 * time.Millisecond,
		threshold: 100,
		errMsg:    "context deadline exceeded",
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
			names:          make([]string, len(o.clusters)),
			lagging:        make([]bool, len(o.clusters)),
		}
		zs.prevAgentSpecs = make([]*vmv1beta1.VMAgentSpec, len(o.clusters))
		for i, c := range o.clusters {
			zs.backends[i] = vmBackend{obj: c}
			zs.names[i] = c.Name
			zs.lagging[i] = strings.HasSuffix(c.Name, "-lagging")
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
		assert.Equal(t, o.wantNames, zs.names)
		for i, name := range zs.names {
			assert.Equal(t, strings.HasSuffix(name, "-lagging"), zs.lagging[i])
		}
		if o.validate != nil {
			o.validate(zs)
		}
	}

	// failed zones sort before operational, lagging state follows zones
	f(opts{
		clusters: []*vmv1beta1.VMCluster{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-a-lagging", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational}},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "zone-b", CreationTimestamp: now},
				Status:     vmv1beta1.VMClusterStatus{StatusMetadata: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusFailed}},
			},
		},
		wantNames: []string{"zone-b", "zone-a-lagging"},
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

func TestCheckLaggingZones(t *testing.T) {
	const mib = 1 << 20
	zoneNames := []string{"zone-a", "zone-b"}
	newCluster := func(name string) *vmv1beta1.VMCluster {
		return &vmv1beta1.VMCluster{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", CreationTimestamp: metav1.Now()},
			Spec:       vmv1beta1.VMClusterSpec{VMInsert: &vmv1beta1.VMInsert{}},
		}
	}
	backendURLs := make(map[string]string)
	for _, name := range zoneNames {
		backendURLs[name] = newCluster(name).GetRemoteWriteURL()
	}

	type opts struct {
		laggingZones *vmv1alpha1.VMDistributedLaggingZones
		prevLagging  []string
		// pending bytes per zone name reported by VMAgent of each zone, nil means VMAgent metrics are unavailable
		pending      map[string]map[string]float64
		wantLagging  []string
		wantChanged  bool
		wantZsMarked []bool
	}
	f := func(o opts) {
		t.Helper()
		var objects []runtime.Object
		zs := &zones{
			httpClient: &http.Client{Timeout: httpTimeout},
			names:      zoneNames,
			lagging:    make([]bool, len(zoneNames)),
		}
		cr := &vmv1alpha1.VMDistributed{
			ObjectMeta: metav1.ObjectMeta{Name: "dist", Namespace: "default"},
			Spec: vmv1alpha1.VMDistributedSpec{
				ZoneCommon: vmv1alpha1.VMDistributedZoneCommon{LaggingZones: o.laggingZones},
			},
			Status: vmv1alpha1.VMDistributedStatus{LaggingZones: o.prevLagging},
		}
		for _, name := range zoneNames {
			cr.Spec.Zones = append(cr.Spec.Zones, vmv1alpha1.VMDistributedZone{Name: name})
			zs.backends = append(zs.backends, vmBackend{obj: newCluster(name)})
			vmAgent := &vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", CreationTimestamp: metav1.Now()},
			}
			zs.vmagents = append(zs.vmagents, vmAgent)

			pending, ok := o.pending[name]
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if !ok {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				var lines []string
				for zone, v := range pending {
					lines = append(lines, fmt.Sprintf("%s{path=%q} %f", podutil.PersistentQueueMetricName, testQueuePath(backendURLs[zone]), v))
				}
				// metrics of unknown urls are ignored
				lines = append(lines, fmt.Sprintf("%s{path=%q} %d", podutil.PersistentQueueMetricName, testQueuePath("http://other:8480/api/v1/write"), 1000*mib))
				fmt.Fprint(w, strings.Join(lines, "\n"))
			}))
			defer ts.Close()
			tsURL, err := url.Parse(ts.URL)
			assert.NoError(t, err)
			host, portStr, err := net.SplitHostPort(tsURL.Host)
			assert.NoError(t, err)
			port, err := strconv.ParseInt(portStr, 10, 32)
			assert.NoError(t, err)
			objects = append(objects, &discoveryv1.EndpointSlice{
				ObjectMeta: metav1.ObjectMeta{
					Name:      name,
					Namespace: "default",
					Labels:    map[string]string{discoveryv1.LabelServiceName: vmAgent.PrefixedName()},
				},
				Endpoints: []discoveryv1.Endpoint{{
					Addresses:  []string{host},
					Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)},
				}},
				Ports: []discoveryv1.EndpointPort{{Name: ptr.To("http"), Port: ptr.To(int32(port))}},
			})
		}
		rclient := k8stools.GetTestClientWithObjects(objects)
		build.AddDefaults(rclient.Scheme())
		rclient.Scheme().Default(cr)

		changed, err := zs.checkLaggingZones(context.Background(), rclient, cr)
		assert.NoError(t, err)
		assert.Equal(t, o.wantChanged, changed)
		assert.Equal(t, o.wantLagging, cr.Status.LaggingZones)
		assert.Equal(t, o.wantZsMarked, zs.lagging)
	}

	enabled := func(mode vmv1alpha1.VMDistributedLaggingZonesMode) *vmv1alpha1.VMDistributedLaggingZones {
		return &vmv1alpha1.VMDistributedLaggingZones{Enabled: true, Mode: mode, ThresholdBytes: ptr.To(vmv1beta1.BytesString("100MiB"))}
	}

	// disabled: previously lagging zones are reset
	f(opts{
		laggingZones: &vmv1alpha1.VMDistributedLaggingZones{},
		prevLagging:  []string{"zone-a"},
		pending:      map[string]map[string]float64{"zone-a": {"zone-a": 500 * mib}, "zone-b": {}},
		wantChanged:  true,
		wantZsMarked: []bool{false, false},
	})

	// disabled without previous state
	f(opts{
		wantZsMarked: []bool{false, false},
	})

	// queues below the threshold
	f(opts{
		laggingZones: enabled(vmv1alpha1.VMDistributedLaggingZonesModeDeprioritize),
		pending: map[string]map[string]float64{
			"zone-a": {"zone-a": 10 * mib, "zone-b": 50 * mib},
			"zone-b": {"zone-a": 10 * mib},
		},
		wantZsMarked: []bool{false, false},
	})

	// queues are summed over all VMAgents
	f(opts{
		laggingZones: enabled(vmv1alpha1.VMDistributedLaggingZonesModeDeprioritize),
		pending: map[string]map[string]float64{
			"zone-a": {"zone-a": 60 * mib},
			"zone-b": {"zone-a": 60 * mib},
		},
		wantLagging:  []string{"zone-a"},
		wantChanged:  true,
		wantZsMarked: []bool{true, false},
	})

	// queue at the threshold is not lagging
	f(opts{
		laggingZones: enabled(vmv1alpha1.VMDistributedLaggingZonesModeExclude),
		prevLagging:  []string{"zone-b"},
		pending: map[string]map[string]float64{
			"zone-a": {"zone-b": 50 * mib},
			"zone-b": {"zone-b": 50 * mib},
		},
		wantChanged:  true,
		wantZsMarked: []bool{false, false},
	})

	// all zones are lagging, status follows the spec order
	f(opts{
		laggingZones: enabled(vmv1alpha1.VMDistributedLaggingZonesModeExclude),
		prevLagging:  []string{"zone-b"},
		pending: map[string]map[string]float64{
			"zone-a": {"zone-a": 200 * mib, "zone-b": 200 * mib},
			"zone-b": {},
		},
		wantLagging:  []string{"zone-a", "zone-b"},
		wantChanged:  true,
		wantZsMarked: []bool{true, true},
	})

	// metrics of some VMAgent are unavailable: zones keep their state
	f(opts{
		laggingZones: enabled(vmv1alpha1.VMDistributedLaggingZonesModeDeprioritize),
		prevLagging:  []string{"zone-b"},
		pending: map[string]map[string]float64{
			"zone-a": {"zone-a": 0, "zone-b": 0},
		},
		wantLagging:  []string{"zone-b"},
		wantZsMarked: []bool{false, true},
	})

	// metrics of some VMAgent are unavailable, but available metrics are enough to mark a zone as lagging
	f(opts{
		laggingZones: enabled(vmv1alpha1.VMDistributedLaggingZonesModeDeprioritize),
		pending: map[string]map[string]float64{
			"zone-a": {"zone-b": 200 * mib},
		},
		wantLagging:  []string{"zone-b"},
		wantChanged:  true,
		wantZsMarked: []bool{false, true},
	})

	// default threshold of 0: any pending data makes a zone lagging
	f(opts{
		laggingZones: &vmv1alpha1.VMDistributedLaggingZones{Enabled: true},
		pending: map[string]map[string]float64{
			"zone-a": {"zone-a": 1},
			"zone-b": {"zone-b": 0},
		},
		wantLagging:  []string{"zone-a"},
		wantChanged:  true,
		wantZsMarked: []bool{true, false},
	})
}

func TestCreateOrUpdate_LaggingZoneCaughtUp(t *testing.T) {
	const namespace = "default"
	type opts struct {
		update    func(cr *vmv1alpha1.VMDistributed)
		threshold string
		// queued is always pending in addition to the data served once
		queued      int64
		wantLagging []string
	}
	f := func(o opts) {
		t.Helper()
		synctest.Test(t, func(t *testing.T) {
			backendURL := (&vmv1beta1.VMCluster{
				ObjectMeta: metav1.ObjectMeta{Name: "dist-zone-1", Namespace: namespace},
				Spec:       vmv1beta1.VMClusterSpec{VMInsert: &vmv1beta1.VMInsert{}},
			}).GetRemoteWriteURL()
			// pending is served once, then queues are drained
			var pending atomic.Int64
			mux := http.NewServeMux()
			mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, "%s{path=%q} %d", podutil.PersistentQueueMetricName, testQueuePath(backendURL), pending.Swap(0)+o.queued)
			})
			ts := httptest.NewServer(mux)
			defer ts.Close()
			tsURL, err := url.Parse(ts.URL)
			assert.NoError(t, err)
			host, portStr, err := net.SplitHostPort(tsURL.Host)
			assert.NoError(t, err)
			port, err := strconv.ParseInt(portStr, 10, 32)
			assert.NoError(t, err)
			fclient := k8stools.GetTestClientWithOptsActionsAndObjects([]runtime.Object{&discoveryv1.EndpointSlice{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "dist-zone-1",
					Namespace: namespace,
					Labels:    map[string]string{discoveryv1.LabelServiceName: "vmagent-dist-zone-1"},
				},
				Endpoints: []discoveryv1.Endpoint{{
					Addresses:  []string{host},
					Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)},
				}},
				Ports: []discoveryv1.EndpointPort{{Name: ptr.To("http"), Port: ptr.To(int32(port))}},
			}}, &k8stools.ClientOpts{SetCreationTimestamp: true})
			build.AddDefaults(fclient.Scheme())
			ctx := context.TODO()

			cr := &vmv1alpha1.VMDistributed{
				ObjectMeta: metav1.ObjectMeta{Name: "dist", Namespace: namespace},
				Spec: vmv1alpha1.VMDistributedSpec{
					ZoneCommon: vmv1alpha1.VMDistributedZoneCommon{
						VMCluster: vmv1alpha1.VMDistributedZoneCluster{Spec: vmv1beta1.VMClusterSpec{
							RetentionPeriod: "1",
							VMStorage:       &vmv1beta1.VMStorage{CommonAppsParams: vmv1beta1.CommonAppsParams{ReplicaCount: ptr.To(int32(1))}},
							VMSelect:        &vmv1beta1.VMSelect{CommonAppsParams: vmv1beta1.CommonAppsParams{ReplicaCount: ptr.To(int32(1))}},
							VMInsert:        &vmv1beta1.VMInsert{CommonAppsParams: vmv1beta1.CommonAppsParams{ReplicaCount: ptr.To(int32(1))}},
						}},
						LaggingZones: &vmv1alpha1.VMDistributedLaggingZones{Enabled: true},
					},
					Zones: []vmv1alpha1.VMDistributedZone{{Name: "zone-1"}},
					VMAuth: vmv1alpha1.VMDistributedAuth{
						Spec: vmv1beta1.VMAuthSpec{CommonAppsParams: vmv1beta1.CommonAppsParams{ReplicaCount: ptr.To(int32(1))}},
					},
				},
			}
			if o.threshold != "" {
				cr.Spec.ZoneCommon.LaggingZones.ThresholdBytes = ptr.To(vmv1beta1.BytesString(o.threshold))
			}
			fclient.Scheme().Default(cr)
			assert.NoError(t, CreateOrUpdate(ctx, cr.DeepCopy(), fclient))

			o.update(cr)
			fclient.Scheme().Default(cr)
			pending.Store(200 << 20)
			assert.NoError(t, CreateOrUpdate(ctx, cr, fclient))
			assert.Zero(t, pending.Load(), "lagging zones check must fetch queue sizes")
			assert.Equal(t, o.wantLagging, cr.Status.LaggingZones)
		})
	}

	// backend changes: the zone is lagging at the start of reconcile, and caught up after its queues are drained before restore
	f(opts{
		update: func(cr *vmv1alpha1.VMDistributed) {
			cr.Spec.Zones[0].VMCluster.Spec.RetentionPeriod = "2"
		},
	})

	// no changes: periodic reconciles don't wait for queues, so the zone keeps lagging until the next check
	f(opts{
		update:      func(cr *vmv1alpha1.VMDistributed) {},
		wantLagging: []string{"zone-1"},
	})

	// only VMAgent changes: there is no queue drain, so the zone keeps lagging until the next check
	f(opts{
		update: func(cr *vmv1alpha1.VMDistributed) {
			cr.Spec.Zones[0].VMAgent.Spec.LogLevel = "WARN"
		},
		wantLagging: []string{"zone-1"},
	})

	// backend changes with data pending below the threshold: the zone serves reads again without waiting for an empty queue
	f(opts{
		update: func(cr *vmv1alpha1.VMDistributed) {
			cr.Spec.Zones[0].VMCluster.Spec.RetentionPeriod = "2"
		},
		threshold: "1KiB",
		queued:    512,
	})

}

// testQueuePath returns the persistent queue path vmagent generates for the remote write URL
func testQueuePath(remoteWriteURL string) string {
	return fmt.Sprintf("/tmp/vmagent-remotewrite-data/persistent-queue/1_%016X", xxhash.Sum64String(remoteWriteURL))
}
