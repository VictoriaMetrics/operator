package vmalertmanager

import (
	"context"
	"fmt"
	"maps"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/config"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/build"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/k8stools"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/logger"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/reconcile"
)

const (
	defaultRetention              = "120h"
	alertmanagerSecretConfigKey   = "alertmanager.yaml"
	alertmanagerSecretConfigKeyGz = alertmanagerSecretConfigKey + ".gz"
	webserverConfigKey            = "webserver_config.yaml"
	gossipConfigKey               = "gossip_config.yaml"
	alertmanagerConfDir           = "/etc/alertmanager/config"
	alertmanagerConfFile          = alertmanagerConfDir + "/alertmanager.yaml"
	tlsAssetsDir                  = "/etc/alertmanager/tls_assets"
	tlsAssetsVolumeName           = "tls-assets"
	alertmanagerStorageDir        = "/alertmanager"
	configVolumeName              = "config-out"
	defaultAMConfig               = `
global:
  resolve_timeout: 5m
route:
  receiver: 'blackhole'
receivers:
- name: blackhole
`
)

func newStsForAlertManager(cr *vmv1beta1.VMAlertmanager) (*appsv1.StatefulSet, error) {
	if cr.Spec.Retention == "" {
		cr.Spec.Retention = defaultRetention
	}

	spec, err := makeStatefulSetSpec(cr)
	if err != nil {
		return nil, err
	}

	statefulset := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            cr.PrefixedName(),
			Labels:          cr.FinalLabels(),
			Annotations:     cr.FinalAnnotations(),
			Namespace:       cr.Namespace,
			OwnerReferences: []metav1.OwnerReference{cr.AsOwner()},
		},
		Spec: *spec,
	}
	if cr.Spec.PersistentVolumeClaimRetentionPolicy != nil {

		statefulset.Spec.PersistentVolumeClaimRetentionPolicy = cr.Spec.PersistentVolumeClaimRetentionPolicy
	}
	build.StatefulSetAddCommonParams(statefulset, &cr.Spec.CommonAppsParams)
	if cr.Spec.Storage != nil && cr.Spec.Storage.EmptyDir == nil {
		build.AddDefaultStorageFSGroupToPod(&statefulset.Spec.Template, &cr.Spec.CommonAppsParams)
	}
	if err := cr.Spec.Storage.IntoSTSVolume(cr.GetVolumeName(), &statefulset.Spec); err != nil {
		return nil, err
	}
	statefulset.Spec.Template.Spec.Volumes = append(statefulset.Spec.Template.Spec.Volumes, cr.Spec.Volumes...)

	return statefulset, nil
}

func buildService(cr *vmv1beta1.VMAlertmanager) (*corev1.Service, error) {
	port, err := strconv.ParseInt(cr.Port(), 10, 32)
	if err != nil {
		return nil, fmt.Errorf("cannot reconcile additional service for vmalertmanager: failed to parse port: %w", err)
	}
	// alertmanager replicas address each other by per-pod DNS records,
	// so the default Service is allowed to be replaced by a non-headless one.
	// see https://github.com/VictoriaMetrics/operator/issues/2487#issuecomment-5807946714
	return build.Service(cr, cr.Spec.PortName, func(svc *corev1.Service) {
		svc.Spec.ClusterIP = "None"
		svc.Spec.Ports[0].Port = int32(port)
		svc.Spec.PublishNotReadyAddresses = true
		svc.Spec.Ports = append(svc.Spec.Ports,
			corev1.ServicePort{
				Name:       "tcp-mesh",
				Port:       9094,
				TargetPort: intstr.FromInt(9094),
				Protocol:   corev1.ProtocolTCP,
			},
			corev1.ServicePort{
				Name:       "udp-mesh",
				Port:       9094,
				TargetPort: intstr.FromInt(9094),
				Protocol:   corev1.ProtocolUDP,
			},
		)
	}, build.AllowNonHeadlessDefault()), nil
}

