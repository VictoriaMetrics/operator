package vmdistributed

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/logger"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/reconcile"
	"github.com/VictoriaMetrics/operator/internal/podutil"
)

// VMBackend is implemented by *vmv1beta1.VMCluster and *vmv1beta1.VMSingle.
type VMBackend interface {
	metav1.Object
	GetStatusMetadata() *vmv1beta1.StatusMetadata
	GetRemoteWriteURL() string
}

// vmBackend wraps a VMCluster or VMSingle with zone-level reconcile state.
type vmBackend struct {
	obj VMBackend
}

type zones struct {
	httpClient     *http.Client
	vmagents       []*vmv1beta1.VMAgent
	prevAgentSpecs []*vmv1beta1.VMAgentSpec
	backends       []vmBackend
	backendChanges []bool
	agentChanges   []bool
	trafficModes   []vmv1alpha1.VMDistributedTrafficMode
	names          []string
	// lagging marks zones with too much data pending in VMAgent persistent queues.
	lagging []bool
	// laggingThreshold is the size of pending data, above which a zone is lagging, if lagging zones are enabled.
	laggingThreshold int64
}

func (zs *zones) Len() int { return len(zs.vmagents) }

// hasChanges returns true if the backend or the VMAgent of the zone has spec changes
func (zs *zones) hasChanges(i int) bool {
	return zs.backendChanges[i] || zs.agentChanges[i]
}

// Apply custom sorting for storage backends and VMAgents updating first not existing or failed zones
// The rest is sorted by observedGeneration in descending order
// If all above is equal then zones are sorted by backend name in ascending order
func (zs *zones) Less(i, j int) bool {
	bi, bj := zs.backends[i].obj, zs.backends[j].obj
	isNonOperationalI := bi.GetStatusMetadata().UpdateStatus != vmv1beta1.UpdateStatusOperational
	isNonOperationalJ := bj.GetStatusMetadata().UpdateStatus != vmv1beta1.UpdateStatusOperational
	if isNonOperationalI != isNonOperationalJ {
		return isNonOperationalI
	}
	isZeroI := bi.GetCreationTimestamp().Time.IsZero()
	isZeroJ := bj.GetCreationTimestamp().Time.IsZero()
	if isZeroI != isZeroJ {
		return isZeroI
	}
	genI := bi.GetStatusMetadata().ObservedGeneration
	genJ := bj.GetStatusMetadata().ObservedGeneration
	if genI != genJ {
		return genI > genJ
	}
	return bi.GetName() < bj.GetName()
}

func (zs *zones) Swap(i, j int) {
	zs.vmagents[i], zs.vmagents[j] = zs.vmagents[j], zs.vmagents[i]
	zs.prevAgentSpecs[i], zs.prevAgentSpecs[j] = zs.prevAgentSpecs[j], zs.prevAgentSpecs[i]
	zs.backends[i], zs.backends[j] = zs.backends[j], zs.backends[i]
	zs.backendChanges[i], zs.backendChanges[j] = zs.backendChanges[j], zs.backendChanges[i]
	zs.agentChanges[i], zs.agentChanges[j] = zs.agentChanges[j], zs.agentChanges[i]
	zs.names[i], zs.names[j] = zs.names[j], zs.names[i]
	zs.lagging[i], zs.lagging[j] = zs.lagging[j], zs.lagging[i]
	zs.trafficModes[i], zs.trafficModes[j] = zs.trafficModes[j], zs.trafficModes[i]
}

func (zs *zones) clusterObjects() []*vmv1beta1.VMCluster {
	result := make([]*vmv1beta1.VMCluster, len(zs.backends))
	for i, b := range zs.backends {
		var ok bool
		result[i], ok = b.obj.(*vmv1beta1.VMCluster)
		if !ok {
			panic(fmt.Sprintf("expected *VMCluster, got %T", b.obj))
		}
	}
	return result
}

func (zs *zones) singleObjects() []*vmv1beta1.VMSingle {
	result := make([]*vmv1beta1.VMSingle, len(zs.backends))
	for i, b := range zs.backends {
		var ok bool
		result[i], ok = b.obj.(*vmv1beta1.VMSingle)
		if !ok {
			panic(fmt.Sprintf("expected *VMSingle, got %T", b.obj))
		}
	}
	return result
}

