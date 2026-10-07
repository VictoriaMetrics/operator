package vmauth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"maps"
	"math/big"
	"net/url"
	"path"
	"strings"

	"github.com/Masterminds/semver/v3"
	"gopkg.in/yaml.v2"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1 "github.com/VictoriaMetrics/operator/api/operator/v1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/build"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/k8stools"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/logger"
)

// allows to skip users based on external conditions
// implementation should has as less implementation details of vmusers as possible
// potentially it could be reused later for scrape objects/vmalert rules.
type parsedObjects struct {
	users *build.ChildObjects[*vmv1beta1.VMUser]
}

func updateCRDObjURLs(ctx context.Context, rclient client.Client, crd *vmv1beta1.CRDRef, objURLs map[string]string) error {
	if crd == nil {
		return nil
	}
	var nsns []vmv1beta1.NamespacedName
	if len(crd.Name) > 0 && len(crd.Namespace) > 0 {
		nsns = append(nsns, crd.NamespacedName)
	}
	nsns = append(nsns, crd.Objects...)
	for _, nsn := range nsns {
		key := crd.AsKey(nsn)
		if _, ok := objURLs[key]; ok {
			continue
		}
		crdObj, err := newTargetObject(crd.Kind)
		if err != nil {
			return fmt.Errorf("cannot resolve targetRef namespace=%q,name=%q: %w", nsn.Namespace, nsn.Name, err)
		}
		crdObj.SetName(nsn.Name)
		crdObj.SetNamespace(nsn.Namespace)
		url, err := getAsURLObject(ctx, rclient, crdObj, nsn.UseExtraService)
		if err != nil {
			if !build.IsNotFound(err) {
				return fmt.Errorf("cannot get object as url: %w", err)
			}
			return fmt.Errorf("cannot find CRD link for kind=%q: %w", crd.Kind, err)
		}
		objURLs[key] = url
	}
	return nil
}

// builds vmauth config.
func (pos *parsedObjects) buildConfig(ctx context.Context, rclient client.Client, cr *vmv1beta1.VMAuth, ac *build.AssetsCache) ([]byte, error) {
	// loads info about exist operator object kind for crdRef.
	objURLs := make(map[string]string)
	backends := make(map[string]*vmv1beta1.TargetRef)
	updateObjURLs := func(ref *vmv1beta1.TargetRef, isDefault bool) error {
		if ref == nil {
			return nil
		}
		if len(ref.Name) > 0 {
			if isDefault {
				backends[ref.Name] = ref
			} else {
				if r, ok := backends[ref.Name]; ok {
					if err := build.MergeDeep(ref, r, true); err != nil {
						return fmt.Errorf("failed to merge target refs: %w", err)
					}
				} else {
					return fmt.Errorf("failed to find defaultTargetRef=%s", ref.Name)
				}
			}
		}
		return updateCRDObjURLs(ctx, rclient, ref.CRD, objURLs)
	}
	if len(cr.Spec.DefaultTargetRefs) > 0 {
		for i := range cr.Spec.DefaultTargetRefs {
			ref := &cr.Spec.DefaultTargetRefs[i]
			if err := updateObjURLs(ref, true); err != nil {
				return nil, fmt.Errorf("failed to fetch spec.defaultTargetRefs[%d]: %w", i, err)
			}
		}
	}
	if cr.Spec.UnauthorizedUserAccessSpec != nil {
		isRetryCodesSet := len(cr.Spec.UnauthorizedUserAccessSpec.RetryStatusCodes) > 0
		for i := range cr.Spec.UnauthorizedUserAccessSpec.TargetRefs {
			ref := &cr.Spec.UnauthorizedUserAccessSpec.TargetRefs[i]
			if err := updateObjURLs(ref, false); err != nil {
				return nil, fmt.Errorf("failed to fetch spec.unauthorizedUserAccessSpec.targetRefs[%d]: %w", i, err)
			}
			if len(ref.Name) > 0 {
				if err := ref.Validate(false, isRetryCodesSet); err != nil {
					return nil, fmt.Errorf("failed to validate target ref: %w", err)
				}
			}
		}
	}
	pos.users.ForEachCollectSkipInvalid(func(user *vmv1beta1.VMUser) error {
		for i := range user.Spec.TargetRefs {
			ref := &user.Spec.TargetRefs[i]
			if err := updateObjURLs(ref, false); err != nil {
				return fmt.Errorf("failed to fetch VMUser=%s/%s spec.targetRefs[%d]: %w", user.Namespace, user.Name, i, err)
			}
			// check even with webhook, it skips unmerged named refs
			if err := ref.ValidateMatchAll(); err != nil {
				return fmt.Errorf("incorrect VMUser=%s/%s spec.targetRefs[%d]: %w", user.Namespace, user.Name, i, err)
			}
		}
		if !build.MustSkipRuntimeValidation() {
			if err := user.Validate(); err != nil {
				return err
			}
		}
		if cr.Spec.ArbitraryFSAccessThroughSMs.Deny {
			if err := user.ValidateArbitraryFSAccess(); err != nil {
				return err
			}
		}
		return nil
	})
	toCreateSecrets, toUpdate, err := pos.addAuthCredentialsBuildSecrets(ac)
	if err != nil {
		return nil, err
	}

	// generate yaml config for vmauth.
	cfg, err := pos.generateConfig(cr, objURLs, ac)
	if err != nil {
		return nil, err
	}

	// inject generated password into secrets, that we want to create.
	if err := createVMUserSecrets(ctx, rclient, toCreateSecrets); err != nil {
		return nil, err
	}
	// update secrets.
	for i := range toUpdate {
		secret := toUpdate[i]
		logger.WithContext(ctx).Info(fmt.Sprintf("updating vmuser secret %s configuration", secret.Name))

		if err := rclient.Update(ctx, secret); err != nil {
			return nil, err
		}
	}

	return cfg, nil
}