func buildScrape(cr *vmv1beta1.VMAlertmanager, svc *corev1.Service) *vmv1beta1.VMServiceScrape {
	if cr == nil || svc == nil || ptr.Deref(cr.Spec.DisableSelfServiceScrape, false) {
		return nil
	}
	scrape := build.VMServiceScrape(svc, cr)
	// vmalertmanager always runs with a config-reloader sidecar
	scrape.Spec.Endpoints = append(scrape.Spec.Endpoints, build.ConfigReloaderVMServiceScrapeEndpoint())
	return scrape
}

func createOrUpdateAlertManagerService(ctx context.Context, rclient client.Client, cr, prevCR *vmv1beta1.VMAlertmanager) error {
	svc, err := buildService(cr)
	if err != nil {
		return err
	}
	var prevSvc, prevAdditionalSvc *corev1.Service
	if prevCR != nil {
		prevSvc, err = buildService(prevCR)
		if err != nil {
			return err
		}
		prevAdditionalSvc = build.AdditionalServiceFromDefault(prevSvc, cr.Spec.ServiceSpec)
	}
	owner := cr.AsOwner()
	if err := cr.Spec.ServiceSpec.IsSomeAndThen(func(s *vmv1beta1.AdditionalServiceSpec) error {
		additionalSvc := build.AdditionalServiceFromDefault(svc, s)
		if additionalSvc.Name == svc.Name {
			return fmt.Errorf("vmalertmanager additional service name: %q cannot be the same as crd.prefixedname: %q", additionalSvc.Name, svc.Name)
		}
		if err := reconcile.Service(ctx, rclient, additionalSvc, prevAdditionalSvc, &owner); err != nil {
			return fmt.Errorf("cannot reconcile additional service for vmalertmanager: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := reconcile.Service(ctx, rclient, svc, prevSvc, &owner); err != nil {
		return fmt.Errorf("cannot reconcile service for vmalertmanager: %w", err)
	}
	if !ptr.Deref(cr.Spec.DisableSelfServiceScrape, false) {
		svs := buildScrape(cr, svc)
		prevSvs := buildScrape(prevCR, prevSvc)
		if err := reconcile.VMServiceScrape(ctx, rclient, svs, prevSvs, &owner, false); err != nil {
			return err
		}
	}
	return nil
}

func makeStatefulSetSpec(cr *vmv1beta1.VMAlertmanager) (*appsv1.StatefulSetSpec, error) {

	image := cr.Spec.Image.Reference()

	amArgs := []string{
		fmt.Sprintf("--config.file=%s", alertmanagerConfFile),
		fmt.Sprintf("--storage.path=%s", alertmanagerStorageDir),
		fmt.Sprintf("--data.retention=%s", cr.Spec.Retention),
	}

	amArgs = addFeatureFlags(amArgs, cr)
	if cr.Spec.WebConfig != nil {
		amArgs = append(amArgs, fmt.Sprintf("--web.config.file=%s/%s", tlsAssetsDir, webserverConfigKey))
	}
	if cr.Spec.GossipConfig != nil {
		amArgs = append(amArgs, fmt.Sprintf("--cluster.tls-config=%s/%s", tlsAssetsDir, gossipConfigKey))
	}

	if ptr.Deref(cr.Spec.ReplicaCount, 0) == 1 {
		amArgs = append(amArgs, "--cluster.listen-address=")
	} else {
		amArgs = append(amArgs, "--cluster.listen-address=[$(POD_IP)]:9094")
	}

	port, err := strconv.ParseInt(cr.Port(), 10, 32)
	if err != nil {
		return nil, fmt.Errorf("cannot reconcile additional service for vmalertmanager: failed to parse port: %w", err)
	}

	listenHost := ""
	if cr.Spec.ListenLocal {
		listenHost = config.GetLocalhost()
	}
	amArgs = append(amArgs, fmt.Sprintf("--web.listen-address=%s:%d", listenHost, port))

	if cr.Spec.ExternalURL != "" {
		amArgs = append(amArgs, "--web.external-url="+cr.Spec.ExternalURL)
	}

	webRoutePrefix := "/"
	if cr.Spec.RoutePrefix != "" {
		webRoutePrefix = cr.Spec.RoutePrefix
	}
	amArgs = append(amArgs, fmt.Sprintf("--web.route-prefix=%s", webRoutePrefix))

	if cr.Spec.LogLevel != "" && cr.Spec.LogLevel != "info" {
		amArgs = append(amArgs, fmt.Sprintf("--log.level=%s", strings.ToLower(cr.Spec.LogLevel)))
	}

	if cr.Spec.LogFormat != "" {
		amArgs = append(amArgs, fmt.Sprintf("--log.format=%s", cr.Spec.LogFormat))
	}

	if cr.Spec.ClusterAdvertiseAddress != "" {
		amArgs = append(amArgs, fmt.Sprintf("--cluster.advertise-address=%s", cr.Spec.ClusterAdvertiseAddress))
	}

	// clusterPeerDomain consists of service name and namespace
	clusterPeerDomain := fmt.Sprintf("%s.%s", cr.PrefixedName(), cr.Namespace)
	if cr.Spec.ClusterDomainName != "" {
		clusterPeerDomain = fmt.Sprintf("%s.svc.%s.", clusterPeerDomain, cr.Spec.ClusterDomainName)
	}

	for i := int32(0); i < ptr.Deref(cr.Spec.ReplicaCount, 0); i++ {
		amArgs = append(amArgs, fmt.Sprintf("--cluster.peer=%s-%d.%s:9094", cr.PrefixedName(), i, clusterPeerDomain))
	}

	for _, peer := range cr.Spec.AdditionalPeers {
		amArgs = append(amArgs, fmt.Sprintf("--cluster.peer=%s", peer))
	}

	amArgs = addClusterLabel(amArgs, cr)
	amArgs = addClusterPeerName(amArgs, cr)

	ports := []corev1.ContainerPort{
		{
			Name:          "mesh-tcp",
			ContainerPort: 9094,
			Protocol:      corev1.ProtocolTCP,
		},
		{
			Name:          "mesh-udp",
			ContainerPort: 9094,
			Protocol:      corev1.ProtocolUDP,
		},
	}
	if !cr.Spec.ListenLocal {
		ports = append([]corev1.ContainerPort{
			{
				Name:          cr.Spec.PortName,
				ContainerPort: int32(port),
				Protocol:      corev1.ProtocolTCP,
			},
		}, ports...)
	}

	volumes := []corev1.Volume{
		{
			Name: configVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
		// use a different volume mount for the case of vm config-reloader
		// it overrides actual mounts with empty dir
		{
			Name: tlsAssetsVolumeName,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: cr.ConfigSecretName(),
				},
			},
		},
	}

	amVolumeMounts := []corev1.VolumeMount{
		{
			Name:      configVolumeName,
			MountPath: alertmanagerConfDir,
			ReadOnly:  true,
		},
		{
			Name:      cr.GetVolumeName(),
			MountPath: alertmanagerStorageDir,
			SubPath:   subPathForStorage(cr.Spec.Storage),
		},
		{
			Name:      tlsAssetsVolumeName,
			MountPath: tlsAssetsDir,
			ReadOnly:  true,
		},
	}

	for _, s := range cr.Spec.Secrets {
		volumes = append(volumes, corev1.Volume{
			Name: k8stools.SanitizeVolumeName("secret-" + s),
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: s,
				},
			},
		})
		amVolumeMounts = append(amVolumeMounts, corev1.VolumeMount{
			Name:      k8stools.SanitizeVolumeName("secret-" + s),
			ReadOnly:  true,
			MountPath: path.Join(vmv1beta1.SecretsDir, s),
		})
	}

	crMounts := []corev1.VolumeMount{
		{
			Name:      configVolumeName,
			MountPath: alertmanagerConfDir,
			ReadOnly:  false,
		},
		{
			Name:      tlsAssetsVolumeName,
			MountPath: tlsAssetsDir,
			ReadOnly:  true,
		},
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
		cmVolumeMount := corev1.VolumeMount{
			Name:      k8stools.SanitizeVolumeName("configmap-" + c),
			ReadOnly:  true,
			MountPath: path.Join(vmv1beta1.ConfigMapsDir, c),
		}
		amVolumeMounts = append(amVolumeMounts, cmVolumeMount)
		crMounts = append(crMounts, cmVolumeMount)
	}

	volumeByName := sets.New[string]()
	for _, t := range cr.Spec.Templates {
		// Deduplicate configmaps by name
		if volumeByName.Has(t.Name) {
			continue
		}
		volumeByName.Insert(t.Name)
		volumes = append(volumes, corev1.Volume{
			Name: k8stools.SanitizeVolumeName("templates-" + t.Name),
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: t.LocalObjectReference,
				},
			},
		})
		tmplVolumeMount := corev1.VolumeMount{
			Name:      k8stools.SanitizeVolumeName("templates-" + t.Name),
			MountPath: path.Join(templatesDir, t.Name),
			ReadOnly:  true,
		}
		amVolumeMounts = append(amVolumeMounts, tmplVolumeMount)
		crMounts = append(crMounts, tmplVolumeMount)
	}

	amVolumeMounts = append(amVolumeMounts, cr.Spec.VolumeMounts...)

	amArgs = build.AddExtraArgsOverrideDefaults(amArgs, cr.Spec.ExtraArgs, "--")
	sort.Strings(amArgs)

	envs := []corev1.EnvVar{
		{
			// Necessary for '--cluster.listen-address' flag
			Name: "POD_IP",
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{
					FieldPath: "status.podIP",
				},
			},
		},
	}
	if usesClusterPeerName(cr) {
		envs = append(envs, corev1.EnvVar{
			// Necessary for '--cluster.peer-name' flag
			Name: "POD_NAME",
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{
					FieldPath: "metadata.name",
				},
			},
		})
	}
	envs = append(envs, cr.Spec.ExtraEnvs...)

	var initContainers []corev1.Container

	ss := &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{
			Name: cr.ConfigSecretName(),
		},
		Key: alertmanagerSecretConfigKey,
	}
	initContainers = append(initContainers, build.ConfigReloaderContainer(build.ConfigReloaderOpts{
		CR:                cr,
		Mounts:            crMounts,
		SecretKeySelector: ss,
		IsInit:            true,
	}))
	build.AddStrictSecuritySettingsToContainers(initContainers, &cr.Spec.CommonAppsParams)

	ic, err := k8stools.MergePatchContainers(initContainers, cr.Spec.InitContainers)
	if err != nil {
		return nil, fmt.Errorf("cannot apply patch for initContainers: %w", err)
	}

	vmaContainer := corev1.Container{
		Args:                     amArgs,
		Name:                     "alertmanager",
		Image:                    image,
		ImagePullPolicy:          cr.Spec.Image.PullPolicy,
		Ports:                    ports,
		VolumeMounts:             amVolumeMounts,
		Resources:                cr.Spec.Resources,
		Env:                      envs,
		EnvFrom:                  cr.Spec.ExtraEnvsFrom,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}
	build.Probe(&vmaContainer, cr, &cr.Spec.CommonAppsParams)
	operatorContainers := []corev1.Container{vmaContainer}
	operatorContainers = append(operatorContainers, build.ConfigReloaderContainer(build.ConfigReloaderOpts{
		CR:                cr,
		Mounts:            crMounts,
		SecretKeySelector: ss,
	}))

	build.AddStrictSecuritySettingsToContainers(operatorContainers, &cr.Spec.CommonAppsParams)
	containers, err := k8stools.MergePatchContainers(operatorContainers, cr.Spec.Containers)
	if err != nil {
		return nil, fmt.Errorf("failed to merge containers spec: %w", err)
	}

	for i := range cr.Spec.TopologySpreadConstraints {
		if cr.Spec.TopologySpreadConstraints[i].LabelSelector == nil {
			cr.Spec.TopologySpreadConstraints[i].LabelSelector = &metav1.LabelSelector{
				MatchLabels: cr.SelectorLabels(),
			}
		}
	}
	volumes = build.AddServiceAccountTokenVolume(volumes, &cr.Spec.CommonAppsParams)
	return &appsv1.StatefulSetSpec{
		ServiceName: cr.PrefixedName(),
		UpdateStrategy: appsv1.StatefulSetUpdateStrategy{
			Type: cr.Spec.RollingUpdateStrategy,
		},
		Selector: &metav1.LabelSelector{
			MatchLabels: cr.SelectorLabels(),
		},
		VolumeClaimTemplates: cr.Spec.ClaimTemplates,
		Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels:      cr.PodLabels(),
				Annotations: cr.PodAnnotations(),
			},
			Spec: corev1.PodSpec{
				InitContainers:     ic,
				Containers:         containers,
				Volumes:            volumes,
				ServiceAccountName: cr.GetServiceAccountName(),
			},
		},
	}, nil
}

