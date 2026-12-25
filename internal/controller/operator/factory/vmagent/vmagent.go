package vmagent

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/cespare/xxhash/v2"
	"gopkg.in/yaml.v2"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/sets"
	vpav1 "k8s.io/autoscaler/vertical-pod-autoscaler/pkg/apis/autoscaling.k8s.io/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/config"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/build"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/finalize"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/k8stools"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/logger"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/reconcile"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/vmscrapes"
)

const (
	confDir                     = "/etc/vmagent/config"
	confOutDir                  = "/etc/vmagent/config_out"
	persistentQueueDir          = "/tmp/vmagent-remotewrite-data"
	persistentQueueSTSDir       = "/vmagent_pq/vmagent-remotewrite-data"
	persistentQueueMountName    = "persistent-queue-data"
	globalRelabelingName        = "global_relabeling.yaml"
	urlRelabelingName           = "url_relabeling-%s.yaml"
	remoteWriteStreamAggrName   = "RWS_%s-CM-STREAM-AGGR-CONF"
	globalAggregationConfigName = "global_aggregation.yaml"

	tlsAssetsDir          = "/etc/vmagent-tls/certs"
	scrapeGzippedFilename = "vmagent.yaml.gz"
	configFilename        = "vmagent.yaml"
	defaultMaxDiskUsage   = "1073741824"
)

func buildVMAgentServiceScrape(cr *vmv1beta1.VMAgent, svc *corev1.Service) *vmv1beta1.VMServiceScrape {
	if cr == nil || svc == nil || ptr.Deref(cr.Spec.DisableSelfServiceScrape, false) {
		return nil
	}
	scrape := build.VMServiceScrape(svc, cr)
	if cr.HasConfigReloader() {
		scrape.Spec.Endpoints = append(scrape.Spec.Endpoints, build.ConfigReloaderVMServiceScrapeEndpoint())
	}
	return scrape
}

func buildVMAgentPodScrape(cr *vmv1beta1.VMAgent) *vmv1beta1.VMPodScrape {
	if cr == nil || ptr.Deref(cr.Spec.DisableSelfServiceScrape, false) {
		return nil
	}
	scrape := build.VMPodScrape(cr, "http")
	if cr.HasConfigReloader() {
		scrape.Spec.PodMetricsEndpoints = append(scrape.Spec.PodMetricsEndpoints, build.ConfigReloaderPodScrapeEndpoint())
	}
	return scrape
}

