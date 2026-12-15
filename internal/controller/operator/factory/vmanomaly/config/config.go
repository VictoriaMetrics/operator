package config

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/timeutil"
	"gopkg.in/yaml.v2"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1 "github.com/VictoriaMetrics/operator/api/operator/v1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/build"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/k8stools"
)

func NewParsedObjects(ctx context.Context, rclient client.Client, cr *vmv1.VMAnomaly) (*ParsedObjects, error) {
	configs, err := selectConfigs(ctx, rclient, cr)
	if err != nil {
		return nil, fmt.Errorf("selecting VMAnomalyConfigs failed: %w", err)
	}
	return &ParsedObjects{
		configs: configs,
	}, nil
}

func selectConfigs(ctx context.Context, rclient client.Client, cr *vmv1.VMAnomaly) (*build.ChildObjects[*vmv1.VMAnomalyConfig], error) {
	var selectedConfigs []*vmv1.VMAnomalyConfig
	var nsn []string
	opts := &k8stools.SelectorOpts{
		DefaultNamespace:  cr.Namespace,
		SelectAll:         cr.Spec.SelectAllByDefault,
		ObjectSelector:    cr.Spec.ConfigSelector,
		NamespaceSelector: cr.Spec.ConfigNamespaceSelector,
	}
	if err := k8stools.VisitSelected(ctx, rclient, opts, func(list *vmv1.VMAnomalyConfigList) {
		for i := range list.Items {
			item := &list.Items[i]
			if !item.DeletionTimestamp.IsZero() {
				continue
			}
			rclient.Scheme().Default(item)
			nsn = append(nsn, fmt.Sprintf("%s/%s", item.Namespace, item.Name))
			selectedConfigs = append(selectedConfigs, item)
		}
	}); err != nil {
		return nil, err
	}
	return build.NewChildObjects("vmanomalyconfigs", selectedConfigs, nsn), nil
}

type ParsedObjects struct {
	configs *build.ChildObjects[*vmv1.VMAnomalyConfig]
}

// ChildObjects returns the VMAnomalyConfig objects selected by cr.
func (pos *ParsedObjects) ChildObjects() *build.ChildObjects[*vmv1.VMAnomalyConfig] {
	return pos.configs
}

// Load returns vmanomaly config merged with provided secrets
func (pos *ParsedObjects) Load(cr *vmv1.VMAnomaly, ac *build.AssetsCache) ([]byte, error) {
	var data []byte
	switch {
	case cr.Spec.ConfigSecret != nil:
		secret, err := ac.LoadKeyFromSecret(cr.Namespace, cr.Spec.ConfigSecret)
		if err != nil {
			return nil, fmt.Errorf("cannot fetch secret content for anomaly config secret, name=%q: %w", cr.Name, err)
		}
		data = []byte(secret)
	case cr.Spec.ConfigRawYaml != "":
		data = []byte(cr.Spec.ConfigRawYaml)
	default:
		return nil, fmt.Errorf(`either "configRawYaml" or "configSecret" are required`)
	}
	c := &config{}
	err := yaml.UnmarshalStrict(data, c)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal anomaly configuration, name=%q: %w", cr.Name, err)
	}
	if err = c.build(cr, pos, ac); err != nil {
		return nil, fmt.Errorf("failed to update secret values with values from anomaly instance, name=%q: %w", cr.Name, err)
	}
	if err = checkRemovedModels(c.Models, cr.Spec.Image.Tag); err != nil {
		return nil, fmt.Errorf("failed to validate anomaly configuration, name=%q: %w", cr.Name, err)
	}
	if err = checkStdPeriods(c.Models, cr.Spec.Image.Tag); err != nil {
		return nil, fmt.Errorf("failed to validate anomaly configuration, name=%q: %w", cr.Name, err)
	}
	if err = c.validate(); err != nil {
		return nil, fmt.Errorf("failed to validate anomaly configuration, name=%q: %w", cr.Name, err)
	}
	output := c.marshal()
	if data, err = yaml.Marshal(output); err != nil {
		return nil, fmt.Errorf("failed to marshal anomaly configuration, name=%q: %w", cr.Name, err)
	}
	return data, nil
}

type header struct {
	Class  string         `yaml:"class"`
	Fields map[string]any `yaml:",inline"`
}