func getAssetsCache(ctx context.Context, rclient client.Client, cr *vmv1beta1.VMAlertmanager) *build.AssetsCache {
	cfg := map[build.ResourceKind]*build.ResourceCfg{
		build.TLSAssetsResourceKind: {
			MountDir:   tlsAssetsDir,
			SecretName: build.ResourceName(build.TLSAssetsResourceKind, cr),
		},
	}
	return build.NewAssetsCache(ctx, rclient, cfg)
}

// CreateOrUpdateConfig - check if secret with config exist,
// if not create with predefined or user value.
func CreateOrUpdateConfig(ctx context.Context, rclient client.Client, cr *vmv1beta1.VMAlertmanager, childCR *vmv1beta1.VMAlertmanagerConfig) error {
	l := logger.WithContext(ctx)
	var prevCR *vmv1beta1.VMAlertmanager
	if cr.Status.LastAppliedSpec != nil {
		prevCR = cr.DeepCopy()
		prevCR.Spec = *cr.Status.LastAppliedSpec
	}

	ac := getAssetsCache(ctx, rclient, cr)
	var configSourceName string
	var alertmanagerConfig []byte
	switch {
	// fetch content from user defined secret
	case cr.Spec.ConfigSecret != "":
		if cr.Spec.ConfigSecret == cr.ConfigSecretName() {
			l.Info("ignoring content of ConfigSecret, "+
				"since it has the same name as secreted created by operator for config",
				"secretName", cr.Spec.ConfigSecret)
		} else {
			// retrieve content
			secretContent, err := getSecretContentForAlertmanager(ctx, rclient, cr.Spec.ConfigSecret, cr.Namespace)
			if err != nil {
				return fmt.Errorf("cannot fetch secret content for alertmanager config secret, err: %w", err)
			}
			alertmanagerConfig = secretContent
			configSourceName = "configSecret ref: " + cr.Spec.ConfigSecret
		}
		// use in-line config
	case cr.Spec.ConfigRawYaml != "":
		alertmanagerConfig = []byte(cr.Spec.ConfigRawYaml)
		configSourceName = "inline configuration at configRawYaml"
	}
	pos, data, err := buildAlertmanagerConfigWithCRDs(ctx, rclient, cr, alertmanagerConfig, ac)
	if err != nil {
		return fmt.Errorf("cannot build alertmanager config with configSelector, err: %w", err)
	}
	alertmanagerConfig = data
	// apply default config to be able just start alertmanager
	if len(alertmanagerConfig) == 0 {
		alertmanagerConfig = []byte(defaultAMConfig)
		configSourceName = "default config"
	}

	webCfg, err := buildWebServerConfigYAML(cr, ac)
	if err != nil {
		return fmt.Errorf("cannot build webserver config: %w", err)
	}

	gossipCfg, err := buildGossipConfigYAML(cr, ac)
	if err != nil {
		return fmt.Errorf("cannot build gossip config: %w", err)
	}

	validateConfig := vmv1beta1.ValidateAlertmanagerConfigSpec
	if !alertmanagerAtLeast(cr, eventRecorderOutputNameMinVersion) {
		validateConfig = vmv1beta1.ValidateAlertmanagerConfigSpecWithoutEventRecorderNames
	}
	if err := validateConfig(alertmanagerConfig); err != nil {
		return fmt.Errorf("incorrect result configuration, config source=%s: %w", configSourceName, err)
	}

	dataGz, err := build.GzipConfig(alertmanagerConfig)
	if err != nil {
		return fmt.Errorf("cannot gzip config for vmalertmanager: %w", err)
	}
	newAMSecretConfig := &corev1.Secret{
		ObjectMeta: *buildConfigSecretMeta(cr),
		Data: map[string][]byte{
			alertmanagerSecretConfigKeyGz: dataGz,
		},
	}
	creds := ac.GetOutput()
	if secret, ok := creds[build.TLSAssetsResourceKind]; ok {
		maps.Copy(newAMSecretConfig.Data, secret.Data)
	}
	if cr.Spec.WebConfig != nil {
		newAMSecretConfig.Data[webserverConfigKey] = webCfg
	}
	if cr.Spec.GossipConfig != nil {
		newAMSecretConfig.Data[gossipConfigKey] = gossipCfg
	}

	var prevSecretMeta *metav1.ObjectMeta
	if prevCR != nil {
		prevSecretMeta = buildConfigSecretMeta(prevCR)
	}

	owner := cr.AsOwner()
	if err := reconcile.Secret(ctx, rclient, newAMSecretConfig, prevSecretMeta, &owner); err != nil {
		return err
	}

	parent := fmt.Sprintf("%s.%s.vmalertmanager", cr.Name, cr.Namespace)

	if childCR != nil {
		// fast path update only single object
		if o := pos.configs.Get(childCR); o != nil {
			return reconcile.StatusForChildObject(ctx, rclient, parent, o)
		}
	}
	if err := reconcile.StatusForChildObjects(ctx, rclient, parent, pos.configs.All()); err != nil {
		return fmt.Errorf("failed to update vmalertmanagerConfigs statuses: %w", err)
	}
	return nil
}

