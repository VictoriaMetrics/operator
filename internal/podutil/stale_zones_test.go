package podutil

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/k8stools"
)

func TestStaleZoneWatcher(t *testing.T) {
	const (
		metric = "vmagent_remotewrite_pending_data_bytes"
		urlA   = "http://zone-a/insert/multitenant/prometheus/api/v1/write"
		urlB   = "http://zone-b/insert/multitenant/prometheus/api/v1/write"
	)
	nsn := types.NamespacedName{Name: "dist", Namespace: "default"}
	es := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-eps",
			Namespace: "default",
			Labels:    map[string]string{discoveryv1.LabelServiceName: "vmagent-test"},
		},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"10.0.0.1"}}},
		Ports:       []discoveryv1.EndpointPort{{Name: ptr.To("http"), Port: ptr.To[int32](8080)}},
	}
	rclient := k8stools.GetTestClientWithObjects([]runtime.Object{es})
	agent := &vmv1beta1.VMAgent{ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"}}

	targets := map[types.NamespacedName]StaleZoneTarget{
		nsn: {
			Settings:    StaleZoneSettings{Interval: 0, Threshold: 100, RecoveryChecks: 2},
			Agents:      []AgentMetrics{agent},
			BackendURLs: []string{urlA, urlB},
		},
	}
	w := NewStaleZoneWatcher(rclient, StaleZoneSource{
		MetricName: metric,
		Dimension:  "url",
		Targets: func(context.Context) (map[types.NamespacedName]StaleZoneTarget, error) {
			return targets, nil
		},
		NewObject: func(nsn types.NamespacedName) client.Object {
			return &vmv1alpha1.VMDistributed{ObjectMeta: metav1.ObjectMeta{Name: nsn.Name, Namespace: nsn.Namespace}}
		},
	})
	var values map[string]map[string]float64
	var fetchErr error
	w.fetch = func(context.Context, string) (map[string]map[string]float64, error) {
		return values, fetchErr
	}
	ctx := context.Background()
	step := func(v map[string]float64, err error, wantStale []string, wantEvent bool) {
		t.Helper()
		values = map[string]map[string]float64{metric: v}
		fetchErr = err
		w.next = map[types.NamespacedName]scheduledCheck{}
		w.tick(ctx)
		var gotEvent bool
		select {
		case ev := <-w.Events():
			gotEvent = true
			assert.Equal(t, nsn.Name, ev.Object.GetName())
			assert.Equal(t, nsn.Namespace, ev.Object.GetNamespace())
		default:
		}
		assert.Equal(t, wantEvent, gotEvent)
		assert.ElementsMatch(t, wantStale, w.Stale(nsn).UnsortedList())
	}

	// nothing is pending
	step(map[string]float64{urlA: 0, urlB: 0}, nil, nil, false)
	// below threshold is not stale
	step(map[string]float64{urlA: 100, urlB: 0}, nil, nil, false)
	// above threshold is stale immediately
	step(map[string]float64{urlA: 101, urlB: 0}, nil, []string{urlA}, true)
	// still pending
	step(map[string]float64{urlA: 500, urlB: 0}, nil, []string{urlA}, false)
	// first empty check does not recover
	step(map[string]float64{urlA: 0, urlB: 0}, nil, []string{urlA}, false)
	// fetch errors keep the state and reset the recovery counter
	step(nil, errors.New("boom"), []string{urlA}, false)
	step(map[string]float64{urlA: 0, urlB: 0}, nil, []string{urlA}, false)
	// missing samples are unknown and also reset the recovery counter
	step(map[string]float64{urlB: 0}, nil, []string{urlA}, false)
	step(map[string]float64{urlA: 0, urlB: 0}, nil, []string{urlA}, false)
	// pending resets recovery counter
	step(map[string]float64{urlA: 200, urlB: 0}, nil, []string{urlA}, false)
	step(map[string]float64{urlA: 0, urlB: 0}, nil, []string{urlA}, false)
	// second consecutive empty check recovers
	step(map[string]float64{urlA: 0, urlB: 0}, nil, nil, true)

	// unavailable targets keep their state
	step(map[string]float64{urlA: 1000}, nil, []string{urlA}, true)
	targets = map[types.NamespacedName]StaleZoneTarget{nsn: {Unavailable: true}}
	step(nil, nil, []string{urlA}, false)

	// removed objects drop stale state and notify
	targets = map[types.NamespacedName]StaleZoneTarget{}
	step(nil, nil, nil, true)
}

func TestStaleZoneWatcherReschedulesOnSettingsChange(t *testing.T) {
	nsn := types.NamespacedName{Name: "dist", Namespace: "default"}
	targets := map[types.NamespacedName]StaleZoneTarget{
		nsn: {Settings: StaleZoneSettings{Interval: time.Hour}},
	}
	w := NewStaleZoneWatcher(k8stools.GetTestClientWithObjects(nil), StaleZoneSource{
		Targets: func(context.Context) (map[types.NamespacedName]StaleZoneTarget, error) {
			return targets, nil
		},
	})
	w.tick(context.Background())
	assert.Equal(t, time.Hour, w.next[nsn].interval)
	first := w.next[nsn].at

	w.tick(context.Background())
	assert.Equal(t, first, w.next[nsn].at)

	targets[nsn] = StaleZoneTarget{Settings: StaleZoneSettings{Interval: time.Second}}
	w.tick(context.Background())
	assert.Equal(t, time.Second, w.next[nsn].interval)
	assert.True(t, w.next[nsn].at.Before(first))
}

func TestStaleZoneWatcherTickReportsTargets(t *testing.T) {
	nsn := types.NamespacedName{Name: "dist", Namespace: "default"}
	targets := map[types.NamespacedName]StaleZoneTarget{}
	w := NewStaleZoneWatcher(k8stools.GetTestClientWithObjects(nil), StaleZoneSource{
		Targets: func(context.Context) (map[types.NamespacedName]StaleZoneTarget, error) {
			return targets, nil
		},
	})
	assert.False(t, w.tick(context.Background()))
	targets[nsn] = StaleZoneTarget{Unavailable: true}
	assert.True(t, w.tick(context.Background()))
}