type validatable interface {
	validate() error
}

type PartialConfig struct {
	Schedulers map[string]*scheduler `yaml:"schedulers,omitempty"`
	Models     map[string]*model     `yaml:"models,omitempty"`
	Queries    map[string]*query     `yaml:"queries,omitempty"`
}

func (pc *PartialConfig) Validate() error {
	for name, s := range pc.Schedulers {
		if s == nil {
			return fmt.Errorf("scheduler=%q is nil", name)
		}
		if err := s.validate(); err != nil {
			return fmt.Errorf("failed to validate scheduler=%q: %w", name, err)
		}
	}
	for name, m := range pc.Models {
		if m == nil {
			return fmt.Errorf("model=%q is nil", name)
		}
		if err := m.validate(); err != nil {
			return fmt.Errorf("failed to validate model=%q: %w", name, err)
		}
	}
	return nil
}

type config struct {
	Schedulers map[string]*scheduler `yaml:"schedulers,omitempty"`
	Models     map[string]*model     `yaml:"models,omitempty"`
	Reader     *reader               `yaml:"reader,omitempty"`
	Writer     *writer               `yaml:"writer,omitempty"`
	Monitoring *monitoring           `yaml:"monitoring,omitempty"`
	Preset     string                `yaml:"preset,omitempty"`
	Settings   *settings             `yaml:"settings,omitempty"`
	Server     *server               `yaml:"server,omitempty"`
}

type server struct {
	Addr                        string `yaml:"addr,omitempty"`
	Port                        string `yaml:"port,omitempty"`
	PathPrefix                  string `yaml:"path_prefix,omitempty"`
	MaxConcurrentTasks          int    `yaml:"max_concurrent_tasks,omitempty"`
	MaxTaskResultsBytes         string `yaml:"max_task_results_bytes,omitempty"`
	UIDefaultState              string `yaml:"ui_default_state,omitempty"`
	UseReaderConnectionSettings bool   `yaml:"use_reader_connection_settings,omitempty"`
	TLSCertFile                 string `yaml:"tls_cert_file,omitempty"`
	TLSKeyFile                  string `yaml:"tls_key_file,omitempty"`
	MTLSCAFile                  string `yaml:"mtls_ca_file,omitempty"`
}

func (s *server) validate() error {
	if s == nil {
		return nil
	}
	if s.MaxConcurrentTasks < 0 {
		return fmt.Errorf("max_concurrent_tasks must be a positive integer, got %d", s.MaxConcurrentTasks)
	}
	// BytesString accepts any integer, while vmanomaly requires a non-negative size.
	if strings.HasPrefix(s.MaxTaskResultsBytes, "-") {
		return fmt.Errorf("max_task_results_bytes must not be negative, got %s", s.MaxTaskResultsBytes)
	}
	return nil
}

type retention struct {
	TTL           duration `yaml:"ttl,omitempty"`
	CheckInterval duration `yaml:"check_interval,omitempty"`
}

type settings struct {
	Workers                int `yaml:"n_workers,omitempty"`
	NativeThreadsPerWorker int `yaml:"native_threads_per_worker,omitempty"`
	// ScoreOutsideRange is a pointer so an explicit 0.0 survives marshalling.
	ScoreOutsideRange *float64          `yaml:"anomaly_score_outside_data_range,omitempty"`
	RestoreState      bool              `yaml:"restore_state,omitempty"`
	Retention         *retention        `yaml:"retention,omitempty"`
	LoggerLevels      map[string]string `yaml:"logger_levels,omitempty"`
}

