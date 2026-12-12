package podutil

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	vmv1alpha1 "github.com/VictoriaMetrics/operator/api/operator/v1alpha1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/logger"
)

const (
	staleZoneTickInterval   = time.Second
	staleZoneIdleInterval   = 10 * time.Second
	staleZoneEventsCapacity = 64
	staleZoneHTTPTimeout    = 10 * time.Second
)

// StaleZoneSettings defines how persistent queues of agents are checked
type StaleZoneSettings struct {
	Interval       time.Duration
	Threshold      float64
	RecoveryChecks int
}

// StaleZoneTarget is a set of agents and zone backends of a single object to check
type StaleZoneTarget struct {
	Settings    StaleZoneSettings
	Agents      []AgentMetrics
	BackendURLs []string
	Unavailable bool
}

// StaleZoneSource provides objects to watch
type StaleZoneSource struct {
	MetricName string
	Dimension  string
	Targets    func(ctx context.Context) (map[types.NamespacedName]StaleZoneTarget, error)
	NewObject  func(nsn types.NamespacedName) client.Object
}

type queueObservation int

const (
	queueUnknown queueObservation = iota
	queueEmpty
	queuePending
)

type scheduledCheck struct {
	at       time.Time
	interval time.Duration
}

type backendState struct {
	stale       bool
	emptyChecks int
}

// StaleZoneWatcher periodically checks persistent queues of agents and tracks backends
// with a non-empty queue, which data is possibly stale.
//
// It implements manager.Runnable. Changes of the stale backends are sent to Events.
type StaleZoneWatcher struct {
	rclient    client.Client
	httpClient *http.Client
	src        StaleZoneSource
	events     chan event.GenericEvent
	fetch      func(ctx context.Context, addr string) (map[string]map[string]float64, error)

	mu    sync.RWMutex
	state map[types.NamespacedName]map[string]*backendState
	next  map[types.NamespacedName]scheduledCheck
}

// NewStaleZoneWatcher returns a new StaleZoneWatcher for the given source
func NewStaleZoneWatcher(rclient client.Client, src StaleZoneSource) *StaleZoneWatcher {
	w := &StaleZoneWatcher{
		rclient:    rclient,
		httpClient: &http.Client{Timeout: staleZoneHTTPTimeout},
		src:        src,
		events:     make(chan event.GenericEvent, staleZoneEventsCapacity),
		state:      make(map[types.NamespacedName]map[string]*backendState),
		next:       make(map[types.NamespacedName]scheduledCheck),
	}
	w.fetch = func(ctx context.Context, addr string) (map[string]map[string]float64, error) {
		return FetchMetricsValues(ctx, w.httpClient, addr, []MetricQuery{{Name: src.MetricName, Dimension: src.Dimension}})
	}
	return w
}

// Events returns a channel with the objects, which stale backends have changed
func (w *StaleZoneWatcher) Events() <-chan event.GenericEvent {
	return w.events
}

// Stale returns the backend URLs of the object nsn, which data is possibly stale
func (w *StaleZoneWatcher) Stale(nsn types.NamespacedName) sets.Set[string] {
	w.mu.RLock()
	defer w.mu.RUnlock()
	result := sets.New[string]()
	for url, s := range w.state[nsn] {
		if s.stale {
			result.Insert(url)
		}
	}
	return result
}