func createVMUserSecrets(ctx context.Context, rclient client.Client, secrets []*corev1.Secret) error {
	for i := range secrets {
		secret := secrets[i]
		if err := rclient.Create(ctx, secret); err != nil {
			if k8serrors.IsAlreadyExists(err) {
				continue
			}
			return err
		}
	}
	return nil
}

type objectWithURL interface {
	client.Object
	AsURL(isExtra bool) string
}

func getAsURLObject(ctx context.Context, rclient client.Client, objT objectWithURL, isExtra bool) (string, error) {
	obj := objT.(client.Object)
	// dirty hack to restore original type of vmcluster or vlcluster
	// since cluster type erased by wrapping it into clusterWithURL
	// we must restore it original type by unwrapping type
	uw, ok := objT.(unwrapObject)
	if ok {
		obj = uw.origin()
	}
	if err := rclient.Get(ctx, types.NamespacedName{Name: obj.GetName(), Namespace: obj.GetNamespace()}, obj); err != nil {
		if build.IsNotFound(err) {
			return "", fmt.Errorf("cannot find object by the given ref,namespace=%q,name=%q: %w", obj.GetNamespace(), obj.GetName(), err)
		}
		return "", fmt.Errorf("cannot get object by given ref namespace=%q,name=%q: %w", obj.GetNamespace(), obj.GetName(), err)
	}
	return objT.AsURL(isExtra), nil
}

func (pos *parsedObjects) addAuthCredentialsBuildSecrets(ac *build.AssetsCache) (needToCreateSecrets []*corev1.Secret, needToUpdateSecrets []*corev1.Secret, resultErr error) {
	resultErr = pos.users.ForEachCollectSkipNotFound(func(user *vmv1beta1.VMUser) error {
		switch {
		case user.Spec.JWT != nil:
			for _, ref := range user.Spec.JWT.PublicKeyRefs {
				if secret, err := ac.LoadKeyFromSecret(user.Namespace, &ref); err != nil {
					return fmt.Errorf("cannot get jwt public key from secret: %w", err)
				} else {
					user.Spec.JWT.PublicKeys = append(user.Spec.JWT.PublicKeys, secret)
				}
			}
		case user.Spec.PasswordRef != nil:
			if secret, err := ac.LoadKeyFromSecret(user.Namespace, user.Spec.PasswordRef); err != nil {
				return fmt.Errorf("cannot get password from secret: %w", err)
			} else {
				user.Spec.Password = ptr.To(secret)
			}
		case user.Spec.TokenRef != nil:
			if secret, err := ac.LoadKeyFromSecret(user.Namespace, user.Spec.TokenRef); err != nil {
				return fmt.Errorf("cannot get token from secret: %w", err)
			} else {
				user.Spec.BearerToken = ptr.To(secret)
			}
		}

		if !user.Spec.DisableSecretCreation {
			if secret, err := ac.LoadSecret(user.Namespace, user.PrefixedName()); err != nil {
				if !build.IsNotFound(err) {
					return fmt.Errorf("cannot get user secret: %w", err)
				}
				userSecret, err := buildUserSecret(user)
				if err != nil {
					return fmt.Errorf("cannot build user secret with password: %w", err)
				}
				needToCreateSecrets = append(needToCreateSecrets, userSecret)

			} else if injectAuthSettings(secret, user) {
				// secret exists, check it's state
				needToUpdateSecrets = append(needToUpdateSecrets, secret)
			}
		}
		if err := injectBackendAuthHeader(user, ac); err != nil {
			return fmt.Errorf("cannot inject backend auth header: %w", err)
		}
		return nil
	})
	return
}

func injectBackendAuthHeader(user *vmv1beta1.VMUser, ac *build.AssetsCache) error {
	for j := range user.Spec.TargetRefs {
		ref := &user.Spec.TargetRefs[j]
		if ref.TargetRefBasicAuth != nil {
			creds, err := ac.BuildBasicAuthCreds(user.Namespace, &vmv1beta1.BasicAuth{
				Username: ref.TargetRefBasicAuth.Username,
				Password: ref.TargetRefBasicAuth.Password,
			})
			if err != nil {
				return fmt.Errorf("could not load basicAuth config: %w", err)
			}
			token := creds.Username + ":" + creds.Password
			token64 := base64.StdEncoding.EncodeToString([]byte(token))
			Header := "Authorization: Basic " + token64
			ref.RequestHeaders = append(ref.RequestHeaders, Header)
		}
	}
	return nil
}

func injectAuthSettings(secret *corev1.Secret, vmuser *vmv1beta1.VMUser) bool {
	if secret.Data == nil {
		secret.Data = make(map[string][]byte)
	}
	// check if secretUpdate needed.
	var needUpdate bool
	if vmuser.Spec.Name != nil {
		if string(secret.Data["name"]) != *vmuser.Spec.Name {
			needUpdate = true
			secret.Data["name"] = []byte(*vmuser.Spec.Name)
		}
	}
	if vmuser.Spec.BearerToken != nil {
		if len(secret.Data["username"]) > 0 || len(secret.Data["password"]) > 0 {
			needUpdate = true
			delete(secret.Data, "username")
			delete(secret.Data, "password")
		}
		if string(secret.Data["bearerToken"]) != *vmuser.Spec.BearerToken {
			needUpdate = true
			secret.Data["bearerToken"] = []byte(*vmuser.Spec.BearerToken)
		}
		return needUpdate
	}
	existUser := secret.Data["username"]

	if vmuser.Spec.Username == nil {
		vmuser.Spec.Username = ptr.To(string(existUser))
	} else if string(existUser) != *vmuser.Spec.Username {
		secret.Data["username"] = []byte(*vmuser.Spec.Username)
		needUpdate = true
	}

	existPassword := secret.Data["password"]
	// add previously generated password.
	if vmuser.Spec.GeneratePassword && vmuser.Spec.Password == nil {
		vmuser.Spec.Password = ptr.To(string(existPassword))
	} else if vmuser.Spec.Password != nil && string(existPassword) != *vmuser.Spec.Password {
		needUpdate = true
		secret.Data["password"] = []byte(*vmuser.Spec.Password)
	}
	return needUpdate
}