// ReleaseAppliedConditions releases the Applied condition this VMAlertmanager wrote to the
// VMAlertmanagerConfigs it used to select. Call it when cr is being deleted: once it's gone,
// no further reconcile notices it dropped out of their selection, so the condition would
// otherwise be left stale forever.
func ReleaseAppliedConditions(ctx context.Context, rclient client.Client, cr *vmv1beta1.VMAlertmanager) error {
	if build.IsControllerDisabled("VMAlertmanagerConfig") {
		// VMAlertmanagerConfig controller is disabled (its CRD may not be installed): there
		// is nothing to list or release, same as buildAlertmanagerConfigWithCRDs skipping
		// selection above.
		return nil
	}
	parent := fmt.Sprintf("%s.%s.vmalertmanager", cr.Name, cr.Namespace)
	return reconcile.StatusForChildObjects(ctx, rclient, parent, []*vmv1beta1.VMAlertmanagerConfig{})
}

func buildConfigSecretMeta(cr *vmv1beta1.VMAlertmanager) *metav1.ObjectMeta {
	return &metav1.ObjectMeta{
		Name:            cr.ConfigSecretName(),
		Namespace:       cr.Namespace,
		Labels:          cr.FinalLabels(),
		Annotations:     cr.FinalAnnotations(),
		OwnerReferences: []metav1.OwnerReference{cr.AsOwner()},
	}

}

