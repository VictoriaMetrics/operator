package vmalertmanager

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"gopkg.in/yaml.v2"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/build"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/k8stools"
)

func mustRouteToJSON(t *testing.T, r vmv1beta1.SubRoute) apiextensionsv1.JSON {
	t.Helper()
	data, err := json.Marshal(r)
	assert.NoError(t, err)
	return apiextensionsv1.JSON{Raw: data}
}

//nolint:gofmt
func TestBuildConfig(t *testing.T) {
	type opts struct {
		cr                *vmv1beta1.VMAlertmanager
		baseCfg           []byte
		predefinedObjects []runtime.Object
		want              string
		parseError        string
	}
	f := func(o opts) {
		t.Helper()
		testClient := k8stools.GetTestClientWithObjects(o.predefinedObjects)
		if o.cr == nil {
			o.cr = &vmv1beta1.VMAlertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerSpec{
					ConfigNamespaceSelector: &metav1.LabelSelector{},
				},
			}
		}
		ctx := context.TODO()
		ac := getAssetsCache(ctx, testClient, o.cr)
		got, data, err := buildAlertmanagerConfigWithCRDs(ctx, testClient, o.cr, o.baseCfg, ac)
		assert.NoError(t, err)
		broken := got.configs.Broken()
		if len(broken) > 0 {
			assert.Equal(t, o.parseError, broken[0].Status.CurrentSyncError)
		}
		assert.Equal(t, o.want, string(data))
	}

	// templates only
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				EnforcedNamespaceLabel:  "alert-namespace",
				ConfigNamespaceSelector: &metav1.LabelSelector{},
				Templates: []vmv1beta1.ConfigMapKeyReference{
					{LocalObjectReference: corev1.LocalObjectReference{Name: "test-am"}, Key: "test_1.tmpl"},
				},
			},
		},
		baseCfg: []byte(`global:
 time_out: 1min
 smtp_smarthost: some:443
`),
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "ca",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"key": []byte("value"),
				},
			},
		},
		want: `global:
  smtp_smarthost: some:443
  time_out: 1min
route:
  receiver: blackhole
receivers:
- name: blackhole
templates:
- /etc/vm/templates/test-am/test_1.tmpl
`,
	})

	// tracing without discovered objects
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				EnforcedNamespaceLabel:  "alert-namespace",
				ConfigNamespaceSelector: &metav1.LabelSelector{},
				TracingConfig: &vmv1beta1.VMAlertmanagerTracingConfig{
					Endpoint: "http://example.com",
					TLSConfig: &vmv1beta1.TLSClientConfig{
						CASecretRef: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{
								Name: "ca",
							},
							Key: "key",
						},
					},
					Compression: "gzip",
					Headers: map[string]string{
						"name": "value",
					},
				},
			},
		},
		baseCfg: []byte(`global:
 time_out: 1min
 smtp_smarthost: some:443
`),
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "ca",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"key": []byte("value"),
				},
			},
		},
		want: `global:
  smtp_smarthost: some:443
  time_out: 1min
route:
  receiver: blackhole
receivers:
- name: blackhole
templates: []
tracing:
  tls_config:
    ca_file: /etc/alertmanager/tls_assets/default_ca_key
  compression: gzip
  http_headers:
    name: value
  endpoint: http://example.com
`,
	})

	// override the top namespace matcher
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				EnforcedNamespaceLabel:  "alert-namespace",
				ConfigNamespaceSelector: &metav1.LabelSelector{},
				TracingConfig: &vmv1beta1.VMAlertmanagerTracingConfig{
					Endpoint: "http://example.com",
					TLSConfig: &vmv1beta1.TLSClientConfig{
						CASecretRef: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{
								Name: "ca",
							},
							Key: "key",
						},
					},
					Compression: "gzip",
					Headers: map[string]string{
						"name": "value",
					},
				},
			},
		},
		baseCfg: []byte(`global:
 time_out: 1min
 smtp_smarthost: some:443
`),
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "ca",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"key": []byte("value"),
				},
			},
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "base",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "email",
							EmailConfigs: []vmv1beta1.EmailConfig{
								{
									SendResolved: ptr.To(true),
									From:         "some-sender",
									To:           "some-dst-1",
									Text:         "some-text",
									Smarthost:    "some:443",
									TLSConfig: &vmv1beta1.TLSConfig{
										CertFile: "some_cert_path",
									},
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver:  "email",
						GroupWait: "1min",
					},
				},
			},
		},
		want: `global:
  smtp_smarthost: some:443
  time_out: 1min
route:
  receiver: blackhole
  routes:
  - matchers:
    - alert-namespace = "default"
    group_wait: 1min
    receiver: default-base-email
    continue: true
receivers:
- name: blackhole
- name: default-base-email
  email_configs:
  - tls_config:
      cert_file: some_cert_path
    from: some-sender
    text: some-text
    to: some-dst-1
    smarthost: some:443
    send_resolved: true
templates: []
tracing:
  tls_config:
    ca_file: /etc/alertmanager/tls_assets/default_ca_key
  compression: gzip
  http_headers:
    name: value
  endpoint: http://example.com
`,
	})

	// with complex routing and enforced matchers
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "base",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				DisableNamespaceMatcher: true,
				EnforcedTopRouteMatchers: []string{
					`env=~{"dev|prod"}`,
					`pod!=""`,
				},
				ConfigNamespaceSelector: &metav1.LabelSelector{},
			},
		},
		baseCfg: []byte(`global:
 time_out: 1min
 smtp_smarthost: some:443
templates: []
`),
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "base",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "email",
							EmailConfigs: []vmv1beta1.EmailConfig{
								{
									SendResolved: ptr.To(true),
									From:         "some-sender",
									To:           "some-dst-1",
									Text:         "some-text",
									Smarthost:    "some:443",
									TLSConfig: &vmv1beta1.TLSConfig{
										CertFile: "some_cert_path",
									},
								},
							},
						},
						{
							Name: "email-sub-1",
							EmailConfigs: []vmv1beta1.EmailConfig{
								{
									SendResolved: ptr.To(true),
									From:         "some-sender",
									To:           "some-dst-1",
									Text:         "some-text",
									Smarthost:    "some:443",
									TLSConfig: &vmv1beta1.TLSConfig{
										CertFile: "some_cert_path",
									},
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver:  "email",
						GroupWait: "1min",
						RawRoutes: []apiextensionsv1.JSON{
							mustRouteToJSON(t, vmv1beta1.SubRoute{
								Receiver:  "email-sub-1",
								GroupWait: "5min",
								Matchers:  []string{"team=prod"},
								RawRoutes: []apiextensionsv1.JSON{
									mustRouteToJSON(t, vmv1beta1.SubRoute{
										Receiver:  "email",
										GroupWait: "10min",
										Matchers:  []string{"pod=dev-env"},
									}),
								},
							}),
						},
					},
				},
			},
		},
		want: `global:
  smtp_smarthost: some:443
  time_out: 1min
route:
  receiver: blackhole
  routes:
  - routes:
    - routes:
      - matchers:
        - pod=dev-env
        group_wait: 10min
        receiver: default-base-email
      matchers:
      - team=prod
      group_wait: 5min
      receiver: default-base-email-sub-1
    matchers:
    - env=~{"dev|prod"}
    - pod!=""
    group_wait: 1min
    receiver: default-base-email
    continue: true
receivers:
- name: blackhole
- name: default-base-email
  email_configs:
  - tls_config:
      cert_file: some_cert_path
    from: some-sender
    text: some-text
    to: some-dst-1
    smarthost: some:443
    send_resolved: true
- name: default-base-email-sub-1
  email_configs:
  - tls_config:
      cert_file: some_cert_path
    from: some-sender
    text: some-text
    to: some-dst-1
    smarthost: some:443
    send_resolved: true
templates: []
`,
	})

	// email section
	f(opts{
		baseCfg: []byte(`global:
 time_out: 1min
 smtp_smarthost: some:443
`),
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "base",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "email",
							EmailConfigs: []vmv1beta1.EmailConfig{
								{
									SendResolved: ptr.To(true),
									From:         "some-sender",
									To:           "some-dst-1",
									Text:         "some-text",
									Smarthost:    "some:443",
									TLSConfig: &vmv1beta1.TLSConfig{
										CertFile: "some_cert_path",
									},
								},
								{
									SendResolved: ptr.To(true),
									From:         "some-sender",
									To:           "some-dst-2",
									Text:         "some-text",
									Smarthost:    "some:443",
									RequireTLS:   ptr.To(false),
									TLSConfig: &vmv1beta1.TLSConfig{
										CertFile: "some_cert_path",
									},
								},
								{
									SendResolved: ptr.To(true),
									From:         "some-sender",
									To:           "some-dst-3",
									Text:         "some-text",
									Smarthost:    "some:443",
									RequireTLS:   ptr.To(true),
									TLSConfig: &vmv1beta1.TLSConfig{
										CertFile: "some_cert_path",
									},
								},

								{
									SendResolved: ptr.To(true),
									From:         "other-sender",
									To:           "other-dst",
									Text:         "other-text",
									RequireTLS:   ptr.To(false),
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver:  "email",
						GroupWait: "1min",
					},
				},
			},
		},
		want: `global:
  smtp_smarthost: some:443
  time_out: 1min
route:
  receiver: blackhole
  routes:
  - matchers:
    - namespace = "default"
    group_wait: 1min
    receiver: default-base-email
    continue: true
receivers:
- name: blackhole
- name: default-base-email
  email_configs:
  - tls_config:
      cert_file: some_cert_path
    from: some-sender
    text: some-text
    to: some-dst-1
    smarthost: some:443
    send_resolved: true
  - require_tls: false
    tls_config:
      cert_file: some_cert_path
    from: some-sender
    text: some-text
    to: some-dst-2
    smarthost: some:443
    send_resolved: true
  - require_tls: true
    tls_config:
      cert_file: some_cert_path
    from: some-sender
    text: some-text
    to: some-dst-3
    smarthost: some:443
    send_resolved: true
  - require_tls: false
    from: other-sender
    text: other-text
    to: other-dst
    send_resolved: true
templates: []
`,
	})

	// complex with providers
	f(opts{
		baseCfg: []byte(`global:
 time_out: 1min
 opsgenie_api_key: some-key
templates: []
`),
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "base",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					InhibitRules: []vmv1beta1.InhibitRule{
						{
							Equal:          []string{`name = "db"`},
							SourceMatchers: []string{`job != "alertmanager"`},
						},
					},
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "email",
							EmailConfigs: []vmv1beta1.EmailConfig{
								{
									SendResolved: ptr.To(true),
									TLSConfig:    &vmv1beta1.TLSConfig{},
									From:         "some-sender",
									To:           "some-dst",
									Text:         "some-text",
									Smarthost:    "some:443",
									RequireTLS:   ptr.To(true),
								},
							},
						},
						{
							Name: "webhook",
							WebhookConfigs: []vmv1beta1.WebhookConfig{
								{
									URL: ptr.To("http://some-wh"),
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver:  "email",
						GroupWait: "1min",
						RawRoutes: []apiextensionsv1.JSON{
							mustRouteToJSON(t, vmv1beta1.SubRoute{
								Receiver: "webhook",
							}),
						},
					},
				},
			},
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "scrape",
					Namespace: "monitoring",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					InhibitRules: []vmv1beta1.InhibitRule{
						{
							Equal: []string{`name = "scrape"`},
						},
					},
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "global",
							OpsGenieConfigs: []vmv1beta1.OpsGenieConfig{
								{
									SendResolved: ptr.To(true),
									APIURL:       "https://opsgen",
									Details:      map[string]string{"msg": "critical"},
									Responders: []vmv1beta1.OpsGenieConfigResponder{
										{
											Name:     "n",
											Username: "f",
											Type:     "team",
										},
									},
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver: "global",
					},
				},
			},
		},
		want: `global:
  opsgenie_api_key: some-key
  time_out: 1min
route:
  receiver: blackhole
  routes:
  - routes:
    - receiver: default-base-webhook
    matchers:
    - namespace = "default"
    group_wait: 1min
    receiver: default-base-email
    continue: true
  - matchers:
    - namespace = "monitoring"
    receiver: monitoring-scrape-global
    continue: true
inhibit_rules:
- target_matchers:
  - namespace = "default"
  source_matchers:
  - job != "alertmanager"
  - namespace = "default"
  equal:
  - name = "db"
- target_matchers:
  - namespace = "monitoring"
  source_matchers:
  - namespace = "monitoring"
  equal:
  - name = "scrape"
receivers:
- name: blackhole
- name: default-base-email
  email_configs:
  - require_tls: true
    from: some-sender
    text: some-text
    to: some-dst
    smarthost: some:443
    send_resolved: true
- name: default-base-webhook
  webhook_configs:
  - url: http://some-wh
- name: monitoring-scrape-global
  opsgenie_configs:
  - api_url: https://opsgen
    details:
      msg: critical
    send_resolved: true
    responders:
    - name: "n"
      username: f
      type: team
templates: []
`,
	})

	// webhook ok
	f(opts{
		baseCfg: []byte(`global:
 time_out: 1min
`),
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "base",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "webhook",
							WebhookConfigs: []vmv1beta1.WebhookConfig{
								{
									SendResolved: ptr.To(true),
									URLSecret: &corev1.SecretKeySelector{
										Key: "url",
										LocalObjectReference: corev1.LocalObjectReference{
											Name: "webhook",
										},
									},
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver:  "webhook",
						GroupWait: "1min",
					},
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"url": []byte("https://webhook.example.com"),
				},
			},
		},
		want: `global:
  time_out: 1min
route:
  receiver: blackhole
  routes:
  - matchers:
    - namespace = "default"
    group_wait: 1min
    receiver: default-base-webhook
    continue: true
receivers:
- name: blackhole
- name: default-base-webhook
  webhook_configs:
  - send_resolved: true
    url: https://webhook.example.com
templates: []
`,
	})

	// slack ok
	f(opts{
		baseCfg: []byte(`global:
 time_out: 1min
`),
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "base",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "slack",
							MattermostConfigs: []vmv1beta1.MattermostConfig{
								{
									URL:          ptr.To("http://mattermost:8080"),
									SendResolved: ptr.To(true),
									Attachments: []*vmv1beta1.MattermostAttachment{{
										Text: "test",
										Fields: []vmv1beta1.MattermostField{{
											Title: "main",
											Value: "value",
											Short: true,
										}},
									}},
								},
							},
							SlackConfigs: []vmv1beta1.SlackConfig{
								{
									APIURL: &corev1.SecretKeySelector{
										Key: "url",
										LocalObjectReference: corev1.LocalObjectReference{
											Name: "slack",
										},
									},
									SendResolved:  ptr.To(true),
									UpdateMessage: ptr.To(true),
									Text:          "some-text",
									Title:         "some-title",
									LinkNames:     false,
									ThumbURL:      "some-url",
									Pretext:       "text-1",
									Username:      "some-user",
									Actions: []vmv1beta1.SlackAction{
										{
											Name: "deny",
											Type: "test",
											Text: "text-5",
											URL:  "some-url",
											ConfirmField: &vmv1beta1.SlackConfirmationField{
												Text: "confirmed",
											},
										},
									},
									Fields: []vmv1beta1.SlackField{
										{
											Short: ptr.To(true),
											Title: "fields",
											Value: "test",
										},
									},
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver:  "slack",
						GroupWait: "1min",
					},
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"url": []byte("https://slack.example.com"),
				},
			},
		},
		want: `global:
  time_out: 1min
route:
  receiver: blackhole
  routes:
  - matchers:
    - namespace = "default"
    group_wait: 1min
    receiver: default-base-slack
    continue: true
receivers:
- name: blackhole
- name: default-base-slack
  slack_configs:
  - api_url: https://slack.example.com
    send_resolved: true
    username: some-user
    pretext: text-1
    text: some-text
    title: some-title
    thumb_url: some-url
    update_message: true
    actions:
    - name: deny
      text: text-5
      url: some-url
      type: test
      confirm:
        text: confirmed
    fields:
    - value: test
      title: fields
      short: true
  mattermost_configs:
  - send_resolved: true
    webhook_url: http://mattermost:8080
    attachments:
    - text: test
      fields:
      - title: main
        value: value
        short: true
templates: []
`,
	})

	// pagerduty ok
	f(opts{
		baseCfg: []byte(`global:
 time_out: 1min
`),
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "base",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "pagerduty",
							PagerDutyConfigs: []vmv1beta1.PagerDutyConfig{
								{
									SendResolved: ptr.To(true),
									RoutingKey: &corev1.SecretKeySelector{
										Key: "some-key",
										LocalObjectReference: corev1.LocalObjectReference{
											Name: "some-secret",
										},
									},
									Class:    "some-class",
									Group:    "some-group",
									Severity: "warning",
									Images: []vmv1beta1.ImageConfig{
										{
											Href:   "http://some-href",
											Source: "http://some-source",
											Alt:    "some-alt-text",
										},
									},
									Links: []vmv1beta1.LinkConfig{
										{
											Href: "http://some-href",
											Text: "some-text",
										},
									},
									Details: map[string]string{
										"alertname":    "alert-name",
										"firing":       "alert-title",
										"instance":     "alert-instance",
										"message":      "alert-message",
										"num_firing":   "1",
										"num_resolved": "0",
										"resolved":     "alert-title",
										"summary":      "alert-summary",
									},
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver:  "pagerduty",
						GroupWait: "1min",
					},
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "some-secret", Namespace: "default"},
				Data:       map[string][]byte{"some-key": []byte(`some-value`)},
			},
		},
		want: `global:
  time_out: 1min
route:
  receiver: blackhole
  routes:
  - matchers:
    - namespace = "default"
    group_wait: 1min
    receiver: default-base-pagerduty
    continue: true
receivers:
- name: blackhole
- name: default-base-pagerduty
  pagerduty_configs:
  - routing_key: some-value
    class: some-class
    group: some-group
    severity: warning
    images:
    - href: http://some-href
      source: http://some-source
      alt: some-alt-text
    links:
    - href: http://some-href
      text: some-text
    details:
      alertname: alert-name
      firing: alert-title
      instance: alert-instance
      message: alert-message
      num_firing: "1"
      num_resolved: "0"
      resolved: alert-title
      summary: alert-summary
    send_resolved: true
templates: []
`,
	})

	// telegram ok
	f(opts{
		baseCfg: []byte(`global:
 time_out: 1min
`),
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "tg-secret",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"token": []byte("some-token"),
				},
			},
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "tg",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "telegram",
							TelegramConfigs: []vmv1beta1.TelegramConfig{
								{
									SendResolved: ptr.To(true),
									ChatID:       -1123123123125,
									BotToken: &corev1.SecretKeySelector{
										LocalObjectReference: corev1.LocalObjectReference{
											Name: "tg-secret",
										},
										Key: "token",
									},
									Message: "some-templated message",
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver:  "telegram",
						GroupWait: "1min",
					},
				},
			},
		},
		want: `global:
  time_out: 1min
route:
  receiver: blackhole
  routes:
  - matchers:
    - namespace = "default"
    group_wait: 1min
    receiver: default-tg-telegram
    continue: true
receivers:
- name: blackhole
- name: default-tg-telegram
  telegram_configs:
  - bot_token: some-token
    send_resolved: true
    chat_id: -1123123123125
    message: some-templated message
templates: []
`,
	})

	// slack bad, with invalid api_url
	f(opts{
		baseCfg: []byte(`global:
 time_out: 1min
`),
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "base",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "slack",
							SlackConfigs: []vmv1beta1.SlackConfig{
								{
									APIURL: &corev1.SecretKeySelector{
										Key: "bad_url",
										LocalObjectReference: corev1.LocalObjectReference{
											Name: "slack",
										},
									},
									SendResolved: ptr.To(true),
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver:  "slack",
						GroupWait: "1min",
					},
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"bad_url": []byte("bad_url"),
				},
			},
		},
		parseError: "invalid URL bad_url in key bad_url from secret slack: unsupported scheme \"\" for URL",
		want: `global:
  time_out: 1min
route:
  receiver: blackhole
receivers:
- name: blackhole
templates: []
`,
	})

	// telegram bad, not strict parse
	f(opts{
		baseCfg: []byte(`global:
 time_out: 1min
`),
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "tg",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "telegram",
							TelegramConfigs: []vmv1beta1.TelegramConfig{
								{
									SendResolved: ptr.To(true),
									ChatID:       125,
									BotToken: &corev1.SecretKeySelector{
										LocalObjectReference: corev1.LocalObjectReference{
											Name: "tg-secret",
										},
										Key: "token",
									},
									Message: "some-templated message",
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver:  "telegram",
						GroupWait: "1min",
					},
				},
			},
		},
		parseError: `unable to fetch secret="tg-secret", ns="default": secrets "tg-secret" not found`,
		want: `global:
  time_out: 1min
route:
  receiver: blackhole
receivers:
- name: blackhole
templates: []
`,
	})

	// jira section
	f(opts{
		baseCfg: []byte(`global:
 smtp_smarthost: some:443
 jira_api_url: "https://jira.cloud"
 time_out: 1min
`),
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "jira-api-access",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"DC_KEY":     []byte(`somekey`),
					"CLOUD_USER": []byte(`username`),
					"CLOUD_PAT":  []byte(`personal-token`),
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "connect-header",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"ch-value1": []byte(`value1`),
					"ch-value2": []byte(`value2`),
				},
			},
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "base",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "jira-dc",
							JiraConfigs: []vmv1beta1.JiraConfig{
								{
									SendResolved: ptr.To(true),
									HTTPConfig: &vmv1beta1.HTTPConfig{
										Authorization: &vmv1beta1.Authorization{
											Credentials: &corev1.SecretKeySelector{
												Key: "DC_KEY",
												LocalObjectReference: corev1.LocalObjectReference{
													Name: "jira-api-access",
												},
											},
										},
									},
									Project:   "main",
									IssueType: "BUG",
									Summary:   "must be fixed",
									Labels: []string{
										"dev",
									},
									Fields: map[string]apiextensionsv1.JSON{
										"components":        {Raw: []byte(`{"name": "Monitoring"}`)},
										"customfield_10001": {Raw: []byte(`"Random text"`)},
										"customfield_10002": {Raw: []byte(`{"value": "red"}`)},
									},
								},
							},
						},
						{
							Name: "jira-cloud",
							JiraConfigs: []vmv1beta1.JiraConfig{
								{
									SendResolved: ptr.To(true),
									HTTPConfig: &vmv1beta1.HTTPConfig{
										ProxyConfig: vmv1beta1.ProxyConfig{
											ProxyURL: "http://localhost:8080",
											ProxyConnectHeader: map[string][]corev1.SecretKeySelector{
												"test": {
													{
														Key: "ch-value1",
														LocalObjectReference: corev1.LocalObjectReference{
															Name: "connect-header",
														},
													},
													{
														Key: "ch-value2",
														LocalObjectReference: corev1.LocalObjectReference{
															Name: "connect-header",
														},
													},
												},
											},
										},
										BasicAuth: &vmv1beta1.BasicAuth{
											Username: corev1.SecretKeySelector{
												Key: "CLOUD_USER",
												LocalObjectReference: corev1.LocalObjectReference{
													Name: "jira-api-access",
												},
											},
											Password: corev1.SecretKeySelector{
												Key: "CLOUD_PAT",
												LocalObjectReference: corev1.LocalObjectReference{
													Name: "jira-api-access",
												},
											},
										},
									},
									Project:   "main",
									IssueType: "BUG",
									Summary:   "must be fixed",
									Labels: []string{
										"dev",
									},
									Fields: map[string]apiextensionsv1.JSON{
										"components":        {Raw: []byte(`{"name": "Monitoring"}`)},
										"customfield_10001": {Raw: []byte(`"Random text"`)},
										"customfield_10002": {Raw: []byte(`{"value": "red"}`)},
									},
								},
							},
						},
					},
					Route: &vmv1beta1.Route{
						Receiver:  "jira-dc",
						GroupWait: "1min",
					},
				},
			},
		},
		want: `global:
  smtp_smarthost: some:443
  jira_api_url: https://jira.cloud
  time_out: 1min
route:
  receiver: blackhole
  routes:
  - matchers:
    - namespace = "default"
    group_wait: 1min
    receiver: default-base-jira-dc
    continue: true
receivers:
- name: blackhole
- name: default-base-jira-dc
  jira_configs:
  - http_config:
      authorization:
        credentials: somekey
        type: Bearer
    send_resolved: true
    project: main
    issue_type: BUG
    summary: must be fixed
    labels:
    - dev
    fields:
      components: '{"name":"Monitoring"}'
      customfield_10001: '"Random text"'
      customfield_10002: '{"value":"red"}'
- name: default-base-jira-cloud
  jira_configs:
  - http_config:
      basic_auth:
        username: username
        password: personal-token
      proxy_url: http://localhost:8080
      proxy_connect_header:
        test:
        - value1
        - value2
    send_resolved: true
    project: main
    issue_type: BUG
    summary: must be fixed
    labels:
    - dev
    fields:
      components: '{"name":"Monitoring"}'
      customfield_10001: '"Random text"'
      customfield_10002: '{"value":"red"}'
templates: []
`,
	})

	// rocketchat section
	f(opts{
		baseCfg: []byte(`global:
 time_out: 1min
 smtp_smarthost: some:443
`),
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "rocket-access",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"ID":           []byte(`12356`),
					"SECRET_TOKEN": []byte(`token value`),
				},
			},
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "base",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Route: &vmv1beta1.Route{
						Receiver: "rocketchat",
					},
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "rocketchat",
							RocketchatConfigs: []vmv1beta1.RocketchatConfig{
								{
									TokenID: &corev1.SecretKeySelector{
										Key: "ID",
										LocalObjectReference: corev1.LocalObjectReference{
											Name: "rocket-access",
										},
									},
									Token: &corev1.SecretKeySelector{
										Key: "SECRET_TOKEN",
										LocalObjectReference: corev1.LocalObjectReference{
											Name: "rocket-access",
										},
									},
									Channel: "some-channel",
									Fields: []vmv1beta1.RocketchatAttachmentField{
										{
											Short: ptr.To(true),
											Title: "alert value",
											Value: "1",
										},
									},
									Actions: []vmv1beta1.RocketchatAttachmentAction{
										{
											Type: "action",
											Text: "some text",
											URL:  "https://example.com/action",
											Msg:  "some message",
										},
									},
								},
							},
						},
					},
				},
			},
		},
		want: `global:
  smtp_smarthost: some:443
  time_out: 1min
route:
  receiver: blackhole
  routes:
  - matchers:
    - namespace = "default"
    receiver: default-base-rocketchat
    continue: true
receivers:
- name: blackhole
- name: default-base-rocketchat
  rocketchat_configs:
  - token_id: "12356"
    token: token value
    channel: some-channel
    fields:
    - title: alert value
      value: "1"
      short: true
    actions:
    - type: action
      text,omitempty: some text
      url: https://example.com/action
      msg: some message
templates: []
`,
	})

	// incidentio
	f(opts{
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "incidentio-dev",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Route: &vmv1beta1.Route{
						Receiver: "incidentio",
					},
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "incidentio",
							IncidentioConfigs: []vmv1beta1.IncidentioConfig{
								{
									URL: "http://example.com/",
									AlertSourceToken: &corev1.SecretKeySelector{
										Key: "TOKEN",
										LocalObjectReference: corev1.LocalObjectReference{
											Name: "incidentio-access",
										},
									},
								},
							},
						},
					},
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "incidentio-access",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"TOKEN": []byte(`token value`),
				},
			},
		},
		want: `route:
  receiver: blackhole
  routes:
  - matchers:
    - namespace = "default"
    receiver: default-incidentio-dev-incidentio
    continue: true
receivers:
- name: blackhole
- name: default-incidentio-dev-incidentio
  incidentio_configs:
  - alert_source_token: token value
    url: http://example.com/
templates: []
`,
	})

	// incidentio with file-based fields
	f(opts{
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "incidentio-file",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Route: &vmv1beta1.Route{
						Receiver: "incidentio-file",
					},
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "incidentio-file",
							IncidentioConfigs: []vmv1beta1.IncidentioConfig{
								{
									URLFile:              "/etc/alertmanager/incidentio_url",
									AlertSourceTokenFile: "/etc/alertmanager/incidentio_token",
								},
							},
						},
					},
				},
			},
		},
		want: `route:
  receiver: blackhole
  routes:
  - matchers:
    - namespace = "default"
    receiver: default-incidentio-file-incidentio-file
    continue: true
receivers:
- name: blackhole
- name: default-incidentio-file-incidentio-file
  incidentio_configs:
  - alert_source_token_file: /etc/alertmanager/incidentio_token
    url_file: /etc/alertmanager/incidentio_url
templates: []
`,
	})

	// msteamsv2
	f(opts{
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "msteams-dev",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Route: &vmv1beta1.Route{
						Receiver: "mstv2",
					},
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "mstv2",
							MSTeamsV2Configs: []vmv1beta1.MSTeamsV2Config{
								{
									URL:   ptr.To("http://example.com/msteams"),
									Title: "some",
									Text:  "some alert text",
									HTTPConfig: &vmv1beta1.HTTPConfig{
										Authorization: &vmv1beta1.Authorization{
											Credentials: &corev1.SecretKeySelector{
												Key: "TOKEN",
												LocalObjectReference: corev1.LocalObjectReference{
													Name: "ms-teams-access",
												},
											},
										},
									},
								},
								{
									URLSecret: &corev1.SecretKeySelector{
										Key: "API_URL",
										LocalObjectReference: corev1.LocalObjectReference{
											Name: "ms-teams-access",
										},
									},
									Title: "team 2",
									Text:  "some other text",
								},
							},
						},
					},
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "ms-teams-access",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"TOKEN":   []byte(`token value`),
					"API_URL": []byte(`https://example.com/v2/msteamsv2`),
				},
			},
		},
		want: `route:
  receiver: blackhole
  routes:
  - matchers:
    - namespace = "default"
    receiver: default-msteams-dev-mstv2
    continue: true
receivers:
- name: blackhole
- name: default-msteams-dev-mstv2
  msteamsv2_configs:
  - http_config:
      authorization:
        credentials: token value
        type: Bearer
    webhook_url: http://example.com/msteams
    text: some alert text
    title: some
  - webhook_url: https://example.com/v2/msteamsv2
    text: some other text
    title: team 2
templates: []
`,
	})

	f(opts{
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "base",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "blackhole",
						},
					},
					Route: &vmv1beta1.Route{
						Receiver: "blackhole",
						RawRoutes: []apiextensionsv1.JSON{
							mustRouteToJSON(t, vmv1beta1.SubRoute{
								// No receiver defined; inherits from parent in alertmanager
								Matchers: []string{`namespace=~"ns1|ns2"`},
								RawRoutes: []apiextensionsv1.JSON{
									mustRouteToJSON(t, vmv1beta1.SubRoute{
										Matchers: []string{`team!~"team1"`},
									}),
								},
							}),
						},
					},
				},
			},
		},
		want: `route:
  receiver: blackhole
  routes:
  - routes:
    - routes:
      - matchers:
        - team!~"team1"
      matchers:
      - namespace=~"ns1|ns2"
    matchers:
    - namespace = "default"
    receiver: default-base-blackhole
    continue: true
receivers:
- name: blackhole
- name: default-base-blackhole
templates: []
`,
	})
}