func createOrUpdateService(ctx context.Context, rclient client.Client, cr, prevCR *vmv1beta1.VMAgent) error {
	var prevSvc, prevAdditionalSvc *corev1.Service
	if prevCR != nil {
		prevSvc = build.Service(prevCR, prevCR.Spec.Port, func(svc *corev1.Service) {
			if prevCR.Spec.StatefulMode {
				svc.Spec.ClusterIP = "None"
			}
			build.AppendInsertPortsToService(prevCR.Spec.InsertPorts, svc)
		})
		prevAdditionalSvc = build.AdditionalServiceFromDefault(prevSvc, cr.Spec.ServiceSpec)
	}
	svc := build.Service(cr, cr.Spec.Port, func(svc *corev1.Service) {
		if cr.Spec.StatefulMode {
			svc.Spec.ClusterIP = "None"
		}
		build.AppendInsertPortsToService(cr.Spec.InsertPorts, svc)
	})
	owner := cr.AsOwner()
	if err := cr.Spec.ServiceSpec.IsSomeAndThen(func(s *vmv1beta1.AdditionalServiceSpec) error {
		additionalSvc := build.AdditionalServiceFromDefault(svc, cr.Spec.ServiceSpec)
		if additionalSvc.Name == svc.Name {
			return fmt.Errorf("vmagent additional service name: %q cannot be the same as crd.prefixedname: %q", additionalSvc.Name, svc.Name)
		}
		if err := reconcile.Service(ctx, rclient, additionalSvc, prevAdditionalSvc, &owner); err != nil {
			return fmt.Errorf("cannot reconcile additional service for vmagent: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}

	if err := reconcile.Service(ctx, rclient, svc, prevSvc, &owner); err != nil {
		return fmt.Errorf("cannot reconcile service for vmagent: %w", err)
	}
	if !ptr.Deref(cr.Spec.DisableSelfServiceScrape, false) {
		var err error
		if cr.Spec.DaemonSetMode {
			svs := buildVMAgentPodScrape(cr)
			prevSvs := buildVMAgentPodScrape(prevCR)
			err = reconcile.VMPodScrape(ctx, rclient, svs, prevSvs, &owner, false)
		} else {
			svs := buildVMAgentServiceScrape(cr, svc)
			prevSvs := buildVMAgentServiceScrape(prevCR, prevSvc)
			err = reconcile.VMServiceScrape(ctx, rclient, svs, prevSvs, &owner, false)
		}
		if err != nil {
			return fmt.Errorf("cannot create or update scrape object: %w", err)
		}
	}
	return nil
}

// CreateOrUpdate creates deployment for vmagent and configures it
// waits for healthy state
func CreateOrUpdate(ctx context.Context, cr *vmv1beta1.VMAgent, rclient client.Client) error {
	return CreateOrUpdateWithConfig(ctx, cr, rclient, config.MustGetBaseConfig())
}

func CreateOrUpdateWithConfig(ctx context.Context, cr *vmv1beta1.VMAgent, rclient client.Client, cfg *config.BaseOperatorConf) error {
	if cr.Paused() {
		return nil
	}
	var prevCR *vmv1beta1.VMAgent
	if cr.Status.LastAppliedSpec != nil {
		prevCR = cr.DeepCopy()
		prevCR.Spec = *cr.Status.LastAppliedSpec
		if err := deleteOrphaned(ctx, rclient, cr, cfg); err != nil {
			return fmt.Errorf("cannot delete objects from prev state: %w", err)
		}
	}
	owner := cr.AsOwner()
	if cr.IsOwnsServiceAccount() {
		var prevSA *corev1.ServiceAccount
		if prevCR != nil {
			prevSA = build.ServiceAccount(prevCR)
		}
		if err := reconcile.ServiceAccount(ctx, rclient, build.ServiceAccount(cr), prevSA, &owner); err != nil {
			return fmt.Errorf("failed create service account: %w", err)
		}
		if !ptr.Deref(cr.Spec.IngestOnlyMode, false) || cr.HasRemoteWriteSecrets() {
			if err := createK8sAPIAccess(ctx, rclient, cr, prevCR, cfg.WatchNamespaces); err != nil {
				return fmt.Errorf("cannot create vmagent role and binding for it, err: %w", err)
			}
		}
	}

	if err := createOrUpdateService(ctx, rclient, cr, prevCR); err != nil {
		return err
	}

	if err := createOrUpdateHPA(ctx, rclient, cr, prevCR); err != nil {
		return err
	}
	if cr.Spec.VPA != nil && !cfg.VPAAPIEnabled {
		return fmt.Errorf("spec.vpa is set but VM_VPA_API_ENABLED=true env var was not provided")
	}
	if err := createOrUpdateVPA(ctx, rclient, cr, prevCR); err != nil {
		return err
	}
	if cr.Spec.NetworkPolicy != nil {
		var prevNP *networkingv1.NetworkPolicy
		if prevCR != nil && prevCR.Spec.NetworkPolicy != nil {
			prevNP = build.NetworkPolicy(prevCR, prevCR.Spec.NetworkPolicy)
		}
		if err := reconcile.NetworkPolicy(ctx, rclient, build.NetworkPolicy(cr, cr.Spec.NetworkPolicy), prevNP, &owner); err != nil {
			return fmt.Errorf("cannot update network policy for vmagent: %w", err)
		}
	}

	ac := getAssetsCache(ctx, rclient, cr)
	extraCount, err := createOrUpdateScrapeConfig(ctx, rclient, cr, prevCR, nil, ac, cfg)
	if err != nil {
		return err
	}

	if err := createOrUpdateRelabelConfigsAssets(ctx, rclient, cr, prevCR, ac); err != nil {
		return fmt.Errorf("cannot update relabeling asset for vmagent: %w", err)
	}

	if err := createOrUpdateStreamAggrConfig(ctx, rclient, cr, prevCR, ac); err != nil {
		return fmt.Errorf("cannot update stream aggregation config for vmagent: %w", err)
	}

	newAppTpl, err := newK8sApp(cr, ac, extraCount)
	if err != nil {
		return fmt.Errorf("cannot build new deploy for vmagent: %w", err)
	}

	var prevAppTpl client.Object

	if prevCR != nil {
		var err error
		prevAppTpl, err = newK8sApp(prevCR, ac, 0)
		if err != nil {
			return fmt.Errorf("cannot build new deploy for vmagent: %w", err)
		}
	}

	return createOrUpdateApp(ctx, rclient, cr, prevCR, newAppTpl, prevAppTpl)
}

func createOrUpdateApp(ctx context.Context, rclient client.Client, cr, prevCR *vmv1beta1.VMAgent, newAppTpl, prevAppTpl client.Object) error {
	deploymentToKeep := sets.New[string]()
	stsToKeep := sets.New[string]()
	pdbToKeep := sets.New[string]()
	shardCount := cr.GetShardCount()
	prevShardCount := prevCR.GetShardCount()

	isUpscaling := prevShardCount < shardCount
	if prevCR.IsSharded() {
		if prevShardCount != shardCount {
			action := "downscaling"
			if isUpscaling {
				action = "upscaling"
			}
			logger.WithContext(ctx).Info(fmt.Sprintf("VMAgent shard %s from=%d to=%d", action, prevShardCount, shardCount))
		}
	}

	var wg sync.WaitGroup

	type returnValue struct {
		deploymentName string
		stsName        string
		err            error
	}
	rtCh := make(chan *returnValue, shardCount)
	owner := cr.AsOwner()
	updateShard := func(shardNum int32) {
		var rv returnValue
		defer func() {
			rtCh <- &rv
			wg.Done()
		}()

		if cr.Spec.PodDisruptionBudget != nil && !cr.Spec.DaemonSetMode {
			pdb := build.ShardPodDisruptionBudget(cr, cr.Spec.PodDisruptionBudget, shardNum)
			var prevPDB *policyv1.PodDisruptionBudget
			if prevCR != nil && prevCR.Spec.PodDisruptionBudget != nil {
				prevPDB = build.ShardPodDisruptionBudget(prevCR, prevCR.Spec.PodDisruptionBudget, shardNum)
			}
			if err := reconcile.PDB(ctx, rclient, pdb, prevPDB, &owner); err != nil {
				rv.err = err
				return
			}
		}

		switch newAppTpl := newAppTpl.(type) {
		case *appsv1.Deployment:
			newApp := newAppTpl
			var prevApp *appsv1.Deployment
			var err error
			if cr.IsSharded() {
				newApp, err = build.RenderShard(newAppTpl, shardNum)
				if err != nil {
					rv.err = fmt.Errorf("cannot fill placeholders for %T sharded vmagent(%d): %w", newAppTpl, shardNum, err)
					return
				}
				if !ptr.Deref(cr.Spec.IngestOnlyMode, false) {
					patchShardContainers(newApp.Spec.Template.Spec.Containers, shardNum, shardCount)
				}
			}
			if prevAppTpl != nil {
				// prev object could be deployment due to switching from statefulmode
				if prevObjApp, ok := prevAppTpl.(*appsv1.Deployment); ok {
					if prevCR.IsSharded() {
						var err error
						prevApp, err = build.RenderShard(prevObjApp, shardNum)
						if err != nil {
							rv.err = fmt.Errorf("cannot fill placeholders for prev %T sharded vmagent(%d): %w", newAppTpl, shardNum, err)
							return
						}
						if !ptr.Deref(prevCR.Spec.IngestOnlyMode, false) {
							patchShardContainers(prevApp.Spec.Template.Spec.Containers, shardNum, shardCount)
						}
					} else {
						prevApp = prevObjApp
					}
				}
			}
			o := reconcile.DeploymentOpts{}
			if err := reconcile.Deployment(ctx, rclient, newApp, prevApp, &owner, &o); err != nil {
				rv.err = fmt.Errorf("cannot reconcile deployment for vmagent(%d): %w", shardNum, err)
				return
			}
			rv.deploymentName = newApp.Name
		case *appsv1.StatefulSet:
			newApp := newAppTpl
			var prevApp *appsv1.StatefulSet
			var err error
			if cr.IsSharded() {
				newApp, err = build.RenderShard(newAppTpl, shardNum)
				if err != nil {
					rv.err = fmt.Errorf("cannot fill placeholders for %T in sharded vmagent(%d): %w", newAppTpl, shardNum, err)
					return
				}
				if !ptr.Deref(cr.Spec.IngestOnlyMode, false) {
					patchShardContainers(newApp.Spec.Template.Spec.Containers, shardNum, shardCount)
				}
			}
			if prevAppTpl != nil {
				// prev object could be deployment due to switching to statefulmode
				if prevObjApp, ok := prevAppTpl.(*appsv1.StatefulSet); ok {
					if prevCR.IsSharded() {
						var err error
						prevApp, err = build.RenderShard(prevObjApp, shardNum)
						if err != nil {
							rv.err = fmt.Errorf("cannot fill placeholders for prev %T in sharded vmagent(%d): %w", newAppTpl, shardNum, err)
							return
						}
						if !ptr.Deref(prevCR.Spec.IngestOnlyMode, false) {
							patchShardContainers(prevApp.Spec.Template.Spec.Containers, shardNum, shardCount)
						}
					} else {
						prevApp = prevObjApp
					}
				}
			}
			selectorLabels := maps.Clone(newApp.Spec.Selector.MatchLabels)
			o := reconcile.StatefulSetOpts{
				SelectorLabels: selectorLabels,
				UpdateBehavior: cr.Spec.StatefulRollingUpdateStrategyBehavior,
			}
			if err := reconcile.StatefulSet(ctx, rclient, newApp, prevApp, &owner, &o); err != nil {
				rv.err = fmt.Errorf("cannot reconcile %T for vmagent(%d): %w", newApp, shardNum, err)
				return
			}
			rv.stsName = newApp.Name
		case *appsv1.DaemonSet:
			newApp := newAppTpl
			var prevApp *appsv1.DaemonSet
			if prevAppTpl != nil {
				prevApp, _ = prevAppTpl.(*appsv1.DaemonSet)
			}
			if err := reconcile.DaemonSet(ctx, rclient, newApp, prevApp, &owner); err != nil {
				rv.err = fmt.Errorf("cannot reconcile daemonset for vmagent: %w", err)
				return
			}
		default:
			panic(fmt.Sprintf("BUG: unexpected deploy object type: %T", newAppTpl))
		}
	}

	for shardNum := range build.ShardNumIter(isUpscaling, shardCount) {
		wg.Add(1)
		go updateShard(shardNum)
	}

	go func() {
		wg.Wait()
		close(rtCh)
	}()

	for rt := range rtCh {
		if rt.err != nil {
			return rt.err
		}
		if rt.deploymentName != "" {
			deploymentToKeep.Insert(rt.deploymentName)
			if cr.Spec.PodDisruptionBudget != nil {
				pdbToKeep.Insert(rt.deploymentName)
			}
		}
		if rt.stsName != "" {
			stsToKeep.Insert(rt.stsName)
			if cr.Spec.PodDisruptionBudget != nil {
				pdbToKeep.Insert(rt.stsName)
			}
		}
	}

	if err := finalize.RemoveOrphanedPDBs(ctx, rclient, cr, pdbToKeep, true); err != nil {
		return err
	}
	if err := finalize.RemoveOrphanedDeployments(ctx, rclient, cr, deploymentToKeep, true); err != nil {
		return err
	}
	if err := finalize.RemoveOrphanedSTSs(ctx, rclient, cr, stsToKeep, true); err != nil {
		return err
	}
	return nil
}

// newK8sApp builds vmagent deployment spec.
func newK8sApp(cr *vmv1beta1.VMAgent, ac *build.AssetsCache, extraConfigSecretCount int) (client.Object, error) {

	podSpec, err := newPodSpec(cr, ac, extraConfigSecretCount)
	if err != nil {
		return nil, err
	}

	if cr.Spec.DaemonSetMode {
		strategyType := appsv1.RollingUpdateDaemonSetStrategyType
		if cr.Spec.DaemonSetUpdateStrategy != nil {
			strategyType = *cr.Spec.DaemonSetUpdateStrategy
		}
		dsSpec := &appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:            cr.PrefixedName(),
				Namespace:       cr.Namespace,
				Labels:          cr.FinalLabels(),
				Annotations:     cr.FinalAnnotations(),
				OwnerReferences: []metav1.OwnerReference{cr.AsOwner()},
			},
			Spec: appsv1.DaemonSetSpec{
				Selector: &metav1.LabelSelector{
					MatchLabels: cr.SelectorLabels(),
				},
				UpdateStrategy: appsv1.DaemonSetUpdateStrategy{
					Type:          strategyType,
					RollingUpdate: cr.Spec.DaemonSetRollingUpdateStrategyBehavior,
				},
				MinReadySeconds: cr.Spec.MinReadySeconds,
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{
						Labels:      cr.PodLabels(),
						Annotations: cr.PodAnnotations(),
					},
					Spec: *podSpec,
				},
			},
		}
		build.DaemonSetAddCommonParams(dsSpec, &cr.Spec.CommonAppsParams)
		dsSpec.Spec.Template.Spec.Volumes = build.AddServiceAccountTokenVolume(dsSpec.Spec.Template.Spec.Volumes, &cr.Spec.CommonAppsParams)

		return dsSpec, nil
	}
	// fast path, use sts
	if cr.Spec.StatefulMode {
		stsSpec := &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:            build.ShardName(cr),
				Namespace:       cr.Namespace,
				Labels:          cr.FinalLabels(),
				Annotations:     cr.FinalAnnotations(),
				OwnerReferences: []metav1.OwnerReference{cr.AsOwner()},
			},
			Spec: appsv1.StatefulSetSpec{
				Selector: &metav1.LabelSelector{
					MatchLabels: build.ShardSelectorLabels(cr),
				},
				UpdateStrategy: appsv1.StatefulSetUpdateStrategy{
					Type: cr.Spec.StatefulRollingUpdateStrategy,
				},
				PodManagementPolicy: appsv1.ParallelPodManagement,
				ServiceName:         buildSTSServiceName(cr),
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{
						Labels:      build.ShardPodLabels(cr),
						Annotations: cr.PodAnnotations(),
					},
					Spec: *podSpec,
				},
			},
		}
		if cr.Spec.PersistentVolumeClaimRetentionPolicy != nil {
			stsSpec.Spec.PersistentVolumeClaimRetentionPolicy = cr.Spec.PersistentVolumeClaimRetentionPolicy
		}
		build.StatefulSetAddCommonParams(stsSpec, &cr.Spec.CommonAppsParams)
		stsSpec.Spec.Template.Spec.Volumes = build.AddServiceAccountTokenVolume(stsSpec.Spec.Template.Spec.Volumes, &cr.Spec.CommonAppsParams)
		if err := cr.Spec.StatefulStorage.IntoSTSVolume(persistentQueueMountName, &stsSpec.Spec); err != nil {
			return nil, err
		}
		stsSpec.Spec.VolumeClaimTemplates = append(stsSpec.Spec.VolumeClaimTemplates, cr.Spec.ClaimTemplates...)
		return stsSpec, nil
	}

	strategyType := appsv1.RollingUpdateDeploymentStrategyType
	if cr.Spec.UpdateStrategy != nil {
		strategyType = *cr.Spec.UpdateStrategy
	}
	depSpec := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            build.ShardName(cr),
			Namespace:       cr.Namespace,
			Labels:          cr.FinalLabels(),
			Annotations:     cr.FinalAnnotations(),
			OwnerReferences: []metav1.OwnerReference{cr.AsOwner()},
		},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels: build.ShardSelectorLabels(cr),
			},
			Strategy: appsv1.DeploymentStrategy{
				Type:          strategyType,
				RollingUpdate: cr.Spec.RollingUpdate,
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      build.ShardPodLabels(cr),
					Annotations: cr.PodAnnotations(),
				},
				Spec: *podSpec,
			},
		},
	}
	build.DeploymentAddCommonParams(depSpec, &cr.Spec.CommonAppsParams)
	depSpec.Spec.Template.Spec.Volumes = build.AddServiceAccountTokenVolume(depSpec.Spec.Template.Spec.Volumes, &cr.Spec.CommonAppsParams)

	return depSpec, nil
}

