package config

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v2"
)

func TestPeerOutlierModelRoundTrip(t *testing.T) {
	for _, class := range []string{"peer_outlier", "model.online.PeerOutlierModel"} {
		for _, params := range []string{"", `
min_peer_count: 10
epsilon_quantile: 0.9
tolerance: 6
decay: 0.999
min_n_samples_seen: 96
groupby: [service, mode]
queries: [cpu]
schedulers: [minute]
data_range: [0, 100]
clip_predictions: true
detection_direction: above_expected
`} {
			t.Run(class+params, func(t *testing.T) {
				input := []byte("class: " + class + "\n" + params)
				var m model
				require.NoError(t, m.Validate(input))
				output, err := yaml.Marshal(&m)
				require.NoError(t, err)
				var before, after map[string]any
				require.NoError(t, yaml.Unmarshal(input, &before))
				require.NoError(t, yaml.Unmarshal(output, &after))
				assert.Equal(t, before, after)
				if params != "" {
					m.addPrefix("ns-config")
					assert.Equal(t, []string{"ns-config-cpu"}, m.queries())
					assert.Equal(t, []string{"ns-config-minute"}, m.schedulers())
					assert.Equal(t, []string{"service", "mode"}, m.anomalyModel.(*peerOutlierModel).GroupBy)
				}
			})
		}
	}
}

func TestAutoPeerModelRoundTrip(t *testing.T) {
	input := []byte(`class: auto
tuned_class_name: peer_outlier
queries: [cpu]
clip_predictions: true
optimization_params:
  anomaly_percentage: 0.02
  frozen_params:
    groupby: [service, mode]
    min_peer_count: 5
  exact: true
`)
	var m model
	require.NoError(t, m.Validate(input))
	output, err := yaml.Marshal(&m)
	require.NoError(t, err)
	var before, after map[string]any
	require.NoError(t, yaml.Unmarshal(input, &before))
	require.NoError(t, yaml.Unmarshal(output, &after))
	assert.Equal(t, before, after)
	m.addPrefix("ns-config")
	assert.Equal(t, []string{"ns-config-cpu"}, m.queries())
	assert.Equal(t, "peer_outlier", m.anomalyModel.(*autoTunedModel).TunedClassName)
}

func TestPeerOutlierModelValidation(t *testing.T) {
	for _, tc := range []struct {
		params  string
		wantErr string
	}{
		{"min_peer_count: 2", "min_peer_count must be at least 3"},
		{"epsilon_quantile: 0", "epsilon_quantile must be in range (0, 1)"},
		{"epsilon_quantile: 1", "epsilon_quantile must be in range (0, 1)"},
		{"tolerance: 0", "tolerance must be finite and greater than 0"},
		{"tolerance: -1", "tolerance must be finite and greater than 0"},
		{"tolerance: .inf", "tolerance must be finite and greater than 0"},
		{"tolerance: -.inf", "tolerance must be finite and greater than 0"},
		{"tolerance: .nan", "tolerance must be finite and greater than 0"},
		{"decay: 0", "decay must be in range (0, 1]"},
		{"decay: 1.1", "decay must be in range (0, 1]"},
		{"min_n_samples_seen: 0", "min_n_samples_seen must be positive"},
		{"args: {unknown: 1}", "peer_outlier does not accept arbitrary args"},
		{"decay: 0.9", "warmup derived from epsilon_quantile (32) cannot be reached with decay 0.9"},
		{"decay: 0.9\nepsilon_quantile: 0.9", "warmup derived from epsilon_quantile (80) cannot be reached with decay 0.9"},
		{"decay: 0.5\nmin_n_samples_seen: 3", "min_n_samples_seen (3) cannot be reached with decay 0.5"},
	} {
		t.Run(tc.params, func(t *testing.T) {
			var m model
			assert.ErrorContains(t, m.Validate(fmt.Appendf(nil, "class: peer_outlier\n%s\n", tc.params)), tc.wantErr)
		})
	}
	var m model
	require.NoError(t, m.Validate([]byte("class: peer_outlier\ndecay: 0.5\nmin_n_samples_seen: 2\n")))
	require.NoError(t, m.Validate([]byte("class: peer_outlier\ndecay: 0.9\nmin_n_samples_seen: 16\n")))
	require.NoError(t, m.Validate([]byte("class: peer_outlier\ndecay: 0.9\nepsilon_quantile: 0.5\n")))
}