func Test_buildConfig_RejectsUnsupportedEventRecorderVersion(t *testing.T) {
	pos := &parsedObjects{configs: build.NewChildObjects[*vmv1beta1.VMAlertmanagerConfig]("vmalertmanagerconfig", nil, nil)}

	cr := &vmv1beta1.VMAlertmanager{
		ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
		Spec: vmv1beta1.VMAlertmanagerSpec{
			CommonAppsParams: vmv1beta1.CommonAppsParams{
				Image: vmv1beta1.Image{Tag: "v0.28.0"},
			},
			EventRecorder: &vmv1beta1.VMAlertmanagerEventRecorder{StdoutOutput: true},
		},
	}
	ctx := context.TODO()
	fclient := k8stools.GetTestClientWithObjects(nil)
	ac := getAssetsCache(ctx, fclient, cr)

	_, err := pos.buildConfig(cr, []byte(`route:
  receiver: blackhole
receivers:
- name: blackhole
`), ac)
	assert.ErrorContains(t, err, "spec.eventRecorder requires alertmanager >= v0.33.0")
}

func Test_buildConfig_RejectsUnsupportedStdoutOutputVersion(t *testing.T) {
	pos := &parsedObjects{configs: build.NewChildObjects[*vmv1beta1.VMAlertmanagerConfig]("vmalertmanagerconfig", nil, nil)}

	cr := &vmv1beta1.VMAlertmanager{
		ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
		Spec: vmv1beta1.VMAlertmanagerSpec{
			CommonAppsParams: vmv1beta1.CommonAppsParams{
				Image: vmv1beta1.Image{Tag: "v0.33.0"},
			},
			EventRecorder: &vmv1beta1.VMAlertmanagerEventRecorder{StdoutOutput: true},
		},
	}
	ctx := context.TODO()
	fclient := k8stools.GetTestClientWithObjects(nil)
	ac := getAssetsCache(ctx, fclient, cr)

	_, err := pos.buildConfig(cr, []byte(`route:
  receiver: blackhole
receivers:
- name: blackhole
`), ac)
	assert.ErrorContains(t, err, "spec.eventRecorder.stdoutOutput requires alertmanager >= v0.34.0")
}

