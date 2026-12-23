package vmdistributed

import (
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/build"
	"github.com/VictoriaMetrics/operator/internal/podutil"
)

const defaultStubAddr = podutil.VMAuthDefaultStubAddr

// vmBackendTargetRef builds the read targetRef for backends.
// Backends marked in deprioritized are moved to the end of the list.
func vmBackendTargetRef(backends []vmBackend, deprioritized []bool, kind string, paths []string, owner *metav1.OwnerReference, excludeIds ...int) vmv1beta1.TargetRef {
	// VMAuthReadTargetRef lists objects in reverse order, so deprioritized backends must go first
	order := make([]int, 0, len(backends))
	for _, wantDeprioritized := range []bool{true, false} {
		for i := range backends {
			if (i < len(deprioritized) && deprioritized[i]) == wantDeprioritized {
				order = append(order, i)
			}
		}
	}
	objects := make([]metav1.Object, 0, len(backends))
	var orderedExcludeIds []int
	for pos, i := range order {
		objects = append(objects, backends[i].obj)
		if slices.Contains(excludeIds, i) {
			orderedExcludeIds = append(orderedExcludeIds, pos)
		}
	}
	return podutil.VMAuthReadTargetRef(objects, kind, paths, owner, orderedExcludeIds...)
}

func vmAgentTargetRef(vmAgents []*vmv1beta1.VMAgent, owner *metav1.OwnerReference, excludeIds ...int) vmv1beta1.TargetRef {
	objects := make([]metav1.Object, 0, len(vmAgents))
	for i := range vmAgents {
		objects = append(objects, vmAgents[i])
	}
	return podutil.VMAuthWriteTargetRef(objects, "VMAgent", []string{"/insert/.+", "/api/v1/write"}, owner, excludeIds...)
}

// zoneExclusion defines zone components excluded from VMAuth LB
type zoneExclusion struct {
	idx int
	// read excludes the zone backend from the read list
	read bool
	// write excludes the zone VMAgent from the write list
	write bool
}

func buildVMAuthLB(cr *vmv1alpha1.VMDistributed, zs *zones, exclusions ...zoneExclusion) *vmv1beta1.VMAuth {
	if !ptr.Deref(cr.Spec.VMAuth.Enabled, true) || build.IsControllerDisabled("VMAuth") {
		return nil
	}
	vmAuth := vmv1beta1.VMAuth{
		ObjectMeta: metav1.ObjectMeta{
			Name:            cr.VMAuthName(),
			Namespace:       cr.Namespace,
			OwnerReferences: []metav1.OwnerReference{cr.AsOwner()},
		},
		Spec: *cr.Spec.VMAuth.Spec.DeepCopy(),
	}
	var writeExcludeIds, readExcludeIds []int
	for _, e := range exclusions {
		if e.read {
			readExcludeIds = append(readExcludeIds, e.idx)
		}
		if e.write {
			writeExcludeIds = append(writeExcludeIds, e.idx)
		}
	}
	var deprioritized []bool
	if lz := cr.Spec.ZoneCommon.LaggingZones; lz.IsEnabled() {
		switch lz.Mode {
		case vmv1alpha1.VMDistributedLaggingZonesModeExclude:
			for i, lagging := range zs.lagging {
				if lagging {
					readExcludeIds = append(readExcludeIds, i)
				}
			}
		default:
			deprioritized = zs.lagging
		}
	}
	for i, mode := range zs.trafficModes {
		switch mode {
		case vmv1alpha1.VMDistributedTrafficModeReadOnly:
			writeExcludeIds = append(writeExcludeIds, i)
		case vmv1alpha1.VMDistributedTrafficModeWriteOnly:
			readExcludeIds = append(readExcludeIds, i)
		case vmv1alpha1.VMDistributedTrafficModeMaintenance:
			writeExcludeIds = append(writeExcludeIds, i)
			readExcludeIds = append(readExcludeIds, i)
		}
	}

	owner := cr.AsOwner()
	var kind string
	paths := []string{"/flags", "/metrics"}
	if cr.Spec.BackendType == vmv1alpha1.VMDistributedBackendTypeVMSingle {
		kind = "VMSingle"
		paths = append(paths, "/api/v1/.+")
	} else {
		kind = "VMCluster/vmselect"
		paths = append(paths, "/select/.+", "/admin/tenants")
	}
	var targetRefs []vmv1beta1.TargetRef
	targetRefs = append(targetRefs, vmAgentTargetRef(zs.vmagents, &owner, writeExcludeIds...))
	targetRefs = append(targetRefs, vmBackendTargetRef(zs.backends, deprioritized, kind, paths, &owner, readExcludeIds...))

	vmAuth.Spec.DefaultTargetRefs = targetRefs
	// Force-enabled regardless of user overrides, so zone rotation only proceeds once vmauth
	// has actually reloaded its routing config, not just written it to the API server.
	vmAuth.Spec.WaitForConfigReload = ptr.To(true)
	return &vmAuth
}
