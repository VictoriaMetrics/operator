package vldistributed

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1 "github.com/VictoriaMetrics/operator/api/operator/v1"
	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/logger"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/reconcile"
	"github.com/VictoriaMetrics/operator/internal/podutil"
)

// vlBackend wraps a VLCluster or VLSingle with zone-level reconcile state.
type vlBackend struct {
	obj         podutil.Backend
	prevAccepts bool
}

type zones struct {
	httpClient   *http.Client
	vlagents     []*vmv1.VLAgent
	backends     []vlBackend
	hasChanges   []bool
	trafficModes []vmv1alpha1.DistributedTrafficMode
	stale        func() sets.Set[string]
}

func (zs *zones) Len() int { return len(zs.vlagents) }

// Apply custom sorting for storage backends and VLAgents updating first not existing or failed zones
func (zs *zones) Less(i, j int) bool {
	return podutil.BackendLess(zs.backends[i].obj, zs.backends[j].obj)
}

func (zs *zones) Swap(i, j int) {
	zs.vlagents[i], zs.vlagents[j] = zs.vlagents[j], zs.vlagents[i]
	zs.backends[i], zs.backends[j] = zs.backends[j], zs.backends[i]
	zs.hasChanges[i], zs.hasChanges[j] = zs.hasChanges[j], zs.hasChanges[i]
	zs.trafficModes[i], zs.trafficModes[j] = zs.trafficModes[j], zs.trafficModes[i]
}

func (zs *zones) clusterObjects() []*vmv1.VLCluster {
	result := make([]*vmv1.VLCluster, len(zs.backends))
	for i, b := range zs.backends {
		var ok bool
		result[i], ok = b.obj.(*vmv1.VLCluster)
		if !ok {
			panic(fmt.Sprintf("expected *VLCluster, got %T", b.obj))
		}
	}
	return result
}

func (zs *zones) singleObjects() []*vmv1.VLSingle {
	result := make([]*vmv1.VLSingle, len(zs.backends))
	for i, b := range zs.backends {
		var ok bool
		result[i], ok = b.obj.(*vmv1.VLSingle)
		if !ok {
			panic(fmt.Sprintf("expected *VLSingle, got %T", b.obj))
		}
	}
	return result
}

// getZones builds desired zones
func getZones(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VLDistributed) (*zones, error) {
	zs := &zones{
		httpClient:   &http.Client{Timeout: httpTimeout},
		vlagents:     make([]*vmv1.VLAgent, len(cr.Spec.Zones)),
		backends:     make([]vlBackend, len(cr.Spec.Zones)),
		hasChanges:   make([]bool, len(cr.Spec.Zones)),
		trafficModes: make([]vmv1alpha1.DistributedTrafficMode, len(cr.Spec.Zones)),
	}
	isVLSingle := cr.Spec.BackendType == vmv1alpha1.VLDistributedBackendTypeVLSingle
	for i := range cr.Spec.Zones {
		z := &cr.Spec.Zones[i]
		zs.trafficModes[i] = z.TrafficMode
		var (
			backend   vlBackend
			hasChange bool
			err       error
		)
		if isVLSingle {
			backend, hasChange, err = buildVLSingleBackend(ctx, rclient, cr, z)
		} else {
			backend, hasChange, err = buildVLClusterBackend(ctx, rclient, cr, z)
		}
		if err != nil {
			return nil, fmt.Errorf("spec.zones[%d]: %w", i, err)
		}
		zs.backends[i] = backend
		zs.hasChanges[i] = hasChange
	}

	for i := range cr.Spec.Zones {
		z := &cr.Spec.Zones[i]
		vlAgentName := z.VLAgentName(cr)
		var vlAgent vmv1.VLAgent
		if err := podutil.GetOrInit(ctx, rclient, &vlAgent, vlAgentName, cr.Namespace, cr.AsOwner()); err != nil {
			return nil, err
		}
		vlAgentCustomSpec, err := podutil.MergeSpecs(&cr.Spec.ZoneCommon.VLAgent.Spec, &z.VLAgent.Spec, z.Name)
		if err != nil {
			return nil, fmt.Errorf("spec.zones[%d].vlagent.spec: %w", i, err)
		}
		vlAgentSpec, err := vlAgentCustomSpec.ToVLAgentSpec()
		if err != nil {
			return nil, fmt.Errorf("spec.zones[%d].vlagent.spec: %w", i, err)
		}
		if vlAgentSpec.RemoteWriteSettings == nil {
			vlAgentSpec.RemoteWriteSettings = &vmv1.VLAgentRemoteWriteSettings{}
		}
		vlAgentSpec.RemoteWrite = vlAgentSpec.RemoteWrite[:0]
		for j := range cr.Spec.Zones {
			cz := &cr.Spec.Zones[j]
			customRemoteWrite, err := podutil.MergeSpecs(&cr.Spec.ZoneCommon.RemoteWrite, &cz.RemoteWrite, cz.Name)
			if err != nil {
				return nil, fmt.Errorf("spec.zones[%d].vlagent: failed to build remote write for zone[%d]: %w", i, j, err)
			}
			backendURL := zs.backends[j].obj.GetRemoteWriteURL()
			remoteWrite, err := customRemoteWrite.ToVLAgentRemoteWriteSpec(backendURL)
			if err != nil {
				return nil, fmt.Errorf("spec.zones[%d].vlagent: spec.zones[%d].remoteWrite: %w", i, j, err)
			}
			vlAgentSpec.RemoteWrite = append(vlAgentSpec.RemoteWrite, *remoteWrite)
		}
		podutil.SortByPrevOrder(vlAgentSpec.RemoteWrite, vlAgent.Spec.RemoteWrite, func(rw vmv1.VLAgentRemoteWriteSpec) string { return rw.URL })
		prevAgentSpec := vlAgent.Spec
		vlAgent.Spec = *vlAgentSpec
		rclient.Scheme().Default(&vlAgent)
		zs.hasChanges[i] = zs.hasChanges[i] || !equality.Semantic.DeepEqual(&vlAgent.Spec, &prevAgentSpec)
		zs.vlagents[i] = &vlAgent
	}

	sort.Sort(zs)
	return zs, nil
}

