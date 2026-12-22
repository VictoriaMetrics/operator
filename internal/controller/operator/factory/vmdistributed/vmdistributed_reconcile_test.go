package vmdistributed

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	discoveryv1 "k8s.io/api/discovery/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/build"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/k8stools"
)

func Test_CreateOrUpdate_Actions(t *testing.T) {
	type args struct {
		cr     *vmv1alpha1.VMDistributed
		preRun func(ctx context.Context, c *k8stools.ClientWithActions, cr *vmv1alpha1.VMDistributed)
	}
	type want struct {
		actions []k8stools.ClientAction
		// vmAuthLBs are VMAuth write and read backends on every VMAuth update, checked if set
		vmAuthLBs []string
		// pqDrains is the number of waits for agent persistent queues to drain, checked if set
		pqDrains *int
		err      error
	}

	name := "test-dist"
	namespace := "default"
	zoneName := "zone-1"
	vmClusterName := types.NamespacedName{Namespace: namespace, Name: "test-dist-zone-1"}
	vmAgentName := types.NamespacedName{Namespace: namespace, Name: "test-dist-zone-1"}
	vmAuthLBName := types.NamespacedName{Namespace: namespace, Name: name}

	objectMeta := metav1.ObjectMeta{Name: name, Namespace: namespace}

	f := func(args args, want want) {
		synctest.Test(t, func(t *testing.T) {
			mux := http.NewServeMux()
			var pqPolls atomic.Int32
			handler := func(w http.ResponseWriter, r *http.Request) {
				pqPolls.Add(1)
				fmt.Fprint(w, `vm_persistentqueue_bytes_pending{path="/tmp/vmagent-remotewrite-data/persistent-queue/1_19F3EC170A0DA31A", name="1:secret-url"} 0`)
			}
			mux.HandleFunc("/metrics", handler)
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
			endpointSlice := discoveryv1.EndpointSlice{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "random-endpoint-name",
					Namespace: namespace,
					Labels:    map[string]string{discoveryv1.LabelServiceName: "vmagent-" + vmAgentName.Name},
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
			fclient := k8stools.GetTestClientWithOptsActionsAndObjects([]runtime.Object{&endpointSlice}, &k8stools.ClientOpts{
				SetCreationTimestamp: true,
			})
			ctx := context.TODO()
			build.AddDefaults(fclient.Scheme())
			fclient.Scheme().Default(args.cr)
			if args.preRun != nil {
				args.preRun(ctx, fclient, args.cr)
			}
			pqPolls.Store(0)

			rec := &vmAuthLBRecorder{Client: fclient}
			err = CreateOrUpdate(ctx, args.cr, rec)
			if want.err != nil {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			if want.vmAuthLBs != nil {
				assert.Equal(t, want.vmAuthLBs, rec.lbs)
			}
			if want.pqDrains != nil {
				// the fake metric reports an empty queue for a single agent pod, so every wait polls once
				assert.Equal(t, int32(*want.pqDrains), pqPolls.Load(), "persistent queue drains")
			}

			if !assert.Equal(t, len(want.actions), len(fclient.Actions)) {
				for i, action := range fclient.Actions {
					t.Logf("Action %d: %s %s %s", i, action.Verb, action.Kind, action.Resource)
				}
			}

			for i, action := range want.actions {
				if i >= len(fclient.Actions) {
					break
				}
				assert.Equal(t, action.Verb, fclient.Actions[i].Verb, "idx %d verb", i)
				assert.Equal(t, action.Kind, fclient.Actions[i].Kind, "idx %d kind", i)
				assert.Equal(t, action.Resource, fclient.Actions[i].Resource, "idx %d resource", i)
			}
		})
	}

	// default
	f(args{
		cr: &vmv1alpha1.VMDistributed{
			ObjectMeta: objectMeta,
			Spec: vmv1alpha1.VMDistributedSpec{
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						Name: zoneName,
						VMCluster: vmv1alpha1.VMDistributedZoneCluster{
							Spec: vmv1beta1.VMClusterSpec{
								RetentionPeriod: "1",
								VMStorage: &vmv1beta1.VMStorage{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
								VMSelect: &vmv1beta1.VMSelect{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
								VMInsert: &vmv1beta1.VMInsert{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
							},
						},
						VMAgent: vmv1alpha1.VMDistributedZoneAgent{
							Spec: vmv1alpha1.VMDistributedZoneAgentSpec{
								PodMetadata: &vmv1beta1.EmbeddedObjectMetadata{},
							},
						},
					},
				},
				VMAuth: vmv1alpha1.VMDistributedAuth{
					Spec: vmv1beta1.VMAuthSpec{
						CommonAppsParams: vmv1beta1.CommonAppsParams{
							ReplicaCount: ptr.To(int32(1)),
						},
					},
				},
			},
		},
	}, want{
		actions: []k8stools.ClientAction{
			// getZones
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// reconcile VMCluster
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Create", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},

			// reconcile VMAgent
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Create", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// reconcile VMAuth
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Create", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
		},
	})

	// create vmagent
	f(args{
		cr: &vmv1alpha1.VMDistributed{
			ObjectMeta: objectMeta,
			Spec: vmv1alpha1.VMDistributedSpec{
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						Name: zoneName,
						VMCluster: vmv1alpha1.VMDistributedZoneCluster{
							Spec: vmv1beta1.VMClusterSpec{
								RetentionPeriod: "1",
								VMStorage: &vmv1beta1.VMStorage{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
								VMSelect: &vmv1beta1.VMSelect{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
								VMInsert: &vmv1beta1.VMInsert{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
							},
						},
						VMAgent: vmv1alpha1.VMDistributedZoneAgent{
							Spec: vmv1alpha1.VMDistributedZoneAgentSpec{
								PodMetadata: &vmv1beta1.EmbeddedObjectMetadata{},
							},
						},
					},
				},
				VMAuth: vmv1alpha1.VMDistributedAuth{
					Enabled: ptr.To(false),
				},
			},
		},
	}, want{
		actions: []k8stools.ClientAction{
			// getZones
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// reconcile VMCluster
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Create", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},

			// reconcile VMAgent
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Create", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},
		},
	})

	// no change on status update
	f(args{
		cr: &vmv1alpha1.VMDistributed{
			ObjectMeta: objectMeta,
			Spec: vmv1alpha1.VMDistributedSpec{
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						Name: zoneName,
						VMCluster: vmv1alpha1.VMDistributedZoneCluster{
							Spec: vmv1beta1.VMClusterSpec{
								RetentionPeriod: "1",
								VMStorage: &vmv1beta1.VMStorage{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
								VMSelect: &vmv1beta1.VMSelect{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
								VMInsert: &vmv1beta1.VMInsert{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
							},
						},
						VMAgent: vmv1alpha1.VMDistributedZoneAgent{
							Spec: vmv1alpha1.VMDistributedZoneAgentSpec{
								PodMetadata: &vmv1beta1.EmbeddedObjectMetadata{},
							},
						},
					},
				},
				VMAuth: vmv1alpha1.VMDistributedAuth{
					Spec: vmv1beta1.VMAuthSpec{
						CommonAppsParams: vmv1beta1.CommonAppsParams{
							ReplicaCount: ptr.To(int32(1)),
						},
					},
				},
			},
		},
		preRun: func(ctx context.Context, c *k8stools.ClientWithActions, cr *vmv1alpha1.VMDistributed) {
			// Create objects first
			assert.NoError(t, CreateOrUpdate(ctx, cr.DeepCopy(), c))

			// clear actions
			c.Actions = nil

			// Update status to simulate consistency
			cr.Status.UpdateStatus = vmv1beta1.UpdateStatusOperational
		},
	}, want{
		actions: []k8stools.ClientAction{
			// getZones
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// reconcile VMCluster
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},

			// reconcile VMAgent
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// check if zone must be restored in VMAuth
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},

			// reconcile VMAuth
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
		},
	})

	// update VMAuth even, when no healthy zones available
	f(args{
		cr: &vmv1alpha1.VMDistributed{
			ObjectMeta: objectMeta,
			Spec: vmv1alpha1.VMDistributedSpec{
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						Name: zoneName,
						VMCluster: vmv1alpha1.VMDistributedZoneCluster{
							Spec: vmv1beta1.VMClusterSpec{
								RetentionPeriod: "1",
								VMStorage: &vmv1beta1.VMStorage{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
								VMSelect: &vmv1beta1.VMSelect{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
								VMInsert: &vmv1beta1.VMInsert{
									CommonAppsParams: vmv1beta1.CommonAppsParams{
										ReplicaCount: ptr.To(int32(1)),
									},
								},
							},
						},
						VMAgent: vmv1alpha1.VMDistributedZoneAgent{
							Spec: vmv1alpha1.VMDistributedZoneAgentSpec{
								PodMetadata: &vmv1beta1.EmbeddedObjectMetadata{},
							},
						},
					},
				},
				VMAuth: vmv1alpha1.VMDistributedAuth{
					Spec: vmv1beta1.VMAuthSpec{
						CommonAppsParams: vmv1beta1.CommonAppsParams{
							ReplicaCount: ptr.To(int32(1)),
						},
					},
				},
			},
		},
		preRun: func(ctx context.Context, c *k8stools.ClientWithActions, cr *vmv1alpha1.VMDistributed) {
			// Create objects first
			assert.NoError(t, CreateOrUpdate(ctx, cr.DeepCopy(), c))

			// clear actions
			c.Actions = nil

			// Update status to simulate consistency
			cr.Status.UpdateStatus = vmv1beta1.UpdateStatusOperational

			cr.Spec.ZoneCommon.VMCluster.Spec.ClusterVersion = "v1.0.0-cluster"
		},
	}, want{
		actions: []k8stools.ClientAction{
			// getZones
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// update LB config
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},

			// reconcile VMCluster
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Update", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},

			// reconcile VMAgent
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// reconcile VMAuth
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
		},
	})

	zoneSpec := vmv1alpha1.VMDistributedZoneCluster{
		Spec: vmv1beta1.VMClusterSpec{
			RetentionPeriod: "1",
			VMStorage: &vmv1beta1.VMStorage{
				CommonAppsParams: vmv1beta1.CommonAppsParams{ReplicaCount: ptr.To(int32(1))},
			},
			VMSelect: &vmv1beta1.VMSelect{
				CommonAppsParams: vmv1beta1.CommonAppsParams{ReplicaCount: ptr.To(int32(1))},
			},
			VMInsert: &vmv1beta1.VMInsert{
				CommonAppsParams: vmv1beta1.CommonAppsParams{ReplicaCount: ptr.To(int32(1))},
			},
		},
	}
	vmAuthSpec := vmv1alpha1.VMDistributedAuth{
		Spec: vmv1beta1.VMAuthSpec{
			CommonAppsParams: vmv1beta1.CommonAppsParams{ReplicaCount: ptr.To(int32(1))},
		},
	}

	// switching from read-write to read-only: no PQ drain
	f(args{
		cr: &vmv1alpha1.VMDistributed{
			ObjectMeta: objectMeta,
			Spec: vmv1alpha1.VMDistributedSpec{
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						Name:        zoneName,
						TrafficMode: vmv1alpha1.VMDistributedTrafficModeReadOnly,
						VMCluster:   zoneSpec,
						VMAgent: vmv1alpha1.VMDistributedZoneAgent{
							Spec: vmv1alpha1.VMDistributedZoneAgentSpec{
								PodMetadata: &vmv1beta1.EmbeddedObjectMetadata{},
							},
						},
					},
				},
				VMAuth: vmAuthSpec,
			},
		},
		preRun: func(ctx context.Context, c *k8stools.ClientWithActions, cr *vmv1alpha1.VMDistributed) {
			crCopy := cr.DeepCopy()
			crCopy.Spec.Zones[0].TrafficMode = ""
			assert.NoError(t, CreateOrUpdate(ctx, crCopy, c))
			c.Actions = nil
		},
	}, want{
		actions: []k8stools.ClientAction{
			// getZones
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// exclude backend from reads
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},

			// reconcile VMCluster: VMInsert.ReplicaCount 1 → 0
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Update", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},

			// reconcile VMAgent: no changes
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// newAcceptsWrites=false: no PQ drain; restore LB with read-only config
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
		},
	})

	// switching from read-only to read-write: PQ drain before restoring the backend
	f(args{
		cr: &vmv1alpha1.VMDistributed{
			ObjectMeta: objectMeta,
			Spec: vmv1alpha1.VMDistributedSpec{
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						Name:        zoneName,
						TrafficMode: vmv1alpha1.VMDistributedTrafficModeReadWrite,
						VMCluster:   zoneSpec,
						VMAgent: vmv1alpha1.VMDistributedZoneAgent{
							Spec: vmv1alpha1.VMDistributedZoneAgentSpec{
								PodMetadata: &vmv1beta1.EmbeddedObjectMetadata{},
							},
						},
					},
				},
				VMAuth: vmAuthSpec,
			},
		},
		preRun: func(ctx context.Context, c *k8stools.ClientWithActions, cr *vmv1alpha1.VMDistributed) {
			crCopy := cr.DeepCopy()
			crCopy.Spec.Zones[0].TrafficMode = vmv1alpha1.VMDistributedTrafficModeReadOnly
			assert.NoError(t, CreateOrUpdate(ctx, crCopy, c))
			c.Actions = nil
		},
	}, want{
		actions: []k8stools.ClientAction{
			// getZones
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// exclude backend from reads
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},

			// reconcile VMCluster: VMInsert.ReplicaCount 0 → 1
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Update", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},

			// reconcile VMAgent: no changes
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// newAcceptsWrites=true: drain PQ (no k8s actions), then restore LB
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
		},
	})

	// read-only mode with no spec changes: no reconcile, no PQ drains
	f(args{
		cr: &vmv1alpha1.VMDistributed{
			ObjectMeta: objectMeta,
			Spec: vmv1alpha1.VMDistributedSpec{
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						Name:        zoneName,
						TrafficMode: vmv1alpha1.VMDistributedTrafficModeReadOnly,
						VMCluster:   zoneSpec,
						VMAgent: vmv1alpha1.VMDistributedZoneAgent{
							Spec: vmv1alpha1.VMDistributedZoneAgentSpec{
								PodMetadata: &vmv1beta1.EmbeddedObjectMetadata{},
							},
						},
					},
				},
				VMAuth: vmAuthSpec,
			},
		},
		preRun: func(ctx context.Context, c *k8stools.ClientWithActions, cr *vmv1alpha1.VMDistributed) {
			assert.NoError(t, CreateOrUpdate(ctx, cr.DeepCopy(), c))
			c.Actions = nil
		},
	}, want{
		actions: []k8stools.ClientAction{
			// getZones
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// no spec changes: no LB exclude, no PQ drains
			// reconcile VMCluster: no changes
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},

			// reconcile VMAgent: no changes
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// restore LB: no changes
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
		},
	})

	updateZoneCR := func() *vmv1alpha1.VMDistributed {
		return &vmv1alpha1.VMDistributed{
			ObjectMeta: objectMeta,
			Spec: vmv1alpha1.VMDistributedSpec{
				Zones: []vmv1alpha1.VMDistributedZone{
					{
						Name:      zoneName,
						VMCluster: *zoneSpec.DeepCopy(),
						VMAgent: vmv1alpha1.VMDistributedZoneAgent{
							Spec: vmv1alpha1.VMDistributedZoneAgentSpec{
								PodMetadata: &vmv1beta1.EmbeddedObjectMetadata{},
							},
						},
					},
				},
				VMAuth: vmAuthSpec,
			},
		}
	}
	createZone := func(ctx context.Context, c *k8stools.ClientWithActions, cr *vmv1alpha1.VMDistributed) {
		assert.NoError(t, CreateOrUpdate(ctx, cr.DeepCopy(), c))
		c.Actions = nil
	}
	zoneLB := "write=" + vmAgentName.Name + " read=" + vmClusterName.Name

	// only VMAgent changes: VMAgent is excluded from writes, the backend keeps serving reads, no PQ drains
	f(args{
		cr: updateZoneCR(),
		preRun: func(ctx context.Context, c *k8stools.ClientWithActions, cr *vmv1alpha1.VMDistributed) {
			createZone(ctx, c, cr)
			cr.Spec.Zones[0].VMAgent.Spec.LogLevel = "WARN"
		},
	}, want{
		actions: []k8stools.ClientAction{
			// getZones
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// exclude VMAgent from writes
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},

			// reconcile VMCluster: no changes
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},

			// reconcile VMAgent
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Update", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// no PQ drain, restore LB
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
		},
		pqDrains: ptr.To(0),
		vmAuthLBs: []string{
			"write=- read=" + vmClusterName.Name,
			zoneLB,
		},
	})

	// only backend changes: the backend is excluded from reads, VMAgent keeps receiving writes
	f(args{
		cr: updateZoneCR(),
		preRun: func(ctx context.Context, c *k8stools.ClientWithActions, cr *vmv1alpha1.VMDistributed) {
			createZone(ctx, c, cr)
			cr.Spec.Zones[0].VMCluster.Spec.RetentionPeriod = "2"
		},
	}, want{
		actions: []k8stools.ClientAction{
			// getZones
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// exclude backend from reads
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},

			// reconcile VMCluster
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Update", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},

			// reconcile VMAgent: no changes
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// drain PQ (no k8s actions), then restore LB
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
		},
		pqDrains: ptr.To(1),
		vmAuthLBs: []string{
			"write=" + vmAgentName.Name + " read=-",
			zoneLB,
		},
	})

	// both change: VMAgent is restored in writes before PQ drain, the backend after it
	f(args{
		cr: updateZoneCR(),
		preRun: func(ctx context.Context, c *k8stools.ClientWithActions, cr *vmv1alpha1.VMDistributed) {
			createZone(ctx, c, cr)
			cr.Spec.Zones[0].VMAgent.Spec.LogLevel = "WARN"
			cr.Spec.Zones[0].VMCluster.Spec.RetentionPeriod = "2"
		},
	}, want{
		actions: []k8stools.ClientAction{
			// getZones
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// exclude zone from reads and writes
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},

			// reconcile VMCluster
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Update", Kind: "VMCluster", Resource: vmClusterName},
			{Verb: "Get", Kind: "VMCluster", Resource: vmClusterName},

			// reconcile VMAgent
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Update", Kind: "VMAgent", Resource: vmAgentName},
			{Verb: "Get", Kind: "VMAgent", Resource: vmAgentName},

			// restore VMAgent in writes
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},

			// drain PQ (no k8s actions), then restore LB
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Update", Kind: "VMAuth", Resource: vmAuthLBName},
			{Verb: "Get", Kind: "VMAuth", Resource: vmAuthLBName},
		},
		pqDrains: ptr.To(1),
		vmAuthLBs: []string{
			"write=- read=-",
			"write=" + vmAgentName.Name + " read=-",
			zoneLB,
		},
	})
}