func (c *config) build(cr *vmv1.VMAnomaly, pos *ParsedObjects, ac *build.AssetsCache) error {
	crCanonicalName := strings.Join([]string{cr.Namespace, cr.Name}, "/")
	if cr.Spec.Server != nil {
		srv := cr.Spec.Server
		data, err := yaml.Marshal(srv)
		if err != nil {
			return fmt.Errorf("failed to marshal anomaly CR server config, name=%q: %w", crCanonicalName, err)
		}
		var s server
		if err = yaml.UnmarshalStrict(data, &s); err != nil {
			return fmt.Errorf("failed to unmarshal anomaly CR server config, name=%q: %w", crCanonicalName, err)
		}
		if srv.TLSConfig != nil {
			creds, err := ac.BuildTLSCreds(cr.Namespace, srv.TLSConfig)
			if err != nil {
				return fmt.Errorf("failed to load anomaly CR server TLS config, name=%q: %w", crCanonicalName, err)
			}
			s.TLSCertFile = creds.CertFile
			s.TLSKeyFile = creds.KeyFile
			s.MTLSCAFile = creds.CAFile
		}
		c.Server = &s
	}
	c.Preset = strings.ToLower(c.Preset)
	if strings.HasPrefix(c.Preset, "ui") {
		s := new(noopScheduler)
		s.setClass("noop")
		c.Reader = &reader{
			Class: "noop",
		}
		c.Writer = &writer{
			Class: "noop",
		}
		c.Schedulers = map[string]*scheduler{
			"noop": {
				anomalyScheduler: s,
			},
		}
		c.Models = map[string]*model{
			"placeholder": {
				anomalyModel: &onlineZScoreModel{
					commonModelParams: commonModelParams{
						Class:      "zscore",
						Schedulers: []string{"noop"},
					},
				},
			},
		}
		c.Monitoring = &monitoring{
			Pull: &endpoint{
				Addr: "0.0.0.0",
				Port: cr.ProbePort(),
			},
		}
		return nil
	}
	if cr.Spec.Reader == nil {
		return fmt.Errorf("reader is required for anomaly name=%q", crCanonicalName)
	}
	if cr.Spec.Writer == nil {
		return fmt.Errorf("writer is required for anomaly name=%q", crCanonicalName)
	}
	// override reader
	data, err := yaml.Marshal(cr.Spec.Reader)
	if err != nil {
		return fmt.Errorf("failed to marshal anomaly CR reader config, name=%q: %w", crCanonicalName, err)
	}
	var r reader
	if err := yaml.UnmarshalStrict(data, &r); err != nil {
		return fmt.Errorf("failed to unmarshal anomaly CR reader config, name=%q: %w", crCanonicalName, err)
	}
	if err = r.ClientConfig.override(cr, &cr.Spec.Reader.VMAnomalyHTTPClientSpec, ac); err != nil {
		return fmt.Errorf("failed to update HTTP client for anomaly reader, name=%q: %w", crCanonicalName, err)
	}
	if r.Class == "" {
		r.Class = "vm"
	}

	if c.Reader != nil {
		r.Queries = c.Reader.Queries
	}
	c.Reader = &r

	// override writer
	data, err = yaml.Marshal(cr.Spec.Writer)
	if err != nil {
		return fmt.Errorf("failed to marshal anomaly CR writer config, name=%q: %w", crCanonicalName, err)
	}
	var w writer
	if err = yaml.UnmarshalStrict(data, &w); err != nil {
		return fmt.Errorf("failed to unmarshal anomaly CR writer config, name=%q: %w", crCanonicalName, err)
	}
	if err = w.ClientConfig.override(cr, &cr.Spec.Writer.VMAnomalyHTTPClientSpec, ac); err != nil {
		return fmt.Errorf("failed to update HTTP client for anomaly writer, name=%q: %w", crCanonicalName, err)
	}
	if w.MetricFormat != nil && len(w.MetricFormat.ExtraLabels) > 0 {
		w.MetricFormat.Labels = w.MetricFormat.ExtraLabels
		w.MetricFormat.ExtraLabels = nil
	}
	w.Class = "vm"
	c.Writer = &w

	// override monitoring
	if cr.Spec.Monitoring != nil {
		mon := cr.Spec.Monitoring
		data, err := yaml.Marshal(mon)
		if err != nil {
			return fmt.Errorf("failed to marshal anomaly CR monitoring config, name=%q: %w", crCanonicalName, err)
		}
		var m monitoring
		if err = yaml.UnmarshalStrict(data, &m); err != nil {
			return fmt.Errorf("failed to unmarshal anomaly CR monitoring config, name=%q: %w", crCanonicalName, err)
		}
		if mon.Push != nil {
			if err = m.Push.ClientConfig.override(cr, &mon.Push.VMAnomalyHTTPClientSpec, ac); err != nil {
				return fmt.Errorf("failed to update HTTP client for anomaly monitoring, name=%q: %w", crCanonicalName, err)
			}
		}
		c.Monitoring = &m
	}

	// override configs
	pos.configs.ForEachCollectSkipInvalid(func(cfg *vmv1.VMAnomalyConfig) error {
		var cv PartialConfig
		if err := yaml.Unmarshal(cfg.Spec.Raw, &cv); err != nil {
			return fmt.Errorf("failed to unmarshal config=%s/%s: %w", cfg.Namespace, cfg.Name, err)
		}
		prefix := fmt.Sprintf("%s-%s", cfg.Namespace, cfg.Name)
		for k, v := range cv.Models {
			name := fmt.Sprintf("%s-%s", prefix, k)
			if c.Models == nil {
				c.Models = make(map[string]*model)
			}
			if _, ok := c.Models[name]; ok {
				return fmt.Errorf("failed to add config=%s/%s, model=%s already exists", cfg.Namespace, cfg.Name, name)
			}
			v.addPrefix(prefix)
			c.Models[name] = v

		}
		for k, v := range cv.Schedulers {
			name := fmt.Sprintf("%s-%s", prefix, k)
			if c.Schedulers == nil {
				c.Schedulers = make(map[string]*scheduler)
			}
			if _, ok := c.Schedulers[name]; ok {
				return fmt.Errorf("failed to add config=%s/%s, scheduler=%s already exists", cfg.Namespace, cfg.Name, name)
			}
			c.Schedulers[name] = v
		}
		for k, v := range cv.Queries {
			name := fmt.Sprintf("%s-%s", prefix, k)
			if c.Reader.Queries == nil {
				c.Reader.Queries = make(map[string]*query)
			}
			if _, ok := c.Reader.Queries[name]; ok {
				return fmt.Errorf("failed to add config=%s/%s, query=%s already exists", cfg.Namespace, cfg.Name, name)
			}
			c.Reader.Queries[name] = v
		}
		return nil
	})

	return nil
}