func Test_buildConfig_RejectsUnsupportedWebhookBatchVersion(t *testing.T) {
	pos := &parsedObjects{configs: build.NewChildObjects[*vmv1beta1.VMAlertmanagerConfig]("vmalertmanagerconfig", nil, nil)}

	cr := &vmv1beta1.VMAlertmanager{
		ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
		Spec: vmv1beta1.VMAlertmanagerSpec{
			CommonAppsParams: vmv1beta1.CommonAppsParams{
				Image: vmv1beta1.Image{Tag: "v0.33.0"},
			},
			EventRecorder: &vmv1beta1.VMAlertmanagerEventRecorder{
				WebhookOutputs: []vmv1beta1.VMAlertmanagerEventRecorderWebhookOutput{
					{URL: ptr.To("https://example.com/hook")},
					{URL: ptr.To("https://example.com/batch"), Batch: true},
				},
			},
		},
	}
	ctx := context.TODO()
	fclient := k8stools.GetTestClientWithObjects(nil)
	ac := getAssetsCache(ctx, fclient, cr)
	baseCfg := []byte(`route:
  receiver: blackhole
receivers:
- name: blackhole
`)

	_, err := pos.buildConfig(cr, baseCfg, ac)
	assert.ErrorContains(t, err, "spec.eventRecorder.webhookOutputs[1].batch requires alertmanager >= v0.34.0")

	cr.Spec.EventRecorder.WebhookOutputs = cr.Spec.EventRecorder.WebhookOutputs[:1]
	_, err = pos.buildConfig(cr, baseCfg, ac)
	assert.NoError(t, err)
}