// getZones builds desired zones
func getZones(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VMDistributed) (*zones, error) {
	zs := &zones{
		httpClient:     &http.Client{Timeout: httpTimeout},
		vmagents:       make([]*vmv1beta1.VMAgent, len(cr.Spec.Zones)),
		prevAgentSpecs: make([]*vmv1beta1.VMAgentSpec, len(cr.Spec.Zones)),
		backends:       make([]vmBackend, len(cr.Spec.Zones)),
		backendChanges: make([]bool, len(cr.Spec.Zones)),
		agentChanges:   make([]bool, len(cr.Spec.Zones)),
		trafficModes:   make([]vmv1alpha1.VMDistributedTrafficMode, len(cr.Spec.Zones)),
		names:          make([]string, len(cr.Spec.Zones)),
		lagging:        make([]bool, len(cr.Spec.Zones)),
	}
	isVMSingle := cr.Spec.BackendType == vmv1alpha1.VMDistributedBackendTypeVMSingle
	for i := range cr.Spec.Zones {
		z := &cr.Spec.Zones[i]
		zs.trafficModes[i] = z.TrafficMode
		zs.names[i] = z.Name
		var (
			backend   vmBackend
			hasChange bool
			err       error
		)
		if isVMSingle {
			backend, hasChange, err = buildVMSingleBackend(ctx, rclient, cr, z)
		} else {
			backend, hasChange, err = buildVMClusterBackend(ctx, rclient, cr, z)
		}
		if err != nil {
			return nil, fmt.Errorf("spec.zones[%d]: %w", i, err)
		}
		zs.backends[i] = backend
		zs.backendChanges[i] = hasChange
	}

	for i := range cr.Spec.Zones {
		z := &cr.Spec.Zones[i]
		vmAgentName := z.VMAgentName(cr)
		nsn := types.NamespacedName{
			Name:      vmAgentName,
			Namespace: cr.Namespace,
		}
		var vmAgent vmv1beta1.VMAgent
		if err := rclient.Get(ctx, nsn, &vmAgent); err != nil {
			if !k8serrors.IsNotFound(err) {
				return nil, fmt.Errorf("unexpected error during attempt to get VMAgent=%s: %w", nsn.String(), err)
			}
			vmAgent.ObjectMeta = metav1.ObjectMeta{
				Name:            vmAgentName,
				Namespace:       cr.Namespace,
				OwnerReferences: []metav1.OwnerReference{cr.AsOwner()},
			}
		}
		vmAgentCustomSpec, err := podutil.MergeSpecs(&cr.Spec.ZoneCommon.VMAgent.Spec, &z.VMAgent.Spec, z.Name)
		if err != nil {
			return nil, fmt.Errorf("spec.zones[%d].vmagent.spec: %w", i, err)
		}
		vmAgentSpec, err := vmAgentCustomSpec.ToVMAgentSpec()
		if err != nil {
			return nil, fmt.Errorf("spec.zones[%d].vmagent.spec: %w", i, err)
		}
		vmAgentSpec.IngestOnlyMode = ptr.To(true)
		if vmAgentSpec.RemoteWriteSettings == nil {
			vmAgentSpec.RemoteWriteSettings = &vmv1beta1.VMAgentRemoteWriteSettings{}
		}
		vmAgentSpec.RemoteWriteSettings.UseMultiTenantMode = true
		vmAgentSpec.RemoteWrite = vmAgentSpec.RemoteWrite[:0]
		for j := range cr.Spec.Zones {
			cz := &cr.Spec.Zones[j]
			customRemoteWrite, err := podutil.MergeSpecs(&cr.Spec.ZoneCommon.RemoteWrite, &cz.RemoteWrite, cz.Name)
			if err != nil {
				return nil, fmt.Errorf("spec.zones[%d].vmagent: failed to build remote write for zone[%d]: %w", i, j, err)
			}
			remoteWrite, err := customRemoteWrite.ToVMAgentRemoteWriteSpec()
			if err != nil {
				return nil, fmt.Errorf("spec.zones[%d].vmagent: spec.zones[%d].remoteWrite: %w", i, j, err)
			}
			remoteWrite.URL = zs.backends[j].obj.GetRemoteWriteURL()
			vmAgentSpec.RemoteWrite = append(vmAgentSpec.RemoteWrite, *remoteWrite)
		}
		// sorting VMAgent's remote write configurations
		orderMap := make(map[string]int)
		for j, rw := range vmAgent.Spec.RemoteWrite {
			orderMap[rw.URL] = j
		}
		sort.SliceStable(vmAgentSpec.RemoteWrite, func(k, j int) bool {
			idxK, okK := orderMap[vmAgentSpec.RemoteWrite[k].URL]
			idxJ, okJ := orderMap[vmAgentSpec.RemoteWrite[j].URL]
			if !okK {
				return false
			}
			if !okJ {
				return true
			}
			return idxK < idxJ
		})
		prevAgentSpec := vmAgent.Spec
		vmAgentSpec.ShardCount = prevAgentSpec.ShardCount
		vmAgent.Spec = *vmAgentSpec
		rclient.Scheme().Default(&vmAgent)
		zs.agentChanges[i] = !equality.Semantic.DeepEqual(&vmAgent.Spec, &prevAgentSpec)
		zs.vmagents[i] = &vmAgent
		if !vmAgent.CreationTimestamp.IsZero() {
			zs.prevAgentSpecs[i] = &prevAgentSpec
		}
	}

	sort.Sort(zs)
	return zs, nil
}

