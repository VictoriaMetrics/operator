package reconcile

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/finalize"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/logger"
)

// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups="",resources=pods/eviction,verbs=create
// +kubebuilder:rbac:groups=apps,resources=statefulsets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=statefulsets/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=apps,resources=statefulsets/finalizers,verbs=update

const podRevisionLabel = "controller-revision-hash"

// StatefulSetOpts options for StatefulSet update
// HPA and UpdateReplicaCount optional
type StatefulSetOpts struct {
	SelectorLabels            map[string]string
	PatchSpec                 func(existingSpec, newSpec *appsv1.StatefulSetSpec)
	UpdateBehavior            *vmv1beta1.StatefulSetUpdateStrategyBehavior
	IgnoreNotReadyPodOrdinals sets.Set[int32]
}

func waitForStatefulSetReady(ctx context.Context, rclient client.Client, newObj *appsv1.StatefulSet, ignoreNotReadyPodOrdinals sets.Set[int32]) error {
	if dryRun {
		return nil
	}
	err := wait.PollUntilContextTimeout(ctx, podWaitReadyInterval, appWaitReadyTimeout, true, func(ctx context.Context) (done bool, err error) {
		var existingObj appsv1.StatefulSet
		if err := rclient.Get(ctx, types.NamespacedName{Namespace: newObj.Namespace, Name: newObj.Name}, &existingObj); err != nil {
			if k8serrors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		if existingObj.Generation > existingObj.Status.ObservedGeneration ||
			// special case to prevent possible race condition between updated object and local cache
			// See this issue https://github.com/VictoriaMetrics/operator/issues/1579
			newObj.Generation > existingObj.Generation {
			return false, nil
		}
		// nil replicas signals HPA manages the count; use the live value so the
		// comparison stays self-consistent even when HPA changes replicas mid-rollout.
		targetReplicas := newObj.Spec.Replicas
		if targetReplicas == nil {
			targetReplicas = existingObj.Spec.Replicas
		}
		if targetReplicas == nil {
			return true, nil
		}
		if ignoreNotReadyPodOrdinals.Len() == 0 {
			if *targetReplicas != existingObj.Status.UpdatedReplicas {
				return false, nil
			}
			return *targetReplicas == existingObj.Status.ReadyReplicas, nil
		}
		// status.updatedReplicas doesn't count terminating pods, e.g. a pod stuck terminating on a shut down node,
		// so check each pod, which is not excluded by ignoreNotReadyPodOrdinals, individually
		var podList corev1.PodList
		if err := rclient.List(ctx, &podList, &client.ListOptions{
			Namespace:     newObj.Namespace,
			LabelSelector: labels.SelectorFromSet(newObj.Spec.Selector.MatchLabels),
		}); err != nil {
			return false, err
		}
		readyOrdinals := sets.New[int32]()
		for _, pod := range podList.Items {
			// a pod counts only if it isn't terminating and already runs the latest revision,
			// so a pod that is ready but not yet updated keeps the wait going until k8s replaces it
			if !pod.DeletionTimestamp.IsZero() || pod.Labels[podRevisionLabel] != existingObj.Status.UpdateRevision {
				continue
			}
			if PodIsReady(&pod, newObj.Spec.MinReadySeconds) {
				if ordinal, err := podOrdinal(pod.Name); err == nil {
					readyOrdinals.Insert(ordinal)
				}
			}
		}
		for i := int32(0); i < *targetReplicas; i++ {
			if ignoreNotReadyPodOrdinals.Has(i) {
				continue
			}
			if !readyOrdinals.Has(i) {
				return false, nil
			}
		}
		return true, nil
	})
	if err != nil {
		return reportFirstNotReadyPodOnError(ctx, rclient, fmt.Errorf("cannot wait for statefulSet=%s to become ready: %w", newObj.Name, err), newObj.Namespace, labels.SelectorFromSet(newObj.Spec.Selector.MatchLabels), newObj.Spec.MinReadySeconds)
	}
	return nil
}

// StatefulSet performs create and update operations for given statefulSet with STSOptions
func StatefulSet(ctx context.Context, rclient client.Client, newObj, prevObj *appsv1.StatefulSet, owner *metav1.OwnerReference, o *StatefulSetOpts) error {
	if err := validateStatefulSet(newObj); err != nil {
		return err
	}
	var recreatePod bool
	var prevMeta *metav1.ObjectMeta
	var prevTemplateAnnotations map[string]string
	var prevVCTs []corev1.PersistentVolumeClaim
	if prevObj != nil {
		prevMeta = &prevObj.ObjectMeta
		prevTemplateAnnotations = prevObj.Spec.Template.Annotations
		prevVCTs = prevObj.Spec.VolumeClaimTemplates
	}

	rclient.Scheme().Default(newObj)
	desiredSpec := newObj.Spec.DeepCopy()
	updateStrategy := newObj.Spec.UpdateStrategy.Type
	nsn := types.NamespacedName{Name: newObj.Name, Namespace: newObj.Namespace}
	removeFinalizer := true
	if o == nil {
		o = new(StatefulSetOpts)
	}
	var existingObj appsv1.StatefulSet
	var hpaManaged bool
	err := retryOnConflict(func() error {
		newObj.Spec = *desiredSpec.DeepCopy()
		existingObj = appsv1.StatefulSet{}
		hpaManaged = false
		if err := rclient.Get(ctx, nsn, &existingObj); err != nil {
			if k8serrors.IsNotFound(err) {
				logger.WithContext(ctx).Info(fmt.Sprintf("creating new StatefulSet=%s", nsn.String()))
				if err = rclient.Create(ctx, newObj); err != nil {
					return fmt.Errorf("cannot create new StatefulSet=%s: %w", nsn.String(), err)
				}
				updateStrategy = appsv1.RollingUpdateStatefulSetStrategyType
				return nil
			}
			return fmt.Errorf("cannot get StatefulSet=%s: %w", nsn.String(), err)
		}
		if err := collectGarbage(ctx, rclient, &existingObj, removeFinalizer); err != nil {
			return err
		}

		if o.PatchSpec != nil {
			o.PatchSpec(&existingObj.Spec, &newObj.Spec)
			// nil replicas is a convention from PatchSpec meaning HPA manages the replica count;
			// restore the live value so the update does not overwrite it.
			if newObj.Spec.Replicas == nil && existingObj.Spec.Replicas != nil {
				hpaManaged = true
				newObj.Spec.Replicas = existingObj.Spec.Replicas
			}
		}

		mustRecreateSTS, mustRecreatePod := isSTSRecreateRequired(ctx, &existingObj, newObj, prevVCTs)
		if mustRecreateSTS {
			recreatePod = mustRecreatePod
			if err := finalize.RemoveFinalizer(ctx, rclient, &existingObj); err != nil {
				return fmt.Errorf("failed to remove finalizer from StatefulSet=%s: %w", nsn.String(), err)
			}
			opts := client.DeleteOptions{
				PropagationPolicy: ptr.To(metav1.DeletePropagationOrphan),
			}
			if err := rclient.Delete(ctx, &existingObj, &opts); err != nil {
				return err
			}
			return newErrRecreate(ctx, &existingObj)
		}

		metaChanged, err := mergeMeta(&existingObj, newObj, prevMeta, owner, removeFinalizer)
		if err != nil {
			return err
		}
		logMessageMetadata := []string{fmt.Sprintf("name=%s, is_prev_nil=%t", nsn.String(), prevObj == nil)}
		newObj.Spec.Template.Annotations = mergeMaps(existingObj.Spec.Template.Annotations, newObj.Spec.Template.Annotations, prevTemplateAnnotations)
		specDiff := diffDeepDerivative(newObj.Spec, existingObj.Spec, "spec")
		needsUpdate := metaChanged || len(specDiff) > 0
		if !needsUpdate {
			return nil
		}
		existingObj.Spec = newObj.Spec
		logger.WithContext(ctx).Info(fmt.Sprintf("updating Statefulset %s", strings.Join(logMessageMetadata, ", ")), "spec_diff", specDiff)
		if err := rclient.Update(ctx, &existingObj); err != nil {
			return fmt.Errorf("cannot perform update on StatefulSet=%s: %w", nsn.String(), err)
		}
		return nil
	})
	if err != nil {
		return err
	}

	// check if pvcs need to resize
	if len(newObj.Spec.VolumeClaimTemplates) > 0 {
		if err := updateSTSPVC(ctx, rclient, newObj, prevVCTs, existingObj.Status.Replicas, o.IgnoreNotReadyPodOrdinals); err != nil {
			return err
		}
	}

	// perform manual update only with OnDelete policy, which is default.
	switch updateStrategy {
	case appsv1.OnDeleteStatefulSetStrategyType:
		opts := rollingUpdateOpts{
			recreate:               recreatePod,
			selector:               o.SelectorLabels,
			maxUnavailable:         1,
			ignoreNotReadyOrdinals: o.IgnoreNotReadyPodOrdinals,
		}
		if o.UpdateBehavior != nil {
			if o.UpdateBehavior.MaxUnavailable.String() == "100%" {
				opts.delete = true
			}
			opts.maxUnavailable, err = intstr.GetScaledValueFromIntOrPercent(o.UpdateBehavior.MaxUnavailable, int(*newObj.Spec.Replicas), false)
			if err != nil {
				return err
			}
		}
		if err := performRollingUpdateOnSts(ctx, rclient, newObj, opts); err != nil {
			return fmt.Errorf("cannot handle rolling-update on StatefulSet=%s: %w", nsn.String(), err)
		}
		return nil
	default:
		logger.WithContext(ctx).Info(fmt.Sprintf("ignoring custom update behavior settings with update strategy=%s on StatefulSet=%s", updateStrategy, nsn.String()))
		if hpaManaged {
			newObj.Spec.Replicas = nil
		}
		if err := waitForStatefulSetReady(ctx, rclient, newObj, o.IgnoreNotReadyPodOrdinals); err != nil {
			return fmt.Errorf("cannot ensure that statefulset is ready with strategy=%q: %w", updateStrategy, err)
		}
	}
	return err
}

// this change is needed to properly handle revision version fields
// object was processed by controller-manager
// if ObservedGeneration matches current generation
func getLatestStsState(ctx context.Context, rclient client.Client, targetSTS types.NamespacedName) (*appsv1.StatefulSet, error) {
	var sts appsv1.StatefulSet
	err := wait.PollUntilContextTimeout(ctx, podWaitReadyInterval,
		appWaitReadyTimeout, true, func(ctx context.Context) (done bool, err error) {
			if err := rclient.Get(ctx, targetSTS, &sts); err != nil {
				return true, err
			}
			if sts.Generation > sts.Status.ObservedGeneration {
				return false, nil
			}
			return true, nil
		})

	if err != nil {
		return nil, fmt.Errorf("cannot wait for StatefulSet=%s observedGeneration to reach generation=%d, current observedGeneration=%d: %w", targetSTS.String(), sts.Generation, sts.Status.ObservedGeneration, err)
	}
	return &sts, nil
}

type rollingUpdateOpts struct {
	recreate               bool
	maxUnavailable         int
	selector               map[string]string
	delete                 bool
	ignoreNotReadyOrdinals sets.Set[int32]
}

// patchSTSCurrentRevision patches statefulset status.currentRevision to match status.updateRevision
// after all pods are updated. This is needed because Kubernetes does not update currentRevision
// for OnDelete strategy, leaving stale data visible to monitoring tools.
// See https://github.com/VictoriaMetrics/operator/issues/1242
func patchSTSCurrentRevision(ctx context.Context, rclient client.Client, nsn types.NamespacedName, updateRevision string, replicas int32) error {
	var sts appsv1.StatefulSet
	if err := rclient.Get(ctx, nsn, &sts); err != nil {
		return fmt.Errorf("cannot get statefulset for status update: %w", err)
	}
	if sts.Status.CurrentRevision == updateRevision {
		return nil
	}
	logger.WithContext(ctx).Info(fmt.Sprintf("updating statefulset=%s/%s status currentRevision from %q to %q", nsn.Namespace, nsn.Name, sts.Status.CurrentRevision, updateRevision))
	sts.Status.CurrentRevision = updateRevision
	// currentReplicas is not updated with OnDelete strategy too
	sts.Status.CurrentReplicas = replicas
	if err := rclient.Status().Update(ctx, &sts); err != nil {
		return fmt.Errorf("cannot update statefulset=%s/%s currentRevision status: %w", nsn.Namespace, nsn.Name, err)
	}
	return nil
}

// we perform rolling update on sts by manually evicting pods one by one or in batches
// we check sts revision (kubernetes controller-manager is responsible for that)
// and compare pods revision label with sts revision
// if it doesn't match - updated is needed
func performRollingUpdateOnSts(ctx context.Context, rclient client.Client, obj *appsv1.StatefulSet, o rollingUpdateOpts) error {
	if dryRun {
		return nil
	}
	time.Sleep(podWaitReadyInterval)
	nsn := types.NamespacedName{
		Name:      obj.Name,
		Namespace: obj.Namespace,
	}
	sts, err := getLatestStsState(ctx, rclient, nsn)
	if err != nil {
		return err
	}
	neededPodCount := 0
	if sts.Spec.Replicas != nil {
		neededPodCount = int(*sts.Spec.Replicas)
	}

	stsVersion := sts.Status.UpdateRevision
	if stsVersion == "" {
		return fmt.Errorf("sts.Status.UpdateRevision is empty. Update cannot be performed. Please check logs of Kubernetes controller-manager or change rollingUpdateStrategy to RollingUpdate")
	}
	l := logger.WithContext(ctx)
	// fast path
	if neededPodCount < 1 {
		l.Info("sts has 0 replicas configured, nothing to update")
		return nil
	}
	l.V(1).Info(fmt.Sprintf("check if pod update needed to desiredVersion=%s, podMustRecreate=%v", stsVersion, o.recreate))
	var podList corev1.PodList
	opts := &client.ListOptions{
		Namespace:     obj.Namespace,
		LabelSelector: labels.SelectorFromSet(o.selector),
	}
	if err := rclient.List(ctx, &podList, opts); err != nil {
		return fmt.Errorf("cannot list pods for statefulset rolling update: %w", err)
	}
	pods := podList.Items[:0]
	for _, p := range podList.Items {
		if isOwnedBySTS(&p) {
			pods = append(pods, p)
		}
	}
	if err := sortStsPodsByID(pods); err != nil {
		return fmt.Errorf("cannot sort statefulset pods: %w", err)
	}
	readyPods, updatedPods, podsForUpdate := filterSTSPods(pods, stsVersion, sts.Spec.MinReadySeconds, o.recreate)
	totalPodsCount := len(readyPods) + len(updatedPods) + len(podsForUpdate)

	switch {
	// sanity check, should help to catch possible bugs
	case totalPodsCount > neededPodCount:
		l.Info(fmt.Sprintf("unexpected count of pods=%d, want pod count=%d for sts. "+
			"It seems like configuration of stateful wasn't correct and kubernetes cannot create pod,"+
			" check kubectl events to find out source of problem", totalPodsCount, neededPodCount))
	// usual case when some param misconfigured
	// or kubernetes for some reason cannot create pod
	// it's better to fail fast
	case totalPodsCount < neededPodCount:
		return fmt.Errorf("actual pod count: %d less than needed: %d, possible statefulset misconfiguration", totalPodsCount, neededPodCount)
	}

	updateNeeded := len(podsForUpdate) != 0 || len(updatedPods) != 0
	if !updateNeeded {
		l.V(1).Info("no pod needs to be updated")
		return patchSTSCurrentRevision(ctx, rclient, nsn, stsVersion, int32(neededPodCount))
	}

	// defer updates for pods excluded by maintenance node IDs
	var deferredUpdate bool
	filteredPodsForUpdate := podsForUpdate[:0]
	for _, pod := range podsForUpdate {
		if ordinal, err := podOrdinal(pod.Name); err == nil && o.ignoreNotReadyOrdinals.Has(ordinal) {
			l.Info(fmt.Sprintf("deferring update for pod %s, excluded by maintenance node IDs", pod.Name))
			deferredUpdate = true
			continue
		}
		filteredPodsForUpdate = append(filteredPodsForUpdate, pod)
	}
	podsForUpdate = filteredPodsForUpdate

	l.Info(fmt.Sprintf("discovered already updated pods=%d, pods needed to be update=%d", len(updatedPods), len(podsForUpdate)))

	// check updated, by not ready pods
	for _, pod := range updatedPods {
		if ordinal, err := podOrdinal(pod.Name); err == nil && o.ignoreNotReadyOrdinals.Has(ordinal) {
			l.Info(fmt.Sprintf("skipping not-ready check for pod %s, excluded by maintenance node IDs", pod.Name))
			continue
		}
		l.Info(fmt.Sprintf("checking ready status for already updated pod %s to revision version=%q", pod.Name, stsVersion))
		podNsn := types.NamespacedName{Namespace: obj.Namespace, Name: pod.Name}
		if err := waitForPodReady(ctx, rclient, podNsn, stsVersion, sts.Spec.MinReadySeconds); err != nil {
			return fmt.Errorf("cannot wait for pod ready state for already updated pod: %w", err)
		}
	}

	// perform update for not updated pods in batches according to podMaxUnavailable
	// clamp to 1 to avoid an infinite loop when percentage-based maxUnavailable rounds to 0
	if o.maxUnavailable == 0 {
		o.maxUnavailable = 1
	}
	for batchStart := 0; batchStart < len(podsForUpdate); batchStart += o.maxUnavailable {
		var batch []corev1.Pod

		// determine batch of pods to update
		batchClose := min(batchStart+o.maxUnavailable, len(podsForUpdate))
		batch = podsForUpdate[batchStart:batchClose]

		errG, ctx := errgroup.WithContext(ctx)
		for _, pod := range batch {
			errG.Go(func() error {
				l.Info(fmt.Sprintf("updating pod=%s revision label=%q", pod.Name, pod.Labels[podRevisionLabel]))
				// eviction may fail due to podDisruption budget and it's unexpected
				// so retry pod eviction
				evictErr := wait.PollUntilContextTimeout(ctx, podWaitReadyInterval, podWaitReadyTimeout, true, func(ctx context.Context) (done bool, err error) {
					if o.delete {
						// Set UID precondition to avoid deleting a pod that was already recreated since listing
						if err := rclient.Delete(ctx, &pod, client.Preconditions{UID: &pod.UID}); err != nil {
							if k8serrors.IsNotFound(err) || k8serrors.IsConflict(err) {
								return true, nil
							}
							return false, fmt.Errorf("failed to delete pod %s: %w", pod.Name, err)
						}
						return true, nil
					}

					// evict pod to trigger re-creation
					podEviction := policyv1.Eviction{
						ObjectMeta:    pod.ObjectMeta,
						DeleteOptions: &metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &pod.UID}},
					}
					if err := rclient.SubResource("eviction").Create(ctx, &pod, &podEviction); err != nil {
						if k8serrors.IsNotFound(err) {
							return true, nil
						}
						if k8serrors.IsConflict(err) {
							var current corev1.Pod
							if getErr := rclient.Get(ctx, types.NamespacedName{Namespace: pod.Namespace, Name: pod.Name}, &current); getErr != nil {
								if k8serrors.IsNotFound(getErr) {
									return true, nil
								}
								return false, fmt.Errorf("cannot get pod %s after eviction conflict: %w", pod.Name, getErr)
							}
							// ignore the conflict if the pod has been re-created
							return current.UID != pod.UID, nil
						}
						// retry disruption interrupt error:
						// https://github.com/kubernetes/kubernetes/blob/9a50e306361ea936e57fb6eb8c635f971e7bb707/pkg/registry/core/pod/storage/eviction.go#L418
						if strings.Contains(err.Error(), "Cannot evict pod as it would violate the pod's disruption budget") {
							return false, nil
						}
						return false, fmt.Errorf("cannot evict pod %s: %w", pod.Name, err)
					}
					return true, nil
				})
				if evictErr != nil {
					return fmt.Errorf("cannot perform pod eviction: %w", evictErr)
				}
				// wait for pod to be re-created
				podNsn := types.NamespacedName{Namespace: obj.Namespace, Name: pod.Name}
				if err := waitForPodReady(ctx, rclient, podNsn, stsVersion, sts.Spec.MinReadySeconds); err != nil {
					return fmt.Errorf("cannot wait for pod ready state during re-creation for pod %s: %w", pod.Name, err)
				}
				l.Info(fmt.Sprintf("pod %s was updated successfully", pod.Name))
				return nil
			})
		}
		if err := errG.Wait(); err != nil {
			return fmt.Errorf("fail to perform batch update with size: %d: %w", len(batch), err)
		}
	}

	if deferredUpdate {
		l.Info("statefulset update is incomplete: some pods were deferred due to maintenance node IDs")
		return nil
	}

	l.Info(fmt.Sprintf("finished statefulset update from revision=%q to revision=%q", sts.Status.CurrentRevision, stsVersion))

	return patchSTSCurrentRevision(ctx, rclient, nsn, stsVersion, int32(neededPodCount))
}