func Test_buildEventRecorderConfig(t *testing.T) {
	type opts struct {
		cr                *vmv1beta1.VMAlertmanager
		predefinedObjects []runtime.Object
		want              string
		wantErr           bool
	}
	f := func(o opts) {
		t.Helper()
		ctx := context.TODO()
		fclient := k8stools.GetTestClientWithObjects(o.predefinedObjects)
		ac := getAssetsCache(ctx, fclient, o.cr)
		got, err := buildEventRecorderConfig(o.cr, ac)
		if o.wantErr {
			assert.Error(t, err)
			return
		}
		assert.NoError(t, err)
		szd, err := yaml.Marshal(got)
		assert.NoError(t, err)
		assert.Equal(t, o.want, string(szd))
	}

	// no event recorder configured
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
		},
		want: "{}\n",
	})

	// file and stdout outputs
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				EventRecorder: &vmv1beta1.VMAlertmanagerEventRecorder{
					FileOutputs: []vmv1beta1.VMAlertmanagerEventRecorderFileOutput{
						{Path: "/var/lib/alertmanager/events.jsonl"},
					},
					StdoutOutput: true,
				},
			},
		},
		want: `file_outputs:
- name: "0"
  path: /var/lib/alertmanager/events.jsonl
stdout_outputs:
- name: "0"
`,
	})

	// alertmanager older than v0.35.0 rejects output names
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				CommonAppsParams: vmv1beta1.CommonAppsParams{
					Image: vmv1beta1.Image{Tag: "v0.34.2"},
				},
				EventRecorder: &vmv1beta1.VMAlertmanagerEventRecorder{
					FileOutputs: []vmv1beta1.VMAlertmanagerEventRecorderFileOutput{
						{Path: "/var/lib/alertmanager/events.jsonl"},
					},
					WebhookOutputs: []vmv1beta1.VMAlertmanagerEventRecorderWebhookOutput{
						{URL: ptr.To("https://example.com/hook")},
					},
					KafkaOutputs: []vmv1beta1.VMAlertmanagerEventRecorderKafkaOutput{
						{Brokers: []string{"kafka:9092"}, Topic: "am-events"},
					},
					StdoutOutput: true,
				},
			},
		},
		want: `file_outputs:
- path: /var/lib/alertmanager/events.jsonl
webhook_outputs:
- url: https://example.com/hook
kafka_outputs:
- brokers:
  - kafka:9092
  topic: am-events
stdout_outputs:
- {}
`,
	})

	// webhook output with plain url and secret-backed url
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				EventRecorder: &vmv1beta1.VMAlertmanagerEventRecorder{
					WebhookOutputs: []vmv1beta1.VMAlertmanagerEventRecorderWebhookOutput{
						{
							URL:            ptr.To("https://example.com/hook"),
							Batch:          true,
							BatchMaxEvents: 50,
						},
						{
							URLSecret: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "webhook-secrets"},
								Key:                  "url",
							},
						},
					},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "webhook-secrets", Namespace: "default"},
				Data:       map[string][]byte{"url": []byte("https://secret.example.com/hook")},
			},
		},
		want: `webhook_outputs:
- name: "0"
  url: https://example.com/hook
  batch: true
  batch_max_events: 50
- name: "1"
  url: https://secret.example.com/hook
`,
	})

	// webhook output with maxRetries set to 1 (single attempt, no retries)
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				EventRecorder: &vmv1beta1.VMAlertmanagerEventRecorder{
					WebhookOutputs: []vmv1beta1.VMAlertmanagerEventRecorderWebhookOutput{
						{
							URL:        ptr.To("https://example.com/hook"),
							MaxRetries: 1,
						},
					},
				},
			},
		},
		want: `webhook_outputs:
- name: "0"
  url: https://example.com/hook
  max_retries: 1
`,
	})

	// webhook output with maxRetries set to 0: omitted, alertmanager uses its default
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				EventRecorder: &vmv1beta1.VMAlertmanagerEventRecorder{
					WebhookOutputs: []vmv1beta1.VMAlertmanagerEventRecorderWebhookOutput{
						{URL: ptr.To("https://example.com/hook")},
					},
				},
			},
		},
		want: `webhook_outputs:
- name: "0"
  url: https://example.com/hook
`,
	})

	// kafka output with TLS config resolved from a secret
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				EventRecorder: &vmv1beta1.VMAlertmanagerEventRecorder{
					KafkaOutputs: []vmv1beta1.VMAlertmanagerEventRecorderKafkaOutput{
						{
							Brokers: []string{"kafka:9092"},
							Topic:   "am-events",
							Format:  "protobuf",
							TLSConfig: &vmv1beta1.TLSClientConfig{
								CASecretRef: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "ca"},
									Key:                  "key",
								},
							},
						},
					},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "ca", Namespace: "default"},
				Data:       map[string][]byte{"key": []byte("value")},
			},
		},
		want: `kafka_outputs:
- name: "0"
  brokers:
  - kafka:9092
  topic: am-events
  format: protobuf
  tls_config:
    ca_file: /etc/alertmanager/tls_assets/default_ca_key
`,
	})

	// missing secret must surface as an error, not a silently empty value
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				EventRecorder: &vmv1beta1.VMAlertmanagerEventRecorder{
					WebhookOutputs: []vmv1beta1.VMAlertmanagerEventRecorderWebhookOutput{
						{
							URLSecret: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "missing"},
								Key:                  "url",
							},
						},
					},
				},
			},
		},
		wantErr: true,
	})
}