// newTargetObject returns a new object for the given targetRef kind.
// Config builds for different VMAuths run concurrently and resolving a ref mutates the object it is given, so each call needs its own.
func newTargetObject(kind string) (objectWithURL, error) {
	switch kind {
	case "VMAgent":
		return &vmv1beta1.VMAgent{}, nil
	case "VMAlert":
		return &vmv1beta1.VMAlert{}, nil
	case "VMSingle":
		return &vmv1beta1.VMSingle{}, nil
	case "VLogs":
		return &vmv1beta1.VLogs{}, nil
	// keep both variants for backward-compatibility
	case "VMAlertmanager", "VMAlertManager":
		return &vmv1beta1.VMAlertmanager{}, nil
	case "VMAnomaly":
		return &vmv1.VMAnomaly{}, nil
	case "VLSingle":
		return &vmv1.VLSingle{}, nil
	case "VLAgent":
		return &vmv1.VLAgent{}, nil
	case "VTSingle":
		return &vmv1.VTSingle{}, nil
	case "VTAgent":
		return &vmv1.VTAgent{}, nil
	case "VMCluster/vmselect", "VMCluster/vminsert", "VMCluster/vmstorage",
		"VLCluster/vlselect", "VLCluster/vlinsert", "VLCluster/vlstorage",
		"VTCluster/vtselect", "VTCluster/vtinsert", "VTCluster/vtstorage":
		// Cluster kinds name their component after the slash.
		_, component, _ := strings.Cut(kind, "/")
		return newClusterWithURL(component), nil
	}
	return nil, fmt.Errorf("unsupported kind=%q", kind)
}

// helper interface to restore VMCluster type
type unwrapObject interface {
	origin() client.Object
}

var clusterComponentToURL = map[string]func(obj client.Object, isExtra bool) string{
	"vminsert": func(obj client.Object, isExtra bool) string {
		return obj.(*vmv1beta1.VMCluster).AsURL(vmv1beta1.ClusterComponentInsert, isExtra)
	},
	"vmselect": func(obj client.Object, isExtra bool) string {
		return obj.(*vmv1beta1.VMCluster).AsURL(vmv1beta1.ClusterComponentSelect, isExtra)
	},
	"vmstorage": func(obj client.Object, isExtra bool) string {
		return obj.(*vmv1beta1.VMCluster).AsURL(vmv1beta1.ClusterComponentStorage, isExtra)
	},
	"vlinsert": func(obj client.Object, isExtra bool) string {
		return obj.(*vmv1.VLCluster).AsURL(vmv1beta1.ClusterComponentInsert, isExtra)
	},
	"vlselect": func(obj client.Object, isExtra bool) string {
		return obj.(*vmv1.VLCluster).AsURL(vmv1beta1.ClusterComponentSelect, isExtra)
	},
	"vlstorage": func(obj client.Object, isExtra bool) string {
		return obj.(*vmv1.VLCluster).AsURL(vmv1beta1.ClusterComponentStorage, isExtra)
	},
	"vtinsert": func(obj client.Object, isExtra bool) string {
		return obj.(*vmv1.VTCluster).AsURL(vmv1beta1.ClusterComponentInsert, isExtra)
	},
	"vtselect": func(obj client.Object, isExtra bool) string {
		return obj.(*vmv1.VTCluster).AsURL(vmv1beta1.ClusterComponentSelect, isExtra)
	},
	"vtstorage": func(obj client.Object, isExtra bool) string {
		return obj.(*vmv1.VTCluster).AsURL(vmv1beta1.ClusterComponentStorage, isExtra)
	},
}

type clusterWithURL struct {
	client.Object
	originObj client.Object
	component string
}

func newClusterWithURL(component string) *clusterWithURL {
	var clusterObj client.Object
	switch {
	case strings.HasPrefix(component, "vm"):
		clusterObj = &vmv1beta1.VMCluster{}
	case strings.HasPrefix(component, "vl"):
		clusterObj = &vmv1.VLCluster{}
	case strings.HasPrefix(component, "vt"):
		clusterObj = &vmv1.VTCluster{}
	default:
		panic(fmt.Sprintf("BUG: unexpected component name: %q", component))
	}
	return &clusterWithURL{clusterObj, clusterObj, component}
}

func (c *clusterWithURL) origin() client.Object {
	return c.originObj
}

// AsURL implements AsURL interface
func (c *clusterWithURL) AsURL(isExtra bool) string {
	builder, ok := clusterComponentToURL[c.component]
	if !ok {
		panic(fmt.Sprintf("BUG: not expected component=%q for clusterWithURL object", c.component))
	}
	return builder(c.Object, isExtra)
}

// generateVMAuthConfig create VMAuth cfg for given Users.
func (pos *parsedObjects) generateConfig(cr *vmv1beta1.VMAuth, objURLs map[string]string, ac *build.AssetsCache) ([]byte, error) {
	var cfg yaml.MapSlice

	var cfgUsers []yaml.MapSlice

	pos.users.ForEachCollectSkipInvalid(func(user *vmv1beta1.VMUser) error {
		userCfg, err := genUserCfg(user, objURLs, cr, ac)
		if err != nil {
			return err
		}
		cfgUsers = append(cfgUsers, userCfg)
		return nil
	})

	if len(cfgUsers) > 0 {
		cfg = yaml.MapSlice{
			{
				Key:   "users",
				Value: cfgUsers,
			},
		}
	}

	unAuthorizedAccessValue, err := buildUnauthorizedConfig(cr, objURLs, ac)
	if err != nil {
		return nil, fmt.Errorf("cannot build unauthorized_user config section: %w", err)
	}

	if len(unAuthorizedAccessValue) > 0 {
		cfg = append(cfg, yaml.MapItem{Key: "unauthorized_user", Value: unAuthorizedAccessValue})
	}

	ssoValue, err := buildSSOConfig(cr, ac)
	if err != nil {
		return nil, fmt.Errorf("cannot build sso config section: %w", err)
	}
	if len(ssoValue) > 0 {
		cfg = append(cfg, yaml.MapItem{Key: "sso", Value: ssoValue})
	}

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to serialize configuration to yaml: %w", err)
	}
	return data, nil
}