func buildVLClusterBackend(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VLDistributed, z *vmv1alpha1.VLDistributedZone) (vlBackend, bool, error) {
	var vlCluster vmv1.VLCluster
	if err := podutil.GetOrInit(ctx, rclient, &vlCluster, z.VLClusterName(cr), cr.Namespace, cr.AsOwner()); err != nil {
		return vlBackend{}, false, err
	}
	vlClusterSpec, err := podutil.MergeSpecs(&cr.Spec.ZoneCommon.VLCluster.Spec, &z.VLCluster.Spec, z.Name)
	if err != nil {
		return vlBackend{}, false, fmt.Errorf("vlcluster.spec: %w", err)
	}
	prevClusterSpec := vlCluster.Spec
	vlCluster.Spec = *vlClusterSpec
	rclient.Scheme().Default(&vlCluster)
	// for maintenance and read-only modes setting VLInsert replicas down to 0 to enable VLAgent buffering
	if (z.TrafficMode == vmv1alpha1.DistributedTrafficModeReadOnly || z.TrafficMode == vmv1alpha1.DistributedTrafficModeMaintenance) && vlCluster.Spec.VLInsert != nil {
		vlCluster.Spec.VLInsert.ReplicaCount = ptr.To(int32(0))
	}
	hasChange := !equality.Semantic.DeepEqual(&vlCluster.Spec, &prevClusterSpec)
	return vlBackend{
		obj:         &vlCluster,
		prevAccepts: prevClusterSpec.VLInsert != nil && ptr.Deref(prevClusterSpec.VLInsert.ReplicaCount, 1) > 0,
	}, hasChange, nil
}

func buildVLSingleBackend(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VLDistributed, z *vmv1alpha1.VLDistributedZone) (vlBackend, bool, error) {
	var vlSingle vmv1.VLSingle
	if err := podutil.GetOrInit(ctx, rclient, &vlSingle, z.VLSingleName(cr), cr.Namespace, cr.AsOwner()); err != nil {
		return vlBackend{}, false, err
	}
	var commonSpec *vmv1.VLSingleSpec
	if cr.Spec.ZoneCommon.VLSingle != nil {
		commonSpec = cr.Spec.ZoneCommon.VLSingle.Spec
	}
	if commonSpec == nil {
		commonSpec = &vmv1.VLSingleSpec{}
	}
	var zoneSpec *vmv1.VLSingleSpec
	if z.VLSingle != nil {
		zoneSpec = z.VLSingle.Spec
	}
	if zoneSpec == nil {
		zoneSpec = &vmv1.VLSingleSpec{}
	}
	vlSingleSpec, err := podutil.MergeSpecs(commonSpec, zoneSpec, z.Name)
	if err != nil {
		return vlBackend{}, false, fmt.Errorf("vlsingle.spec: %w", err)
	}
	prevSingleSpec := vlSingle.Spec
	vlSingle.Spec = *vlSingleSpec
	rclient.Scheme().Default(&vlSingle)
	hasChange := !equality.Semantic.DeepEqual(&vlSingle.Spec, &prevSingleSpec)
	return vlBackend{
		obj:         &vlSingle,
		prevAccepts: !vlSingle.CreationTimestamp.IsZero(),
	}, hasChange, nil
}

