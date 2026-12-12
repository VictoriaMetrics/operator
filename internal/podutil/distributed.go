package podutil

import (
	"context"
	"fmt"
	"sort"
	"time"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/logger"
)

// Backend is a storage backend of a distributed zone.
type Backend interface {
	metav1.Object
	GetStatusMetadata() *vmv1beta1.StatusMetadata
	GetRemoteWriteURL() string
}

// BackendLess orders backends, so that not existing or failed ones are updated first.
// The rest is sorted by observedGeneration in descending order and then by name in ascending order.
func BackendLess(a, b Backend) bool {
	nonOperationalA := a.GetStatusMetadata().UpdateStatus != vmv1beta1.UpdateStatusOperational
	nonOperationalB := b.GetStatusMetadata().UpdateStatus != vmv1beta1.UpdateStatusOperational
	if nonOperationalA != nonOperationalB {
		return nonOperationalA
	}
	zeroA := a.GetCreationTimestamp().Time.IsZero()
	zeroB := b.GetCreationTimestamp().Time.IsZero()
	if zeroA != zeroB {
		return zeroA
	}
	genA := a.GetStatusMetadata().ObservedGeneration
	genB := b.GetStatusMetadata().ObservedGeneration
	if genA != genB {
		return genA > genB
	}
	return a.GetName() < b.GetName()
}

// SortByPrevOrder keeps items in the order they had in prev, new items go last.
func SortByPrevOrder[T any](items []T, prev []T, key func(T) string) {
	order := make(map[string]int, len(prev))
	for i, p := range prev {
		order[key(p)] = i
	}
	sort.SliceStable(items, func(i, j int) bool {
		idxI, okI := order[key(items[i])]
		idxJ, okJ := order[key(items[j])]
		if !okI {
			return false
		}
		if !okJ {
			return true
		}
		return idxI < idxJ
	})
}

// TrafficExcludes returns indexes of zones to exclude from write and read traffic according to their traffic modes.
func TrafficExcludes(modes []vmv1alpha1.DistributedTrafficMode) (write, read []int) {
	for i, mode := range modes {
		switch mode {
		case vmv1alpha1.DistributedTrafficModeReadOnly:
			write = append(write, i)
		case vmv1alpha1.DistributedTrafficModeWriteOnly:
			read = append(read, i)
		case vmv1alpha1.DistributedTrafficModeMaintenance:
			write = append(write, i)
			read = append(read, i)
		}
	}
	return write, read
}

// AcceptsWrites returns true if a zone with a single node backend accepts writes in the given traffic mode.
func AcceptsWrites(mode vmv1alpha1.DistributedTrafficMode) bool {
	return mode != vmv1alpha1.DistributedTrafficModeReadOnly && mode != vmv1alpha1.DistributedTrafficModeMaintenance
}

// GetOrInit loads obj by name or sets its metadata to be created if it doesn't exist.
func GetOrInit(ctx context.Context, rclient client.Client, obj client.Object, name, namespace string, owner metav1.OwnerReference) error {
	nsn := types.NamespacedName{Name: name, Namespace: namespace}
	if err := rclient.Get(ctx, nsn, obj); err != nil {
		if !k8serrors.IsNotFound(err) {
			return fmt.Errorf("unexpected error during attempt to get %T=%s: %w", obj, nsn.String(), err)
		}
		obj.SetName(name)
		obj.SetNamespace(namespace)
		obj.SetOwnerReferences([]metav1.OwnerReference{owner})
	}
	return nil
}

// UpgradeZones calls upgrade for each zone one by one and pauses between zones with changes.
func UpgradeZones(ctx context.Context, cr client.Object, hasChanges []bool, pause time.Duration, upgrade func(i int) error) error {
	last := max(0, len(hasChanges)-1)
	for i := range hasChanges {
		if err := upgrade(i); err != nil {
			return err
		}
		if i != last && hasChanges[i] && pause > 0 {
			logger.WithContext(ctx).Info("pausing between zone updates", "name", client.ObjectKeyFromObject(cr).String(), "zone", fmt.Sprintf("%d/%d", i+1, len(hasChanges)), "updatePause", pause)
			select {
			case <-time.After(pause):
			case <-ctx.Done():
				return fmt.Errorf("update of %T=%s was canceled by controller", cr, client.ObjectKeyFromObject(cr))
			}
		}
	}
	return nil
}