func buildSTSServiceName(cr *vmv1beta1.VMAgent) string {
	// set service name for sts if additional service is headless
	if cr.Spec.ServiceSpec != nil &&
		!cr.Spec.ServiceSpec.UseAsDefault &&
		cr.Spec.ServiceSpec.Spec.ClusterIP == corev1.ClusterIPNone {
		return cr.Spec.ServiceSpec.NameOrDefault(cr.PrefixedName())
	}
	// special case for sharded mode
	if cr.IsSharded() {
		return cr.PrefixedName()
	}
	return ""
}

func newPodSpec(cr *vmv1beta1.VMAgent, ac *build.AssetsCache, extraConfigSecretCount int) (*corev1.PodSpec, error) {
	var args []string

	if rwArgs, err := buildRemoteWriteArgs(cr, ac); err != nil {
		return nil, fmt.Errorf("failed to build remote write args: %w", err)
	} else {
		args = append(args, rwArgs...)
	}

	cfg := config.MustGetBaseConfig()
	args = append(args, fmt.Sprintf("-httpListenAddr=:%s", cr.Spec.Port))
	if cfg.EnableTCP6 {
		args = append(args, "-enableTCP6")
	}

	if cr.Spec.LogLevel != "" {
		args = append(args, fmt.Sprintf("-loggerLevel=%s", cr.Spec.LogLevel))
	}
	if cr.Spec.LogFormat != "" {
		args = append(args, fmt.Sprintf("-loggerFormat=%s", cr.Spec.LogFormat))
	}
	if len(cr.Spec.ExtraEnvs) > 0 || len(cr.Spec.ExtraEnvsFrom) > 0 {
		args = append(args, "-envflag.enable=true")
	}

	var envs []corev1.EnvVar
	envs = append(envs, cr.Spec.ExtraEnvs...)

	if cr.Spec.DaemonSetMode {
		envs = append(envs, corev1.EnvVar{
			Name: vmv1beta1.KubeNodeEnvName,
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{
					FieldPath: "spec.nodeName",
				},
			},
		})
	}

	var ports []corev1.ContainerPort
	ports = append(ports, corev1.ContainerPort{Name: "http", Protocol: "TCP", ContainerPort: intstr.Parse(cr.Spec.Port).IntVal})
	ports = build.AppendInsertPorts(ports, cr.Spec.InsertPorts)

	var crMounts []corev1.VolumeMount
	// mount data path any way, even if user changes its value
	// we cannot rely on value of remoteWriteSettings.
	pqMountPath := persistentQueueDir
	if cr.Spec.StatefulMode {
		pqMountPath = persistentQueueSTSDir
	}

	volumes, vmMounts, err := build.StorageVolumeMountsTo(cr.Spec.Volumes, cr.Spec.VolumeMounts, nil, pqMountPath, persistentQueueMountName, cr.Spec.StatefulMode)
	if err != nil {
		return nil, fmt.Errorf("cannot configure persistent queue volume: %w", err)
	}

	ingestOnly := ptr.Deref(cr.Spec.IngestOnlyMode, false)
	needsConfigSecret := !ingestOnly || cr.HasRemoteWriteSecrets()

	if !ingestOnly {
		args = append(args,
			fmt.Sprintf("-promscrape.config=%s", path.Join(confOutDir, configFilename)))

		// preserve order of volumes and volumeMounts
		// it must prevent vmagent restarts during operator version change
		volumes = append(volumes, corev1.Volume{
			Name: string(build.TLSAssetsResourceKind),
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: build.ResourceName(build.TLSAssetsResourceKind, cr),
				},
			},
		})
	}
	if needsConfigSecret {
		volumes = append(volumes, corev1.Volume{
			Name: "config-out",
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		})
		volumes = append(volumes, corev1.Volume{
			Name: string(build.SecretConfigResourceKind),
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: build.ResourceName(build.SecretConfigResourceKind, cr),
				},
			},
		})

		m := corev1.VolumeMount{
			Name:      "config-out",
			MountPath: confOutDir,
		}
		crMounts = append(crMounts, m)
		if !ingestOnly {
			m.ReadOnly = true
			vmMounts = append(vmMounts, m)
			vmMounts = append(vmMounts, corev1.VolumeMount{
				Name:      string(build.TLSAssetsResourceKind),
				MountPath: tlsAssetsDir,
				ReadOnly:  true,
			})
		}
		vmMounts = append(vmMounts, corev1.VolumeMount{
			Name:      string(build.SecretConfigResourceKind),
			MountPath: confDir,
			ReadOnly:  true,
		})

		// Shared EmptyDir for overflow: config-reloader writes decompressed job files here,
		// vmagent reads them via scrape_config_files. Only present when overflow is active.
		if !ingestOnly && extraConfigSecretCount > 0 {
			volumes = append(volumes, corev1.Volume{
				Name: "sc-files-out",
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
			})
			vmMounts = append(vmMounts, corev1.VolumeMount{
				Name:      "sc-files-out",
				MountPath: vmscrapes.ExtraConfigOutDir,
				ReadOnly:  true,
			})
		}
	}
	mountsLen := len(vmMounts)
	volumes, vmMounts = build.StreamAggrVolumeTo(volumes, vmMounts, cr)
	volumes, vmMounts = build.RelabelVolumeTo(volumes, vmMounts, cr)
	crMounts = append(crMounts, vmMounts[mountsLen:]...)
	for _, s := range cr.Spec.Secrets {
		volumes = append(volumes, corev1.Volume{
			Name: k8stools.SanitizeVolumeName("secret-" + s),
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: s,
				},
			},
		})
		vmMounts = append(vmMounts, corev1.VolumeMount{
			Name:      k8stools.SanitizeVolumeName("secret-" + s),
			ReadOnly:  true,
			MountPath: path.Join(vmv1beta1.SecretsDir, s),
		})
	}

	for _, c := range cr.Spec.ConfigMaps {
		volumes = append(volumes, corev1.Volume{
			Name: k8stools.SanitizeVolumeName("configmap-" + c),
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: c,
					},
				},
			},
		})
		cvm := corev1.VolumeMount{
			Name:      k8stools.SanitizeVolumeName("configmap-" + c),
			ReadOnly:  true,
			MountPath: path.Join(vmv1beta1.ConfigMapsDir, c),
		}
		vmMounts = append(vmMounts, cvm)
		crMounts = append(crMounts, cvm)
	}

	volumes, vmMounts = build.LicenseVolumeTo(volumes, vmMounts, cr.Spec.License, vmv1beta1.SecretsDir)
	args = build.LicenseArgsTo(args, cr.Spec.License, vmv1beta1.SecretsDir)
	volumes, vmMounts = build.OpenShiftServiceCAVolumeTo(volumes, vmMounts)

	relabelKeys := []string{globalRelabelingName}
	relabelConfigs := []*vmv1beta1.CommonRelabelParams{&cr.Spec.CommonRelabelParams}
	args = build.RelabelArgsTo(args, "remoteWrite.relabelConfig", relabelKeys, relabelConfigs...)

	streamAggrKeys := []string{globalAggregationConfigName}
	streamAggrConfigs := []*vmv1beta1.StreamAggrConfig{cr.Spec.StreamAggrConfig}
	args = build.StreamAggrArgsTo(args, "streamAggr", streamAggrKeys, streamAggrConfigs...)

	args = build.AppendArgsForInsertPorts(args, cr.Spec.InsertPorts)
	args = build.AddExtraArgsOverrideDefaults(args, cr.Spec.ExtraArgs, "-")
	build.SortArgs(args)

	vmagentContainer := corev1.Container{
		Name:                     "vmagent",
		Image:                    cr.Spec.Image.Reference(),
		ImagePullPolicy:          cr.Spec.Image.PullPolicy,
		Ports:                    ports,
		Args:                     args,
		Env:                      envs,
		EnvFrom:                  cr.Spec.ExtraEnvsFrom,
		VolumeMounts:             vmMounts,
		Resources:                cr.Spec.Resources,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}

	build.AddServiceAccountTokenVolumeMount(&vmagentContainer, cr.AutomountServiceAccountToken())
	build.Probe(&vmagentContainer, cr, &cr.Spec.CommonAppsParams)
	build.Lifecycle(&vmagentContainer, &cr.Spec.CommonAppsParams)
	build.AddConfigReloadAuthKeyToApp(&vmagentContainer, cr.Spec.ExtraArgs, &cr.Spec.CommonConfigReloaderParams)

	var operatorContainers []corev1.Container
	var ic []corev1.Container
	// conditional add config reloader container
	if cr.HasConfigReloader() {
		var ss *corev1.SecretKeySelector
		if needsConfigSecret {
			ss = &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: cr.PrefixedName(),
				},
				Key: configFilename,
			}
			ic = append(ic, build.ConfigReloaderContainer(build.ConfigReloaderOpts{
				CR:                cr,
				Mounts:            crMounts,
				SecretKeySelector: ss,
				IsInit:            true,
			}))
			build.AddStrictSecuritySettingsToContainers(ic, &cr.Spec.CommonAppsParams)
		}
		configReloader := build.ConfigReloaderContainer(build.ConfigReloaderOpts{
			CR:                cr,
			Mounts:            crMounts,
			SecretKeySelector: ss,
		})

		// Per-bucket: source Secret volume (read-only) + sc-files-out write mount + paired
		// --watched-dir/--target-dir args so the reloader decompresses on change.
		if extraConfigSecretCount > 0 {
			configReloader.VolumeMounts = append(configReloader.VolumeMounts, corev1.VolumeMount{
				Name:      "sc-files-out",
				MountPath: vmscrapes.ExtraConfigOutDir,
			})
			for i := 1; i <= extraConfigSecretCount; i++ {
				rawDir := fmt.Sprintf(vmscrapes.ExtraConfigRawDirFmt, i)
				rawBasename := fmt.Sprintf("sc-raw-%d", i)
				volName := rawBasename
				volumes = append(volumes, corev1.Volume{
					Name: volName,
					VolumeSource: corev1.VolumeSource{
						Secret: &corev1.SecretVolumeSource{
							SecretName: vmscrapes.ExtraConfigSecretName(cr, i),
						},
					},
				})
				build.AddWatchTargetDir(&configReloader, corev1.VolumeMount{
					Name:      volName,
					MountPath: rawDir,
					ReadOnly:  true,
				}, path.Join(vmscrapes.ExtraConfigOutDir, rawBasename))
			}
		}
		operatorContainers = append(operatorContainers, configReloader)
	}
	ic, err = k8stools.MergePatchContainers(ic, cr.Spec.InitContainers)
	if err != nil {
		return nil, fmt.Errorf("cannot apply patch for initContainers: %w", err)
	}

	operatorContainers = append([]corev1.Container{vmagentContainer}, operatorContainers...)

	build.AddStrictSecuritySettingsToContainers(operatorContainers, &cr.Spec.CommonAppsParams)

	containers, err := k8stools.MergePatchContainers(operatorContainers, cr.Spec.Containers)
	if err != nil {
		return nil, err
	}

	for i := range cr.Spec.TopologySpreadConstraints {
		if cr.Spec.TopologySpreadConstraints[i].LabelSelector == nil {
			cr.Spec.TopologySpreadConstraints[i].LabelSelector = &metav1.LabelSelector{
				MatchLabels: cr.SelectorLabels(),
			}
		}
	}
	volumes = build.AddConfigReloadAuthKeyVolume(volumes, &cr.Spec.CommonConfigReloaderParams)

	return &corev1.PodSpec{
		Volumes:            volumes,
		InitContainers:     ic,
		Containers:         containers,
		ServiceAccountName: cr.GetServiceAccountName(),
	}, nil
}