func (c *config) validate() error {
	if len(c.Schedulers) < 1 {
		return fmt.Errorf("at least one scheduler is required")
	}
	if len(c.Models) < 1 {
		return fmt.Errorf("at least on model is required")
	}
	if c.Reader == nil {
		return fmt.Errorf("reader is required")
	}
	for modelName, m := range c.Models {
		for _, q := range m.queries() {
			if _, ok := c.Reader.Queries[q]; !ok {
				return fmt.Errorf(`models.%s.queries contains %q, which is not listed in reader.queries`, modelName, q)
			}
		}
		for _, s := range m.schedulers() {
			if _, ok := c.Schedulers[s]; !ok {
				return fmt.Errorf(`models.%s.schedulers contains %q, which is not listed in schedulers`, modelName, s)
			}
		}
	}
	for name, s := range c.Schedulers {
		if err := s.validate(); err != nil {
			return fmt.Errorf("failed to validate scheduler=%q: %w", name, err)
		}
	}
	for name, m := range c.Models {
		if err := m.validate(); err != nil {
			return fmt.Errorf("failed to validate model=%q: %w", name, err)
		}
	}
	if err := c.Reader.validate(); err != nil {
		return fmt.Errorf("failed to validate reader section: %w", err)
	}
	if err := c.Writer.validate(); err != nil {
		return fmt.Errorf("failed to validate writer section: %w", err)
	}
	if err := c.Monitoring.validate(); err != nil {
		return fmt.Errorf("failed to validate monitoring section: %w", err)
	}
	if err := c.Server.validate(); err != nil {
		return fmt.Errorf("failed to validate server section: %w", err)
	}
	return nil
}

func marshalValues[T any](vs map[string]T) yaml.MapSlice {
	var keys []string
	var output yaml.MapSlice
	for name, v := range vs {
		keys = append(keys, name)
		output = append(output, yaml.MapItem{Key: name, Value: v})
	}
	build.OrderByKeys(output, keys)
	return output
}