func TestV130ModelValidation(t *testing.T) {
	tests := []struct {
		name    string
		config  string
		wantErr string
	}{
		{
			name: "history strength must be positive",
			config: `
class: zscore
history_strength: 0
`,
			wantErr: "history_strength must be greater than 0",
		},
		{
			name: "autotune anomaly percentage is required",
			config: `
class: auto
tuned_class_name: temporal_envelope
optimization_params: {}
`,
			wantErr: "anomaly_percentage is required",
		},
		{
			name: "autotune parallelism is bounded",
			config: `
class: auto
tuned_class_name: temporal_envelope
optimization_params:
  anomaly_percentage: 0.02
  n_jobs: 0
`,
			wantErr: "n_jobs must be -1 or a positive integer",
		},
		{
			name: "envelope quantiles cannot be empty",
			config: `
class: temporal_envelope
quantiles: []
`,
			wantErr: "quantiles must contain 2 ordered values",
		},
		{
			name: "envelope seasonality must be a preset",
			config: `
class: temporal_envelope
seasonalities: [hourly]
`,
			wantErr: "unsupported temporal_envelope seasonality",
		},
		{
			name: "multivariate advisory limit cannot exceed hard limit",
			config: `
class: temporal_envelope_multivariate
max_channels: 10
recommended_max_channels: 20
`,
			wantErr: "recommended_max_channels must not exceed max_channels",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var m model
			err := m.Validate([]byte(tt.config))
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestEnvelopeVersionRoundTrip(t *testing.T) {
	for _, class := range []string{"temporal_envelope", "model.online.TemporalEnvelopeModel", "temporal_envelope_multivariate", "model.online.TemporalEnvelopeMultivariateModel"} {
		for _, params := range []string{"", "model_version: v1\nseasonalities: [month_smooth]\n", "model_version: v2\nseasonalities: [hod_smooth, dow_smooth, calendar_month]\n"} {
			t.Run(class+params, func(t *testing.T) {
				input := []byte("class: " + class + "\n" + params)
				var m model
				require.NoError(t, yaml.UnmarshalStrict(input, &m))
				require.NoError(t, m.validate())
				output, err := yaml.Marshal(&m)
				require.NoError(t, err)
				var before, after map[string]any
				require.NoError(t, yaml.Unmarshal(input, &before))
				require.NoError(t, yaml.Unmarshal(output, &after))
				assert.Equal(t, before, after)
			})
		}
	}
}

func TestEnvelopeVersionValidation(t *testing.T) {
	for _, class := range []string{"temporal_envelope", "temporal_envelope_multivariate"} {
		for _, tc := range []struct{ params, wantErr string }{
			{"model_version: v3", "model_version must be v1 or v2"},
			{"model_version: ''", "model_version must be v1 or v2"},
			{"seasonalities: [calendar_month]", "calendar_month requires model_version=v2"},
			{"model_version: v1\nseasonalities: [calendar_month]", "calendar_month requires model_version=v2"},
			{"model_version: v2\nseasonalities: [month_smooth]", "month_smooth requires model_version=v1"},
			{"model_version: v2\nseasonalities: [month_plateau]", "month_plateau requires model_version=v1"},
			{"model_version: v2\nseasonalities: [calendar_month, calendar_month]", "duplicate temporal_envelope seasonality"},
			{"model_version: v2\nseasonalities: [unknown]", "unsupported temporal_envelope seasonality"},
		} {
			t.Run(class+tc.params, func(t *testing.T) {
				var m model
				assert.ErrorContains(t, m.Validate([]byte("class: "+class+"\n"+tc.params)), tc.wantErr)
			})
		}
	}
	for _, version := range []string{"v1", "v2"} {
		t.Run("dependency_strength/"+version, func(t *testing.T) {
			var m model
			err := m.Validate([]byte("class: temporal_envelope_multivariate\nmodel_version: " + version + "\nprovide_series: [dependency_strength]\n"))
			if version == "v1" {
				require.ErrorContains(t, err, "dependency_strength requires model_version=v2")
			} else {
				require.NoError(t, err)
				output, err := yaml.Marshal(&m)
				require.NoError(t, err)
				assert.Contains(t, string(output), "dependency_strength")
			}
		})
	}
}

func TestProphetHolidayOutputRoundTrip(t *testing.T) {
	for _, calendar := range []string{`holidays:
  countries: [US, CA]
  special_events: ["2026-11-19", "12-24"]
  group: true
`, `args:
  country_holidays: US
`, ""} {
		input := []byte("class: prophet\nprovide_series: [anomaly_score, is_holiday]\n" + calendar)
		var m model
		require.NoError(t, m.Validate(input))
		output, err := yaml.Marshal(&m)
		require.NoError(t, err)
		var before, after map[string]any
		require.NoError(t, yaml.Unmarshal(input, &before))
		require.NoError(t, yaml.Unmarshal(output, &after))
		assert.Equal(t, before, after)
	}
}

func TestCheckRemovedModels(t *testing.T) {
	f := func(imageTag, models string, wantUsages ...string) {
		t.Helper()
		var parsed map[string]*model
		require.NoError(t, yaml.Unmarshal([]byte(models), &parsed))
		err := checkRemovedModels(parsed, imageTag)
		if len(wantUsages) == 0 {
			assert.NoError(t, err)
			return
		}
		require.Error(t, err)
		for _, usage := range wantUsages {
			assert.Contains(t, err.Error(), usage)
		}
	}
	holtWinters := `
hw:
  class: holtwinters
  seasonality: 1d
`
	// older images still run removed models
	f("v1.33.2", holtWinters)
	f("v1.33.2-dhi", holtWinters)
	f("v1.33.99-enterprise", holtWinters)

	// v1.34.0 and newer, including suffixed and digest-pinned tags
	f("v1.34.0", holtWinters, "models.hw.class", "removed in v1.34.0")
	f("v1.34.0-dhi", holtWinters, "models.hw.class")
	f("v1.34.0-rc1", holtWinters, "models.hw.class")
	f("1.34.1", holtWinters, "models.hw.class")
	f("v1.35.0-enterprise", holtWinters, "models.hw.class")
	f("v2.0.0", holtWinters, "models.hw.class")
	f("v1.34.0@sha256:0123456789abcdef", holtWinters, "models.hw.class")

	// every accepted spelling resolves to a removed struct
	f("v1.34.0", `
a: {class: model.holtwinters.HoltWinters}
b: {class: isolation_forest}
c: {class: isolation_forest_univariate}
d: {class: model.isolation_forest.IsolationForestModel}
e: {class: isolation_forest_multivariate}
f: {class: model.isolation_forest.IsolationForestMultivariateModel}
`, "models.a.class, models.b.class, models.c.class, models.d.class, models.e.class, models.f.class")

	// AutoTuned models are checked by their tuned class
	f("v1.34.0-dhi", `
tuned:
  class: auto
  tuned_class_name: isolation_forest_multivariate
  optimization_params:
    anomaly_percentage: 0.01
`, "models.tuned.tuned_class_name")
	f("v1.34.0", `
tuned:
  class: auto
  tuned_class_name: temporal_envelope
  optimization_params:
    anomaly_percentage: 0.01
`)

	// supported models and unparsable tags are left alone
	f("v1.34.0", `
mad: {class: mad_online}
envelope: {class: temporal_envelope_multivariate}
`)
	f("latest", holtWinters)
	f("", holtWinters)
}

func TestStdModelRoundTrip(t *testing.T) {
	for _, class := range []string{"std", "model.online.StdModel", "model.std.StdModel"} {
		for _, params := range []string{"", "period: 288\n", "period: [288, 2016]\nseasonal_smoothing: 0.1\nz_threshold: 3\n"} {
			t.Run(class+params, func(t *testing.T) {
				input := []byte("class: " + class + "\n" + params)
				var m model
				require.NoError(t, yaml.UnmarshalStrict(input, &m))
				require.NoError(t, m.validate())
				output, err := yaml.Marshal(&m)
				require.NoError(t, err)
				var before, after map[string]any
				require.NoError(t, yaml.Unmarshal(input, &before))
				require.NoError(t, yaml.Unmarshal(output, &after))
				assert.Equal(t, before, after)
			})
		}
	}
	// a one-element list renders as an integer, which images older than v1.34.0 accept
	var m model
	require.NoError(t, yaml.UnmarshalStrict([]byte("class: std\nperiod: [288]\n"), &m))
	output, err := yaml.Marshal(&m)
	require.NoError(t, err)
	assert.Contains(t, string(output), "period: 288\n")
}

func TestStdModelValidation(t *testing.T) {
	f := func(params, wantErr string) {
		t.Helper()
		var m model
		assert.ErrorContains(t, m.Validate([]byte("class: std\n"+params)), wantErr)
	}

	f("period: 0", "period must contain positive integers")
	f("period: [288, -1]", "period must contain positive integers")
	f("period: [288, 288]", "period values must be distinct")
	f("period: []", "non-empty list of integers")
	f("period: [6, 5]", "additional periods must be at least 7")
	f("period: daily", "period must be an integer or a list of integers")
	f("seasonal_smoothing: 0", "seasonal_smoothing must be in (0, 1]")
	f("seasonal_smoothing: 1.5", "seasonal_smoothing must be in (0, 1]")
	f("seasonal_smoothing: .nan", "seasonal_smoothing must be in (0, 1]")

	var m model
	assert.NoError(t, m.Validate([]byte("class: std\nperiod: [2016, 288]\nseasonal_smoothing: 1\n")))
	assert.NoError(t, m.Validate([]byte("class: std\nperiod: [3, 7]\n")))
	assert.NoError(t, m.Validate([]byte("class: std\nperiod: [288, 6]\n")))
}

func TestCheckStdPeriods(t *testing.T) {
	f := func(imageTag, models string, wantUsages ...string) {
		t.Helper()
		var parsed map[string]*model
		require.NoError(t, yaml.Unmarshal([]byte(models), &parsed))
		err := checkStdPeriods(parsed, imageTag)
		if len(wantUsages) == 0 {
			assert.NoError(t, err)
			return
		}
		require.Error(t, err)
		for _, usage := range wantUsages {
			assert.Contains(t, err.Error(), usage)
		}
	}
	periods := `
daily_weekly: {class: std, period: [288, 2016]}
daily: {class: std, period: 288}
single: {class: std, period: [288]}
`
	// images older than v1.34.0 accept a single period only
	f("v1.33.2", periods, "models.daily_weekly.period", "v1.34.0 or newer")
	f("v1.33.2-dhi@sha256:0123456789abcdef", periods, "models.daily_weekly.period")
	f("v1.33.2", "daily: {class: std, period: 288}\nsingle: {class: std, period: [288]}\n")
	// v1.34.0 and newer, and unparsable tags, are left to vmanomaly
	f("v1.34.0", periods)
	f("v1.34.0-dhi", periods)
	f("v1.34.0-rc1", periods)
	f("latest", periods)
	f("", periods)
}