func Test_buildEventRecorderConfig_DoesNotMutateCRSpec(t *testing.T) {
	ctx := context.TODO()
	tlsConfig := &vmv1beta1.TLSClientConfig{
		CASecretRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "ca"},
			Key:                  "key",
		},
	}
	cr := &vmv1beta1.VMAlertmanager{
		ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
		Spec: vmv1beta1.VMAlertmanagerSpec{
			EventRecorder: &vmv1beta1.VMAlertmanagerEventRecorder{
				KafkaOutputs: []vmv1beta1.VMAlertmanagerEventRecorderKafkaOutput{
					{Brokers: []string{"kafka:9092"}, Topic: "am-events", TLSConfig: tlsConfig},
				},
			},
		},
	}
	fclient := k8stools.GetTestClientWithObjects([]runtime.Object{
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "ca", Namespace: "default"},
			Data:       map[string][]byte{"key": []byte("value")},
		},
	})
	ac := getAssetsCache(ctx, fclient, cr)

	_, err := buildEventRecorderConfig(cr, ac)
	assert.NoError(t, err)

	// the CR's own TLSConfig pointer must be untouched: it's shared with the informer
	// cache, and populating CAFile/CertFile/KeyFile in place would corrupt it for
	// every other reader of the same cached object.
	assert.Empty(t, tlsConfig.CAFile, "buildEventRecorderConfig must not mutate the CR's TLSConfig in place")
}

func TestAddConfigTemplates(t *testing.T) {
	type opts struct {
		config    string
		templates []string
		want      string
	}

	f := func(o opts) {
		t.Helper()
		var baseCfg amConfig
		assert.NoError(t, yaml.Unmarshal([]byte(o.config), &baseCfg))
		addConfigTemplates(&baseCfg, o.templates)
		data, err := yaml.Marshal(&baseCfg)
		assert.NoError(t, err)
		assert.Equal(t, o.want, string(data))
	}

	// add templates to empty config
	f(opts{
		templates: []string{"/etc/vm/templates/test/template1.tmpl"},
		want: `templates:
- /etc/vm/templates/test/template1.tmpl
`,
	})

	// add templates to config without templates
	f(opts{
		config: `global:
  resolve_timeout: 5m
route:
  receiver: webhook
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 12h
receivers:
- name: webhook
  webhook_configs:
  - url: http://localhost:30500/
`,
		templates: []string{
			"/etc/vm/templates/test/template1.tmpl",
			"/etc/vm/templates/test/template2.tmpl",
		},
		want: `global:
  resolve_timeout: 5m
route:
  receiver: webhook
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 12h
receivers:
- name: webhook
  webhook_configs:
  - url: http://localhost:30500/
templates:
- /etc/vm/templates/test/template1.tmpl
- /etc/vm/templates/test/template2.tmpl
`,
	})

	// add templates to config with templates
	f(opts{
		config: `global:
  resolve_timeout: 5m
route:
  receiver: webhook
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 12h
receivers:
- name: webhook
  webhook_configs:
  - url: http://localhost:30500/
templates:
- /etc/vm/templates/test/template1.tmpl
- /etc/vm/templates/test/template2.tmpl
`,
		templates: []string{
			"/etc/vm/templates/test/template3.tmpl",
			"/etc/vm/templates/test/template4.tmpl",
			"/etc/vm/templates/test/template0.tmpl",
		},
		want: `global:
  resolve_timeout: 5m
route:
  receiver: webhook
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 12h
receivers:
- name: webhook
  webhook_configs:
  - url: http://localhost:30500/
templates:
- /etc/vm/templates/test/template1.tmpl
- /etc/vm/templates/test/template2.tmpl
- /etc/vm/templates/test/template3.tmpl
- /etc/vm/templates/test/template4.tmpl
- /etc/vm/templates/test/template0.tmpl
`,
	})

	// add empty and duplicated templates
	f(opts{
		templates: []string{
			"",
			"/etc/vm/templates/test/template1.tmpl",
			" ",
			"/etc/vm/templates/test/template1.tmpl",
			"\t",
		},
		want: `templates:
- /etc/vm/templates/test/template1.tmpl
`,
	})

	// add empty templates list
	f(opts{
		config: `global:
  test: test`,
		templates: []string{},
		want: `global:
  test: test
templates: []
`,
	})

	// add template duplicates without path
	f(opts{
		config: `global:
  resolve_timeout: 5m
route:
  receiver: webhook
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 12h
receivers:
- name: webhook
  webhook_configs:
  - url: http://localhost:30500/
templates:
- template1.tmpl
- template2.tmpl
- /etc/vm/templates/test/template3.tmpl
`,
		templates: []string{
			"/etc/vm/templates/test/template1.tmpl",
			"/etc/vm/templates/test/template2.tmpl",
			"/etc/vm/templates/test/template0.tmpl",
		},
		want: `global:
  resolve_timeout: 5m
route:
  receiver: webhook
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 12h
receivers:
- name: webhook
  webhook_configs:
  - url: http://localhost:30500/
templates:
- /etc/vm/templates/test/template1.tmpl
- /etc/vm/templates/test/template2.tmpl
- /etc/vm/templates/test/template3.tmpl
- /etc/vm/templates/test/template0.tmpl
`,
	})
}