func getSecretContentForAlertmanager(ctx context.Context, rclient client.Client, secretName, ns string) ([]byte, error) {
	var s corev1.Secret
	if err := rclient.Get(ctx, types.NamespacedName{Namespace: ns, Name: secretName}, &s); err != nil {
		// return nil for backward compatibility
		if k8serrors.IsNotFound(err) {
			logger.WithContext(ctx).Error(err, fmt.Sprintf("alertmanager config secret=%q doesn't exist at namespace=%q, default config is used", secretName, ns))
			return nil, nil
		}
		return nil, fmt.Errorf("cannot get secret: %s at ns: %s, err: %w", secretName, ns, err)
	}
	if d, ok := s.Data[alertmanagerSecretConfigKey]; ok {
		return d, nil
	}
	return nil, fmt.Errorf("cannot find alertmanager config key: %q at secret: %q", alertmanagerSecretConfigKey, secretName)
}

func buildAlertmanagerConfigWithCRDs(ctx context.Context, rclient client.Client, cr *vmv1beta1.VMAlertmanager, originConfig []byte, ac *build.AssetsCache) (*parsedObjects, []byte, error) {
	var configs []*vmv1beta1.VMAlertmanagerConfig
	var nsn []string
	opts := &k8stools.SelectorOpts{
		SelectAll:         cr.Spec.SelectAllByDefault,
		ObjectSelector:    cr.Spec.ConfigSelector,
		NamespaceSelector: cr.Spec.ConfigNamespaceSelector,
		DefaultNamespace:  cr.Namespace,
	}
	if !build.IsControllerDisabled("VMAlertmanagerConfig") {
		if err := k8stools.VisitSelected(ctx, rclient, opts, func(ams *vmv1beta1.VMAlertmanagerConfigList) {
			for i := range ams.Items {
				item := &ams.Items[i]
				if !item.DeletionTimestamp.IsZero() {
					continue
				}
				nsn = append(nsn, fmt.Sprintf("%s/%s", item.Namespace, item.Name))
				configs = append(configs, item.DeepCopy())
			}
		}); err != nil {
			return nil, nil, fmt.Errorf("cannot select alertmanager configs: %w", err)
		}
	}
	pos := &parsedObjects{configs: build.NewChildObjects("vmalertmanagerconfig", configs, nsn)}
	data, err := pos.buildConfig(cr, originConfig, ac)
	if err != nil {
		return nil, nil, err
	}
	pos.configs.UpdateMetrics(ctx)
	return pos, data, nil
}