func patchShardContainers(containers []corev1.Container, shardNum, shardCount int32) {
	for i := range containers {
		container := &containers[i]
		if container.Name == "vmagent" {
			args := container.Args
			// filter extraArgs defined by user
			cnt := 0
			for i := range args {
				arg := args[i]
				if !strings.Contains(arg, "promscrape.cluster.membersCount") && !strings.Contains(arg, "promscrape.cluster.memberNum") {
					args[cnt] = arg
					cnt++
				}
			}
			args = args[:cnt]
			args = append(args, fmt.Sprintf("-promscrape.cluster.membersCount=%d", shardCount))
			args = append(args, fmt.Sprintf("-promscrape.cluster.memberNum=%d", shardNum))
			container.Args = args
		}
	}
}

// remoteWriteDestination contains remoteWrite fields that define where and as whom data is written.
//
// Fields that are mounted as hot-reloaded files (relabeling, stream aggregation rules) must not be here,
// otherwise their change renames the files and rolls out pods instead of reloading them.
type remoteWriteDestination struct {
	URL               string                       `json:"url"`
	Headers           []string                     `json:"headers,omitempty"`
	BasicAuthUsername *corev1.SecretKeySelector    `json:"basicAuthUsername,omitempty"`
	BearerTokenSecret *corev1.SecretKeySelector    `json:"bearerTokenSecret,omitempty"`
	OAuth2ClientID    *vmv1beta1.SecretOrConfigMap `json:"oauth2ClientID,omitempty"`
	OAuth2TokenURL    string                       `json:"oauth2TokenURL,omitempty"`
	TLSCert           *vmv1beta1.SecretOrConfigMap `json:"tlsCert,omitempty"`
	TLSCertFile       string                       `json:"tlsCertFile,omitempty"`
	AWSRegion         string                       `json:"awsRegion,omitempty"`
	AWSRoleARN        string                       `json:"awsRoleARN,omitempty"`
	AWSService        string                       `json:"awsService,omitempty"`
}

// buildRemoteWriteKeys returns per-remoteWrite keys for configmap files mounted into pods.
//
// Keys are derived from the remoteWrite destination instead of its position in spec.remoteWrite,
// See https://github.com/VictoriaMetrics/operator/issues/2915
func buildRemoteWriteKeys(rws []vmv1beta1.VMAgentRemoteWriteSpec) ([]string, error) {
	keys := make([]string, len(rws))
	seen := make(map[string]int, len(rws))
	for i, rw := range rws {
		dst := remoteWriteDestination{
			URL:               rw.URL,
			Headers:           rw.Headers,
			BearerTokenSecret: rw.BearerTokenSecret,
		}
		// empty references are skipped, so setting an unrelated field of a section keeps the key
		if rw.BasicAuth != nil && len(rw.BasicAuth.Username.Name) > 0 {
			dst.BasicAuthUsername = &rw.BasicAuth.Username
		}
		if rw.OAuth2 != nil {
			if len(rw.OAuth2.ClientID.PrefixedName()) > 0 {
				dst.OAuth2ClientID = &rw.OAuth2.ClientID
			}
			dst.OAuth2TokenURL = rw.OAuth2.TokenURL
		}
		if rw.TLSConfig != nil {
			if len(rw.TLSConfig.Cert.PrefixedName()) > 0 {
				dst.TLSCert = &rw.TLSConfig.Cert
			}
			dst.TLSCertFile = rw.TLSConfig.CertFile
		}
		if rw.AWS != nil {
			dst.AWSRegion = rw.AWS.Region
			dst.AWSRoleARN = rw.AWS.RoleARN
			dst.AWSService = rw.AWS.Service
		}
		data, err := json.Marshal(dst)
		if err != nil {
			return nil, fmt.Errorf("cannot serialize remoteWrite entry %d: %w", i, err)
		}
		hash := fmt.Sprintf("%016X", xxhash.Sum64(data))
		key := hash
		if n := seen[hash]; n > 0 {
			key = fmt.Sprintf("%s-%d", hash, n)
		}
		seen[hash]++
		keys[i] = key
	}
	return keys, nil
}