func buildVMClusterBackend(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VMDistributed, z *vmv1alpha1.VMDistributedZone) (vmBackend, bool, error) {
	nsn := types.NamespacedName{
		Name:      z.VMClusterName(cr),
		Namespace: cr.Namespace,
	}
	var vmCluster vmv1beta1.VMCluster
	if err := rclient.Get(ctx, nsn, &vmCluster); err != nil {
		if !k8serrors.IsNotFound(err) {
			return vmBackend{}, false, fmt.Errorf("unexpected error during attempt to get VMCluster=%s: %w", nsn.String(), err)
		}
		vmCluster.ObjectMeta = metav1.ObjectMeta{
			Name:            z.VMClusterName(cr),
			Namespace:       cr.Namespace,
			OwnerReferences: []metav1.OwnerReference{cr.AsOwner()},
		}
	}
	vmClusterSpec, err := podutil.MergeSpecs(&cr.Spec.ZoneCommon.VMCluster.Spec, &z.VMCluster.Spec, z.Name)
	if err != nil {
		return vmBackend{}, false, fmt.Errorf("vmcluster.spec: %w", err)
	}
	prevClusterSpec := vmCluster.Spec
	vmCluster.Spec = *vmClusterSpec
	rclient.Scheme().Default(&vmCluster)
	// for maintenance and read-only modes setting VMInsert replicas down to 0 to enable VMAgent buffering
	if (z.TrafficMode == vmv1alpha1.VMDistributedTrafficModeReadOnly || z.TrafficMode == vmv1alpha1.VMDistributedTrafficModeMaintenance) && vmCluster.Spec.VMInsert != nil {
		vmCluster.Spec.VMInsert.ReplicaCount = ptr.To(int32(0))
	}
	hasChange := !equality.Semantic.DeepEqual(&vmCluster.Spec, &prevClusterSpec)
	return vmBackend{
		obj: &vmCluster,
	}, hasChange, nil
}