func subPathForStorage(s *vmv1beta1.StorageSpec) string {
	if s == nil {
		return ""
	}

	return "alertmanager-db"
}

var utf8MinVersion = semver.MustParse("v0.28.0")

// eventRecorderMinVersion is the first Alertmanager release containing the
// event-recorder feature, see https://github.com/prometheus/alertmanager/blob/main/CHANGELOG.md
var eventRecorderMinVersion = semver.MustParse("v0.33.0")

// stdoutOutputMinVersion is the first Alertmanager release supporting the
// event-recorder's stdout_outputs destination, added later than the base
// event-recorder feature, see https://github.com/prometheus/alertmanager/commit/85fc7ce83c12c5aa75d7fe5b77db48271dd17965
var stdoutOutputMinVersion = semver.MustParse("v0.34.0")

// batchWebhookMinVersion is the first Alertmanager release supporting the
// event-recorder's webhook batch settings, added later than the base
// event-recorder feature, see https://github.com/prometheus/alertmanager/blob/v0.34.0/eventrecorder/webhook.go
var batchWebhookMinVersion = semver.MustParse("v0.34.0")

// eventRecorderOutputNameMinVersion is the first Alertmanager release requiring a name
// for each event-recorder output, see https://github.com/prometheus/alertmanager/pull/5393
var eventRecorderOutputNameMinVersion = semver.MustParse("v0.35.0")