func Test_configBuilder_buildHTTPConfig(t *testing.T) {
	type opts struct {
		httpCfg           *vmv1beta1.HTTPConfig
		predefinedObjects []runtime.Object
		want              string
	}
	f := func(o opts) {
		t.Helper()
		testClient := k8stools.GetTestClientWithObjects(o.predefinedObjects)
		cr := &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-am",
				Namespace: "default",
			},
		}
		ac := getAssetsCache(context.Background(), testClient, cr)
		gotYAML, err := buildHTTPConfig(o.httpCfg, cr.Namespace, ac)
		assert.NoError(t, err)
		got, err := yaml.Marshal(gotYAML)
		assert.NoError(t, err)
		assert.Equalf(t, o.want, string(got), "buildHTTPConfig(%v)", o.httpCfg)
	}

	// build empty config
	f(opts{
		want: "{}\n",
	})

	// with basic auth
	f(opts{
		httpCfg: &vmv1beta1.HTTPConfig{
			BasicAuth: &vmv1beta1.BasicAuth{
				Username: corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: "secret-store",
					},
					Key: "username",
				},
				PasswordFile: "/etc/vm/secrets/password_file",
			},
		},
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "secret-store",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"username": []byte("user-1"),
				},
			},
		},
		want: `basic_auth:
  username: user-1
  password_file: /etc/vm/secrets/password_file
`,
	})

	// with tls and bearer
	f(opts{
		httpCfg: &vmv1beta1.HTTPConfig{
			BearerTokenFile: "/etc/mounted_dir/bearer_file",
			TLSConfig: &vmv1beta1.TLSConfig{
				InsecureSkipVerify: true,
				Cert: vmv1beta1.SecretOrConfigMap{
					Secret: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "secret-store",
						},
						Key: "cert",
					},
				},
				CA: vmv1beta1.SecretOrConfigMap{
					Secret: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "secret-store",
						},
						Key: "ca",
					},
				},
				KeyFile: "/etc/mounted_dir/key.pem",
			},
		},
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "secret-store",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"cert": []byte("---PEM---"),
					"ca":   []byte("---PEM-CA"),
				},
			},
		},
		want: `tls_config:
  insecure_skip_verify: true
  ca_file: /etc/alertmanager/tls_assets/default_secret-store_ca
  cert_file: /etc/alertmanager/tls_assets/default_secret-store_cert
  key_file: /etc/mounted_dir/key.pem
authorization:
  credentials_file: /etc/mounted_dir/bearer_file
`,
	})

	// with tls (configmap) and bearer
	f(opts{
		httpCfg: &vmv1beta1.HTTPConfig{
			BearerTokenSecret: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: "secret-bearer",
				},
				Key: "token",
			},
			TLSConfig: &vmv1beta1.TLSConfig{
				InsecureSkipVerify: true,
				Cert: vmv1beta1.SecretOrConfigMap{
					Secret: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "secret-store",
						},
						Key: "cert",
					},
				},
				CA: vmv1beta1.SecretOrConfigMap{
					ConfigMap: &corev1.ConfigMapKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "cm-store",
						},
						Key: "ca",
					},
				},
				KeySecret: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: "secret-store",
					},
					Key: "key",
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "secret-store",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"cert": []byte("---PEM---"),
					"key":  []byte("--KEY-PEM--"),
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "secret-bearer",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"token": []byte("secret-token"),
				},
			},
			&corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cm-store",
					Namespace: "default",
				},
				Data: map[string]string{
					"ca": "--CA-PEM--",
				},
			},
		},
		want: `tls_config:
  insecure_skip_verify: true
  ca_file: /etc/alertmanager/tls_assets/default_configmap_cm-store_ca
  cert_file: /etc/alertmanager/tls_assets/default_secret-store_cert
  key_file: /etc/alertmanager/tls_assets/default_secret-store_key
authorization:
  credentials: secret-token
`,
	})

	// with oauth2 (configmap)
	f(opts{
		predefinedObjects: []runtime.Object{
			&corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "default",
					Name:      "oauth-store",
				},
				Data: map[string]string{
					"client_id": "client-value",
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "secret-store",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"client-secret": []byte("value"),
				},
			},
		},
		httpCfg: &vmv1beta1.HTTPConfig{
			OAuth2: &vmv1beta1.OAuth2{
				TokenURL: "https://some-oauth2-proxy",
				EndpointParams: map[string]string{
					"param-1": "value1",
					"param-2": "value2",
				},
				Scopes: []string{"org", "team"},
				ClientID: vmv1beta1.SecretOrConfigMap{
					ConfigMap: &corev1.ConfigMapKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "oauth-store",
						},
						Key: "client_id",
					},
				},
				ClientSecret: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: "secret-store",
					},
					Key: "client-secret",
				},
			},
		},
		want: `oauth2:
  client_id: client-value
  client_secret: value
  scopes:
  - org
  - team
  endpoint_params:
    param-1: value1
    param-2: value2
  token_url: https://some-oauth2-proxy
`,
	})

	// with oauth2 (secret)
	f(opts{
		httpCfg: &vmv1beta1.HTTPConfig{
			OAuth2: &vmv1beta1.OAuth2{
				TokenURL: "https://some-oauth2-proxy",
				EndpointParams: map[string]string{
					"param-1": "value1",
					"param-2": "value2",
				},
				Scopes: []string{"org", "team"},
				ClientID: vmv1beta1.SecretOrConfigMap{
					Secret: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "secret-store",
						},
						Key: "client-id",
					},
				},
				ClientSecret: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: "secret-store",
					},
					Key: "client-secret",
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "secret-store",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"client-secret": []byte("value"),
					"client-id":     []byte("client-value"),
				},
			},
		},
		want: `oauth2:
  client_id: client-value
  client_secret: value
  scopes:
  - org
  - team
  endpoint_params:
    param-1: value1
    param-2: value2
  token_url: https://some-oauth2-proxy
`,
	})

	// with http_headers: literal values, a secret-backed value, and a file path
	f(opts{
		httpCfg: &vmv1beta1.HTTPConfig{
			HTTPHeaders: map[string]vmv1beta1.HTTPHeaderConfig{
				"X-Custom-Header": {
					Values: []string{"foo"},
				},
				"X-Api-Key": {
					Secrets: []corev1.SecretKeySelector{
						{
							LocalObjectReference: corev1.LocalObjectReference{
								Name: "secret-store",
							},
							Key: "api-key",
						},
					},
					Files: []string{"/etc/vm/secrets/header_file"},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "secret-store",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"api-key": []byte("secret-value"),
				},
			},
		},
		want: `http_headers:
  X-Api-Key:
    secrets:
    - secret-value
    files:
    - /etc/vm/secrets/header_file
  X-Custom-Header:
    values:
    - foo
`,
	})
}