func appendIfNotEmpty(src []string, key string, origin yaml.MapSlice) yaml.MapSlice {
	if len(src) > 0 {
		return append(origin, yaml.MapItem{
			Key:   key,
			Value: src,
		})
	}
	return origin
}

func appendMatchAll(opt vmv1beta1.URLMapCommon, dst yaml.MapSlice) yaml.MapSlice {
	if ptr.Deref(opt.SrcQueryArgsMatchAll, false) {
		dst = append(dst, yaml.MapItem{Key: "src_query_args_match_all", Value: true})
	}
	if ptr.Deref(opt.SrcHeadersMatchAll, false) {
		dst = append(dst, yaml.MapItem{Key: "src_headers_match_all", Value: true})
	}
	return dst
}

func buildUnauthorizedConfig(cr *vmv1beta1.VMAuth, objURLs map[string]string, ac *build.AssetsCache) ([]yaml.MapItem, error) {
	var result []yaml.MapItem

	switch {
	case cr.Spec.UnauthorizedUserAccessSpec != nil:
		uua := cr.Spec.UnauthorizedUserAccessSpec
		if err := uua.Validate(); err != nil {
			return nil, fmt.Errorf("incorrect spec.UnauthorizedUserAccess syntax: %w", err)
		}
		var urlMapYAML []yaml.MapSlice
		for _, uc := range uua.URLMap { //nolint:staticcheck
			urlMap := appendIfNotEmpty(uc.SrcPaths, "src_paths", yaml.MapSlice{})
			urlMap = appendIfNotEmpty(uc.SrcHosts, "src_hosts", urlMap)
			urlMap = appendIfNotEmpty(uc.URLPrefix, "url_prefix", urlMap)
			urlMap = addURLMapCommonToYaml(urlMap, uc.URLMapCommon, false)
			urlMapYAML = append(urlMapYAML, urlMap)
		}
		resultLen := len(result)
		if len(urlMapYAML) > 0 {
			result = append(result, yaml.MapItem{Key: "url_map", Value: urlMapYAML})
		}
		if len(uua.URLPrefix) > 0 {
			result = append(result, yaml.MapItem{Key: "url_prefix", Value: uua.URLPrefix})
		}
		if len(uua.MetricLabels) > 0 {
			result = append(result, yaml.MapItem{
				Key:   "metric_labels",
				Value: uua.MetricLabels,
			})
		}
		var err error
		if resultLen == len(result) && len(uua.TargetRefs) > 0 {
			result, err = genURLMaps("unauthorized_user", uua.TargetRefs, result, objURLs)
			if err != nil {
				return nil, fmt.Errorf("cannot generate urlMaps for user: %w", err)
			}
		}
		result, err = addUserConfigOptionToYaml(result, uua.VMUserConfigOptions, cr, ac)
		if err != nil {
			return nil, err
		}

	case len(cr.Spec.UnauthorizedAccessConfig) > 0: //nolint:staticcheck
		// Deprecated and will be removed at v1.0
		var urlMapYAML []yaml.MapSlice
		for _, uc := range cr.Spec.UnauthorizedAccessConfig { //nolint:staticcheck
			urlMap := appendIfNotEmpty(uc.SrcPaths, "src_paths", yaml.MapSlice{})
			urlMap = appendIfNotEmpty(uc.SrcHosts, "src_hosts", urlMap)
			urlMap = appendIfNotEmpty(uc.URLPrefix, "url_prefix", urlMap)

			urlMap = addURLMapCommonToYaml(urlMap, uc.URLMapCommon, false)
			urlMapYAML = append(urlMapYAML, urlMap)
		}
		result = append(result, yaml.MapItem{Key: "url_map", Value: urlMapYAML})

		var err error
		result, err = addUserConfigOptionToYaml(result, cr.Spec.VMUserConfigOptions, cr, ac)
		if err != nil {
			return nil, err
		}

	default:
		return nil, nil
	}
	return result, nil
}

// buildSSOConfig renders cr.Spec.SSO into the sso config section of vmauth config,
// resolving the client and cookie secrets referenced by each entry.
func buildSSOConfig(cr *vmv1beta1.VMAuth, ac *build.AssetsCache) ([]yaml.MapSlice, error) {
	var result []yaml.MapSlice
	for i := range cr.Spec.SSO {
		sso := &cr.Spec.SSO[i]
		if err := sso.Validate(); err != nil {
			return nil, fmt.Errorf("incorrect spec.sso[%d]: %w", i, err)
		}
		clientSecret, err := ac.LoadKeyFromSecret(cr.Namespace, sso.OIDC.ClientSecretRef)
		if err != nil {
			return nil, fmt.Errorf("cannot load sso[%d].oidc.client_secret_ref: %w", i, err)
		}
		if len(clientSecret) == 0 {
			return nil, fmt.Errorf("sso[%d].oidc.client_secret_ref value cannot be empty", i)
		}
		cookieSecret, err := ac.LoadKeyFromSecret(cr.Namespace, sso.OIDC.CookieSecretRef)
		if err != nil {
			return nil, fmt.Errorf("cannot load sso[%d].oidc.cookie_secret_ref: %w", i, err)
		}
		if len(cookieSecret) < 16 {
			return nil, fmt.Errorf("sso[%d].oidc.cookie_secret_ref value must be at least 16 characters long", i)
		}
		oidc := yaml.MapSlice{
			{Key: "issuer", Value: sso.OIDC.Issuer},
			{Key: "client_id", Value: sso.OIDC.ClientID},
			{Key: "client_secret", Value: clientSecret},
			{Key: "cookie_secret", Value: cookieSecret},
		}
		if sso.OIDC.Insecure {
			oidc = append(oidc, yaml.MapItem{Key: "insecure", Value: sso.OIDC.Insecure})
		}
		oidc = appendIfNotEmpty(sso.OIDC.Scopes, "scopes", oidc)
		if sso.OIDC.SessionDuration != "" {
			oidc = append(oidc, yaml.MapItem{Key: "session_duration", Value: sso.OIDC.SessionDuration})
		}
		if sso.OIDC.DefaultRedirectURL != "" {
			oidc = append(oidc, yaml.MapItem{Key: "default_redirect_url", Value: sso.OIDC.DefaultRedirectURL})
		}
		if len(sso.OIDC.AuthParams) > 0 {
			oidc = append(oidc, yaml.MapItem{Key: "auth_params", Value: sso.OIDC.AuthParams})
		}
		result = append(result, yaml.MapSlice{
			{Key: "src_host", Value: sso.SrcHost},
			{Key: "oidc", Value: oidc},
		})
	}
	return result, nil
}