func (zs *zones) upgrade(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VLDistributed, i int) error {
	ctx, cancel := context.WithTimeout(ctx, cr.Spec.ZoneCommon.ReadyTimeout.Duration)
	defer cancel()

	owner := cr.AsOwner()
	vlAgent := zs.vlagents[i]
	backend := zs.backends[i]
	item := fmt.Sprintf("%d/%d", i+1, len(cr.Spec.Zones))

	backendCreated := !backend.obj.GetCreationTimestamp().Time.IsZero()
	// backend or vlagent have been created
	needsLBUpdate := backendCreated && !vlAgent.CreationTimestamp.IsZero()
	// No backend or vlagent spec changes required
	if !zs.hasChanges[i] {
		needsLBUpdate = false
	}

	if needsLBUpdate {
		if backend.prevAccepts {
			// wait for empty persistent queue before excluding from LB
			zs.waitForEmptyPQ(ctx, rclient, defaultMetricsCheckInterval, i)
			if ctx.Err() != nil {
				return fmt.Errorf("zone=%s: failed to wait till backend=%s queue is empty", item, backend.obj.GetName())
			}
		}

		// excluding zone from VMAuth LB
		if err := zs.updateLB(ctx, rclient, cr, i); err != nil {
			return fmt.Errorf("zone=%s: failed to update VMAuth LB with excluded backend=%s: %w", item, backend.obj.GetName(), err)
		}
	}

	// reconcile storage backend
	switch obj := backend.obj.(type) {
	case *vmv1.VLCluster:
		nsnCluster := types.NamespacedName{Name: obj.Name, Namespace: obj.Namespace}
		logger.WithContext(ctx).Info("reconciling VLCluster", "item", item, "name", nsnCluster)
		if err := reconcile.VLCluster(ctx, rclient, obj, nil, &owner); err != nil {
			return fmt.Errorf("zone=%s: failed to reconcile VLCluster=%s: %w", item, nsnCluster.String(), err)
		}
	case *vmv1.VLSingle:
		nsnSingle := types.NamespacedName{Name: obj.Name, Namespace: obj.Namespace}
		logger.WithContext(ctx).Info("reconciling VLSingle", "item", item, "name", nsnSingle)
		if err := reconcile.VLSingle(ctx, rclient, obj, nil, &owner); err != nil {
			return fmt.Errorf("zone=%s: failed to reconcile VLSingle=%s: %w", item, nsnSingle.String(), err)
		}
	}

	// reconcile VLAgent
	nsnAgent := types.NamespacedName{Name: vlAgent.Name, Namespace: vlAgent.Namespace}
	if err := reconcile.VLAgent(ctx, rclient, vlAgent, nil, &owner); err != nil {
		return fmt.Errorf("zone=%s: failed to reconcile VLAgent=%s: %w", item, nsnAgent.String(), err)
	}

	mode := zs.trafficModes[i]
	var newAcceptsWrites bool
	switch obj := backend.obj.(type) {
	case *vmv1.VLCluster:
		newAcceptsWrites = obj.Spec.VLInsert != nil && ptr.Deref(obj.Spec.VLInsert.ReplicaCount, 1) > 0
	case *vmv1.VLSingle:
		newAcceptsWrites = podutil.AcceptsWrites(mode)
	}
	if newAcceptsWrites {
		// wait for empty persistent queue before restoring in LB
		zs.waitForEmptyPQ(ctx, rclient, defaultMetricsCheckInterval, i)
		if ctx.Err() != nil {
			return fmt.Errorf("zone=%s: failed to wait till VLAgent queue for backend=%s is drained", item, backend.obj.GetName())
		}
	}

	// restore zone in VMAuth LB
	if err := zs.updateLB(ctx, rclient, cr); err != nil {
		return fmt.Errorf("zone=%s: failed to update VMAuth LB: %w", item, err)
	}

	return nil
}