func buildVMSingleBackend(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VMDistributed, z *vmv1alpha1.VMDistributedZone) (vmBackend, bool, error) {
	nsn := types.NamespacedName{
		Name:      z.VMSingleName(cr),
		Namespace: cr.Namespace,
	}
	var vmSingle vmv1beta1.VMSingle
	if err := rclient.Get(ctx, nsn, &vmSingle); err != nil {
		if !k8serrors.IsNotFound(err) {
			return vmBackend{}, false, fmt.Errorf("unexpected error during attempt to get VMSingle=%s: %w", nsn.String(), err)
		}
		vmSingle.ObjectMeta = metav1.ObjectMeta{
			Name:            z.VMSingleName(cr),
			Namespace:       cr.Namespace,
			OwnerReferences: []metav1.OwnerReference{cr.AsOwner()},
		}
	}
	var commonSpec *vmv1beta1.VMSingleSpec
	if cr.Spec.ZoneCommon.VMSingle != nil {
		commonSpec = cr.Spec.ZoneCommon.VMSingle.Spec
	}
	if commonSpec == nil {
		commonSpec = &vmv1beta1.VMSingleSpec{}
	}
	var zoneSpec *vmv1beta1.VMSingleSpec
	if z.VMSingle != nil {
		zoneSpec = z.VMSingle.Spec
	}
	if zoneSpec == nil {
		zoneSpec = &vmv1beta1.VMSingleSpec{}
	}
	vmSingleSpec, err := podutil.MergeSpecs(commonSpec, zoneSpec, z.Name)
	if err != nil {
		return vmBackend{}, false, fmt.Errorf("vmsingle.spec: %w", err)
	}
	prevSingleSpec := vmSingle.Spec
	vmSingle.Spec = *vmSingleSpec
	rclient.Scheme().Default(&vmSingle)
	hasChange := !equality.Semantic.DeepEqual(&vmSingle.Spec, &prevSingleSpec)
	return vmBackend{
		obj: &vmSingle,
	}, hasChange, nil
}