func addURLMapCommonToYaml(dst yaml.MapSlice, opt vmv1beta1.URLMapCommon, isDefaultRoute bool) yaml.MapSlice {
	if !isDefaultRoute {
		dst = appendIfNotEmpty(opt.SrcQueryArgs, "src_query_args", dst)
		dst = appendIfNotEmpty(opt.SrcHeaders, "src_headers", dst)
		dst = appendMatchAll(opt, dst)
	}
	dst = appendIfNotEmpty(opt.RequestHeaders, "headers", dst)
	dst = appendIfNotEmpty(opt.ResponseHeaders, "response_headers", dst)
	if opt.DiscoverBackendIPs != nil {
		dst = append(dst, yaml.MapItem{
			Key:   "discover_backend_ips",
			Value: *opt.DiscoverBackendIPs,
		},
		)
	}
	if len(opt.RetryStatusCodes) > 0 {
		dst = append(dst, yaml.MapItem{
			Key:   "retry_status_codes",
			Value: opt.RetryStatusCodes,
		},
		)
	}
	if opt.LoadBalancingPolicy != nil {
		dst = append(dst, yaml.MapItem{
			Key:   "load_balancing_policy",
			Value: *opt.LoadBalancingPolicy,
		},
		)
	}
	if opt.DropSrcPathPrefixParts != nil {
		dst = append(dst, yaml.MapItem{
			Key:   "drop_src_path_prefix_parts",
			Value: *opt.DropSrcPathPrefixParts,
		},
		)
	}
	return dst
}

func addUserConfigOptionToYaml(dst yaml.MapSlice, opt vmv1beta1.VMUserConfigOptions, cr *vmv1beta1.VMAuth, ac *build.AssetsCache) (yaml.MapSlice, error) {
	if len(opt.DefaultURLs) > 0 {
		dst = append(dst, yaml.MapItem{Key: "default_url", Value: opt.DefaultURLs})
	}
	cfg, err := ac.TLSToYAML(cr.Namespace, "tls_", opt.TLSConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to build tls config for vmauth %s under %s: %w", cr.Name, cr.Namespace, err)
	}
	if len(cfg) > 0 {
		dst = append(dst, cfg...)
	}
	dst = addIPFiltersToYaml(dst, opt.IPFilters)
	dst = appendIfNotEmpty(opt.Headers, "headers", dst)
	dst = appendIfNotEmpty(opt.ResponseHeaders, "response_headers", dst)
	if opt.DiscoverBackendIPs != nil {
		dst = append(dst, yaml.MapItem{
			Key:   "discover_backend_ips",
			Value: *opt.DiscoverBackendIPs,
		},
		)
	}
	if len(opt.RetryStatusCodes) > 0 {
		dst = append(dst, yaml.MapItem{
			Key:   "retry_status_codes",
			Value: opt.RetryStatusCodes,
		},
		)
	}
	if opt.MaxConcurrentRequests != nil {
		dst = append(dst, yaml.MapItem{
			Key:   "max_concurrent_requests",
			Value: *opt.MaxConcurrentRequests,
		},
		)
	}
	if opt.LoadBalancingPolicy != nil {
		dst = append(dst, yaml.MapItem{
			Key:   "load_balancing_policy",
			Value: *opt.LoadBalancingPolicy,
		},
		)
	}
	if opt.DropSrcPathPrefixParts != nil {
		dst = append(dst, yaml.MapItem{
			Key:   "drop_src_path_prefix_parts",
			Value: *opt.DropSrcPathPrefixParts,
		},
		)
	}
	if opt.DumpRequestOnErrors != nil {
		dst = append(dst, yaml.MapItem{
			Key:   "dump_request_on_errors",
			Value: *opt.DumpRequestOnErrors,
		})
	}
	if opt.AccessLog != nil {
		var accessLog yaml.MapSlice
		if opt.AccessLog.Filters != nil && len(opt.AccessLog.Filters.SkipStatusCodes) > 0 {
			accessLog = append(accessLog, yaml.MapItem{
				Key:   "filters",
				Value: yaml.MapSlice{{Key: "skip_status_codes", Value: opt.AccessLog.Filters.SkipStatusCodes}},
			})
		}
		if len(opt.AccessLog.Headers) > 0 && accessLogHeadersSupported(cr) {
			accessLog = append(accessLog, yaml.MapItem{Key: "headers", Value: opt.AccessLog.Headers})
		}
		dst = append(dst, yaml.MapItem{Key: "access_log", Value: accessLog})
	}
	return dst, nil
}

var accessLogHeadersMinVersion = semver.MustParse("v1.153.0")

// accessLogHeadersSupported reports whether vmauth at cr.Spec.Image.Tag accepts access_log.headers.
// Tags that cannot be parsed as a version, such as `latest`, are treated as newer than any release.
func accessLogHeadersSupported(cr *vmv1beta1.VMAuth) bool {
	tag, _, _ := strings.Cut(cr.Spec.Image.Tag, "@")
	v, err := semver.NewVersion(tag)
	if err != nil {
		return true
	}
	release := semver.New(v.Major(), v.Minor(), v.Patch(), "", "")
	return release.GreaterThanEqual(accessLogHeadersMinVersion)
}