func (c *config) marshal() yaml.MapSlice {
	output := yaml.MapSlice{
		yaml.MapItem{Key: "models", Value: marshalValues(c.Models)},
		yaml.MapItem{Key: "schedulers", Value: marshalValues(c.Schedulers)},
	}
	if c.Reader != nil {
		output = append(output, yaml.MapItem{Key: "reader", Value: c.Reader})
	}
	if c.Writer != nil {
		output = append(output, yaml.MapItem{Key: "writer", Value: c.Writer})
	}
	if c.Monitoring != nil {
		output = append(output, yaml.MapItem{Key: "monitoring", Value: c.Monitoring})
	}
	if c.Settings != nil {
		output = append(output, yaml.MapItem{Key: "settings", Value: c.Settings})
	}
	if c.Server != nil {
		output = append(output, yaml.MapItem{Key: "server", Value: c.Server})
	}
	if c.Preset != "" {
		output = append(output, yaml.MapItem{Key: "preset", Value: c.Preset})
	}
	return output
}

type duration string

var _ yaml.Unmarshaler = (*duration)(nil)

// UnmarshalYAML implements yaml.Unmarshaler interface
func (d *duration) UnmarshalYAML(unmarshal func(any) error) (err error) {
	var input any
	if err = unmarshal(&input); err != nil {
		return
	}
	v, ok := input.(string)
	if !ok {
		return fmt.Errorf("duration must be a string, got %T", input)
	}
	v = strings.TrimSpace(v)
	if len(v) > 1 && (v[0] == '"' || v[0] == '`') && v[0] == v[len(v)-1] {
		if v, err = strconv.Unquote(v); err != nil {
			return
		}
	}
	_, err = timeutil.ParseDuration(v)
	if err != nil {
		return fmt.Errorf("failed to parse duration %q: %w", v, err)
	}
	*d = duration(v)
	return nil
}

type clientConfig struct {
	TenantID        string    `yaml:"tenant_id,omitempty"`
	HealthPath      string    `yaml:"health_path,omitempty"`
	Timeout         *duration `yaml:"timeout,omitempty"`
	User            string    `yaml:"user,omitempty"`
	Password        string    `yaml:"password,omitempty"`
	BearerToken     string    `yaml:"bearer_token,omitempty"`
	BearerTokenFile string    `yaml:"bearer_token_file,omitempty"`
	// VerifyTLS mirrors vmanomaly's `verify_tls` option, which is overloaded:
	// false disables verification, true uses the system CA store and a string
	// is treated as a path to the CA bundle to verify against.
	// See:
	//   https://docs.victoriametrics.com/anomaly-detection/components/writer/#config-parameters
	//   https://docs.victoriametrics.com/anomaly-detection/components/reader/#config-parameters
	VerifyTLS   any    `yaml:"verify_tls,omitempty"`
	TLSCertFile string `yaml:"tls_cert_file,omitempty"`
	TLSKeyFile  string `yaml:"tls_key_file,omitempty"`
}

func (c *clientConfig) override(cr *vmv1.VMAnomaly, cfg *vmv1.VMAnomalyHTTPClientSpec, ac *build.AssetsCache) error {
	if cfg.TLSConfig != nil {
		creds, err := ac.BuildTLSCreds(cr.Namespace, cfg.TLSConfig)
		if err != nil {
			return fmt.Errorf("failed to load TLS config: %w", err)
		}
		c.TLSCertFile = creds.CertFile
		c.TLSKeyFile = creds.KeyFile
		switch {
		case cfg.TLSConfig.InsecureSkipVerify:
			c.VerifyTLS = false
		case creds.CAFile != "":
			// vmanomaly expects the CA bundle path to be passed via `verify_tls`.
			c.VerifyTLS = creds.CAFile
		default:
			c.VerifyTLS = true
		}
	}
	if cfg.BasicAuth != nil {
		creds, err := ac.BuildBasicAuthCreds(cr.Namespace, cfg.BasicAuth)
		if err != nil {
			return fmt.Errorf("failed to load basic auth: %w", err)
		}
		c.User = creds.Username
		c.Password = creds.Password
	}
	if cfg.BearerAuth != nil {
		if bearerToken, err := ac.LoadKeyFromSecret(cr.Namespace, cfg.BearerAuth.TokenSecret); err != nil {
			return err
		} else if len(bearerToken) > 0 {
			c.BearerToken = bearerToken
		}
		c.BearerTokenFile = cfg.BearerAuth.TokenFilePath
	}
	return nil
}