// buildRelabelingsAssets combines all possible relabeling config configuration and adding it to the configmap.
func buildRelabelingsAssets(cr *vmv1beta1.VMAgent, ac *build.AssetsCache) (*corev1.ConfigMap, error) {
	cfgCM := &corev1.ConfigMap{
		ObjectMeta: build.ResourceMeta(build.RelabelConfigResourceKind, cr),
		Data:       make(map[string]string),
	}
	// global section
	if len(cr.Spec.InlineRelabelConfig) > 0 {
		rcs := vmscrapes.AddRelabelConfigs(nil, cr.Spec.InlineRelabelConfig)
		data, err := yaml.Marshal(rcs)
		if err != nil {
			return nil, fmt.Errorf("cannot serialize relabelConfig as yaml: %w", err)
		}
		if len(data) > 0 {
			cfgCM.Data[globalRelabelingName] = string(data)
		}
	}
	if cr.Spec.RelabelConfig != nil {
		// need to fetch content from
		data, err := ac.LoadKeyFromConfigMap(cr.Namespace, cr.Spec.RelabelConfig)
		if err != nil {
			return nil, fmt.Errorf("cannot fetch configmap: %s, err: %w", cr.Spec.RelabelConfig.Name, err)
		}
		if len(data) > 0 {
			cfgCM.Data[globalRelabelingName] += data
		}
	}
	// per remoteWrite section.
	rwKeys, err := buildRemoteWriteKeys(cr.Spec.RemoteWrite)
	if err != nil {
		return nil, err
	}
	for i := range cr.Spec.RemoteWrite {
		rw := cr.Spec.RemoteWrite[i]
		if len(rw.InlineUrlRelabelConfig) > 0 {
			rcs := vmscrapes.AddRelabelConfigs(nil, rw.InlineUrlRelabelConfig)
			data, err := yaml.Marshal(rcs)
			if err != nil {
				return nil, fmt.Errorf("cannot serialize urlRelabelConfig as yaml: %w", err)
			}
			if len(data) > 0 {
				cfgCM.Data[fmt.Sprintf(urlRelabelingName, rwKeys[i])] = string(data)
			}
		}
		if rw.UrlRelabelConfig != nil {
			data, err := ac.LoadKeyFromConfigMap(cr.Namespace, rw.UrlRelabelConfig)
			if err != nil {
				return nil, fmt.Errorf("cannot fetch configmap: %s, err: %w", rw.UrlRelabelConfig.Name, err)
			}
			if len(data) > 0 {
				cfgCM.Data[fmt.Sprintf(urlRelabelingName, rwKeys[i])] += data
			}
		}
	}
	return cfgCM, nil
}

// createOrUpdateRelabelConfigsAssets builds relabeling configs for vmagent at separate configmap, serialized as yaml.
func createOrUpdateRelabelConfigsAssets(ctx context.Context, rclient client.Client, cr, prevCR *vmv1beta1.VMAgent, ac *build.AssetsCache) error {
	if !cr.HasAnyRelabellingConfigs() {
		return nil
	}
	assetsCM, err := buildRelabelingsAssets(cr, ac)
	if err != nil {
		return err
	}
	var prevConfigMeta *metav1.ObjectMeta
	if prevCR != nil {
		prevConfigMeta = ptr.To(build.ResourceMeta(build.RelabelConfigResourceKind, prevCR))
	}
	owner := cr.AsOwner()
	_, err = reconcile.ConfigMap(ctx, rclient, assetsCM, prevConfigMeta, &owner)
	return err
}

// buildStreamAggrConfig combines all possible stream aggregation configs and adding it to the configmap.
func buildStreamAggrConfig(cr *vmv1beta1.VMAgent, ac *build.AssetsCache) (*corev1.ConfigMap, error) {
	cfgCM := &corev1.ConfigMap{
		ObjectMeta: build.ResourceMeta(build.StreamAggrConfigResourceKind, cr),
		Data:       make(map[string]string),
	}
	// global section
	if cr.Spec.StreamAggrConfig != nil {
		if len(cr.Spec.StreamAggrConfig.Rules) > 0 {
			data, err := yaml.Marshal(cr.Spec.StreamAggrConfig.Rules)
			if err != nil {
				return nil, fmt.Errorf("cannot serialize relabelConfig as yaml: %w", err)
			}
			if len(data) > 0 {
				cfgCM.Data[globalAggregationConfigName] = string(data)
			}
		}
		if cr.Spec.StreamAggrConfig.RuleConfigMap != nil {
			data, err := ac.LoadKeyFromConfigMap(cr.Namespace, cr.Spec.StreamAggrConfig.RuleConfigMap)
			if err != nil {
				return nil, fmt.Errorf("cannot fetch configmap: %s, err: %w", cr.Spec.StreamAggrConfig.RuleConfigMap.Name, err)
			}
			if len(data) > 0 {
				cfgCM.Data[globalAggregationConfigName] += data
			}
		}
	}

	rwKeys, err := buildRemoteWriteKeys(cr.Spec.RemoteWrite)
	if err != nil {
		return nil, err
	}
	for i := range cr.Spec.RemoteWrite {
		rw := cr.Spec.RemoteWrite[i]
		if rw.StreamAggrConfig != nil {
			c := rw.StreamAggrConfig
			if len(c.Rules) > 0 {
				data, err := yaml.Marshal(c.Rules)
				if err != nil {
					return nil, fmt.Errorf("cannot serialize relabelConfig as yaml: %w", err)
				}
				if len(data) > 0 {
					cfgCM.Data[fmt.Sprintf(remoteWriteStreamAggrName, rwKeys[i])] = string(data)
				}
			}
			if c.RuleConfigMap != nil {
				data, err := ac.LoadKeyFromConfigMap(cr.Namespace, c.RuleConfigMap)
				if err != nil {
					return nil, err
				}
				if len(data) > 0 {
					cfgCM.Data[fmt.Sprintf(remoteWriteStreamAggrName, rwKeys[i])] += data
				}
			}

		}

	}
	return cfgCM, nil
}

// createOrUpdateStreamAggrConfig builds stream aggregation configs for vmagent at separate configmap, serialized as yaml.
func createOrUpdateStreamAggrConfig(ctx context.Context, rclient client.Client, cr, prevCR *vmv1beta1.VMAgent, ac *build.AssetsCache) error {
	// fast path
	if !cr.HasAnyStreamAggrRule() {
		return nil
	}
	streamAggrCM, err := buildStreamAggrConfig(cr, ac)
	if err != nil {
		return err
	}
	var prevConfigMeta *metav1.ObjectMeta
	if prevCR != nil {
		prevConfigMeta = ptr.To(build.ResourceMeta(build.StreamAggrConfigResourceKind, prevCR))
	}
	owner := cr.AsOwner()
	_, err = reconcile.ConfigMap(ctx, rclient, streamAggrCM, prevConfigMeta, &owner)
	return err
}

type item struct {
	key, value string
}

func sortMap(m map[string]string) []item {
	var kv []item
	for k, v := range m {
		kv = append(kv, item{key: k, value: v})
	}
	sort.Slice(kv, func(i, j int) bool {
		return kv[i].key < kv[j].key
	})
	return kv
}