// AddToYaml conditionally adds ip filters to dst yaml
func addIPFiltersToYaml(dst yaml.MapSlice, ipf vmv1beta1.VMUserIPFilters) yaml.MapSlice {
	ipFilters := yaml.MapSlice{}
	if len(ipf.AllowList) > 0 {
		ipFilters = append(ipFilters, yaml.MapItem{
			Key:   "allow_list",
			Value: ipf.AllowList,
		})
	}
	if len(ipf.DenyList) > 0 {
		ipFilters = append(ipFilters, yaml.MapItem{
			Key:   "deny_list",
			Value: ipf.DenyList,
		})
	}
	if len(ipFilters) > 0 {
		dst = append(dst, yaml.MapItem{Key: "ip_filters", Value: ipFilters})
	}
	return dst
}

// generates routing config for given target refs
func genURLMaps(userName string, refs []vmv1beta1.TargetRef, result yaml.MapSlice, objURLs map[string]string) (yaml.MapSlice, error) {
	var urlMaps []yaml.MapSlice
	handleRef := func(ref vmv1beta1.TargetRef) ([]string, error) {
		var urlPrefixes []string
		switch {
		case ref.CRD != nil:
			var nsns []vmv1beta1.NamespacedName
			if len(ref.CRD.Name) > 0 && len(ref.CRD.Namespace) > 0 {
				nsns = append(nsns, ref.CRD.NamespacedName)
			}
			nsns = append(nsns, ref.CRD.Objects...)
			for _, nsn := range nsns {
				key := ref.CRD.AsKey(nsn)
				urlPrefix := objURLs[key]
				if urlPrefix == "" {
					return nil, fmt.Errorf("cannot find crdRef target: %q, for user: %s", key, userName)
				}
				urlPrefixes = append(urlPrefixes, urlPrefix)
			}
		case len(ref.Static.URL) > 0:
			urlPrefixes = append(urlPrefixes, ref.Static.URL)
		case len(ref.Static.URLs) > 0:
			urlPrefixes = append(urlPrefixes, ref.Static.URLs...)
		default:
			return nil, fmt.Errorf("static.url, static.urls and ref.crd cannot be empty for user: %s", userName)
		}

		if ref.TargetPathSuffix != "" || len(ref.QueryArgs) > 0 {
			urlParsed := &url.URL{}
			if ref.TargetPathSuffix != "" {
				var err error
				urlParsed, err = url.Parse(ref.TargetPathSuffix)
				if err != nil {
					return nil, fmt.Errorf("cannot parse targetPath=%q: %w", ref.TargetPathSuffix, err)
				}
			}
			if len(ref.QueryArgs) > 0 {
				qs := urlParsed.Query()
				for _, q := range ref.QueryArgs {
					qs[q.Name] = q.Values
				}
				urlParsed.RawQuery = qs.Encode()
			}
			for idx, urlPrefix := range urlPrefixes {
				parsedURLPrefix, err := url.Parse(urlPrefix)
				if err != nil {
					return nil, fmt.Errorf("cannot parse urlPrefix=%q: %w", urlPrefix, err)
				}
				parsedURLPrefix.Path = path.Join(parsedURLPrefix.Path, urlParsed.Path)
				qs := urlParsed.Query()
				// update query params if needed.
				if len(qs) > 0 {
					urlQ := parsedURLPrefix.Query()
					maps.Copy(urlQ, qs)
					parsedURLPrefix.RawQuery = urlQ.Encode()
				}
				urlPrefixes[idx] = parsedURLPrefix.String()
			}
		}
		return urlPrefixes, nil
	}
	// fast path for single or empty route
	if len(refs) == 1 && len(refs[0].Paths) < 2 {
		srcPaths := refs[0].Paths
		var isDefaultRoute bool
		switch len(srcPaths) {
		case 0:
			// default route to everything
			isDefaultRoute = true
		case 1:
			// probably default route
			switch srcPaths[0] {
			case "/", "/*", "/.*":
				isDefaultRoute = true
			}
		}
		// special case, use different config syntax.
		if isDefaultRoute {
			ref := refs[0]
			urlPrefix, err := handleRef(ref)
			if err != nil {
				return result, fmt.Errorf("cannot build urlPrefix for one ref: %w", err)
			}
			result = append(result, yaml.MapItem{Key: "url_prefix", Value: urlPrefix})
			result = addURLMapCommonToYaml(result, ref.URLMapCommon, isDefaultRoute)
			return result, nil
		}

	}

	appendPaths := func(paths []string, tr *vmv1beta1.TargetRef) []string {
		if tr.CRD != nil {
			switch tr.CRD.Kind {
			case "VMCluster/vminsert":
				if len(tr.TargetPathSuffix) == 0 {
					return append(paths, "/insert/.*")
				}
				return addVMInsertPaths(paths)
			case "VMCluster/vmselect":
				if len(tr.TargetPathSuffix) == 0 {
					return append(paths, "/select/.*", "/admin/.*")
				}
				return addVMSelectPaths(paths)
			case "VLCluster/vlinsert", "VTCluster/vtinsert":
				return append(paths, "/insert/.*")
			case "VLCluster/vlselect", "VTCluster/vtselect":
				return append(paths, "/select/.*")
			}
		}
		return append(paths, "/.*")

	}

	for i := range refs {
		var urlMap yaml.MapSlice
		ref := refs[i]
		if ref.Static == nil && ref.CRD == nil {
			continue
		}
		urlPrefix, err := handleRef(ref)
		if err != nil {
			return result, err
		}

		paths := ref.Paths
		switch len(paths) {
		case 0:
			// special case for
			// https://github.com/VictoriaMetrics/operator/issues/379
			paths = appendPaths(paths, &ref)

		case 1:
			switch paths[0] {
			case "/", "/*":
				paths = []string{"/.*"}
			}
		default:
		}

		urlMap = append(urlMap, yaml.MapItem{
			Key:   "url_prefix",
			Value: urlPrefix,
		})
		urlMap = append(urlMap, yaml.MapItem{
			Key:   "src_paths",
			Value: paths,
		})
		if len(ref.Hosts) > 0 {
			urlMap = append(urlMap, yaml.MapItem{
				Key:   "src_hosts",
				Value: ref.Hosts,
			})
		}
		if ref.DiscoverBackendIPs != nil {
			urlMap = append(urlMap, yaml.MapItem{
				Key:   "discover_backend_ips",
				Value: *ref.DiscoverBackendIPs,
			},
			)
		}
		urlMap = appendIfNotEmpty(ref.SrcHeaders, "src_headers", urlMap)
		urlMap = appendIfNotEmpty(ref.SrcQueryArgs, "src_query_args", urlMap)
		urlMap = appendMatchAll(ref.URLMapCommon, urlMap)
		if len(ref.RequestHeaders) > 0 {
			urlMap = append(urlMap, yaml.MapItem{
				Key:   "headers",
				Value: ref.RequestHeaders,
			})
		}
		if len(ref.ResponseHeaders) > 0 {
			urlMap = append(urlMap, yaml.MapItem{Key: "response_headers", Value: ref.ResponseHeaders})
		}
		if len(ref.RetryStatusCodes) > 0 {
			urlMap = append(urlMap, yaml.MapItem{Key: "retry_status_codes", Value: ref.RetryStatusCodes})
		}
		if ref.DropSrcPathPrefixParts != nil {
			urlMap = append(urlMap, yaml.MapItem{Key: "drop_src_path_prefix_parts", Value: ref.DropSrcPathPrefixParts})
		}
		if ref.LoadBalancingPolicy != nil {
			urlMap = append(urlMap, yaml.MapItem{Key: "load_balancing_policy", Value: ref.LoadBalancingPolicy})
		}
		urlMaps = append(urlMaps, urlMap)
	}
	if len(urlMaps) == 0 {
		return nil, fmt.Errorf("user must have at least 1 url target")
	}
	result = append(result, yaml.MapItem{Key: "url_map", Value: urlMaps})
	return result, nil
}