func (zs *zones) updateLB(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VLDistributed, excludeIds ...int) error {
	owner := cr.AsOwner()
	if !ptr.Deref(cr.Spec.VMAuth.Enabled, true) {
		return nil
	}
	vmAuth := buildVMAuthLB(cr, zs, excludeIds...)
	if vmAuth == nil {
		return nil
	}
	return reconcile.VMAuth(ctx, rclient, vmAuth, nil, &owner)
}

func (zs *zones) waitForEmptyPQ(ctx context.Context, rclient client.Client, interval time.Duration, clusterIdx int) {
	if reconcile.IsDryRun() {
		return
	}
	backend := zs.backends[clusterIdx].obj
	nsn := types.NamespacedName{Name: backend.GetName(), Namespace: zs.vlagents[clusterIdx].Namespace}
	logger.WithContext(ctx).Info("ensuring persistent queues are drained", "name", nsn.String())
	podutil.WaitForEmptyPQ(ctx, rclient, zs.vlagents, backend.GetRemoteWriteURL(), podutil.WaitForEmptyPQOpts{
		HTTPClient:     zs.httpClient,
		MetricName:     vlAgentQueueMetricName,
		Dimension:      "url",
		CheckInterval:  interval,
		MatchesBackend: func(labelValue, backendURL string) bool { return labelValue == backendURL },
	}, defaultEndpointsUpdateInterval)
	if ctx.Err() == nil {
		logger.WithContext(ctx).Info("all persistent queues were drained", "name", nsn.String())
	}
}

func (zs *zones) staleSet() sets.Set[string] {
	if zs.stale == nil {
		return nil
	}
	return zs.stale()
}

func (zs *zones) staleReadExcludes(owner *metav1.OwnerReference, excluded []int) []int {
	urls := make([]string, len(zs.backends))
	unroutable := slices.Clone(excluded)
	for i := range zs.backends {
		obj := zs.backends[i].obj
		urls[i] = obj.GetRemoteWriteURL()
		if obj.GetCreationTimestamp().Time.IsZero() || !podutil.HasOwnerReference(obj.GetOwnerReferences(), owner) {
			unroutable = append(unroutable, i)
		}
	}
	return podutil.StaleReadExcludes(urls, zs.staleSet(), unroutable)
}

// NewStaleZoneWatcher returns a watcher, which tracks zones with a non-empty persistent queue of VLAgents
func NewStaleZoneWatcher(rclient client.Client) *podutil.StaleZoneWatcher {
	return podutil.NewStaleZoneWatcher(rclient, podutil.StaleZoneSource{
		MetricName: vlAgentQueueMetricName,
		Dimension:  "url",
		NewObject: func(nsn types.NamespacedName) client.Object {
			return &vmv1alpha1.VLDistributed{ObjectMeta: metav1.ObjectMeta{Name: nsn.Name, Namespace: nsn.Namespace}}
		},
		Targets: podutil.DistributedTargets(func(ctx context.Context) ([]podutil.DistributedObject, error) {
			var crs vmv1alpha1.VLDistributedList
			if err := rclient.List(ctx, &crs); err != nil {
				return nil, fmt.Errorf("failed to list VLDistributed: %w", err)
			}
			objects := make([]podutil.DistributedObject, 0, len(crs.Items))
			for i := range crs.Items {
				cr := &crs.Items[i]
				objects = append(objects, podutil.DistributedObject{
					Object:    cr,
					Paused:    cr.Paused(),
					Exclusion: cr.Spec.ZoneCommon.StaleZoneExclusion,
					Zones: func(ctx context.Context) ([]string, []podutil.AgentMetrics, error) {
						zs, err := getZones(ctx, rclient, cr)
						if err != nil {
							return nil, nil, err
						}
						urls := make([]string, len(zs.backends))
						var agents []podutil.AgentMetrics
						for j := range zs.backends {
							urls[j] = zs.backends[j].obj.GetRemoteWriteURL()
							if !zs.vlagents[j].CreationTimestamp.IsZero() {
								agents = append(agents, zs.vlagents[j])
							}
						}
						return urls, agents, nil
					},
				})
			}
			return objects, nil
		}),
	})
}