func buildRemoteWriteArgs(cr *vmv1beta1.VMAgent, ac *build.AssetsCache) ([]string, error) {
	maxDiskUsage := defaultMaxDiskUsage
	var queues int32
	if cr.Spec.RemoteWriteSettings != nil {
		if cr.Spec.RemoteWriteSettings.MaxDiskUsagePerURL != nil {
			maxDiskUsage = cr.Spec.RemoteWriteSettings.MaxDiskUsagePerURL.String()
		}
		if cr.Spec.RemoteWriteSettings.Queues != nil {
			queues = *cr.Spec.RemoteWriteSettings.Queues
		}
	}

	var args []string
	var hasAnyQueuesSet bool
	var hasAnyDiskUsagesSet bool
	var storageLimit int64

	pqMountPath := persistentQueueDir
	if cr.Spec.StatefulMode {
		pqMountPath = persistentQueueSTSDir
		if cr.Spec.StatefulStorage != nil {
			if storage, ok := cr.Spec.StatefulStorage.VolumeClaimTemplate.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
				storageInt, ok := storage.AsInt64()
				if ok {
					storageLimit = storageInt
				}
			}
		}
	}

	if len(cr.Spec.RemoteWrite) > 0 {
		remoteTargets := cr.Spec.RemoteWrite
		url := build.NewFlag("-remoteWrite.url", "")
		authUser := build.NewFlag("-remoteWrite.basicAuth.username", `""`)
		authPasswordFile := build.NewFlag("-remoteWrite.basicAuth.passwordFile", "")
		bearerTokenFile := build.NewFlag("-remoteWrite.bearerTokenFile", `""`)
		sendTimeout := build.NewFlag("-remoteWrite.sendTimeout", "")
		tlsCAs := build.NewFlag("-remoteWrite.tlsCAFile", "")
		tlsCerts := build.NewFlag("-remoteWrite.tlsCertFile", "")
		tlsKeys := build.NewFlag("-remoteWrite.tlsKeyFile", "")
		tlsInsecure := build.NewFlag("-remoteWrite.tlsInsecureSkipVerify", "false")
		tlsServerName := build.NewFlag("-remoteWrite.tlsServerName", "")
		oauth2ClientID := build.NewFlag("-remoteWrite.oauth2.clientID", "")
		oauth2ClientSecretFile := build.NewFlag("-remoteWrite.oauth2.clientSecretFile", "")
		oauth2Scopes := build.NewFlag("-remoteWrite.oauth2.scopes", "")
		oauth2TokenURL := build.NewFlag("-remoteWrite.oauth2.tokenUrl", "")
		headers := build.NewFlag("-remoteWrite.headers", "")
		forceVMProto := build.NewFlag("-remoteWrite.forceVMProto", "false")
		proxyURL := build.NewFlag("-remoteWrite.proxyURL", "")
		awsEC2Endpoint := build.NewFlag("-remoteWrite.aws.ec2Endpoint", "")
		awsRegion := build.NewFlag("-remoteWrite.aws.region", "")
		awsRoleARN := build.NewFlag("-remoteWrite.aws.roleARN", "")
		awsService := build.NewFlag("-remoteWrite.aws.service", "")
		awsSTSEndpoint := build.NewFlag("-remoteWrite.aws.stsEndpoint", "")
		awsUseSigv4 := build.NewFlag("-remoteWrite.aws.useSigv4", "false")

		var streamAggrConfigs []*vmv1beta1.StreamAggrConfig
		var streamAggrKeys []string

		var relabelConfigs []*vmv1beta1.CommonRelabelParams
		rwKeys, err := buildRemoteWriteKeys(remoteTargets)
		if err != nil {
			return nil, err
		}
		relabelKeys := make([]string, len(rwKeys))
		for i, key := range rwKeys {
			relabelKeys[i] = fmt.Sprintf(urlRelabelingName, key)
		}

		var maxDiskUsagesPerRW []string
		var queuesPerRW []int32

		if storageLimit > 0 && maxDiskUsage == defaultMaxDiskUsage {
			// conditionally change default value of maxDiskUsage
			// user defined value must have priority over automatically calculated.
			//
			// it's fine to have over-provisioing of total disk usage
			// however, we should return warning during validation.
			maxDiskUsage = strconv.FormatInt((storageLimit)/int64(len(remoteTargets)), 10)
		}
		for i, rw := range remoteTargets {
			url.Add(rw.URL, i)
			if rw.TLSConfig != nil {
				creds, err := ac.BuildTLSCreds(cr.Namespace, rw.TLSConfig)
				if err != nil {
					return nil, err
				}
				tlsCAs.Add(creds.CAFile, i)
				tlsCerts.Add(creds.CertFile, i)
				tlsKeys.Add(creds.KeyFile, i)
				if rw.TLSConfig.InsecureSkipVerify {
					tlsInsecure.Add("true", i)
				}
				tlsServerName.Add(rw.TLSConfig.ServerName, i)
			}
			if rw.BasicAuth != nil {
				user, err := ac.LoadKeyFromSecret(cr.Namespace, &rw.BasicAuth.Username)
				if err != nil {
					return nil, fmt.Errorf("cannot load BasicAuth username: %w", err)
				}
				authUser.Add(strconv.Quote(user), i)
				if len(rw.BasicAuth.Password.Name) > 0 {
					passFile, err := ac.LoadPathFromSecret(build.SecretConfigResourceKind, cr.Namespace, &rw.BasicAuth.Password)
					if err != nil {
						return nil, fmt.Errorf("cannot load BasicAuth password: %w", err)
					}
					authPasswordFile.Add(passFile, i)
				}
				if len(rw.BasicAuth.PasswordFile) > 0 {
					authPasswordFile.Add(rw.BasicAuth.PasswordFile, i)
				}
			}
			if rw.BearerTokenSecret != nil && rw.BearerTokenSecret.Name != "" {
				value, err := ac.LoadPathFromSecret(build.SecretConfigResourceKind, cr.Namespace, rw.BearerTokenSecret)
				if err != nil {
					return nil, fmt.Errorf("cannot load BearerTokenSecret: %w", err)
				}
				bearerTokenFile.Add(strconv.Quote(value), i)
			}
			if rw.Queues != nil {
				queuesPerRW = append(queuesPerRW, *rw.Queues)
				hasAnyQueuesSet = true
			} else {
				queuesPerRW = append(queuesPerRW, queues)
			}
			var relabelConfig *vmv1beta1.CommonRelabelParams
			if rw.UrlRelabelConfig != nil || len(rw.InlineUrlRelabelConfig) > 0 {
				relabelConfig = &vmv1beta1.CommonRelabelParams{
					RelabelConfig:       rw.UrlRelabelConfig,
					InlineRelabelConfig: rw.InlineUrlRelabelConfig,
				}
			}
			relabelConfigs = append(relabelConfigs, relabelConfig)
			if rw.SendTimeout != nil {
				sendTimeout.Add(*rw.SendTimeout, i)
			}
			if len(rw.Headers) > 0 {
				value := ""
				for _, headerValue := range rw.Headers {
					value += headerValue + "^^"
				}
				value = strings.TrimSuffix(value, "^^")
				headers.Add(value, i)
			}
			if rw.OAuth2 != nil {
				if len(rw.OAuth2.TokenURL) > 0 {
					oauth2TokenURL.Add(rw.OAuth2.TokenURL, i)
				}
				if len(rw.OAuth2.Scopes) > 0 {
					oauth2Scopes.Add(strings.Join(rw.OAuth2.Scopes, ","), i)
				}
				if len(rw.OAuth2.ClientSecretFile) > 0 {
					oauth2ClientSecretFile.Add(rw.OAuth2.ClientSecretFile, i)
				}
				if rw.OAuth2.ClientSecret != nil {
					oaSecretKeyFile, err := ac.LoadPathFromSecret(build.SecretConfigResourceKind, cr.Namespace, rw.OAuth2.ClientSecret)
					if err != nil {
						return nil, fmt.Errorf("cannot load OAuth2 ClientSecret: %w", err)
					}
					oauth2ClientSecretFile.Add(oaSecretKeyFile, i)
				}
				if len(rw.OAuth2.ClientID.PrefixedName()) > 0 {
					secret, err := ac.LoadKeyFromSecretOrConfigMap(cr.Namespace, &rw.OAuth2.ClientID)
					if err != nil {
						return nil, err
					}
					oauth2ClientID.Add(secret, i)
				}
			}
			if rw.AWS != nil {
				awsEC2Endpoint.Add(rw.AWS.EC2Endpoint, i)
				awsRegion.Add(rw.AWS.Region, i)
				awsRoleARN.Add(rw.AWS.RoleARN, i)
				awsService.Add(rw.AWS.Service, i)
				awsSTSEndpoint.Add(rw.AWS.STSEndpoint, i)
				awsUseSigv4.Add(strconv.FormatBool(rw.AWS.UseSigv4), i)
			}
			streamAggrConfigs = append(streamAggrConfigs, rw.StreamAggrConfig)
			streamAggrKeys = append(streamAggrKeys, fmt.Sprintf(remoteWriteStreamAggrName, rwKeys[i]))
			if rw.MaxDiskUsage != nil {
				maxDiskUsagesPerRW = append(maxDiskUsagesPerRW, rw.MaxDiskUsage.String())
				hasAnyDiskUsagesSet = true
			} else {
				maxDiskUsagesPerRW = append(maxDiskUsagesPerRW, maxDiskUsage)
			}
			forceVMProto.Add(strconv.FormatBool(rw.ForceVMProto), i)
			if rw.ProxyURL != nil {
				proxyURL.Add(*rw.ProxyURL, i)
			}
		}
		maxDiskUsagePerURL := build.NewFlag("-remoteWrite.maxDiskUsagePerURL", maxDiskUsage)
		if hasAnyDiskUsagesSet {
			for i, usage := range maxDiskUsagesPerRW {
				maxDiskUsagePerURL.Add(usage, i)
			}
		}
		rwQueues := build.NewFlag("-remoteWrite.queues", strconv.Itoa(int(queues)))
		if hasAnyQueuesSet {
			for i, q := range queuesPerRW {
				rwQueues.Add(strconv.Itoa(int(q)), i)
			}
		}

		totalCount := len(remoteTargets)
		args = build.AppendFlagsToArgs(args, totalCount, url, authUser, bearerTokenFile, rwQueues)
		args = build.RelabelArgsTo(args, "remoteWrite.urlRelabelConfig", relabelKeys, relabelConfigs...)
		args = build.AppendFlagsToArgs(args, totalCount, tlsInsecure, sendTimeout, proxyURL)
		args = build.AppendFlagsToArgs(args, totalCount, tlsServerName, tlsKeys, tlsCerts, tlsCAs)
		args = build.AppendFlagsToArgs(args, totalCount, oauth2ClientID, oauth2ClientSecretFile, oauth2Scopes, oauth2TokenURL)
		args = build.AppendFlagsToArgs(args, totalCount, headers, authPasswordFile, maxDiskUsagePerURL, forceVMProto)
		args = build.StreamAggrArgsTo(args, "remoteWrite.streamAggr", streamAggrKeys, streamAggrConfigs...)
		args = build.AppendFlagsToArgs(args, totalCount, awsEC2Endpoint, awsRegion, awsRoleARN, awsService, awsSTSEndpoint, awsUseSigv4)
	}

	if cr.Spec.RemoteWriteSettings != nil {
		rws := cr.Spec.RemoteWriteSettings
		if rws.MaxDiskUsagePerURL != nil {
			maxDiskUsage = rws.MaxDiskUsagePerURL.String()
		}
		if rws.FlushInterval != nil {
			args = append(args, fmt.Sprintf("-remoteWrite.flushInterval=%s", *rws.FlushInterval))
		}
		if rws.Queues != nil && !hasAnyQueuesSet {
			args = append(args, fmt.Sprintf("-remoteWrite.queues=%d", *rws.Queues))
		}
		if rws.ShowURL != nil {
			args = append(args, fmt.Sprintf("-remoteWrite.showURL=%t", *rws.ShowURL))
		}
		if rws.TmpDataPath != nil {
			pqMountPath = *rws.TmpDataPath
		}
		if rws.MaxBlockSize != nil {
			args = append(args, fmt.Sprintf("-remoteWrite.maxBlockSize=%d", *rws.MaxBlockSize))
		}
		if rws.Labels != nil {
			lbls := sortMap(rws.Labels)
			flagValue := "-remoteWrite.label="
			if len(lbls) > 0 {
				flagValue += fmt.Sprintf("%s=%s", lbls[0].key, lbls[0].value)
				for _, lv := range lbls[1:] {
					flagValue += fmt.Sprintf(",%s=%s", lv.key, lv.value)
				}
				args = append(args, flagValue)
			}
		}
		if rws.UseMultiTenantMode {
			args = append(args, "-enableMultitenantHandlers=true")
		}
	}

	args = append(args, fmt.Sprintf("-remoteWrite.tmpDataPath=%s", pqMountPath))
	if !hasAnyDiskUsagesSet {
		args = append(args, fmt.Sprintf("-remoteWrite.maxDiskUsagePerURL=%s", maxDiskUsage))
	}
	return args, nil
}