// buildVMAccessClaimYAML renders a VMAccessClaim into a yaml.MapSlice,
// omitting unset fields. An unset claim renders as an empty mapping,
// which vmauth treats as an explicit opt-in with no overrides.
// Account and project IDs are pointers, so an explicitly set zero is rendered
// as well - zero is a valid tenant ID and must not be confused with an unset field.
func buildVMAccessClaimYAML(c *vmv1beta1.VMAccessClaim) yaml.MapSlice {
	var claim yaml.MapSlice
	if c.MetricsAccountID != nil {
		claim = append(claim, yaml.MapItem{Key: "metrics_account_id", Value: *c.MetricsAccountID})
	}
	if c.MetricsProjectID != nil {
		claim = append(claim, yaml.MapItem{Key: "metrics_project_id", Value: *c.MetricsProjectID})
	}
	if len(c.MetricsExtraFilters) > 0 {
		claim = append(claim, yaml.MapItem{Key: "metrics_extra_filters", Value: c.MetricsExtraFilters})
	}
	if len(c.MetricsExtraLabels) > 0 {
		claim = append(claim, yaml.MapItem{Key: "metrics_extra_labels", Value: c.MetricsExtraLabels})
	}
	if c.LogsAccountID != nil {
		claim = append(claim, yaml.MapItem{Key: "logs_account_id", Value: *c.LogsAccountID})
	}
	if c.LogsProjectID != nil {
		claim = append(claim, yaml.MapItem{Key: "logs_project_id", Value: *c.LogsProjectID})
	}
	if len(c.LogsExtraFilters) > 0 {
		claim = append(claim, yaml.MapItem{Key: "logs_extra_filters", Value: c.LogsExtraFilters})
	}
	if len(c.LogsExtraStreamFilters) > 0 {
		claim = append(claim, yaml.MapItem{Key: "logs_extra_stream_filters", Value: c.LogsExtraStreamFilters})
	}
	return claim
}

// this function mutates user and fills missing fields,
// such password or username.
func genUserCfg(user *vmv1beta1.VMUser, objURLs map[string]string, cr *vmv1beta1.VMAuth, ac *build.AssetsCache) (yaml.MapSlice, error) {
	var r yaml.MapSlice

	r, err := genURLMaps(user.Name, user.Spec.TargetRefs, r, objURLs)
	if err != nil {
		return nil, fmt.Errorf("cannot generate urlMaps for user: %w", err)
	}

	// generate user access config.
	var name, username, password, token string
	if user.Spec.Name != nil {
		name = *user.Spec.Name
	}
	if name != "" {
		r = append(r, yaml.MapItem{
			Key:   "name",
			Value: name,
		})
	}

	if user.Spec.Username != nil {
		username = *user.Spec.Username
	}
	if user.Spec.Password != nil {
		password = *user.Spec.Password
	}

	if user.Spec.BearerToken != nil {
		token = *user.Spec.BearerToken
	}
	r, err = addUserConfigOptionToYaml(r, user.Spec.VMUserConfigOptions, cr, ac)
	if err != nil {
		return nil, err
	}
	if len(user.Spec.MetricLabels) > 0 {
		r = append(r, yaml.MapItem{
			Key:   "metric_labels",
			Value: user.Spec.MetricLabels,
		})
	}

	// fast path.
	if token != "" {
		r = append(r, yaml.MapItem{
			Key:   "bearer_token",
			Value: token,
		})
		return r, nil
	}

	if user.Spec.JWT != nil {
		var jwt yaml.MapSlice
		if user.Spec.JWT.SkipVerify {
			jwt = append(jwt, yaml.MapItem{
				Key:   "skip_verify",
				Value: user.Spec.JWT.SkipVerify,
			})
		} else if len(user.Spec.JWT.PublicKeys) > 0 {
			jwt = append(jwt, yaml.MapItem{
				Key:   "public_keys",
				Value: user.Spec.JWT.PublicKeys,
			})
		}
		if len(user.Spec.JWT.MatchClaims) > 0 {
			jwt = append(jwt, yaml.MapItem{
				Key:   "match_claims",
				Value: user.Spec.JWT.MatchClaims,
			})
		}
		if user.Spec.JWT.OIDC != nil {
			jwt = append(jwt, yaml.MapItem{
				Key: "oidc",
				Value: yaml.MapSlice{
					yaml.MapItem{
						Key:   "issuer",
						Value: user.Spec.JWT.OIDC.Issuer,
					},
				},
			})
		}
		if user.Spec.JWT.DefaultVMAccessClaim != nil {
			jwt = append(jwt, yaml.MapItem{
				Key:   "default_vm_access_claim",
				Value: buildVMAccessClaimYAML(user.Spec.JWT.DefaultVMAccessClaim),
			})
		}
		if user.Spec.JWT.ProxyCookieAuthorizationToken != "" {
			jwt = append(jwt, yaml.MapItem{
				Key:   "proxy_cookie_authorization_token",
				Value: user.Spec.JWT.ProxyCookieAuthorizationToken,
			})
		}
		r = append(r, yaml.MapItem{
			Key:   "jwt",
			Value: jwt,
		})
		return r, nil
	}

	// mutate vmuser
	if username == "" {
		username = user.Name
		user.Spec.Username = ptr.To(username)
	}

	r = append(r, yaml.MapItem{
		Key:   "username",
		Value: username,
	})
	if password != "" {
		r = append(r, yaml.MapItem{
			Key:   "password",
			Value: password,
		})
	}

	return r, nil
}