// PodIsReady check is pod is ready
func PodIsReady(pod *corev1.Pod, minReadySeconds int32) bool {
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodReady && cond.Status == "True" {
			if minReadySeconds > 0 {
				return time.Since(cond.LastTransitionTime.Time) > time.Duration(minReadySeconds)*time.Second
			}
			return true
		}
	}
	return false
}

func waitForPodReady(ctx context.Context, rclient client.Client, nsn types.NamespacedName, desiredRevision string, minReadySeconds int32) error {
	var pod corev1.Pod
	if err := wait.PollUntilContextTimeout(ctx, podWaitReadyInterval, podWaitReadyTimeout, true, func(ctx context.Context) (done bool, err error) {
		if err := rclient.Get(ctx, nsn, &pod); err != nil {
			if k8serrors.IsNotFound(err) {
				return false, nil
			}
			return false, fmt.Errorf("cannot get Pod=%s: %w", nsn.String(), err)
		}
		if !pod.DeletionTimestamp.IsZero() {
			return false, nil
		}
		revision := pod.Labels[podRevisionLabel]
		if revision != desiredRevision {
			logger.WithContext(ctx).Info(fmt.Sprintf("unexpected pod label %s=%s, want revision=%s", podRevisionLabel, revision, desiredRevision))
			return false, nil
		}
		return PodIsReady(&pod, minReadySeconds), nil
	}); err != nil {
		if len(pod.Name) == 0 {
			return err
		}
		return podStatusesToError(err, &pod)
	}
	return nil
}