func deleteOrphaned(ctx context.Context, rclient client.Client, cr *vmv1beta1.VMAgent, baseConf *config.BaseOperatorConf) error {
	svcName := cr.PrefixedName()
	keepServices := sets.New(svcName)
	keepServiceScrapes := sets.New[string]()
	keepPodScrapes := sets.New[string]()
	if !ptr.Deref(cr.Spec.DisableSelfServiceScrape, false) {
		if cr.Spec.DaemonSetMode {
			keepPodScrapes.Insert(svcName)
		} else {
			keepServiceScrapes.Insert(svcName)
		}
	}
	if cr.Spec.ServiceSpec != nil && !cr.Spec.ServiceSpec.UseAsDefault {
		extraSvcName := cr.Spec.ServiceSpec.NameOrDefault(svcName)
		keepServices.Insert(extraSvcName)
	}
	if err := finalize.RemoveOrphanedServices(ctx, rclient, cr, keepServices, true); err != nil {
		return fmt.Errorf("cannot remove services: %w", err)
	}
	if err := finalize.RemoveOrphanedVMServiceScrapes(ctx, rclient, cr, keepServiceScrapes, true); err != nil {
		return fmt.Errorf("cannot remove serviceScrapes: %w", err)
	}
	if err := finalize.RemoveOrphanedVMPodScrapes(ctx, rclient, cr, keepPodScrapes, true); err != nil {
		return fmt.Errorf("cannot remove podScrapes: %w", err)
	}

	var objsToRemove []client.Object
	objMeta := metav1.ObjectMeta{Name: cr.PrefixedName(), Namespace: cr.Namespace}
	if !cr.Spec.DaemonSetMode {
		objsToRemove = append(objsToRemove, &appsv1.DaemonSet{ObjectMeta: objMeta})
	}
	// TODO: drop the cr.Name-named HPA/VPA objects deletes after v0.80.0
	if cr.PrefixedName() != cr.Name {
		objsToRemove = append(objsToRemove, &autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metav1.ObjectMeta{Name: cr.Name, Namespace: cr.Namespace}})
	}
	if cr.Spec.HPA == nil || cr.Spec.DaemonSetMode {
		objsToRemove = append(objsToRemove, &autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: objMeta})
	}
	if baseConf.VPAAPIEnabled {
		if cr.PrefixedName() != cr.Name {
			objsToRemove = append(objsToRemove, &vpav1.VerticalPodAutoscaler{ObjectMeta: metav1.ObjectMeta{Name: cr.Name, Namespace: cr.Namespace}})
		}
		if cr.Spec.VPA == nil || cr.Spec.DaemonSetMode {
			objsToRemove = append(objsToRemove, &vpav1.VerticalPodAutoscaler{ObjectMeta: objMeta})
		}
	}
	if cr.Spec.NetworkPolicy == nil {
		objsToRemove = append(objsToRemove, &networkingv1.NetworkPolicy{ObjectMeta: objMeta})
	}
	// Roles and RoleBindings outside cr.Namespace cannot reference cr as their owner,
	// so Kubernetes never garbage-collects them and they must be removed explicitly.
	var crossNamespaceObjsToRemove []client.Object
	if !cr.IsOwnsServiceAccount() {
		rbacName := cr.GetRBACName()
		objsToRemove = append(objsToRemove,
			&corev1.ServiceAccount{ObjectMeta: objMeta},
			// a Role and RoleBinding at cr.Namespace exists in both modes,
			// in cluster-wide mode it keeps the secrets access namespace-scoped
			&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: rbacName, Namespace: cr.Namespace}},
			&rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: rbacName, Namespace: cr.Namespace}},
		)
		if len(baseConf.WatchNamespaces) == 0 {
			objsToRemove = append(objsToRemove,
				&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: rbacName}},
				&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: rbacName}},
			)
		} else {
			for _, ns := range baseConf.WatchNamespaces {
				if ns == cr.Namespace {
					continue
				}
				crossNamespaceObjsToRemove = append(crossNamespaceObjsToRemove,
					&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: rbacName, Namespace: ns}},
					&rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: rbacName, Namespace: ns}},
				)
			}
		}
	}
	if err := finalize.SafeDeleteCrossNamespaceWithFinalizer(ctx, rclient, crossNamespaceObjsToRemove, cr); err != nil {
		return fmt.Errorf("cannot remove rbac objects from watched namespaces: %w", err)
	}
	return finalize.SafeDeleteWithFinalizer(ctx, rclient, objsToRemove, cr)
}

func getAssetsCache(ctx context.Context, rclient client.Client, cr *vmv1beta1.VMAgent) *build.AssetsCache {
	cfg := map[build.ResourceKind]*build.ResourceCfg{
		build.SecretConfigResourceKind: {
			MountDir:   confDir,
			SecretName: build.ResourceName(build.SecretConfigResourceKind, cr),
		},
		build.TLSAssetsResourceKind: {
			MountDir:   tlsAssetsDir,
			SecretName: build.ResourceName(build.TLSAssetsResourceKind, cr),
		},
	}
	return build.NewAssetsCache(ctx, rclient, cfg)
}

// CreateOrUpdateScrapeConfig builds scrape configuration for VMAgent
func CreateOrUpdateScrapeConfig(ctx context.Context, rclient client.Client, cr *vmv1beta1.VMAgent, childObject client.Object) error {
	return CreateOrUpdateScrapeConfigWithConfig(ctx, rclient, cr, childObject, config.MustGetBaseConfig())
}