func Test_UpdateDefaultAMConfig(t *testing.T) {
	type opts struct {
		cr                  *vmv1beta1.VMAlertmanager
		predefinedObjects   []runtime.Object
		secretMustBeMissing bool
	}

	f := func(o opts) {
		t.Helper()
		fclient := k8stools.GetTestClientWithObjects(o.predefinedObjects)
		ctx := context.TODO()

		// Create secret with alert manager config
		assert.NoError(t, CreateOrUpdateConfig(ctx, fclient, o.cr, nil))
		var amCfgs []*vmv1beta1.VMAlertmanagerConfig
		opts := &k8stools.SelectorOpts{
			SelectAll:         o.cr.Spec.SelectAllByDefault,
			ObjectSelector:    o.cr.Spec.ConfigSelector,
			NamespaceSelector: o.cr.Spec.ConfigNamespaceSelector,
			DefaultNamespace:  o.cr.Namespace,
		}
		assert.NoError(t, k8stools.VisitSelected(ctx, fclient, opts, func(ams *vmv1beta1.VMAlertmanagerConfigList) {
			for i := range ams.Items {
				item := ams.Items[i]
				amCfgs = append(amCfgs, &item)
			}
		}))
		for _, amc := range amCfgs {
			assert.Empty(t, amc.Status.Reason, "unexpected sync error")
		}

		var createdSecret corev1.Secret
		secretName := o.cr.ConfigSecretName()
		if err := fclient.Get(ctx, types.NamespacedName{Namespace: o.cr.Namespace, Name: secretName}, &createdSecret); err != nil {
			if k8serrors.IsNotFound(err) && o.secretMustBeMissing {
				return
			}
			if !assert.NoError(t, err, "secret for alertmanager not exist") {
				return
			}
		}

		// check secret config after creating
		d, ok := createdSecret.Data[alertmanagerSecretConfigKeyGz]
		assert.True(t, ok)
		var secretConfig amConfig
		data, err := build.GunzipConfig(d)
		assert.NoError(t, err)
		assert.NoError(t, yaml.Unmarshal(data, &secretConfig))
		var amc vmv1beta1.VMAlertmanagerConfig
		assert.NoError(t, fclient.Get(ctx, types.NamespacedName{Namespace: o.cr.Namespace, Name: "test-amc"}, &amc))
		// we add blachole as first route by default
		assert.Len(t, secretConfig.Receivers, len(amc.Spec.Receivers)+1)
		assert.Len(t, secretConfig.InhibitRules, len(amc.Spec.InhibitRules))
		assert.Len(t, secretConfig.Route.Routes, 1)
		assert.Len(t, secretConfig.Route.Routes[0], len(amc.Spec.Route.Routes)+2)
		// Update secret with alert manager config
		assert.NoError(t, CreateOrUpdateConfig(ctx, fclient, o.cr, nil))

		if err := fclient.Get(ctx, types.NamespacedName{Namespace: o.cr.Namespace, Name: secretName}, &createdSecret); err != nil {
			if k8serrors.IsNotFound(err) && o.secretMustBeMissing {
				return
			}
			if !assert.NoError(t, err, "secret for alertmanager not exist") {
				return
			}
		}

		// check secret config after updating
		d, ok = createdSecret.Data[alertmanagerSecretConfigKeyGz]
		assert.True(t, ok)
		data, err = build.GunzipConfig(d)
		assert.NoError(t, err)
		assert.NoError(t, yaml.Unmarshal(data, &secretConfig))
		assert.Len(t, secretConfig.Receivers, len(amc.Spec.Receivers)+1)
		assert.Len(t, secretConfig.InhibitRules, len(amc.Spec.InhibitRules))
		assert.Len(t, secretConfig.Route.Routes, 1)
		assert.Len(t, secretConfig.Route.Routes[0], len(amc.Spec.Route.Routes)+2)
	}

	// with alertmanager config support
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-am",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				ConfigSecret:       "vmalertmanager-test-am-config",
				ConfigRawYaml:      "global: {}",
				SelectAllByDefault: true,
				TracingConfig: &vmv1beta1.VMAlertmanagerTracingConfig{
					Endpoint: "http://example.com",
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "vmalertmanager-test-am-config",
					Namespace: "default",
				},
				Data: map[string][]byte{alertmanagerSecretConfigKeyGz: {}},
			},
			&vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-amc",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					InhibitRules: []vmv1beta1.InhibitRule{
						{Equal: []string{"alertname"}, SourceMatchers: []string{"severity=\"critical\""}, TargetMatchers: []string{"severity=\"warning\""}},
						{SourceMatchers: []string{"alertname=\"QuietWeeklyNotifications\""}, TargetMatchers: []string{"alert_group=\"l2ci_weekly\""}},
					},
					Route: &vmv1beta1.Route{
						GroupBy:  []string{"alertname", "l2ci_channel"},
						Receiver: "blackhole",
						RawRoutes: []apiextensionsv1.JSON{
							mustRouteToJSON(t, vmv1beta1.SubRoute{Receiver: "blackhole", Matchers: []string{"alertname=\"QuietWeeklyNotifications\""}}),
							mustRouteToJSON(t, vmv1beta1.SubRoute{Receiver: "blackhole", Matchers: []string{"alertname=\"QuietDailyNotifications\""}}),
							mustRouteToJSON(t, vmv1beta1.SubRoute{Receiver: "l2ci_receiver", Matchers: []string{"alert_group=~\"^l2ci.*\""}}),
						},
					},
					Receivers: []vmv1beta1.Receiver{
						{
							Name: "l2ci_receiver",
							WebhookConfigs: []vmv1beta1.WebhookConfig{
								{URL: ptr.To("http://notification_stub_ci1:8080")},
							},
						},
						{Name: "blackhole"},
						{
							Name: "ca_em_receiver",
							WebhookConfigs: []vmv1beta1.WebhookConfig{
								{URL: ptr.To("http://notification_stub_ci2:8080")},
							},
						},
					},
				},
			},
		},
	})
	assert.NoError(t, os.Setenv("WATCH_NAMESPACE", "default"))
}

func TestBuildWebConfig(t *testing.T) {
	type opts struct {
		cr                *vmv1beta1.VMAlertmanager
		predefinedObjects []runtime.Object
		want              string
	}
	f := func(o opts) {
		t.Helper()
		fclient := k8stools.GetTestClientWithObjects(o.predefinedObjects)
		ctx := context.TODO()
		ac := getAssetsCache(ctx, fclient, o.cr)
		c, err := buildWebServerConfigYAML(o.cr, ac)
		assert.NoError(t, err)
		assert.Equal(t, o.want, string(c))
	}

	// simple test
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "test",
				Name:      "web-cfg",
			},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				WebConfig: &vmv1beta1.VMAlertmanagerWebConfig{
					HTTPServerConfig: &vmv1beta1.VMAlertmanagerHTTPConfig{
						Headers: map[string]string{"h-1": "v-1", "h-2": "v-2"},
					},
				},
			},
		},
		want: `http_server_config:
  headers:
    h-1: v-1
    h-2: v-2
`,
	})

	// with http2 and tls files
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "test",
				Name:      "web-cfg",
			},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				GossipConfig: &vmv1beta1.VMAlertmanagerGossipConfig{
					TLSClientConfig: &vmv1beta1.TLSClientConfig{
						CAFile: "/etc/client/client_ca",
						Certs: vmv1beta1.Certs{
							CertFile: "/etc/client/cert.pem",
							KeyFile:  "/etc/client/cert.key",
						},
					},
					TLSServerConfig: &vmv1beta1.TLSServerConfig{
						ClientCAFile: "/etc/server/client_ca",
						Certs: vmv1beta1.Certs{
							CertFile: "/etc/server/cert.pem",
							KeyFile:  "/etc/server/cert.key",
						},
					},
				},
				WebConfig: &vmv1beta1.VMAlertmanagerWebConfig{
					TLSServerConfig: &vmv1beta1.TLSServerConfig{
						ClientCAFile: "/etc/server/client_ca",
						Certs: vmv1beta1.Certs{
							CertFile: "/etc/server/cert.pem",
							KeyFile:  "/etc/server/cert.key",
						},
					},
					HTTPServerConfig: &vmv1beta1.VMAlertmanagerHTTPConfig{
						HTTP2:   true,
						Headers: map[string]string{"h-1": "v-1", "h-2": "v-2"},
					},
				},
			},
		},
		want: `http_server_config:
  http2: true
  headers:
    h-1: v-1
    h-2: v-2
tls_server_config:
  client_ca_file: /etc/server/client_ca
  cert_file: /etc/server/cert.pem
  key_file: /etc/server/cert.key
`,
	})

	// http2 and tls secrets
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "test",
				Name:      "web-cfg",
			},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				WebConfig: &vmv1beta1.VMAlertmanagerWebConfig{
					TLSServerConfig: &vmv1beta1.TLSServerConfig{
						ClientCASecretRef: &corev1.SecretKeySelector{
							Key:                  "client_ca",
							LocalObjectReference: corev1.LocalObjectReference{Name: "tls-secret"},
						},
						Certs: vmv1beta1.Certs{
							CertSecretRef: &corev1.SecretKeySelector{
								Key:                  "cert",
								LocalObjectReference: corev1.LocalObjectReference{Name: "tls-secret"},
							},
							KeySecretRef: &corev1.SecretKeySelector{
								Key:                  "key",
								LocalObjectReference: corev1.LocalObjectReference{Name: "tls-secret-key"},
							},
						},
					},
					HTTPServerConfig: &vmv1beta1.VMAlertmanagerHTTPConfig{
						HTTP2:   true,
						Headers: map[string]string{"h-1": "v-1", "h-2": "v-2"},
					},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "test",
					Name:      "tls-secret",
				},
				Data: map[string][]byte{
					"client_ca": []byte(`content`),
					"cert":      []byte(`content`),
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "test",
					Name:      "tls-secret-key",
				},
				Data: map[string][]byte{
					"key": []byte(`content`),
				},
			},
		},
		want: `http_server_config:
  http2: true
  headers:
    h-1: v-1
    h-2: v-2
tls_server_config:
  client_ca_file: /etc/alertmanager/tls_assets/test_tls-secret_client_ca
  cert_file: /etc/alertmanager/tls_assets/test_tls-secret_cert
  key_file: /etc/alertmanager/tls_assets/test_tls-secret-key_key
`,
	})
}

