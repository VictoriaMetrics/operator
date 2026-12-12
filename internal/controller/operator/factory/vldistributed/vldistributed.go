package vldistributed

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/build"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/logger"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/reconcile"
	"github.com/VictoriaMetrics/operator/internal/podutil"
)

const (
	vlAgentQueueMetricName         = "vlagent_remotewrite_pending_data_bytes"
	httpTimeout                    = 10 * time.Second
	defaultEndpointsUpdateInterval = 5 * time.Second
	defaultMetricsCheckInterval    = 50 * time.Second
	defaultStatusCheckInterval     = 5 * time.Second
)

// CreateOrUpdate handles VL deployment reconciliation.
func CreateOrUpdate(ctx context.Context, cr *vmv1alpha1.VLDistributed, rclient client.Client, opts ...podutil.Option) error {
	// No actions performed if CR is paused
	if cr.Paused() {
		return nil
	}

	if !build.MustSkipRuntimeValidation() {
		if err := cr.Validate(); err != nil {
			return err
		}
	}
	nsn := types.NamespacedName{
		Name:      cr.Name,
		Namespace: cr.Namespace,
	}

	logger.WithContext(ctx).Info("starting reconciliation", "name", nsn.String())

	// build VLDistributed desired zones state
	zs, err := getZones(ctx, rclient, cr)
	if err != nil {
		return fmt.Errorf("failed to build distributed zones VLDistributed=%s: %w", nsn.String(), err)
	}
	if p := podutil.NewOptions(opts...).StaleZones; p != nil && cr.Spec.ZoneCommon.StaleZoneExclusion.IsEnabled() {
		zs.stale = func() sets.Set[string] { return p.Stale(nsn) }
	}

	pause := cr.Spec.ZoneCommon.UpdatePause.Duration
	if reconcile.IsDryRun() {
		pause = 0
	}
	if err := podutil.UpgradeZones(ctx, cr, zs.hasChanges, pause, func(i int) error {
		return zs.upgrade(ctx, rclient, cr, i)
	}); err != nil {
		return err
	}

	logger.WithContext(ctx).Info("reconciliation completed", "name", nsn.String())
	return nil
}