// upgrade applies the desired spec of zone i and keeps VMAuth LB routing only to its components that are ready:
//  1. exclude the backend from reads if it has spec changes, and the VMAgent from writes if it has spec changes;
//  2. reconcile the backend and wait until it's operational;
//  3. reconcile the VMAgent and wait until it's operational;
//  4. if needed, wait until data pending for the backend in persistent queues of all VMAgents is written to it;
//  5. restore the zone in VMAuth LB.
func (zs *zones) upgrade(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VMDistributed, i int) error {
	ctx, cancel := context.WithTimeout(ctx, cr.Spec.ZoneCommon.ReadyTimeout.Duration)
	defer cancel()

	owner := cr.AsOwner()
	vmAgent := zs.vmagents[i]
	backend := zs.backends[i]
	item := fmt.Sprintf("%d/%d", i+1, len(cr.Spec.Zones))

	// 1. Remove components that will be restarted by spec changes from VMAuth LB:
	// the backend from the read list and the VMAgent from the write list
	exclusion := zoneExclusion{
		idx:   i,
		read:  zs.backendChanges[i] && !backend.obj.GetCreationTimestamp().Time.IsZero(),
		write: zs.agentChanges[i] && !vmAgent.CreationTimestamp.IsZero(),
	}

	if exclusion.read || exclusion.write {
		if err := zs.updateLB(ctx, rclient, cr, exclusion); err != nil {
			return fmt.Errorf("zone=%s: failed to update VMAuth LB with excluded backend=%s or VMAgent=%s: %w", item, backend.obj.GetName(), vmAgent.Name, err)
		}
	}

	// 2. Reconcile the backend.
	// newAcceptsWrites is false if the backend can't receive data,
	// so data pending for it can't be drained, e.g. VMCluster with vminsert scaled to 0 in read-only or maintenance mode.
	var newAcceptsWrites bool
	switch obj := backend.obj.(type) {
	case *vmv1beta1.VMCluster:
		newAcceptsWrites = obj.Spec.VMInsert != nil && ptr.Deref(obj.Spec.VMInsert.ReplicaCount, 1) > 0
		nsnCluster := types.NamespacedName{Name: obj.Name, Namespace: obj.Namespace}
		logger.WithContext(ctx).Info("reconciling VMCluster", "item", item, "name", nsnCluster)
		if err := reconcile.VMCluster(ctx, rclient, obj, nil, &owner); err != nil {
			return fmt.Errorf("zone=%s: failed to reconcile VMCluster=%s: %w", item, nsnCluster.String(), err)
		}
	case *vmv1beta1.VMSingle:
		newAcceptsWrites = true
		nsnSingle := types.NamespacedName{Name: obj.Name, Namespace: obj.Namespace}
		logger.WithContext(ctx).Info("reconciling VMSingle", "item", item, "name", nsnSingle)
		if err := reconcile.VMSingle(ctx, rclient, obj, nil, &owner); err != nil {
			return fmt.Errorf("zone=%s: failed to reconcile VMSingle=%s: %w", item, nsnSingle.String(), err)
		}
	}

	// 3. Reconcile the VMAgent.
	nsnAgent := types.NamespacedName{Name: vmAgent.Name, Namespace: vmAgent.Namespace}
	if err := reconcile.VMAgent(ctx, rclient, vmAgent, nil, &owner); err != nil {
		return fmt.Errorf("zone=%s: failed to reconcile VMAgent=%s: %w", item, nsnAgent.String(), err)
	}

	// 4. Decide whether to wait for persistent queues before the backend serves reads again:
	//   - no wait if the backend can't receive data, since the queue can't drain;
	//   - no wait if only the VMAgent has changes, since its restart doesn't delay data for the backend;
	//   - otherwise, wait if any zone has changes, or VMAuth LB misses a backend or VMAgent, e.g. left out by a failed rollout.
	// Periodic reconciles without changes don't wait
	agentChangesOnly := zs.agentChanges[i] && !zs.backendChanges[i]
	var needsDrain bool
	if newAcceptsWrites && !agentChangesOnly {
		var err error
		if needsDrain, err = zs.needsDrainBeforeRestore(ctx, rclient, cr); err != nil {
			return fmt.Errorf("zone=%s: %w", item, err)
		}
	}
	if needsDrain {
		if exclusion.read && exclusion.write {
			// Both components were excluded.
			// Now the VMAgent is already operational, add it back to the write list,
			// so the VMAgent receives writes during the wait below, and stays in the write list if the wait times out.
			if err := zs.updateLB(ctx, rclient, cr, zoneExclusion{idx: i, read: true}); err != nil {
				return fmt.Errorf("zone=%s: failed to update VMAuth LB with restored VMAgent=%s: %w", item, vmAgent.Name, err)
			}
		}
		// The backend serves reads again once data pending for it is at or below thresholdBytes with lagging zones, or 0 otherwise.
		var threshold int64
		if cr.Spec.ZoneCommon.LaggingZones.IsEnabled() {
			threshold = zs.laggingThreshold
		}
		zs.waitForPendingAtOrBelow(ctx, rclient, defaultMetricsCheckInterval, i, threshold)
		if ctx.Err() != nil {
			return fmt.Errorf("zone=%s: failed to wait till data pending in VMAgent persistent queues for backend=%s is at or below %d bytes", item, backend.obj.GetName(), threshold)
		}
		// mark the backend as caught up, so the VMAuth update below restores it
		// at its normal position in reads without waiting for the next lagging zones check
		zs.markCaughtUp(ctx, cr, i)
	}

	// 5. Restore the zone in VMAuth LB:
	//   - components excluded in step 1 are added back: the backend to the read list, the VMAgent to the write list;
	//   - traffic modes still apply: read-only zones stay out of the write list, write-only zones out of the read list,
	//     and maintenance zones out of both;
	//   - lagging zones still apply: in exclude mode a lagging backend stays out of the read list,
	//     in deprioritize mode it's moved to the end of it;
	if err := zs.updateLB(ctx, rclient, cr); err != nil {
		return fmt.Errorf("zone=%s: failed to update VMAuth LB: %w", item, err)
	}

	return nil
}

// needsDrainBeforeRestore returns whether persistent queues must be drained before updating VMAuth LB.
// It returns false if no zones have changes and there is no zone to restore:
// all of them already receive traffic, or VMAuth is disabled or missing.
func (zs *zones) needsDrainBeforeRestore(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VMDistributed) (bool, error) {
	for i := range zs.backends {
		if zs.hasChanges(i) {
			return true, nil
		}
	}
	vmAuth := buildVMAuthLB(cr, zs)
	if vmAuth == nil {
		return false, nil
	}
	nsn := types.NamespacedName{Name: vmAuth.Name, Namespace: vmAuth.Namespace}
	var existing vmv1beta1.VMAuth
	if err := rclient.Get(ctx, nsn, &existing); err != nil {
		if k8serrors.IsNotFound(err) {
			// vmauth could be deleted by mistake or has just been enabled,
			// create it without waiting for persistent queues to drain
			return false, nil
		}
		return false, fmt.Errorf("cannot get VMAuth=%s: %w", nsn.String(), err)
	}
	return !podutil.HasCRDTargetObjects(existing.Spec.DefaultTargetRefs, vmAuth.Spec.DefaultTargetRefs), nil
}