// alertmanagerAtLeast reports whether cr's image version is at least minVersion.
// Tags that cannot be parsed as a version, such as `latest`, are treated as newer than any release.
func alertmanagerAtLeast(cr *vmv1beta1.VMAlertmanager, minVersion *semver.Version) bool {
	tag, _, _ := strings.Cut(cr.Spec.Image.Tag, "@")
	v, err := semver.NewVersion(tag)
	if err != nil {
		return true
	}
	release := semver.New(v.Major(), v.Minor(), v.Patch(), "", "")
	return release.GreaterThanEqual(minVersion)
}

// clusterLabelMinVersion is the first Alertmanager release supporting the
// --cluster.label flag.
var clusterLabelMinVersion = semver.MustParse("v0.26.0")

// addClusterLabel sets --cluster.label to <namespace>/<name>, so gossip messages
// from other Alertmanager clusters are rejected.
// See https://github.com/VictoriaMetrics/operator/issues/2865
//
// The label is skipped for <2 replicas, since there are no peers to
// gossip with, for Alertmanager versions that don't support the flag, and when
// spec.additionalPeers is set, since those peers may run without a label and
// would stop gossiping with this cluster.
// spec.extraArgs can set or override it.
func addClusterLabel(args []string, cr *vmv1beta1.VMAlertmanager) []string {
	if ptr.Deref(cr.Spec.ReplicaCount, 0) <= 1 || len(cr.Spec.AdditionalPeers) > 0 || !alertmanagerAtLeast(cr, clusterLabelMinVersion) {
		return args
	}
	return append(args, fmt.Sprintf("--cluster.label=%s/%s", cr.Namespace, cr.Name))
}