func podStatusesToError(origin error, pod *corev1.Pod) error {
	var hasCrashedContainers bool
	var conditions []string
	for _, cond := range pod.Status.Conditions {
		conditions = append(conditions, fmt.Sprintf("name=%s,status=%s,message=%s", cond.Type, cond.Status, cond.Message))
	}

	stateToString := func(state corev1.ContainerState) string {
		switch {
		case state.Running != nil:
			return fmt.Sprintf("running since: %s", state.Running.StartedAt)
		case state.Terminated != nil:
			return fmt.Sprintf("terminated message=%s, exit_code=%d, reason=%s", state.Terminated.Message, state.Terminated.ExitCode, state.Terminated.Reason)
		case state.Waiting != nil:
			return fmt.Sprintf("waiting with reason=%s, message=%s", state.Waiting.Reason, state.Waiting.Message)
		}
		return ""
	}
	isCrashed := func(st corev1.ContainerStatus) bool {
		if st.RestartCount > 0 && st.LastTerminationState.Terminated != nil && st.State.Waiting != nil {
			return true
		}
		if st.State.Waiting != nil && st.State.Waiting.Reason != "PodInitializing" && st.State.Waiting.Message != "" {
			return true
		}
		return false
	}
	var containerStates []string
	addContainerStatus := func(namePrefix string, css []corev1.ContainerStatus) {
		for _, condStatus := range css {
			stateMsg := stateToString(condStatus.LastTerminationState)
			if stateMsg == "" {
				stateMsg = stateToString(condStatus.State)
			}
			if stateMsg == "" {
				continue
			}
			if isCrashed(condStatus) {
				hasCrashedContainers = true
			}
			containerStates = append(containerStates, fmt.Sprintf("%sname=[%s],is_ready=%v,restart_count=%d,state=%s", namePrefix, condStatus.Name, condStatus.Ready, condStatus.RestartCount, stateMsg))
		}
	}
	addContainerStatus("", pod.Status.ContainerStatuses)
	addContainerStatus("init_container_", pod.Status.InitContainerStatuses)
	msg := fmt.Sprintf("pod phase=%s, pod conditions=%s, pod statuses=%s", pod.Status.Phase, strings.Join(conditions, ","), strings.Join(containerStates, ","))
	if hasCrashedContainers {
		return fmt.Errorf("%s: pod has crashed containers", msg)
	}
	return fmt.Errorf("%s: %w", msg, origin)
}