func (zs *zones) updateLB(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VMDistributed, exclusions ...zoneExclusion) error {
	owner := cr.AsOwner()
	if !ptr.Deref(cr.Spec.VMAuth.Enabled, true) {
		return nil
	}
	vmAuth := buildVMAuthLB(cr, zs, exclusions...)
	if vmAuth == nil {
		return nil
	}
	return reconcile.VMAuth(ctx, rclient, vmAuth, nil, &owner)
}

func (zs *zones) updateLBWithTimeout(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VMDistributed) error {
	ctx, cancel := context.WithTimeout(ctx, cr.Spec.ZoneCommon.ReadyTimeout.Duration)
	defer cancel()
	return zs.updateLB(ctx, rclient, cr)
}

var vmAgentQueueMetricQueries = []podutil.MetricQuery{
	{Name: podutil.PersistentQueueMetricName, Dimension: podutil.PersistentQueueMetricLabel},
}

// waitForPendingAtOrBelow waits until data pending for the zone backend in persistent queues is at or below threshold.
// Metrics of all VMAgent pods are fetched on each poll.
// It keeps waiting while metrics of some VMAgent pods can't be fetched, since they may hold data for the backend.
func (zs *zones) waitForPendingAtOrBelow(ctx context.Context, rclient client.Client, interval time.Duration, i int, threshold int64) {
	if reconcile.IsDryRun() {
		return
	}
	nsn := types.NamespacedName{Name: zs.backends[i].obj.GetName(), Namespace: zs.vmagents[i].Namespace}
	logger.WithContext(ctx).Info("waiting for persistent queues to drain", "name", nsn.String(), "thresholdBytes", threshold)
	err := wait.PollUntilContextCancel(ctx, interval, true, func(ctx context.Context) (bool, error) {
		sizes, complete := zs.fetchQueueSizes(ctx, rclient)
		if !complete || sizes[i] > float64(threshold) {
			logger.WithContext(ctx).V(1).Info("persistent queues are not drained yet", "name", nsn.String(), "size", sizes[i], "thresholdBytes", threshold, "complete", complete)
			return false, nil
		}
		return true, nil
	})
	if err == nil {
		logger.WithContext(ctx).Info("persistent queues were drained", "name", nsn.String(), "thresholdBytes", threshold)
	}
}

// fetchQueueSizes returns the size of data pending in persistent queues for each zone, summed over all VMAgent pods.
// complete is false if metrics of some VMAgents are not available, then sizes are lower bounds.
func (zs *zones) fetchQueueSizes(ctx context.Context, rclient client.Client) (sizes []float64, complete bool) {
	sizes = make([]float64, len(zs.backends))
	urls := make([]string, len(zs.backends))
	for i := range zs.backends {
		urls[i] = zs.backends[i].obj.GetRemoteWriteURL()
	}
	complete = true
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	for j, vmAgent := range zs.vmagents {
		if vmAgent.CreationTimestamp.IsZero() {
			continue
		}
		// pods may still run the previous spec, so -remoteWrite.queuePath is checked in both specs
		customQueuePaths := make([][]string, len(urls))
		for i, u := range urls {
			customQueuePaths[i] = []string{remoteWriteQueuePath(&vmAgent.Spec, u)}
			if j < len(zs.prevAgentSpecs) && zs.prevAgentSpecs[j] != nil {
				customQueuePaths[i] = append(customQueuePaths[i], remoteWriteQueuePath(zs.prevAgentSpecs[j], u))
			}
		}
		nsn := types.NamespacedName{Name: vmAgent.Name, Namespace: vmAgent.Namespace}
		addrs := podutil.GetMetricsAddrs(ctx, rclient, vmAgent)
		if len(addrs) == 0 {
			logger.WithContext(ctx).Info("cannot check persistent queues of VMAgent without ready pods", "name", nsn.String())
			mu.Lock()
			complete = false
			mu.Unlock()
			continue
		}
		for addr := range addrs {
			wg.Go(func() {
				metrics, err := podutil.FetchMetricsValues(ctx, zs.httpClient, addr, vmAgentQueueMetricQueries)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					logger.WithContext(ctx).Error(err, "cannot check persistent queues of VMAgent", "url", addr, "name", nsn.String())
					complete = false
					return
				}
				for queuePath, v := range metrics[podutil.PersistentQueueMetricName] {
					for i, u := range urls {
						if podutil.IsPersistentQueueForURL(queuePath, u, customQueuePaths[i]...) {
							sizes[i] += v
							break
						}
					}
				}
			})
		}
	}
	wg.Wait()
	return sizes, complete
}