func Test_CreateOrUpdate_Paused(t *testing.T) {
	cr := &vmv1alpha1.VMDistributed{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-dist-paused",
			Namespace: "default",
		},
		Spec: vmv1alpha1.VMDistributedSpec{
			Paused: true,
			Zones: []vmv1alpha1.VMDistributedZone{
				{
					Name: "zone-1",
					VMCluster: vmv1alpha1.VMDistributedZoneCluster{
						Spec: vmv1beta1.VMClusterSpec{
							RetentionPeriod: "1",
							VMStorage: &vmv1beta1.VMStorage{
								CommonAppsParams: vmv1beta1.CommonAppsParams{
									ReplicaCount: ptr.To(int32(1)),
								},
							},
							VMSelect: &vmv1beta1.VMSelect{
								CommonAppsParams: vmv1beta1.CommonAppsParams{
									ReplicaCount: ptr.To(int32(1)),
								},
							},
							VMInsert: &vmv1beta1.VMInsert{
								CommonAppsParams: vmv1beta1.CommonAppsParams{
									ReplicaCount: ptr.To(int32(1)),
								},
							},
						},
					},
				},
			},
		},
	}
	fclient := k8stools.GetTestClientWithObjects([]runtime.Object{cr})
	ctx := context.TODO()
	build.AddDefaults(fclient.Scheme())
	fclient.Scheme().Default(cr)

	assert.NoError(t, CreateOrUpdate(ctx, cr, fclient))

	// check that child objects are not created
	var vmCluster vmv1beta1.VMCluster
	err := fclient.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: "test-dist-paused-zone-1"}, &vmCluster)
	assert.Error(t, err)
	assert.True(t, k8serrors.IsNotFound(err))

	// unpause and verify reconciliation
	cr.Spec.Paused = false
	assert.NoError(t, CreateOrUpdate(ctx, cr, fclient))
	err = fclient.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: "test-dist-paused-zone-1"}, &vmCluster)
	assert.NoError(t, err)

	// pause and update retention
	cr.Spec.Paused = true
	cr.Spec.Zones[0].VMCluster.Spec.RetentionPeriod = "2"
	assert.NoError(t, CreateOrUpdate(ctx, cr, fclient))

	// check that retention is not updated
	err = fclient.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: "test-dist-paused-zone-1"}, &vmCluster)
	assert.NoError(t, err)
	assert.Equal(t, "1", vmCluster.Spec.RetentionPeriod)
}

// vmAuthLBRecorder records VMAuth write and read backends on every VMAuth update
type vmAuthLBRecorder struct {
	client.Client
	lbs []string
}

func (r *vmAuthLBRecorder) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if vmAuth, ok := obj.(*vmv1beta1.VMAuth); ok {
		names := func(ref vmv1beta1.TargetRef) string {
			if ref.CRD == nil {
				return "-"
			}
			var result []string
			for _, o := range ref.CRD.Objects {
				result = append(result, o.Name)
			}
			return strings.Join(result, ",")
		}
		refs := vmAuth.Spec.DefaultTargetRefs
		r.lbs = append(r.lbs, fmt.Sprintf("write=%s read=%s", names(refs[0]), names(refs[1])))
	}
	return r.Client.Update(ctx, obj, opts...)
}