func podOrdinal(name string) (int32, error) {
	n := strings.LastIndexByte(name, '-')
	if n <= 0 {
		return 0, fmt.Errorf("cannot find - at the pod name: %s", name)
	}
	id, err := strconv.ParseInt(name[n+1:], 10, 32)
	if err != nil {
		return 0, fmt.Errorf("cannot parse pod id number: %s from name: %s", name[n+1:], name)
	}
	return int32(id), nil
}

func sortStsPodsByID(src []corev1.Pod) error {
	var firstParseError error
	sort.Slice(src, func(i, j int) bool {
		if firstParseError != nil {
			return false
		}
		pID := func(name string) uint64 {
			n := strings.LastIndexByte(name, '-')
			if n <= 0 {
				firstParseError = fmt.Errorf("cannot find - at the pod name: %s", name)
				return 0
			}
			id, err := strconv.ParseUint(name[n+1:], 10, 64)
			if err != nil {
				firstParseError = fmt.Errorf("cannot parse pod id number: %s from name: %s", name[n+1:], name)
				return 0
			}
			return id
		}
		return pID(src[i].Name) < pID(src[j].Name)
	})
	return firstParseError
}

func isOwnedBySTS(pod *corev1.Pod) bool {
	for _, ref := range pod.OwnerReferences {
		if ref.Kind == "StatefulSet" {
			return true
		}
	}
	return false
}