func remoteWriteQueuePath(spec *vmv1beta1.VMAgentSpec, remoteWriteURL string) string {
	for j, rw := range spec.RemoteWrite {
		if rw.URL == remoteWriteURL {
			return podutil.RemoteWriteQueuePath(spec.ExtraArgs, j)
		}
	}
	return ""
}

// checkLaggingZones sets zs.lagging and cr.Status.LaggingZones by sizes of VMAgent persistent queues.
// It returns true if the set of lagging zones has changed since the previous check.
//
// The check is best effort: a zone is lagging if the size of data pending for it is above the threshold.
// If metrics of some pods cannot be fetched, the zone keeps its previous state.
func (zs *zones) checkLaggingZones(ctx context.Context, rclient client.Client, cr *vmv1alpha1.VMDistributed) (bool, error) {
	prev := sets.New(cr.Status.LaggingZones...)
	lz := cr.Spec.ZoneCommon.LaggingZones
	if !lz.IsEnabled() {
		clear(zs.lagging)
		cr.Status.LaggingZones = nil
		return prev.Len() > 0, nil
	}
	threshold, err := lz.ThresholdBytes.Bytes()
	if err != nil {
		return false, fmt.Errorf("cannot parse zoneCommon.laggingZones.thresholdBytes: %w", err)
	}
	zs.laggingThreshold = threshold
	for i, name := range zs.names {
		zs.lagging[i] = prev.Has(name)
	}
	if !reconcile.IsDryRun() {
		sizes, complete := zs.fetchQueueSizes(ctx, rclient)
		for i := range zs.names {
			switch {
			case sizes[i] > float64(threshold):
				zs.lagging[i] = true
			case complete:
				zs.lagging[i] = false
			}
		}
	}

	// keep zones in the spec order
	lagging := sets.New[string]()
	for i, name := range zs.names {
		if zs.lagging[i] {
			lagging.Insert(name)
		}
	}
	var laggingZones []string
	for i := range cr.Spec.Zones {
		if name := cr.Spec.Zones[i].Name; lagging.Has(name) {
			laggingZones = append(laggingZones, name)
		}
	}
	cr.Status.LaggingZones = laggingZones

	if lagging.Equal(prev) {
		return false, nil
	}
	nsn := types.NamespacedName{Name: cr.Name, Namespace: cr.Namespace}
	logger.WithContext(ctx).Info("lagging zones have changed", "name", nsn.String(), "mode", lz.Mode,
		"laggingZones", laggingZones, "newLagging", sets.List(lagging.Difference(prev)), "recovered", sets.List(prev.Difference(lagging)))
	return true, nil
}

// markCaughtUp clears the lagging state of the zone
func (zs *zones) markCaughtUp(ctx context.Context, cr *vmv1alpha1.VMDistributed, i int) {
	if reconcile.IsDryRun() || i >= len(zs.lagging) || !zs.lagging[i] {
		return
	}
	zs.lagging[i] = false
	name := zs.names[i]
	laggingZones := slices.DeleteFunc(slices.Clone(cr.Status.LaggingZones), func(z string) bool {
		return z == name
	})
	if len(laggingZones) == 0 {
		laggingZones = nil
	}
	cr.Status.LaggingZones = laggingZones
	nsn := types.NamespacedName{Name: cr.Name, Namespace: cr.Namespace}
	logger.WithContext(ctx).Info("zone has caught up", "name", nsn.String(), "zone", name)
}
