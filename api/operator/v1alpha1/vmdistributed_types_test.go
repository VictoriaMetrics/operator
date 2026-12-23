package v1alpha1

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
)

func TestValidateVMDistributed(t *testing.T) {
	type opts struct {
		cr    VMDistributed
		isErr bool
	}
	f := func(o opts) {
		t.Helper()
		err := o.cr.Validate()
		if o.isErr {
			assert.Error(t, err)
		} else {
			assert.NoError(t, err)
		}
	}

	// no zone name defined error
	f(opts{
		cr: VMDistributed{
			ObjectMeta: metav1.ObjectMeta{
				Name: "test",
			},
			Spec: VMDistributedSpec{
				Zones: []VMDistributedZone{
					{
						VMCluster: VMDistributedZoneCluster{Name: "a"},
					},
				},
			},
		},
		isErr: true,
	})

	// duplicated zone names
	f(opts{
		cr: VMDistributed{
			ObjectMeta: metav1.ObjectMeta{
				Name: "test",
			},
			Spec: VMDistributedSpec{
				Zones: []VMDistributedZone{
					{
						Name:      "zone-1",
						VMCluster: VMDistributedZoneCluster{Name: "a"},
					},
					{
						Name:      "zone-1",
						VMCluster: VMDistributedZoneCluster{Name: "b"},
					},
				},
			},
		},
		isErr: true,
	})

	// same vmcluster in two zones
	f(opts{
		cr: VMDistributed{
			ObjectMeta: metav1.ObjectMeta{
				Name: "test",
			},
			Spec: VMDistributedSpec{
				Zones: []VMDistributedZone{
					{
						Name:      "zone-1",
						VMCluster: VMDistributedZoneCluster{Name: "a"},
					},
					{
						Name:      "zone-2",
						VMCluster: VMDistributedZoneCluster{Name: "a"},
					},
				},
			},
		},
		isErr: true,
	})

	// same vmsingle in two zones
	f(opts{
		cr: VMDistributed{
			ObjectMeta: metav1.ObjectMeta{
				Name: "test",
			},
			Spec: VMDistributedSpec{
				BackendType: VMDistributedBackendTypeVMSingle,
				Zones: []VMDistributedZone{
					{
						Name:     "zone-1",
						VMSingle: &VMDistributedZoneSingle{Name: "a"},
					},
					{
						Name:     "zone-2",
						VMSingle: &VMDistributedZoneSingle{Name: "a"},
					},
				},
			},
		},
		isErr: true,
	})

	// backendType=VMSingle incompatible with vmcluster config in zone
	f(opts{
		cr: VMDistributed{
			ObjectMeta: metav1.ObjectMeta{
				Name: "test",
			},
			Spec: VMDistributedSpec{
				BackendType: VMDistributedBackendTypeVMSingle,
				Zones: []VMDistributedZone{
					{
						Name:     "zone-1",
						VMSingle: &VMDistributedZoneSingle{Name: "single-a"},
						VMCluster: VMDistributedZoneCluster{Spec: vmv1beta1.VMClusterSpec{
							VMInsert: &vmv1beta1.VMInsert{},
						}},
					},
				},
			},
		},
		isErr: true,
	})

	// backendType=VMSingle incompatible with common vmcluster config
	f(opts{
		cr: VMDistributed{
			ObjectMeta: metav1.ObjectMeta{
				Name: "test",
			},
			Spec: VMDistributedSpec{
				BackendType: VMDistributedBackendTypeVMSingle,
				ZoneCommon: VMDistributedZoneCommon{
					VMSingle: &VMDistributedZoneSingle{
						Spec: &vmv1beta1.VMSingleSpec{},
					},
					VMCluster: VMDistributedZoneCluster{Spec: vmv1beta1.VMClusterSpec{
						VMInsert: &vmv1beta1.VMInsert{},
					}},
				},
				Zones: []VMDistributedZone{
					{
						Name: "zone-1",
					},
				},
			},
		},
		isErr: true,
	})
	// backendType=VMCluster (default) incompatible with common vmsingle config
	f(opts{
		cr: VMDistributed{
			ObjectMeta: metav1.ObjectMeta{
				Name: "test",
			},
			Spec: VMDistributedSpec{
				ZoneCommon: VMDistributedZoneCommon{
					VMSingle: &VMDistributedZoneSingle{
						Spec: &vmv1beta1.VMSingleSpec{},
					},
				},
				Zones: []VMDistributedZone{
					{
						Name: "zone-1",
					},
				},
			},
		},
		isErr: true,
	})

	withLaggingZones := func(lz *VMDistributedLaggingZones) VMDistributed {
		return VMDistributed{
			ObjectMeta: metav1.ObjectMeta{Name: "test"},
			Spec: VMDistributedSpec{
				ZoneCommon: VMDistributedZoneCommon{
					LaggingZones: lz,
					VMCluster: VMDistributedZoneCluster{Spec: vmv1beta1.VMClusterSpec{
						VMInsert: &vmv1beta1.VMInsert{},
						VMSelect: &vmv1beta1.VMSelect{},
					}},
				},
				Zones: []VMDistributedZone{{Name: "zone-1"}},
			},
		}
	}

	// valid lagging zones config
	f(opts{
		cr: withLaggingZones(&VMDistributedLaggingZones{
			Enabled:        true,
			Mode:           VMDistributedLaggingZonesModeExclude,
			CheckInterval:  &metav1.Duration{Duration: 10 * time.Second},
			ThresholdBytes: ptr.To(vmv1beta1.BytesString("100MiB")),
		}),
	})

	// lagging zones with non-positive checkInterval
	f(opts{
		cr: withLaggingZones(&VMDistributedLaggingZones{
			Enabled:       true,
			CheckInterval: &metav1.Duration{},
		}),
		isErr: true,
	})

	// lagging zones with disabled vmauth
	cr := withLaggingZones(&VMDistributedLaggingZones{Enabled: true})
	cr.Spec.VMAuth.Enabled = ptr.To(false)
	f(opts{
		cr:    cr,
		isErr: true,
	})

	// disabled lagging zones with disabled vmauth
	cr = withLaggingZones(&VMDistributedLaggingZones{Mode: VMDistributedLaggingZonesModeExclude})
	cr.Spec.VMAuth.Enabled = ptr.To(false)
	f(opts{
		cr: cr,
	})

	// lagging zones with invalid thresholdBytes
	f(opts{
		cr: withLaggingZones(&VMDistributedLaggingZones{
			Enabled:        true,
			ThresholdBytes: ptr.To(vmv1beta1.BytesString("100Mi")),
		}),
		isErr: true,
	})
}

func TestEnsureNoVMOwners(t *testing.T) {
	cr := &VMDistributed{
		TypeMeta: metav1.TypeMeta{
			APIVersion: SchemeGroupVersion.String(),
			Kind:       "VMDistributed",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vdc",
			Namespace: "default",
			UID:       k8stypes.UID("owner-uid"),
		},
	}
	otherCR := &VMDistributed{
		TypeMeta: metav1.TypeMeta{
			APIVersion: SchemeGroupVersion.String(),
			Kind:       "VMDistributed",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "other",
			Namespace: "default",
			UID:       k8stypes.UID("other-uid"),
		},
	}

	vmc := &vmv1beta1.VMCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vmc",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: otherCR.APIVersion,
					Kind:       otherCR.Kind,
					Name:       otherCR.Name,
					UID:        otherCR.UID,
				},
			},
		},
	}

	err := cr.Owns(vmc)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "is owned by other distributed resource")
}