func filterSTSPods(pods []corev1.Pod, revision string, minReadySeconds int32, recreate bool) ([]corev1.Pod, []corev1.Pod, []corev1.Pod) {
	var readyPods, updatedPods, podsForUpdate []corev1.Pod
	for _, pod := range pods {
		isSameRevision := pod.Labels[podRevisionLabel] == revision
		switch {
		case !pod.DeletionTimestamp.IsZero() || recreate:
			podsForUpdate = append(podsForUpdate, pod)
		case PodIsReady(&pod, minReadySeconds) && isSameRevision:
			readyPods = append(readyPods, pod)
		case isSameRevision:
			updatedPods = append(updatedPods, pod)
		default:
			podsForUpdate = append(podsForUpdate, pod)
		}
	}
	return readyPods, updatedPods, podsForUpdate
}

// validateStatefulSet performs validation Statefulset spec
// Kubernetes doesn't perform some checks and produces runtime error
// during Pod creation.
// VolumeMounts validation is missing:
// https://github.com/kubernetes/kubernetes/blob/b15dfce6cbd0d5bbbcd6172cf7e2082f4d31055e/pkg/apis/apps/validation/validation.go#L66
func validateStatefulSet(sts *appsv1.StatefulSet) error {
	volumeNames := sets.New[string]()
	var joinedNames string
	for _, vl := range sts.Spec.Template.Spec.Volumes {
		if volumeNames.Has(vl.Name) {
			return fmt.Errorf("duplicate Volume.Name=%s", vl.Name)
		}
		volumeNames.Insert(vl.Name)
		joinedNames += vl.Name + ","
	}
	for _, vct := range sts.Spec.VolumeClaimTemplates {
		if volumeNames.Has(vct.Name) {
			return fmt.Errorf("duplicate VolumeClaimTemplate.Name=%s", vct.Name)
		}
		volumeNames.Insert(vct.Name)
		joinedNames += vct.Name + ","
	}
	for _, cnt := range sts.Spec.Template.Spec.Containers {
		for _, vm := range cnt.VolumeMounts {
			if !volumeNames.Has(vm.Name) {
				return fmt.Errorf("cannot find volumeMount.name=%s link for container=%s at volumes and claimTemplates names=%s", vm.Name, cnt.Name, joinedNames)
			}
		}
	}
	for _, cnt := range sts.Spec.Template.Spec.InitContainers {
		for _, vm := range cnt.VolumeMounts {
			if !volumeNames.Has(vm.Name) {
				return fmt.Errorf("cannot find volumeMount.name=%s link for initContainer=%s at volumes and claimTemplates names=%s", vm.Name, cnt.Name, joinedNames)
			}
		}
	}

	return nil
}