// Start implements manager.Runnable
func (w *StaleZoneWatcher) Start(ctx context.Context) error {
	for {
		interval := staleZoneTickInterval
		if !w.tick(ctx) {
			interval = staleZoneIdleInterval
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

func (w *StaleZoneWatcher) tick(ctx context.Context) bool {
	targets, err := w.src.Targets(ctx)
	if err != nil {
		logger.WithContext(ctx).Error(err, "failed to get targets for stale zones check")
		return true
	}
	w.mu.Lock()
	var removed []types.NamespacedName
	for nsn, backends := range w.state {
		if _, ok := targets[nsn]; ok {
			continue
		}
		for _, s := range backends {
			if s.stale {
				removed = append(removed, nsn)
				break
			}
		}
		delete(w.state, nsn)
	}
	for nsn := range w.next {
		if _, ok := targets[nsn]; !ok {
			delete(w.next, nsn)
		}
	}
	w.mu.Unlock()
	for _, nsn := range removed {
		w.notify(ctx, nsn)
	}

	now := time.Now()
	for nsn, t := range targets {
		if ctx.Err() != nil {
			return true
		}
		w.mu.Lock()
		sc, scheduled := w.next[nsn]
		due := !scheduled || sc.interval != t.Settings.Interval || !now.Before(sc.at)
		if due && !t.Unavailable {
			w.next[nsn] = scheduledCheck{at: now.Add(t.Settings.Interval), interval: t.Settings.Interval}
		}
		w.mu.Unlock()
		if !due || t.Unavailable {
			continue
		}
		observations := w.observe(ctx, t)
		if w.apply(nsn, t, observations) {
			w.notify(ctx, nsn)
		}
	}
	return len(targets) > 0
}

func (w *StaleZoneWatcher) notify(ctx context.Context, nsn types.NamespacedName) {
	select {
	case w.events <- event.GenericEvent{Object: w.src.NewObject(nsn)}:
	case <-ctx.Done():
	}
}

func (w *StaleZoneWatcher) observe(ctx context.Context, t StaleZoneTarget) map[string]queueObservation {
	pending := sets.New[string]()
	missing := sets.New[string]()
	incomplete := false
	var checked bool
	for _, agent := range t.Agents {
		addrs := GetMetricsAddrs(ctx, w.rclient, agent)
		if addrs.Len() == 0 {
			incomplete = true
			continue
		}
		for _, addr := range sets.List(addrs) {
			values, err := w.fetch(ctx, addr)
			if err != nil {
				logger.WithContext(ctx).V(1).Info("failed to get agent metrics for stale zones check", "url", addr, "error", err.Error())
				incomplete = true
				continue
			}
			checked = true
			for _, url := range t.BackendURLs {
				v, ok := values[w.src.MetricName][url]
				switch {
				case !ok:
					missing.Insert(url)
				case v > t.Settings.Threshold:
					pending.Insert(url)
				}
			}
		}
	}
	result := make(map[string]queueObservation, len(t.BackendURLs))
	for _, url := range t.BackendURLs {
		switch {
		case pending.Has(url):
			result[url] = queuePending
		case checked && !incomplete && !missing.Has(url):
			result[url] = queueEmpty
		default:
			result[url] = queueUnknown
		}
	}
	return result
}

func (w *StaleZoneWatcher) apply(nsn types.NamespacedName, t StaleZoneTarget, observations map[string]queueObservation) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	backends := w.state[nsn]
	if backends == nil {
		backends = make(map[string]*backendState)
		w.state[nsn] = backends
	}
	var changed bool
	for url := range backends {
		if !slices.Contains(t.BackendURLs, url) {
			changed = changed || backends[url].stale
			delete(backends, url)
		}
	}
	for _, url := range t.BackendURLs {
		s := backends[url]
		if s == nil {
			s = &backendState{}
			backends[url] = s
		}
		switch observations[url] {
		case queuePending:
			s.emptyChecks = 0
			if !s.stale {
				s.stale = true
				changed = true
			}
		case queueUnknown:
			s.emptyChecks = 0
		case queueEmpty:
			if !s.stale {
				continue
			}
			s.emptyChecks++
			if s.emptyChecks >= max(t.Settings.RecoveryChecks, 1) {
				s.stale = false
				s.emptyChecks = 0
				changed = true
			}
		}
	}
	return changed
}

// StaleZonesProvider returns the backend URLs of the object, which data is possibly stale
type StaleZonesProvider interface {
	Stale(nsn types.NamespacedName) sets.Set[string]
}

// Options customize reconciliation of distributed objects
type Options struct {
	StaleZones StaleZonesProvider
}

// Option customizes reconciliation of distributed objects
type Option func(*Options)

// WithStaleZones excludes the zones reported by p from read traffic
func WithStaleZones(p StaleZonesProvider) Option {
	return func(o *Options) {
		o.StaleZones = p
	}
}

// NewOptions applies opts to the default Options
func NewOptions(opts ...Option) Options {
	var o Options
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// StaleReadExcludes returns indexes of zones with possibly stale data to exclude from read traffic.
// excluded are indexes of zones, which are already excluded.
// At least one zone is always kept readable.
func StaleReadExcludes(backendURLs []string, stale sets.Set[string], excluded []int) []int {
	if stale.Len() == 0 {
		return nil
	}
	var result []int
	var readable int
	for i, url := range backendURLs {
		if slices.Contains(excluded, i) {
			continue
		}
		if stale.Has(url) {
			result = append(result, i)
		} else {
			readable++
		}
	}
	if readable == 0 {
		return nil
	}
	return result
}

// DistributedObject is an object with zones, which are checked for stale data
type DistributedObject struct {
	client.Object
	Paused    bool
	Exclusion *vmv1alpha1.StaleZoneExclusion
	Zones     func(ctx context.Context) (backendURLs []string, agents []AgentMetrics, err error)
}

// DistributedTargets returns StaleZoneSource.Targets for the objects returned by list
func DistributedTargets(list func(ctx context.Context) ([]DistributedObject, error)) func(ctx context.Context) (map[types.NamespacedName]StaleZoneTarget, error) {
	return func(ctx context.Context) (map[types.NamespacedName]StaleZoneTarget, error) {
		objects, err := list(ctx)
		if err != nil {
			return nil, err
		}
		result := make(map[types.NamespacedName]StaleZoneTarget)
		for _, o := range objects {
			if !o.Exclusion.IsEnabled() || o.Paused || !o.GetDeletionTimestamp().IsZero() {
				continue
			}
			urls, agents, err := o.Zones(ctx)
			if err != nil {
				logger.WithContext(ctx).Error(err, "failed to build zones for stale zones check", "name", o.GetName(), "namespace", o.GetNamespace())
				result[types.NamespacedName{Name: o.GetName(), Namespace: o.GetNamespace()}] = StaleZoneTarget{Unavailable: true}
				continue
			}
			result[types.NamespacedName{Name: o.GetName(), Namespace: o.GetNamespace()}] = StaleZoneTarget{
				Settings: StaleZoneSettings{
					Interval:       o.Exclusion.GetCheckInterval(),
					Threshold:      float64(o.Exclusion.ThresholdBytes),
					RecoveryChecks: o.Exclusion.GetRecoveryChecks(),
				},
				Agents:      agents,
				BackendURLs: urls,
			}
		}
		return result, nil
	}
}
