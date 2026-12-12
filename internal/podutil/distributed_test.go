package podutil

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
)

type testBackend struct {
	metav1.ObjectMeta
	status vmv1beta1.StatusMetadata
}

func (b *testBackend) GetStatusMetadata() *vmv1beta1.StatusMetadata { return &b.status }
func (b *testBackend) GetRemoteWriteURL() string                    { return "" }

func TestTrafficExcludes(t *testing.T) {
	write, read := TrafficExcludes([]vmv1alpha1.DistributedTrafficMode{
		vmv1alpha1.DistributedTrafficModeReadWrite,
		vmv1alpha1.DistributedTrafficModeReadOnly,
		vmv1alpha1.DistributedTrafficModeWriteOnly,
		vmv1alpha1.DistributedTrafficModeMaintenance,
	})
	assert.Equal(t, []int{1, 3}, write)
	assert.Equal(t, []int{2, 3}, read)
	assert.True(t, AcceptsWrites(vmv1alpha1.DistributedTrafficModeWriteOnly))
	assert.False(t, AcceptsWrites(vmv1alpha1.DistributedTrafficModeMaintenance))
}

func TestSortByPrevOrder(t *testing.T) {
	items := []string{"c", "new", "a", "b"}
	SortByPrevOrder(items, []string{"a", "b", "c"}, func(s string) string { return s })
	assert.Equal(t, []string{"a", "b", "c", "new"}, items)
}

func TestBackendLess(t *testing.T) {
	failed := &testBackend{ObjectMeta: metav1.ObjectMeta{Name: "b", CreationTimestamp: metav1.Now()}, status: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusFailed}}
	ok := &testBackend{ObjectMeta: metav1.ObjectMeta{Name: "a", CreationTimestamp: metav1.Now()}, status: vmv1beta1.StatusMetadata{UpdateStatus: vmv1beta1.UpdateStatusOperational}}
	assert.True(t, BackendLess(failed, ok))
	assert.False(t, BackendLess(ok, failed))
}

func TestUpgradeZones(t *testing.T) {
	var got []int
	err := UpgradeZones(t.Context(), &vmv1alpha1.VMDistributed{}, []bool{true, false, true}, time.Millisecond, func(i int) error {
		got = append(got, i)
		return nil
	})
	assert.NoError(t, err)
	assert.Equal(t, []int{0, 1, 2}, got)
}