func TestBuildGossipConfig(t *testing.T) {
	type opts struct {
		cr                *vmv1beta1.VMAlertmanager
		predefinedObjects []runtime.Object
		want              string
	}

	f := func(o opts) {
		t.Helper()
		fclient := k8stools.GetTestClientWithObjects(o.predefinedObjects)
		ctx := context.TODO()
		ac := getAssetsCache(ctx, fclient, o.cr)
		c, err := buildGossipConfigYAML(o.cr, ac)
		assert.NoError(t, err)
		assert.Equal(t, o.want, string(c))
	}

	// tls secrets
	f(opts{
		cr: &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "test",
				Name:      "web-cfg",
			},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				GossipConfig: &vmv1beta1.VMAlertmanagerGossipConfig{
					TLSClientConfig: &vmv1beta1.TLSClientConfig{
						CAFile: "/etc/client/client_ca",
						Certs: vmv1beta1.Certs{
							CertFile: "/etc/client/cert.pem",
							KeyFile:  "/etc/client/cert.key",
						},
					},
					TLSServerConfig: &vmv1beta1.TLSServerConfig{
						ClientCAFile: "/etc/server/client_ca",
						Certs: vmv1beta1.Certs{
							CertFile: "/etc/server/cert.pem",
							KeyFile:  "/etc/server/cert.key",
						},
					},
				},
			},
		},
		want: `tls_server_config:
  client_ca_file: /etc/server/client_ca
  cert_file: /etc/server/cert.pem
  key_file: /etc/server/cert.key
tls_client_config:
  ca_file: /etc/client/client_ca
  cert_file: /etc/client/cert.pem
  key_file: /etc/client/cert.key
`,
	})
}

func TestCreateOrUpdateConfig_EventRecorderOutputNames(t *testing.T) {
	type opts struct {
		tag           string
		configRawYaml string
		eventRecorder *vmv1beta1.VMAlertmanagerEventRecorder
		wantErr       string
		wantInConfig  string
		wantNoNames   bool
	}
	f := func(o opts) {
		t.Helper()
		ctx := context.TODO()
		fclient := k8stools.GetTestClientWithObjects(nil)
		cr := &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "test-am", Namespace: "default"},
			Spec: vmv1beta1.VMAlertmanagerSpec{
				CommonAppsParams: vmv1beta1.CommonAppsParams{
					Image: vmv1beta1.Image{Tag: o.tag},
				},
				ConfigRawYaml: o.configRawYaml,
				EventRecorder: o.eventRecorder,
			},
		}
		err := CreateOrUpdateConfig(ctx, fclient, cr, nil)
		if o.wantErr != "" {
			assert.ErrorContains(t, err, o.wantErr)
			return
		}
		assert.NoError(t, err)
		var secret corev1.Secret
		assert.NoError(t, fclient.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: cr.ConfigSecretName()}, &secret))
		data, err := build.GunzipConfig(secret.Data[alertmanagerSecretConfigKeyGz])
		assert.NoError(t, err)
		assert.Contains(t, string(data), o.wantInConfig)
		if o.wantNoNames {
			assert.NotContains(t, string(data), "name: \"0\"")
		}
	}
	eventRecorder := &vmv1beta1.VMAlertmanagerEventRecorder{
		FileOutputs:  []vmv1beta1.VMAlertmanagerEventRecorderFileOutput{{Path: "/tmp/events.jsonl"}},
		StdoutOutput: true,
	}

	// alertmanager v0.35.0 and newer: outputs are named
	f(opts{
		tag:           "v0.35.1",
		eventRecorder: eventRecorder,
		wantInConfig: `  file_outputs:
  - name: "0"
    path: /tmp/events.jsonl
  stdout_outputs:
  - name: "0"
`,
	})

	// alertmanager older than v0.35.0: outputs have no name
	f(opts{
		tag:           "v0.34.2",
		eventRecorder: eventRecorder,
		wantInConfig: `  file_outputs:
  - path: /tmp/events.jsonl
  stdout_outputs:
  - {}
`,
		wantNoNames: true,
	})

	// user-defined config without output names for alertmanager v0.35.0 and newer
	f(opts{
		tag: "v0.35.1",
		configRawYaml: `route:
  receiver: blackhole
receivers:
- name: blackhole
event_recorder:
  file_outputs:
  - path: /tmp/events.jsonl
`,
		wantErr: "event_recorder file output requires a name",
	})

	// user-defined config with output names for alertmanager older than v0.35.0
	f(opts{
		tag: "v0.34.2",
		configRawYaml: `route:
  receiver: blackhole
receivers:
- name: blackhole
event_recorder:
  file_outputs:
  - name: events
    path: /tmp/events.jsonl
`,
		wantErr: "event_recorder.file_outputs[0].name requires alertmanager v0.35.0 or newer",
	})
}

func TestCreateOrUpdateConfig_SecretReadError(t *testing.T) {
	type opts struct {
		// error returned for team-b secret
		getErr error
		// content of team-b secret
		apiURL     string
		wantErr    bool
		wantRoutes []string
	}
	f := func(o opts) {
		t.Helper()
		ctx := context.TODO()
		var getErr error
		fns := k8stools.GetInterceptorsWithObjects(nil)
		fns.Get = func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, getOpts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok && key.Namespace == "team-b" && getErr != nil {
				return getErr
			}
			return cl.Get(ctx, key, obj, getOpts...)
		}
		slackSecret := func(ns, apiURL string) *corev1.Secret {
			return &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "slack", Namespace: ns},
				Data:       map[string][]byte{"api_url": []byte(apiURL)},
			}
		}
		amConfig := func(ns string) *vmv1beta1.VMAlertmanagerConfig {
			return &vmv1beta1.VMAlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{Name: "alerts", Namespace: ns},
				Spec: vmv1beta1.VMAlertmanagerConfigSpec{
					Route: &vmv1beta1.Route{Receiver: "slack"},
					Receivers: []vmv1beta1.Receiver{{
						Name: "slack",
						SlackConfigs: []vmv1beta1.SlackConfig{{
							Channel: "#alerts",
							APIURL: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "slack"},
								Key:                  "api_url",
							},
						}},
					}},
				},
			}
		}
		fclient := k8stools.GetTestClientWithObjectsAndInterceptors([]runtime.Object{
			slackSecret("team-a", "https://slack.example.com/a"), amConfig("team-a"),
			slackSecret("team-b", "https://slack.example.com/b"), amConfig("team-b"),
		}, fns)
		cr := &vmv1beta1.VMAlertmanager{
			ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: "default"},
			Spec:       vmv1beta1.VMAlertmanagerSpec{SelectAllByDefault: true},
		}
		getConfig := func() string {
			t.Helper()
			var s corev1.Secret
			assert.NoError(t, fclient.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: cr.ConfigSecretName()}, &s))
			data, err := build.GunzipConfig(s.Data[alertmanagerSecretConfigKeyGz])
			assert.NoError(t, err)
			return string(data)
		}

		assert.NoError(t, CreateOrUpdateConfig(ctx, fclient, cr, nil))
		initial := getConfig()
		assert.Contains(t, initial, "receiver: team-a-alerts-slack")
		assert.Contains(t, initial, "receiver: team-b-alerts-slack")

		// change team-a secret, so the config must be rebuilt
		assert.NoError(t, fclient.Update(ctx, slackSecret("team-a", "https://slack.example.com/a-new")))
		if o.apiURL != "" {
			assert.NoError(t, fclient.Update(ctx, slackSecret("team-b", o.apiURL)))
		}
		getErr = o.getErr
		err := CreateOrUpdateConfig(ctx, fclient, cr, nil)
		if o.wantErr {
			assert.ErrorIs(t, err, o.getErr)
			assert.Equal(t, initial, getConfig())

			// config is updated as soon as the secret is available
			getErr = nil
			assert.NoError(t, CreateOrUpdateConfig(ctx, fclient, cr, nil))
		} else {
			assert.NoError(t, err)
		}
		got := getConfig()
		assert.Contains(t, got, "https://slack.example.com/a-new")
		for _, ns := range []string{"team-a", "team-b"} {
			route := fmt.Sprintf("receiver: %s-alerts-slack", ns)
			if slices.Contains(o.wantRoutes, ns) {
				assert.Contains(t, got, route)
			} else {
				assert.NotContains(t, got, route)
			}
		}
	}

	bothTeams := []string{"team-a", "team-b"}

	// config must be kept if the secret cannot be read
	f(opts{getErr: k8serrors.NewForbidden(corev1.Resource("secrets"), "slack", nil), wantErr: true, wantRoutes: bothTeams})
	f(opts{getErr: k8serrors.NewInternalError(fmt.Errorf("etcd is not available")), wantErr: true, wantRoutes: bothTeams})
	f(opts{getErr: context.DeadlineExceeded, wantErr: true, wantRoutes: bothTeams})

	// missing secret, only the object with the broken reference is skipped
	f(opts{getErr: k8serrors.NewNotFound(corev1.Resource("secrets"), "slack"), wantRoutes: []string{"team-a"}})

	// incorrect secret content, only the object with the broken reference is skipped
	f(opts{apiURL: "not-a-url", wantRoutes: []string{"team-a"}})
}