// simple password generation.
// its kubernetes, strong security does not work there.
var (
	passwordLength = 10
	charSet        = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdedfghijklmnopqrst0123456789"
	maxIdx         = big.NewInt(int64(len(charSet)))
)

func genPassword() (string, error) {
	var dst strings.Builder
	for i := 0; i < passwordLength; i++ {
		r, err := rand.Int(rand.Reader, maxIdx)
		if err != nil {
			return "", err
		}
		dst.WriteRune(rune(charSet[r.Int64()]))
	}

	return dst.String(), nil
}

// selects vmusers for given vmauth.
func selectUsers(ctx context.Context, rclient client.Client, cr *vmv1beta1.VMAuth) (*parsedObjects, error) {
	var res []*vmv1beta1.VMUser
	var nsn []string
	if !build.IsControllerDisabled("VMUser") {
		opts := &k8stools.SelectorOpts{
			SelectAll:         cr.Spec.SelectAllByDefault,
			ObjectSelector:    cr.Spec.UserSelector,
			NamespaceSelector: cr.Spec.UserNamespaceSelector,
			DefaultNamespace:  cr.Namespace,
		}
		if err := k8stools.VisitSelected(ctx, rclient, opts, func(list *vmv1beta1.VMUserList) {
			for _, item := range list.Items {
				if !item.DeletionTimestamp.IsZero() {
					continue
				}
				item.Status.ObservedGeneration = item.GetGeneration()
				res = append(res, item.DeepCopy())
				nsn = append(nsn, fmt.Sprintf("%s/%s", item.Namespace, item.Name))
			}
		}); err != nil {
			return nil, err
		}
	}
	return &parsedObjects{users: build.NewChildObjects("vmuser", res, nsn)}, nil
}

// note, username and password must be filled by operator
// with default values if need.
func buildUserSecret(src *vmv1beta1.VMUser) (*corev1.Secret, error) {
	s := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            src.PrefixedName(),
			Namespace:       src.Namespace,
			Labels:          src.FinalLabels(),
			Annotations:     src.FinalAnnotations(),
			OwnerReferences: []metav1.OwnerReference{src.AsOwner()},
		},
		Data: map[string][]byte{},
	}
	if src.Spec.GeneratePassword && src.Spec.Password == nil {
		pwd, err := genPassword()
		if err != nil {
			return nil, fmt.Errorf("cannot generate password for user=%q: %w", src.Name, err)
		}
		src.Spec.Password = ptr.To(pwd)
	}
	if src.Spec.Name != nil {
		s.Data["name"] = []byte(*src.Spec.Name)
	}
	if src.Spec.BearerToken != nil {
		s.Data["bearerToken"] = []byte(*src.Spec.BearerToken)
	}
	if src.Spec.Username != nil {
		s.Data["username"] = []byte(*src.Spec.Username)
	}
	if src.Spec.Password != nil {
		s.Data["password"] = []byte(*src.Spec.Password)
	}
	return s, nil
}

func addVMInsertPaths(src []string) []string {
	return append(src,
		"/newrelic/.*",
		"/opentelemetry/.*",
		"/prometheus/api/v1/write",
		"/prometheus/api/v1/import.*",
		"/influx/.*",
		"/datadog/.*",
	)
}

func addVMSelectPaths(src []string) []string {
	return append(src, "/vmui.*",
		"/vmui.*",
		"/graph.*",
		"/prometheus/graph.*",
		"/prometheus/vmui.*",
		"/prometheus/api/v1/label.*",
		"/prometheus/api/v1/query.*",
		"/prometheus/api/v1/rules",
		"/prometheus/api/v1/alerts",
		"/prometheus/api/v1/metadata",
		"/prometheus/api/v1/series.*",
		"/prometheus/api/v1/status.*",
		"/prometheus/api/v1/export.*",
		"/prometheus/federate",
		"/admin/tenants",
		"/api/v1/status/.*",
		"/api/v1/rules",
		"/internal/resetRollupResultCache",
		"/prometheus/api/v1/admin/.*",
		"/prometheus.*-debug",
		"/prometheus/prettify-query",
		"/prometheus/api/v1/notifiers",
		"/prometheus/api/v1/query_exemplars",
	)
}