func CreateOrUpdateScrapeConfigWithConfig(ctx context.Context, rclient client.Client, cr *vmv1beta1.VMAgent, childObject client.Object, cfg *config.BaseOperatorConf) error {
	var prevCR *vmv1beta1.VMAgent
	if cr.Status.LastAppliedSpec != nil {
		prevCR = cr.DeepCopy()
		prevCR.Spec = *cr.Status.LastAppliedSpec
	}
	ac := getAssetsCache(ctx, rclient, cr)
	_, err := createOrUpdateScrapeConfig(ctx, rclient, cr, prevCR, childObject, ac, cfg)
	return err
}

// createOrUpdateScrapeConfig reconciles the main scrape config.
func createOrUpdateScrapeConfig(ctx context.Context, rclient client.Client, cr, prevCR *vmv1beta1.VMAgent, childObject client.Object, ac *build.AssetsCache, cfg *config.BaseOperatorConf) (int, error) {
	if ptr.Deref(cr.Spec.IngestOnlyMode, false) {
		if !cr.HasRemoteWriteSecrets() {
			return 0, nil
		}
		// ingest-only mode with remote write credentials: reconcile a credential-only secret
		// so vmagent can read credentials from files and the config-reloader can watch for changes.
		if _, err := buildRemoteWriteArgs(cr, ac); err != nil {
			return 0, fmt.Errorf("cannot load remote write assets for ingest-only mode: %w", err)
		}
		owner := cr.AsOwner()
		for kind, secret := range ac.GetOutput() {
			var prevSecretMeta *metav1.ObjectMeta
			if prevCR != nil {
				prevSecretMeta = ptr.To(build.ResourceMeta(kind, prevCR))
			}
			if kind == build.SecretConfigResourceKind {
				// placeholder gzipped config so config-reloader finds its expected key
				d, err := build.GzipConfig([]byte{})
				if err != nil {
					return 0, fmt.Errorf("cannot gzip placeholder config: %w", err)
				}
				secret.Data[scrapeGzippedFilename] = d
			}
			secret.ObjectMeta = build.ResourceMeta(kind, cr)
			secret.Annotations = map[string]string{"generated": "true"}
			if err := reconcile.Secret(ctx, rclient, &secret, prevSecretMeta, &owner); err != nil {
				return 0, err
			}
		}
		return 0, nil
	}
	// HACK: newPodSpec could load content into ac and it must be called
	// before secret config reconcile
	//
	// TODO: @f41gh7 rewrite this section with VLAgent secret assets injection pattern
	if _, err := newPodSpec(cr, ac, 0); err != nil {
		return 0, err
	}

	pos := &vmscrapes.ParsedObjects{
		Namespace:                cr.Namespace,
		APIServerConfig:          cr.Spec.APIServerConfig,
		MustUseNodeSelector:      cr.Spec.DaemonSetMode,
		HasClusterWideAccess:     len(cfg.WatchNamespaces) == 0 || !cr.IsOwnsServiceAccount(),
		ExternalLabels:           cr.ExternalLabels(),
		IgnoreNamespaceSelectors: cr.Spec.IgnoreNamespaceSelectors,
	}
	if !pos.HasClusterWideAccess {
		logger.WithContext(ctx).Info("Setting discovery for the single namespace only." +
			" Since operator launched with set WATCH_NAMESPACE param." +
			" Set custom ServiceAccountName property for VMAgent if needed.")
		pos.IgnoreNamespaceSelectors = true
	}
	sp := &cr.Spec.CommonScrapeParams
	if err := pos.Init(ctx, rclient, sp); err != nil {
		return 0, err
	}
	pos.ValidateObjects(sp)

	// Build the global config section and the flat list of individual scrape job configs.
	cfgBase, jobs, err := pos.BuildScrapeJobsConfig(ctx, sp, ac)
	if err != nil {
		return 0, fmt.Errorf("generating config for vmagent failed: %w", err)
	}

	// Split jobs into gzip-compressed buckets, each fitting within the Kubernetes Secret limit.
	buckets, err := build.PackItems(jobs, cfg.ConfigDataBudgetBytes, 150)
	if err != nil {
		return 0, fmt.Errorf("splitting scrape config into buckets: %w", err)
	}
	extraCount := len(buckets) - 1

	// Assemble main config: global section + optional scrape_config_files glob + first bucket's jobs.
	mainCfg := cfgBase
	if extraCount > 0 {
		mainCfg = append(mainCfg, yaml.MapItem{
			Key:   "scrape_config_files",
			Value: []string{vmscrapes.ExtraConfigFilesGlob},
		})
	}
	mainCfg = append(mainCfg, yaml.MapItem{Key: "scrape_configs", Value: buckets[0]})
	generatedConfig, err := yaml.Marshal(mainCfg)
	if err != nil {
		return 0, fmt.Errorf("marshalling config for vmagent: %w", err)
	}

	owner := cr.AsOwner()
	secrets := ac.GetOutput()
	keys := make([]build.ResourceKind, 0, len(secrets))
	for kind := range secrets {
		keys = append(keys, kind)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i] < keys[j]
	})

	for _, kind := range keys {
		secret := secrets[kind]
		var prevSecretMeta *metav1.ObjectMeta
		if prevCR != nil {
			prevSecretMeta = ptr.To(build.ResourceMeta(kind, prevCR))
		}
		if kind == build.SecretConfigResourceKind {
			d, err := build.GzipConfig(generatedConfig)
			if err != nil {
				return 0, fmt.Errorf("cannot gzip config for vmagent: %w", err)
			}
			secret.Data[scrapeGzippedFilename] = d
		}
		secret.ObjectMeta = build.ResourceMeta(kind, cr)
		secret.Annotations = map[string]string{
			"generated": "true",
		}
		if err := reconcile.Secret(ctx, rclient, &secret, prevSecretMeta, &owner); err != nil {
			return 0, err
		}
	}

	// Reconcile extra scrape config secrets (one per overflow bucket, gzip-compressed).
	// The config-reloader decompresses these and writes them as plain YAML files under
	// scrapeConfigExtraDir so vmagent can load them via scrape_config_files.
	for i, bucket := range buckets[1:] {
		idx := i + 1
		extraData, err := yaml.Marshal(bucket)
		if err != nil {
			return 0, fmt.Errorf("marshalling extra scrape config bucket %d: %w", idx, err)
		}
		compressed, err := build.GzipConfig(extraData)
		if err != nil {
			return 0, fmt.Errorf("gzipping extra scrape config bucket %d: %w", idx, err)
		}
		s := vmscrapes.BuildExtraConfigSecret(cr, idx, compressed)
		if err := reconcile.Secret(ctx, rclient, s, nil, &owner); err != nil {
			return 0, err
		}
	}

	// Remove any stale extra secrets left over from a previous reconcile with more buckets.
	if err := vmscrapes.RemoveStaleExtraConfigSecrets(ctx, rclient, cr, extraCount); err != nil {
		return 0, err
	}

	parentName := fmt.Sprintf("%s.%s.vmagent", cr.Name, cr.Namespace)
	if err := pos.UpdateStatusesForScrapeObjects(ctx, rclient, parentName, childObject); err != nil {
		return 0, err
	}

	return extraCount, nil
}

func createOrUpdateHPA(ctx context.Context, rclient client.Client, cr, prevCR *vmv1beta1.VMAgent) error {
	if cr.Spec.HPA == nil {
		return nil
	}
	if cr.Spec.DaemonSetMode {
		return nil
	}
	// Target the VMAgent CR via its scale subresource so HPA controls spec.shardCount,
	// not pod replicas inside a single shard deployment.
	targetRef := autoscalingv2.CrossVersionObjectReference{
		Name:       cr.Name,
		Kind:       "VMAgent",
		APIVersion: "operator.victoriametrics.com/v1beta1",
	}
	newHPA := build.HPA(cr, targetRef, cr.Spec.HPA)
	var prevHPA *autoscalingv2.HorizontalPodAutoscaler
	if prevCR != nil && prevCR.Spec.HPA != nil {
		prevHPA = build.HPA(prevCR, targetRef, prevCR.Spec.HPA)
	}
	owner := cr.AsOwner()
	return reconcile.HPA(ctx, rclient, newHPA, prevHPA, &owner)
}

func createOrUpdateVPA(ctx context.Context, rclient client.Client, cr, prevCR *vmv1beta1.VMAgent) error {
	if cr.Spec.VPA == nil || cr.Spec.DaemonSetMode {
		return nil
	}
	targetRef := autoscalingv1.CrossVersionObjectReference{
		Name:       cr.Name,
		Kind:       "VMAgent",
		APIVersion: "operator.victoriametrics.com/v1beta1",
	}
	newVPA := build.VPA(cr, targetRef, cr.Spec.VPA)
	var prevVPA *vpav1.VerticalPodAutoscaler
	if prevCR != nil && prevCR.Spec.VPA != nil && !prevCR.Spec.DaemonSetMode {
		prevVPA = build.VPA(prevCR, targetRef, prevCR.Spec.VPA)
	}
	owner := cr.AsOwner()
	return reconcile.VPA(ctx, rclient, newVPA, prevVPA, &owner)
}