// clusterPeerNameMinVersion is the first Alertmanager release supporting the
// --cluster.peer-name flag.
var clusterPeerNameMinVersion = semver.MustParse("v0.30.0")

// usesClusterPeerName reports whether --cluster.peer-name is set to the pod name.
//
// It's skipped for <2 replicas, since there are no peers to gossip with,
// when spec.additionalPeers is set, like --cluster.label,
// and for Alertmanager versions that don't support the flag. A bare digest
// such as `sha256:<hex>` carries no version, and an older Alertmanager fails
// to start with the flag, while without it a pod only gets a random peer name,
// so the flag is skipped for bare digests too.
func usesClusterPeerName(cr *vmv1beta1.VMAlertmanager) bool {
	return ptr.Deref(cr.Spec.ReplicaCount, 0) > 1 && len(cr.Spec.AdditionalPeers) == 0 && !isBareDigest(cr.Spec.Image.Tag) && alertmanagerAtLeast(cr, clusterPeerNameMinVersion)
}

// isBareDigest reports whether tag is an image digest without a version tag,
// such as `sha256:<hex>`. A version tag can't contain ":", while `v0.30.0@sha256:<hex>`
// keeps its version before the "@".
func isBareDigest(tag string) bool {
	return !strings.Contains(tag, "@") && strings.Contains(tag, ":")
}

// addClusterPeerName sets --cluster.peer-name to the pod name, so each pod
// keeps the same gossip peer name across restarts instead of a random one.
// See https://github.com/VictoriaMetrics/operator/issues/2881
//
// spec.extraArgs can override it.
func addClusterPeerName(args []string, cr *vmv1beta1.VMAlertmanager) []string {
	if !usesClusterPeerName(cr) {
		return args
	}
	return append(args, "--cluster.peer-name=$(POD_NAME)")
}

// addFeatureFlags adds features based on alertmanager version
//
// https://github.com/prometheus/alertmanager/blob/main/featurecontrol/featurecontrol.go#L23
func addFeatureFlags(args []string, cr *vmv1beta1.VMAlertmanager) []string {
	var features []string
	if amVersion, err := semver.NewVersion(cr.Spec.Image.Tag); err == nil && amVersion.GreaterThanEqual(utf8MinVersion) {
		features = append(features, "utf8-strict-mode")
	}
	if cr.Spec.EventRecorder != nil && alertmanagerAtLeast(cr, eventRecorderMinVersion) {
		features = append(features, "event-recorder")
	}
	if len(features) > 0 {
		args = append(args, fmt.Sprintf("--enable-feature=%s", strings.Join(features, ",")))
	}
	return args
}
