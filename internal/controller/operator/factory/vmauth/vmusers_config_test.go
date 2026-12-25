package vmauth

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"gopkg.in/yaml.v2"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmv1 "github.com/VictoriaMetrics/operator/api/operator/v1"
	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/build"
	"github.com/VictoriaMetrics/operator/internal/controller/operator/factory/k8stools"
)

func Test_genUserCfg(t *testing.T) {

	type opts struct {
		user              *vmv1beta1.VMUser
		objURLs           map[string]string
		predefinedObjects []runtime.Object
		imageTag          string
		want              string
	}
	f := func(o opts) {
		t.Helper()
		cr := &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-auth",
				Namespace: "default",
			},
		}
		cr.Spec.Image.Tag = o.imageTag
		ctx := context.TODO()
		fclient := k8stools.GetTestClientWithObjects(o.predefinedObjects)
		ac := getAssetsCache(ctx, fclient, cr)
		got, err := genUserCfg(o.user, o.objURLs, cr, ac)
		assert.NoError(t, err)
		szd, err := yaml.Marshal(got)
		assert.NoError(t, err)
		assert.Equal(t, o.want, string(szd))
	}

	// with vmcluster crd and specific tenant suffix
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:        ptr.To("user1"),
				BearerToken: ptr.To("secret-token"),
				TargetRefs: []vmv1beta1.TargetRef{
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMCluster/vminsert",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "vminsert",
								Namespace: "monitoring",
							},
						},
						TargetPathSuffix: "/insert/1",
					},
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMCluster/vmselect",
							NamespacedName: vmv1beta1.NamespacedName{
								Namespace: "monitoring",
								Name:      "vmselect",
							},
						},
						TargetPathSuffix: "/select/1",
					},
				},
			},
		},
		objURLs: map[string]string{
			"VMCluster/vminsert/monitoring/vminsert": "http://vminsert.monitoring.svc:8481",
			"VMCluster/vmselect/monitoring/vmselect": "http://vmselect.monitoring.svc:8482",
		},
		want: `url_map:
- url_prefix:
  - http://vminsert.monitoring.svc:8481/insert/1
  src_paths:
  - /newrelic/.*
  - /opentelemetry/.*
  - /prometheus/api/v1/write
  - /prometheus/api/v1/import.*
  - /influx/.*
  - /datadog/.*
- url_prefix:
  - http://vmselect.monitoring.svc:8482/select/1
  src_paths:
  - /vmui.*
  - /vmui.*
  - /graph.*
  - /prometheus/graph.*
  - /prometheus/vmui.*
  - /prometheus/api/v1/label.*
  - /prometheus/api/v1/query.*
  - /prometheus/api/v1/rules
  - /prometheus/api/v1/alerts
  - /prometheus/api/v1/metadata
  - /prometheus/api/v1/series.*
  - /prometheus/api/v1/status.*
  - /prometheus/api/v1/export.*
  - /prometheus/federate
  - /admin/tenants
  - /api/v1/status/.*
  - /api/v1/rules
  - /internal/resetRollupResultCache
  - /prometheus/api/v1/admin/.*
  - /prometheus.*-debug
  - /prometheus/prettify-query
  - /prometheus/api/v1/notifiers
  - /prometheus/api/v1/query_exemplars
name: user1
bearer_token: secret-token
`,
	})

	// with cluster CRD and empty targetSuffix
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:        ptr.To("user1"),
				BearerToken: ptr.To("secret-token"),
				TargetRefs: []vmv1beta1.TargetRef{
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMCluster/vminsert",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "vminsert",
								Namespace: "monitoring",
							},
						},
					},
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMCluster/vmselect",
							NamespacedName: vmv1beta1.NamespacedName{
								Namespace: "monitoring",
								Name:      "vmselect",
							},
						},
						QueryArgs: []vmv1beta1.QueryArg{
							{
								Name:   "foo",
								Values: []string{"bar"},
							},
						},
					},
				},
			},
		},
		objURLs: map[string]string{
			"VMCluster/vminsert/monitoring/vminsert": "http://vminsert.monitoring.svc:8481",
			"VMCluster/vmselect/monitoring/vmselect": "http://vmselect.monitoring.svc:8482",
		},
		want: `url_map:
- url_prefix:
  - http://vminsert.monitoring.svc:8481
  src_paths:
  - /insert/.*
- url_prefix:
  - http://vmselect.monitoring.svc:8482?foo=bar
  src_paths:
  - /select/.*
  - /admin/.*
name: user1
bearer_token: secret-token
`,
	})
	// with cluster CRD and mixed targetSuffix
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:        ptr.To("user1"),
				BearerToken: ptr.To("secret-token"),
				TargetRefs: []vmv1beta1.TargetRef{
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMCluster/vminsert",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "vminsert",
								Namespace: "monitoring",
							},
						},
						Paths:            []string{"/"},
						TargetPathSuffix: "/insert/1",
					},
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMCluster/vmselect",
							NamespacedName: vmv1beta1.NamespacedName{
								Namespace: "monitoring",
								Name:      "vmselect",
							},
						},
					},
				},
			},
		},
		objURLs: map[string]string{
			"VMCluster/vminsert/monitoring/vminsert": "http://vminsert.monitoring.svc:8481",
			"VMCluster/vmselect/monitoring/vmselect": "http://vmselect.monitoring.svc:8482",
		},
		want: `url_map:
- url_prefix:
  - http://vminsert.monitoring.svc:8481/insert/1
  src_paths:
  - /.*
- url_prefix:
  - http://vmselect.monitoring.svc:8482
  src_paths:
  - /select/.*
  - /admin/.*
name: user1
bearer_token: secret-token
`,
	})

	// basic user cfg
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:     ptr.To("user1"),
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{
							URL: "http://vmselect",
						},
						Paths: []string{
							"/select/0/prometheus",
							"/select/0/graphite",
						},
					},
				},
			},
		},
		want: `url_map:
- url_prefix:
  - http://vmselect
  src_paths:
  - /select/0/prometheus
  - /select/0/graphite
name: user1
username: basic
password: pass
`,
	})

	// with crd
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:        ptr.To("user1"),
				BearerToken: ptr.To("secret-token"),
				TargetRefs: []vmv1beta1.TargetRef{
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMAgent",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "base",
								Namespace: "monitoring",
							},
						},
						Paths: []string{
							"/api/v1/write",
							"/api/v1/targets",
							"/targets",
						},
					},
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMSingle",
							NamespacedName: vmv1beta1.NamespacedName{
								Namespace: "monitoring",
								Name:      "db",
							},
						},
					},
				},
			},
		},
		objURLs: map[string]string{
			"VMAgent/monitoring/base": "http://vmagent-base.monitoring.svc:8429",
			"VMSingle/monitoring/db":  "http://vmsingle-b.monitoring.svc:8429",
		},
		want: `url_map:
- url_prefix:
  - http://vmagent-base.monitoring.svc:8429
  src_paths:
  - /api/v1/write
  - /api/v1/targets
  - /targets
- url_prefix:
  - http://vmsingle-b.monitoring.svc:8429
  src_paths:
  - /.*
name: user1
bearer_token: secret-token
`,
	})

	// with crd and custom suffix
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				BearerToken: ptr.To("secret-token"),
				TargetRefs: []vmv1beta1.TargetRef{
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMAgent",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "base",
								Namespace: "monitoring",
							},
						},
						TargetPathSuffix: "/insert/0/prometheus?extra_label=key=value",
						Paths: []string{
							"/api/v1/write",
							"/api/v1/targets",
							"/targets",
						},
						URLMapCommon: vmv1beta1.URLMapCommon{
							RequestHeaders: []string{"baz: bar"},
						},
					},
					{
						Static:           &vmv1beta1.StaticRef{URL: "http://vmcluster-remote.mydomain.com:8401"},
						TargetPathSuffix: "/insert/0/prometheus?extra_label=key=value",
						Paths: []string{
							"/",
						},
					},
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VLogs",
							NamespacedName: vmv1beta1.NamespacedName{
								Namespace: "monitoring",
								Name:      "db",
							},
						},
						Paths: []string{"/logs/v1.*"},
					},
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMSingle",
							NamespacedName: vmv1beta1.NamespacedName{
								Namespace: "monitoring",
								Name:      "db",
							},
						},
					},
				},
			},
		},
		objURLs: map[string]string{
			"VMAgent/monitoring/base": "http://vmagent-base.monitoring.svc:8429",
			"VMSingle/monitoring/db":  "http://vmsingle-b.monitoring.svc:8429",
			"VLogs/monitoring/db":     "http://vlogs-b.monitoring.svc:8482",
		},
		want: `url_map:
- url_prefix:
  - http://vmagent-base.monitoring.svc:8429/insert/0/prometheus?extra_label=key%3Dvalue
  src_paths:
  - /api/v1/write
  - /api/v1/targets
  - /targets
  headers:
  - 'baz: bar'
- url_prefix:
  - http://vmcluster-remote.mydomain.com:8401/insert/0/prometheus?extra_label=key%3Dvalue
  src_paths:
  - /.*
- url_prefix:
  - http://vlogs-b.monitoring.svc:8482
  src_paths:
  - /logs/v1.*
- url_prefix:
  - http://vmsingle-b.monitoring.svc:8429
  src_paths:
  - /.*
bearer_token: secret-token
`,
	})

	// with one target
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:        ptr.To("user1"),
				BearerToken: ptr.To("secret-token"),
				TargetRefs: []vmv1beta1.TargetRef{
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMAgent",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "base",
								Namespace: "monitoring",
							},
						},
					},
				},
			},
		},
		objURLs: map[string]string{
			"VMAgent/monitoring/base": "http://vmagent-base.monitoring.svc:8429",
			"VMSingle/monitoring/db":  "http://vmsingle-b.monitoring.svc:8429",
		},
		want: `url_prefix:
- http://vmagent-base.monitoring.svc:8429
name: user1
bearer_token: secret-token
`,
	})

	// with target headers
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:        ptr.To("user2"),
				BearerToken: ptr.To("secret-token"),
				TargetRefs: []vmv1beta1.TargetRef{
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMAgent",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "base",
								Namespace: "monitoring",
							},
						},
						URLMapCommon: vmv1beta1.URLMapCommon{
							RequestHeaders: []string{"X-Scope-OrgID: abc", "X-Scope-Team: baz"},
						},
					},
				},
			},
		},
		objURLs: map[string]string{
			"VMAgent/monitoring/base": "http://vmagent-base.monitoring.svc:8429",
			"VMSingle/monitoring/db":  "http://vmsingle-b.monitoring.svc:8429",
		},
		want: `url_prefix:
- http://vmagent-base.monitoring.svc:8429
headers:
- 'X-Scope-OrgID: abc'
- 'X-Scope-Team: baz'
name: user2
bearer_token: secret-token
`,
	})

	// with ip filters and multiple targets
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:     ptr.To("user1"),
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					IPFilters: vmv1beta1.VMUserIPFilters{
						AllowList: []string{"127.0.0.1"},
					},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{
							URL: "http://vmselect",
						},
						Paths: []string{
							"/select/0/prometheus",
							"/select/0/graphite",
						},
					},
					{
						Static: &vmv1beta1.StaticRef{
							URL: "http://vminsert",
						},
						Paths: []string{
							"/insert/0/prometheus",
						},
					},
				},
			},
		},
		want: `url_map:
- url_prefix:
  - http://vmselect
  src_paths:
  - /select/0/prometheus
  - /select/0/graphite
- url_prefix:
  - http://vminsert
  src_paths:
  - /insert/0/prometheus
name: user1
ip_filters:
  allow_list:
  - 127.0.0.1
username: basic
password: pass
`,
	})

	// with headers and max concurrent
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:     ptr.To("user1"),
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					Headers:               []string{"H1:V1", "H2:V2"},
					ResponseHeaders:       []string{"RH1:V3", "RH2:V4"},
					MaxConcurrentRequests: ptr.To(400),
					RetryStatusCodes:      []int{502, 503},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{
							URL: "http://vmselect",
						},
						Paths: []string{
							"/select/0/prometheus",
							"/select/0/graphite",
						},
						URLMapCommon: vmv1beta1.URLMapCommon{
							RequestHeaders:  []string{"H1:V2", "H2:V3"},
							ResponseHeaders: []string{"RH1:V6", "RH2:V7"},
						},
					},
					{
						Static: &vmv1beta1.StaticRef{
							URL: "http://vminsert",
						},
						Paths: []string{
							"/insert/0/prometheus",
						},
					},
				},
			},
		},
		want: `url_map:
- url_prefix:
  - http://vmselect
  src_paths:
  - /select/0/prometheus
  - /select/0/graphite
  headers:
  - H1:V2
  - H2:V3
  response_headers:
  - RH1:V6
  - RH2:V7
- url_prefix:
  - http://vminsert
  src_paths:
  - /insert/0/prometheus
name: user1
headers:
- H1:V1
- H2:V2
response_headers:
- RH1:V3
- RH2:V4
retry_status_codes:
- 502
- 503
max_concurrent_requests: 400
username: basic
password: pass
`,
	})

	// with all URLMapCommon options and tls_insecure_skip_verify
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:     ptr.To("user1"),
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					LoadBalancingPolicy:    ptr.To("first_available"),
					DropSrcPathPrefixParts: ptr.To(1),
					TLSConfig: &vmv1beta1.TLSConfig{
						InsecureSkipVerify: true,
					},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{
							URL: "http://vmselect",
						},
						Paths: []string{
							"/select/0/prometheus",
							"/select/0/graphite",
						},
						URLMapCommon: vmv1beta1.URLMapCommon{
							SrcQueryArgs:           []string{"AccountID=1", "ProjectID=2"},
							SrcHeaders:             []string{"AccountID: 1", "ProjectID: 2"},
							SrcQueryArgsMatchAll:   ptr.To(true),
							SrcHeadersMatchAll:     ptr.To(true),
							DiscoverBackendIPs:     ptr.To(true),
							RequestHeaders:         []string{"X-Scope-OrgID: abc"},
							ResponseHeaders:        []string{"RH1:V3"},
							RetryStatusCodes:       []int{502, 503},
							LoadBalancingPolicy:    ptr.To("first_available"),
							DropSrcPathPrefixParts: ptr.To(2),
						},
					},
					{
						Static: &vmv1beta1.StaticRef{
							URL: "http://vminsert",
						},
						Paths: []string{
							"/insert/0/prometheus",
						},
					},
				},
			},
		},
		want: `url_map:
- url_prefix:
  - http://vmselect
  src_paths:
  - /select/0/prometheus
  - /select/0/graphite
  discover_backend_ips: true
  src_headers:
  - 'AccountID: 1'
  - 'ProjectID: 2'
  src_query_args:
  - AccountID=1
  - ProjectID=2
  src_query_args_match_all: true
  src_headers_match_all: true
  headers:
  - 'X-Scope-OrgID: abc'
  response_headers:
  - RH1:V3
  retry_status_codes:
  - 502
  - 503
  drop_src_path_prefix_parts: 2
  load_balancing_policy: first_available
- url_prefix:
  - http://vminsert
  src_paths:
  - /insert/0/prometheus
name: user1
tls_insecure_skip_verify: true
load_balancing_policy: first_available
drop_src_path_prefix_parts: 1
username: basic
password: pass
`,
	})

	// with metric_labels
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:     ptr.To("user1"),
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				MetricLabels: map[string]string{
					"foo": "bar",
					"buz": "qux",
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://localhost:8435"},
					},
				},
			},
		},
		want: `url_prefix:
- http://localhost:8435
name: user1
metric_labels:
  buz: qux
  foo: bar
username: basic
password: pass
`,
	})

	// with vl crd refs
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Name:        ptr.To("user1"),
				BearerToken: ptr.To("secret-token"),
				TargetRefs: []vmv1beta1.TargetRef{
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VLAgent",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "collector",
								Namespace: "monitoring",
							},
						},
						Paths: []string{
							"/insert/jsonline",
						},
					},
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VLSingle",
							NamespacedName: vmv1beta1.NamespacedName{
								Namespace: "monitoring",
								Name:      "db",
							},
						},
					},
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VLCluster/vlinsert",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "main-cluster",
								Namespace: "monitoring",
							},
						},
						Paths: []string{
							"/insert/logstash",
						},
					},
					{
						CRD: &vmv1beta1.CRDRef{
							Kind: "VLCluster/vlselect",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "main-cluster",
								Namespace: "monitoring",
							},
						},
						Paths: []string{
							"/select/.*",
						},
					},
				},
			},
		},
		objURLs: map[string]string{
			"VLAgent/monitoring/collector":                "http://vlagent-base.monitoring.svc:9429",
			"VLSingle/monitoring/db":                      "http://vlsingle-db.monitoring.svc:9428",
			"VLCluster/vlinsert/monitoring/main-cluster":  "http://vlinsert-main-cluster.monitoring.svc:9401",
			"VLCluster/vlselect/monitoring/main-cluster":  "http://vlselect-main-cluster.monitoring.svc:9401",
			"VLCluster/vlstorage/monitoring/main-cluster": "http://vlstorage-main-cluster.monitoring.svc:9401",
		},
		want: `url_map:
- url_prefix:
  - http://vlagent-base.monitoring.svc:9429
  src_paths:
  - /insert/jsonline
- url_prefix:
  - http://vlsingle-db.monitoring.svc:9428
  src_paths:
  - /.*
- url_prefix:
  - http://vlinsert-main-cluster.monitoring.svc:9401
  src_paths:
  - /insert/logstash
- url_prefix:
  - http://vlselect-main-cluster.monitoring.svc:9401
  src_paths:
  - /select/.*
name: user1
bearer_token: secret-token
`,
	})

	// access_log enabled with no filters
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					AccessLog: &vmv1beta1.VMUserAccessLog{},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
access_log: {}
username: basic
password: pass
`,
	})

	// access_log with skip_status_codes filter
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					AccessLog: &vmv1beta1.VMUserAccessLog{
						Filters: &vmv1beta1.VMUserAccessLogFilters{
							SkipStatusCodes: []int{200, 204},
						},
					},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
access_log:
  filters:
    skip_status_codes:
    - 200
    - 204
username: basic
password: pass
`,
	})

	// access_log with headers
	f(opts{
		imageTag: "v1.153.0",
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					AccessLog: &vmv1beta1.VMUserAccessLog{
						Filters: &vmv1beta1.VMUserAccessLogFilters{
							SkipStatusCodes: []int{200},
						},
						Headers: []string{"X-Forwarded-Email", "AccountID"},
					},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
access_log:
  filters:
    skip_status_codes:
    - 200
  headers:
  - X-Forwarded-Email
  - AccountID
username: basic
password: pass
`,
	})

	// access_log headers with enterprise tag suffix
	f(opts{
		imageTag: "v1.154.1-enterprise",
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					AccessLog: &vmv1beta1.VMUserAccessLog{Headers: []string{"X-Forwarded-Email"}},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
access_log:
  headers:
  - X-Forwarded-Email
username: basic
password: pass
`,
	})

	// access_log headers kept for a digest-pinned tag
	f(opts{
		imageTag: "v1.154.0@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					AccessLog: &vmv1beta1.VMUserAccessLog{Headers: []string{"X-Forwarded-Email"}},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
access_log:
  headers:
  - X-Forwarded-Email
username: basic
password: pass
`,
	})

	// access_log headers kept for the FIPS build of the first supporting version
	f(opts{
		imageTag: "v1.153.0-enterprise-fips",
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					AccessLog: &vmv1beta1.VMUserAccessLog{Headers: []string{"X-Forwarded-Email"}},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
access_log:
  headers:
  - X-Forwarded-Email
username: basic
password: pass
`,
	})

	// access_log headers kept for a release candidate of the first supporting version
	f(opts{
		imageTag: "v1.153.0-rc0",
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					AccessLog: &vmv1beta1.VMUserAccessLog{Headers: []string{"X-Forwarded-Email"}},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
access_log:
  headers:
  - X-Forwarded-Email
username: basic
password: pass
`,
	})

	// access_log headers kept for a tag that is not a version
	f(opts{
		imageTag: "latest",
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					AccessLog: &vmv1beta1.VMUserAccessLog{Headers: []string{"X-Forwarded-Email"}},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
access_log:
  headers:
  - X-Forwarded-Email
username: basic
password: pass
`,
	})

	// access_log headers dropped for vmauth older than v1.153.0
	f(opts{
		imageTag: "v1.152.0",
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				Username: ptr.To("basic"),
				Password: ptr.To("pass"),
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					AccessLog: &vmv1beta1.VMUserAccessLog{
						Filters: &vmv1beta1.VMUserAccessLogFilters{SkipStatusCodes: []int{200}},
						Headers: []string{"X-Forwarded-Email"},
					},
				},
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
access_log:
  filters:
    skip_status_codes:
    - 200
username: basic
password: pass
`,
	})

	// jwt with empty defaultVMAccessClaim opts in tokens without a vm_access claim
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
				JWT: &vmv1beta1.VMUserJWT{
					OIDC: &vmv1beta1.VMUserOIDC{
						Issuer: "https://idp.example.com",
					},
					MatchClaims: map[string]string{
						"sub": "admin",
					},
					DefaultVMAccessClaim: &vmv1beta1.VMAccessClaim{},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
jwt:
  match_claims:
    sub: admin
  oidc:
    issuer: https://idp.example.com
  default_vm_access_claim: {}
`,
	})

	// jwt with populated defaultVMAccessClaim
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
				JWT: &vmv1beta1.VMUserJWT{
					DefaultVMAccessClaim: &vmv1beta1.VMAccessClaim{
						MetricsAccountID:    ptr.To(uint32(10)),
						MetricsProjectID:    ptr.To(uint32(20)),
						MetricsExtraFilters: []string{`{instance="sandbox"}`},
						MetricsExtraLabels:  []string{"team=dev"},
					},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
jwt:
  default_vm_access_claim:
    metrics_account_id: 10
    metrics_project_id: 20
    metrics_extra_filters:
    - '{instance="sandbox"}'
    metrics_extra_labels:
    - team=dev
`,
	})

	// jwt with explicitly zeroed defaultVMAccessClaim
	// zero is a valid tenant id, it must be rendered instead of being omitted
	f(opts{
		user: &vmv1beta1.VMUser{
			Spec: vmv1beta1.VMUserSpec{
				TargetRefs: []vmv1beta1.TargetRef{
					{
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect"},
						Paths:  []string{"/.*"},
					},
				},
				JWT: &vmv1beta1.VMUserJWT{
					DefaultVMAccessClaim: &vmv1beta1.VMAccessClaim{
						MetricsAccountID: ptr.To(uint32(0)),
						LogsAccountID:    ptr.To(uint32(0)),
					},
				},
			},
		},
		want: `url_prefix:
- http://vmselect
jwt:
  default_vm_access_claim:
    metrics_account_id: 0
    logs_account_id: 0
`,
	})
}

func Test_genPassword(t *testing.T) {
	f := func() {
		t.Helper()
		got1, err := genPassword()
		assert.NoError(t, err)
		got2, err := genPassword()
		assert.NoError(t, err)
		assert.NotEqual(t, got1, got2)
	}

	// simple test
	f()
}

func Test_selectVMUserSecrets(t *testing.T) {
	type opts struct {
		wantToCreateSecrets []string
		wantToUpdateSecrets []string
		predefinedObjects   []runtime.Object
	}
	f := func(o opts) {
		t.Helper()
		ctx := context.TODO()
		testClient := k8stools.GetTestClientWithObjects(o.predefinedObjects)
		cr := &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				UserNamespaceSelector: &metav1.LabelSelector{},
			},
		}
		pos, err := selectUsers(ctx, testClient, cr)
		assert.NoError(t, err)
		ac := getAssetsCache(ctx, testClient, cr)
		got, got1, err := pos.addAuthCredentialsBuildSecrets(ac)
		assert.NoError(t, err)
		secretFound := func(src []*corev1.Secret, wantName string) bool {
			for i := range src {
				s := src[i]
				if s.Name == wantName {
					return true
				}
			}
			return false
		}
		joinSecretNames := func(src []*corev1.Secret) string {
			var dst strings.Builder
			for _, s := range src {
				dst.WriteString(s.Name)
				dst.WriteString(",")
			}
			return dst.String()
		}
		assert.Equal(t, len(o.wantToCreateSecrets), len(got), "not expected count of want and got to create secrets, got=%q", joinSecretNames(got))
		assert.Equal(t, len(o.wantToUpdateSecrets), len(got1), "not expected count of want and got to update secrets, got=%q", joinSecretNames(got1))
		for _, wantCreateName := range o.wantToCreateSecrets {
			assert.True(t, secretFound(got, wantCreateName), "wanted secret name: %s not found at toCreateSecrets", wantCreateName)
		}
		for _, wantExistName := range o.wantToUpdateSecrets {
			assert.True(t, secretFound(got1, wantExistName), "wanted secret name: %s not found at existSecrets", wantExistName)
		}
	}

	// want 1 updateSecret
	f(opts{
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "exist",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{BearerToken: ptr.To("some-bearer")},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "not-exist",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{BearerToken: ptr.To("some-bearer-1")},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "vmuser-exist", Namespace: "default"},
			},
		},
		wantToUpdateSecrets: []string{"vmuser-exist"},
		wantToCreateSecrets: []string{"vmuser-not-exist"},
	})

	// want 1 updateSecret
	f(opts{
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "must-not-exist",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken:           ptr.To("some-bearer"),
					DisableSecretCreation: true,
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "not-exists-must-create",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{BearerToken: ptr.To("some-bearer")},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "exists",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{BearerToken: ptr.To("some-bearer")},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "vmuser-exists",
					Namespace: "default",
				},
			},
		},
		wantToUpdateSecrets: []string{"vmuser-exists"},
		wantToCreateSecrets: []string{"vmuser-not-exists-must-create"},
	})

	// want nothing
	f(opts{
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "exist-with-generated",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					GeneratePassword: true,
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "exist-hardcoded",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "vmuser-exist-with-generated", Namespace: "default"},
				Data:       map[string][]byte{"username": []byte(`vmuser-exist-with-generated`), "password": []byte(`generated`)},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "vmuser-exist-hardcoded", Namespace: "default"},
				Data:       map[string][]byte{"bearerToken": []byte(`some-bearer`)},
			},
		},
	})

	// update secret value
	f(opts{
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "exist-with-generated",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					GeneratePassword: true,
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "exist-to-update",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{Password: ptr.To("some-new-password"), Username: ptr.To("some-user")},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "vmuser-exist-with-generated", Namespace: "default"},
				Data:       map[string][]byte{"password": []byte(`generated`)},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "vmuser-exist-to-update", Namespace: "default"},
				Data:       map[string][]byte{"password": []byte(`some-old-password`), "username": []byte(`some-user`)},
			},
		},
		wantToUpdateSecrets: []string{"vmuser-exist-to-update"},
	})
}

func Test_buildConfig(t *testing.T) {
	type opts struct {
		cr                *vmv1beta1.VMAuth
		want              string
		predefinedObjects []runtime.Object
	}
	f := func(o opts) {
		t.Helper()
		ctx := context.TODO()
		rand.Shuffle(len(o.predefinedObjects), func(i, j int) {
			o.predefinedObjects[i], o.predefinedObjects[j] = o.predefinedObjects[j], o.predefinedObjects[i]
		})
		testClient := k8stools.GetTestClientWithObjects(o.predefinedObjects)
		// fetch exist users for vmauth.
		pos, err := selectUsers(ctx, testClient, o.cr)
		assert.NoError(t, err)
		ac := getAssetsCache(ctx, testClient, o.cr)

		got, err := pos.buildConfig(ctx, testClient, o.cr, ac)
		assert.NoError(t, err)
		if !assert.Equal(t, o.want, string(got)) {
			return
		}
		// fetch exist users for vmauth.
		pos, err = selectUsers(ctx, testClient, o.cr)
		assert.NoError(t, err)
		got2, err := pos.buildConfig(ctx, testClient, o.cr, ac)
		assert.NoError(t, err)
		assert.Equal(t, o.want, string(got2))
	}

	// default match_all, skip only user without list
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-auth",
				Namespace: "monitoring",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
				DefaultTargetRefs: []vmv1beta1.TargetRef{
					{
						Name:   "tenant",
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect:8481"},
						Paths:  []string{"/select/.+"},
						URLMapCommon: vmv1beta1.URLMapCommon{
							SrcHeadersMatchAll: ptr.To(true),
						},
					},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "bad",
					Namespace: "monitoring",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bad-token"),
					TargetRefs: []vmv1beta1.TargetRef{
						{Name: "tenant"},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "ok",
					Namespace: "monitoring",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("ok-token"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Name: "tenant",
							URLMapCommon: vmv1beta1.URLMapCommon{
								SrcHeaders: []string{"AccountID: 1", "ProjectID: 2"},
							},
						},
					},
				},
			},
		},
		want: `users:
- url_map:
  - url_prefix:
    - http://vmselect:8481
    src_paths:
    - /select/.+
    src_headers:
    - 'AccountID: 1'
    - 'ProjectID: 2'
    src_headers_match_all: true
  bearer_token: ok-token
`,
	})

	// named ref false overrides default match_all
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-auth",
				Namespace: "monitoring",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
				DefaultTargetRefs: []vmv1beta1.TargetRef{
					{
						Name:   "tenant",
						Static: &vmv1beta1.StaticRef{URL: "http://vmselect:8481"},
						Paths:  []string{"/select/.+"},
						URLMapCommon: vmv1beta1.URLMapCommon{
							SrcHeaders:           []string{"AccountID: 1", "ProjectID: 2"},
							SrcHeadersMatchAll:   ptr.To(true),
							SrcQueryArgs:         []string{"AccountID=1", "ProjectID=2"},
							SrcQueryArgsMatchAll: ptr.To(true),
						},
					},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "any",
					Namespace: "monitoring",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("any-token"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Name: "tenant",
							URLMapCommon: vmv1beta1.URLMapCommon{
								SrcHeadersMatchAll:   ptr.To(false),
								SrcQueryArgsMatchAll: ptr.To(false),
							},
						},
					},
				},
			},
		},
		want: `users:
- url_map:
  - url_prefix:
    - http://vmselect:8481
    src_paths:
    - /select/.+
    src_headers:
    - 'AccountID: 1'
    - 'ProjectID: 2'
    src_query_args:
    - AccountID=1
    - ProjectID=2
  bearer_token: any-token
`,
	})

	// with default target refs
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-auth",
				Namespace: "monitoring",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
				DefaultTargetRefs: []vmv1beta1.TargetRef{
					{
						Name: "write",
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMAgent",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "cache",
								Namespace: "monitoring",
							},
						},
						Paths: []string{"/insert/.+", "/api/v1/write"},
						URLMapCommon: vmv1beta1.URLMapCommon{
							RetryStatusCodes:    []int{500, 502, 503},
							LoadBalancingPolicy: ptr.To("first_available"),
						},
					},
					{
						Name: "read",
						CRD: &vmv1beta1.CRDRef{
							Kind: "VMCluster/vmselect",
							NamespacedName: vmv1beta1.NamespacedName{
								Name:      "cluster",
								Namespace: "monitoring",
							},
						},
						Paths: []string{"/select/.+", "/admin/tenants"},
						URLMapCommon: vmv1beta1.URLMapCommon{
							RetryStatusCodes:    []int{500, 502, 503},
							LoadBalancingPolicy: ptr.To("first_available"),
						},
					},
				},
				UnauthorizedUserAccessSpec: &vmv1beta1.VMAuthUnauthorizedUserAccessSpec{
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Name: "write",
							URLMapCommon: vmv1beta1.URLMapCommon{
								LoadBalancingPolicy: ptr.To("least_loaded"),
							},
						},
						{
							Name: "read",
							URLMapCommon: vmv1beta1.URLMapCommon{
								LoadBalancingPolicy: ptr.To("least_loaded"),
							},
						},
						{
							Static: &vmv1beta1.StaticRef{
								URLs: []string{
									"http://vmagent-cache-az-1:8429",
									"http://vmagent-cache-az-2:8429",
								},
							},
							TargetPathSuffix: "/insert/2",
							Paths: []string{
								"/vmagent",
								"/vmagent/.*",
							},
							URLMapCommon: vmv1beta1.URLMapCommon{
								RequestHeaders:         []string{"baz: bar"},
								RetryStatusCodes:       []int{500, 502, 503},
								LoadBalancingPolicy:    ptr.To("least_loaded"),
								DropSrcPathPrefixParts: ptr.To(1),
							},
						},
					},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMCluster{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cluster",
					Namespace: "monitoring",
				},
				Spec: vmv1beta1.VMClusterSpec{
					VMSelect: &vmv1beta1.VMSelect{},
					VMInsert: &vmv1beta1.VMInsert{},
				},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cache",
					Namespace: "monitoring",
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-1",
					Namespace: "monitoring",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("secret-token"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Name:             "write",
							TargetPathSuffix: "/insert/1",
						},
						{
							Name:             "read",
							TargetPathSuffix: "/select/1",
						},
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMCluster/vminsert",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "cluster",
									Namespace: "monitoring",
								},
							},
							TargetPathSuffix: "/insert/2",
						},
					},
				},
			},
		},
		want: `users:
- url_map:
  - url_prefix:
    - http://vmagent-cache.monitoring.svc:8429/insert/1
    src_paths:
    - /insert/.+
    - /api/v1/write
    retry_status_codes:
    - 500
    - 502
    - 503
    load_balancing_policy: first_available
  - url_prefix:
    - http://vmselect-cluster.monitoring.svc:8481/select/1
    src_paths:
    - /select/.+
    - /admin/tenants
    retry_status_codes:
    - 500
    - 502
    - 503
    load_balancing_policy: first_available
  - url_prefix:
    - http://vminsert-cluster.monitoring.svc:8480/insert/2
    src_paths:
    - /newrelic/.*
    - /opentelemetry/.*
    - /prometheus/api/v1/write
    - /prometheus/api/v1/import.*
    - /influx/.*
    - /datadog/.*
  name: user1
  bearer_token: secret-token
unauthorized_user:
  url_map:
  - url_prefix:
    - http://vmagent-cache.monitoring.svc:8429
    src_paths:
    - /insert/.+
    - /api/v1/write
    retry_status_codes:
    - 500
    - 502
    - 503
    load_balancing_policy: least_loaded
  - url_prefix:
    - http://vmselect-cluster.monitoring.svc:8481
    src_paths:
    - /select/.+
    - /admin/tenants
    retry_status_codes:
    - 500
    - 502
    - 503
    load_balancing_policy: least_loaded
  - url_prefix:
    - http://vmagent-cache-az-1:8429/insert/2
    - http://vmagent-cache-az-2:8429/insert/2
    src_paths:
    - /vmagent
    - /vmagent/.*
    headers:
    - 'baz: bar'
    retry_status_codes:
    - 500
    - 502
    - 503
    drop_src_path_prefix_parts: 1
    load_balancing_policy: least_loaded
`,
	})

	// simple cfg
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-1",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-2",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-token-2"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-3",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-token-3"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VLSingle",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-4",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-token-4"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VTCluster/vtselect",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1.VTCluster{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
				Spec: vmv1.VTClusterSpec{
					Select: &vmv1.VTSelect{},
				},
			},
			&vmv1.VLSingle{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
		},
		want: `users:
- url_prefix:
  - http://some-static
  name: user1
  bearer_token: bearer
- url_prefix:
  - http://vmagent-test.default.svc:8429
  bearer_token: bearer-token-2
- url_prefix:
  - http://vlsingle-test.default.svc:9428
  bearer_token: bearer-token-3
- url_prefix:
  - http://vtselect-test.default.svc:10471
  bearer_token: bearer-token-4
`,
	})

	// simple cfg with duplicated users
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "user-1",
					Namespace:         "default",
					CreationTimestamp: metav1.Time{Time: time.Unix(123, 0)},
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "user-1-duplicate",
					Namespace:         "default",
					CreationTimestamp: metav1.Time{Time: time.Unix(150, 0)},
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-2",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-token-2"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
		},
		want: `users:
- url_prefix:
  - http://some-static
  name: user1
  bearer_token: bearer
- url_prefix:
  - http://vmagent-test.default.svc:8429
  bearer_token: bearer-token-2
`,
	})

	// same username with different passwords at passwordRef, both users must be kept
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "client-a",
					Namespace:         "default",
					CreationTimestamp: metav1.Time{Time: time.Unix(123, 0)},
				},
				Spec: vmv1beta1.VMUserSpec{
					Username: ptr.To("client"),
					PasswordRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "client-a"},
						Key:                  "password",
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://client-a"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "client-b",
					Namespace:         "default",
					CreationTimestamp: metav1.Time{Time: time.Unix(150, 0)},
				},
				Spec: vmv1beta1.VMUserSpec{
					Username: ptr.To("client"),
					PasswordRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "client-b"},
						Key:                  "password",
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://client-b"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "client-a", Namespace: "default"},
				Data:       map[string][]byte{"password": []byte("old-pass")},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "client-b", Namespace: "default"},
				Data:       map[string][]byte{"password": []byte("new-pass")},
			},
		},
		want: `users:
- url_prefix:
  - http://client-a
  username: client
  password: old-pass
- url_prefix:
  - http://client-b
  username: client
  password: new-pass
`,
	})

	// same username and different secrets with the same password at passwordRef, only the oldest user must be kept
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "client-a",
					Namespace:         "default",
					CreationTimestamp: metav1.Time{Time: time.Unix(123, 0)},
				},
				Spec: vmv1beta1.VMUserSpec{
					Username: ptr.To("client"),
					PasswordRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "client-a"},
						Key:                  "password",
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://client-a"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "client-b",
					Namespace:         "default",
					CreationTimestamp: metav1.Time{Time: time.Unix(150, 0)},
				},
				Spec: vmv1beta1.VMUserSpec{
					Username: ptr.To("client"),
					PasswordRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "client-b"},
						Key:                  "password",
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://client-b"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "client-a", Namespace: "default"},
				Data:       map[string][]byte{"password": []byte("same-pass")},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "client-b", Namespace: "default"},
				Data:       map[string][]byte{"password": []byte("same-pass")},
			},
		},
		want: `users:
- url_prefix:
  - http://client-a
  username: client
  password: same-pass
`,
	})

	// same username and the same passwordRef, only the oldest user must be kept
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "client-a",
					Namespace:         "default",
					CreationTimestamp: metav1.Time{Time: time.Unix(123, 0)},
				},
				Spec: vmv1beta1.VMUserSpec{
					Username: ptr.To("client"),
					PasswordRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "client"},
						Key:                  "password",
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://client-a"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "client-b",
					Namespace:         "default",
					CreationTimestamp: metav1.Time{Time: time.Unix(150, 0)},
				},
				Spec: vmv1beta1.VMUserSpec{
					Username: ptr.To("client"),
					PasswordRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "client"},
						Key:                  "password",
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://client-b"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "client", Namespace: "default"},
				Data:       map[string][]byte{"password": []byte("pass")},
			},
		},
		want: `users:
- url_prefix:
  - http://client-a
  username: client
  password: pass
`,
	})

	// with targetRef basicauth secret refs and headers
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{SelectAllByDefault: true},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-1",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:     ptr.To("user-1"),
					Username: ptr.To("some-user"),
					PasswordRef: &corev1.SecretKeySelector{
						Key: "password",
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "generated-secret",
						},
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
							URLMapCommon: vmv1beta1.URLMapCommon{
								RequestHeaders: []string{"baz: bar"},
							},
							TargetRefBasicAuth: &vmv1beta1.TargetRefBasicAuth{
								Username: corev1.SecretKeySelector{
									Key: "username",
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "backend-auth-secret",
									},
								},
								Password: corev1.SecretKeySelector{
									Key: "password",
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "backend-auth-secret",
									},
								},
							},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-22",
					Namespace: "monitoring",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name: ptr.To("user-22"),
					JWT: &vmv1beta1.VMUserJWT{
						SkipVerify: true,
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: nil,
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-25",
					Namespace: "monitoring",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name: ptr.To("user-25"),
					JWT: &vmv1beta1.VMUserJWT{
						MatchClaims: map[string]string{
							"test": "test",
						},
						OIDC: &vmv1beta1.VMUserOIDC{
							Issuer: "http://test",
						},
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: nil,
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-23",
					Namespace: "monitoring",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name: ptr.To("user-23"),
					JWT:  &vmv1beta1.VMUserJWT{},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: nil,
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-24",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name: ptr.To("user-24"),
					JWT: &vmv1beta1.VMUserJWT{
						PublicKeys: []string{"testkey"},
						PublicKeyRefs: []corev1.SecretKeySelector{{
							Key: "password",
							LocalObjectReference: corev1.LocalObjectReference{
								Name: "backend-auth-secret",
							},
						}},
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: nil,
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-15",
					Namespace: "monitoring",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user-15"),
					BearerToken: ptr.To("bearer-token-10"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: nil,
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "generated-secret",
					Namespace: "default",
				},
				Data: map[string][]byte{"password": []byte(`generated-password`), "token": []byte(`some-bearer-token`)},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "backend-auth-secret",
					Namespace: "default",
				},
				Data: map[string][]byte{"password": []byte(`pass`), "username": []byte(`user`)},
			},
		},
		want: `users:
- url_prefix:
  - http://some-static
  headers:
  - 'baz: bar'
  - 'Authorization: Basic dXNlcjpwYXNz'
  name: user-1
  username: some-user
  password: generated-password
- url_prefix:
  - http://vmagent-test.default.svc:8429
  name: user-24
  jwt:
    public_keys:
    - testkey
    - pass
- url_prefix:
  - http://vmagent-test.default.svc:8429
  name: user-15
  bearer_token: bearer-token-10
- url_prefix:
  - http://vmagent-test.default.svc:8429
  name: user-22
  jwt:
    skip_verify: true
- url_prefix:
  - http://vmagent-test.default.svc:8429
  name: user-25
  jwt:
    match_claims:
      test: test
    oidc:
      issuer: http://test
`,
	})

	// with secret refs
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{SelectAllByDefault: true},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-1",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user-1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-2",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user-2"),
					BearerToken: ptr.To("bearer-token-2"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-5",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:     ptr.To("user-5"),
					Username: ptr.To("some-user"),
					PasswordRef: &corev1.SecretKeySelector{
						Key: "password",
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "generated-secret",
						},
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-10",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name: ptr.To("user-10"),
					TokenRef: &corev1.SecretKeySelector{
						Key: "token",
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "generated-secret",
						},
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "generated-secret",
					Namespace: "default",
				},
				Data: map[string][]byte{"password": []byte(`generated-password`), "token": []byte(`some-bearer-token`)},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
		},
		want: `users:
- url_prefix:
  - http://some-static
  name: user-1
  bearer_token: bearer
- url_prefix:
  - http://vmagent-test.default.svc:8429
  name: user-10
  bearer_token: some-bearer-token
- url_prefix:
  - http://vmagent-test.default.svc:8429
  name: user-2
  bearer_token: bearer-token-2
- url_prefix:
  - http://vmagent-test.default.svc:8429
  name: user-5
  username: some-user
  password: generated-password
`,
	})

	// default cfg with empty selectors
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-1",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user-1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-2",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user-2"),
					BearerToken: ptr.To("bearer-token-2"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
		},
		want: `{}
`,
	})

	// vmauth ns selector
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{SelectAllByDefault: false, UserNamespaceSelector: &metav1.LabelSelector{}},
		},
		predefinedObjects: []runtime.Object{
			&corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{Name: "default"},
			},
			&corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{Name: "monitoring"},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-11",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user-11"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static-15"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-15",
					Namespace: "monitoring",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user-15"),
					BearerToken: ptr.To("bearer-token-10"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: nil,
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
							Hosts: []string{"host.com"},
							URLMapCommon: vmv1beta1.URLMapCommon{
								// src_* options are dropped for the single default route
								SrcQueryArgs:         []string{"AccountID=1", "ProjectID=2"},
								SrcHeaders:           []string{"AccountID: 1", "ProjectID: 2"},
								SrcQueryArgsMatchAll: ptr.To(true),
								SrcHeadersMatchAll:   ptr.To(true),
								DiscoverBackendIPs:   ptr.To(true),
								RequestHeaders:       []string{"X-Scope-OrgID: abc"},
								ResponseHeaders:      []string{"X-Server-Hostname: a"},
								RetryStatusCodes:     []int{500, 502},
								LoadBalancingPolicy:  ptr.To("first_available"),
							},
							TargetPathSuffix: "/prometheus?extra_label=key=value",
						},
					},
					VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
						DefaultURLs: []string{"https://default1:8888/unsupported_url_handler", "https://default2:8888/unsupported_url_handler"},
						TLSConfig: &vmv1beta1.TLSConfig{
							CA: vmv1beta1.SecretOrConfigMap{
								Secret: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "secret-store",
									},
									Key: "ca",
								},
							},
							Cert: vmv1beta1.SecretOrConfigMap{
								Secret: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "secret-store",
									},
									Key: "cert",
								},
							},
							KeyFile:            "/path/to/tls/key",
							ServerName:         "foo.bar.com",
							InsecureSkipVerify: true,
						},
						IPFilters: vmv1beta1.VMUserIPFilters{
							AllowList: []string{"10.0.0.0/24", "1.2.3.4"},
							DenyList:  []string{"10.0.0.42"},
						},
						MaxConcurrentRequests: ptr.To(180),
					},
				},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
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
		want: `users:
- url_prefix:
  - http://some-static-15
  name: user-11
  bearer_token: bearer
- url_prefix:
  - http://vmagent-test.default.svc:8429/prometheus?extra_label=key%3Dvalue
  headers:
  - 'X-Scope-OrgID: abc'
  response_headers:
  - 'X-Server-Hostname: a'
  discover_backend_ips: true
  retry_status_codes:
  - 500
  - 502
  load_balancing_policy: first_available
  name: user-15
  default_url:
  - https://default1:8888/unsupported_url_handler
  - https://default2:8888/unsupported_url_handler
  tls_insecure_skip_verify: true
  tls_ca_file: /opt/vmauth/config/default_secret-store_ca
  tls_cert_file: /opt/vmauth/config/default_secret-store_cert
  tls_key_file: /path/to/tls/key
  tls_server_name: foo.bar.com
  ip_filters:
    allow_list:
    - 10.0.0.0/24
    - 1.2.3.4
    deny_list:
    - 10.0.0.42
  max_concurrent_requests: 180
  bearer_token: bearer-token-10
`,
	})

	// with full unauthorized access and ip_filter
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
				UnauthorizedAccessConfig: []vmv1beta1.UnauthorizedAccessConfigURLMap{
					{
						SrcPaths:  []string{"/api/v1/query", "/api/v1/query_range", "/api/v1/label/[^/]+/values"},
						SrcHosts:  []string{"app1.my-host.com"},
						URLPrefix: []string{"http://vmselect1:8481/select/42/prometheus", "http://vmselect2:8481/select/42/prometheus"},
						URLMapCommon: vmv1beta1.URLMapCommon{
							SrcQueryArgs:        []string{"db=foo"},
							SrcHeaders:          []string{"TenantID: 123:456"},
							DiscoverBackendIPs:  ptr.To(true),
							RequestHeaders:      []string{"X-Scope-OrgID: abc"},
							ResponseHeaders:     []string{"X-Server-Hostname: a"},
							RetryStatusCodes:    []int{500, 502},
							LoadBalancingPolicy: ptr.To("first_available"),
						},
					},
					{
						SrcPaths:  []string{"/app1/.*"},
						URLPrefix: []string{"http://app1-backend/"},
						URLMapCommon: vmv1beta1.URLMapCommon{
							DropSrcPathPrefixParts: ptr.To(1),
						},
					},
				},
				VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
					DefaultURLs: []string{"https://default1:8888/unsupported_url_handler", "https://default2:8888/unsupported_url_handler"},
					TLSConfig: &vmv1beta1.TLSConfig{
						CAFile:             "/path/to/tls/root/ca",
						CertFile:           "/path/to/tls/cert",
						KeyFile:            "/path/to/tls/key",
						ServerName:         "foo.bar.com",
						InsecureSkipVerify: true,
					},
					IPFilters: vmv1beta1.VMUserIPFilters{
						AllowList: []string{"192.168.0.1/24"},
						DenyList:  []string{"10.0.0.43"},
					},
					DiscoverBackendIPs:     ptr.To(false),
					Headers:                []string{"X-Scope-OrgID: cba"},
					ResponseHeaders:        []string{"X-Server-Hostname: b"},
					RetryStatusCodes:       []int{503},
					LoadBalancingPolicy:    ptr.To("least_loaded"),
					MaxConcurrentRequests:  ptr.To(150),
					DropSrcPathPrefixParts: ptr.To(2),
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-1",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-2",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-token-2"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
		},
		want: `users:
- url_prefix:
  - http://some-static
  name: user1
  bearer_token: bearer
- url_prefix:
  - http://vmagent-test.default.svc:8429
  bearer_token: bearer-token-2
unauthorized_user:
  url_map:
  - src_paths:
    - /api/v1/query
    - /api/v1/query_range
    - /api/v1/label/[^/]+/values
    src_hosts:
    - app1.my-host.com
    url_prefix:
    - http://vmselect1:8481/select/42/prometheus
    - http://vmselect2:8481/select/42/prometheus
    src_query_args:
    - db=foo
    src_headers:
    - 'TenantID: 123:456'
    headers:
    - 'X-Scope-OrgID: abc'
    response_headers:
    - 'X-Server-Hostname: a'
    discover_backend_ips: true
    retry_status_codes:
    - 500
    - 502
    load_balancing_policy: first_available
  - src_paths:
    - /app1/.*
    url_prefix:
    - http://app1-backend/
    drop_src_path_prefix_parts: 1
  default_url:
  - https://default1:8888/unsupported_url_handler
  - https://default2:8888/unsupported_url_handler
  tls_insecure_skip_verify: true
  tls_ca_file: /path/to/tls/root/ca
  tls_cert_file: /path/to/tls/cert
  tls_key_file: /path/to/tls/key
  tls_server_name: foo.bar.com
  ip_filters:
    allow_list:
    - 192.168.0.1/24
    deny_list:
    - 10.0.0.43
  headers:
  - 'X-Scope-OrgID: cba'
  response_headers:
  - 'X-Server-Hostname: b'
  discover_backend_ips: false
  retry_status_codes:
  - 503
  max_concurrent_requests: 150
  load_balancing_policy: least_loaded
  drop_src_path_prefix_parts: 2
`,
	})

	// with disabled headers, max concurrent and response headers
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
				UnauthorizedAccessConfig: []vmv1beta1.UnauthorizedAccessConfigURLMap{
					{
						SrcPaths:  []string{"/", "/default"},
						URLPrefix: []string{"http://route-1", "http://route-2"},
					},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-1",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:                  ptr.To("user1"),
					BearerToken:           ptr.To("bearer"),
					DisableSecretCreation: true,
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-2",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-token-2"),
					VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
						MaxConcurrentRequests: ptr.To(500),
						RetryStatusCodes:      []int{400, 500},
						ResponseHeaders:       []string{"H1:V1"},
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
		},
		want: `users:
- url_prefix:
  - http://some-static
  name: user1
  bearer_token: bearer
- url_prefix:
  - http://vmagent-test.default.svc:8429
  response_headers:
  - H1:V1
  retry_status_codes:
  - 400
  - 500
  max_concurrent_requests: 500
  bearer_token: bearer-token-2
unauthorized_user:
  url_map:
  - src_paths:
    - /
    - /default
    url_prefix:
    - http://route-1
    - http://route-2
`,
	})

	// with cluster discovery and auth
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
				UnauthorizedAccessConfig: []vmv1beta1.UnauthorizedAccessConfigURLMap{
					{
						SrcPaths:  []string{"/", "/default"},
						URLPrefix: []string{"http://route-1", "http://route-2"},
					},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-for-cluster",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:                  ptr.To("user1"),
					BearerToken:           ptr.To("bearer"),
					DisableSecretCreation: true,
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMCluster/vmselect",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "main-cluster",
									Namespace: "default",
								},
							},
							TargetRefBasicAuth: &vmv1beta1.TargetRefBasicAuth{
								Password: corev1.SecretKeySelector{
									Key: "password",
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "cluster-auth",
									},
								},
								Username: corev1.SecretKeySelector{
									Key: "username",
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "cluster-auth",
									},
								},
							},
						},
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMCluster/vminsert",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "main-cluster",
									Namespace: "default",
								},
							},
							TargetRefBasicAuth: &vmv1beta1.TargetRefBasicAuth{
								Password: corev1.SecretKeySelector{
									Key: "password",
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "cluster-auth",
									},
								},
								Username: corev1.SecretKeySelector{
									Key: "username",
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "cluster-auth",
									},
								},
							},
						},
					},
					VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
						DefaultURLs: []string{"https://default1:8888/unsupported_url_handler", "https://default2:8888/unsupported_url_handler"},
						TLSConfig: &vmv1beta1.TLSConfig{
							CAFile:             "/path/to/tls/root/ca",
							CertFile:           "/path/to/tls/cert",
							KeyFile:            "/path/to/tls/key",
							ServerName:         "foo.bar.com",
							InsecureSkipVerify: true,
						},
						IPFilters: vmv1beta1.VMUserIPFilters{
							AllowList: []string{"192.168.0.1/24"},
							DenyList:  []string{"10.0.0.43"},
						},
						DiscoverBackendIPs:     ptr.To(false),
						Headers:                []string{"X-Scope-OrgID: cba"},
						ResponseHeaders:        []string{"X-Server-Hostname: b"},
						RetryStatusCodes:       []int{503},
						LoadBalancingPolicy:    ptr.To("least_loaded"),
						MaxConcurrentRequests:  ptr.To(150),
						DropSrcPathPrefixParts: ptr.To(2),
					},
				},
			},
			&vmv1beta1.VMCluster{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "main-cluster",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMClusterSpec{
					VMSelect: &vmv1beta1.VMSelect{
						CommonAppsParams: vmv1beta1.CommonAppsParams{
							ReplicaCount: ptr.To(int32(10)),
						},
					},
					VMInsert: &vmv1beta1.VMInsert{
						CommonAppsParams: vmv1beta1.CommonAppsParams{
							ReplicaCount: ptr.To(int32(5)),
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-2",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					GeneratePassword: true,
					VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
						MaxConcurrentRequests: ptr.To(500),
						RetryStatusCodes:      []int{400, 500},
						ResponseHeaders:       []string{"H1:V1"},
						LoadBalancingPolicy:   ptr.To("first_available"),
					},
					MetricLabels: map[string]string{
						"team": "dev",
						"env":  "core",
					},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "vmuser-user-2",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"username": []byte(`vmuser-user-2`),
					"password": []byte(`generated-1`),
				},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cluster-auth",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"username": []byte(`some-1`),
					"password": []byte(`some-2`),
				},
			},
		},
		want: `users:
- url_prefix:
  - http://vmagent-test.default.svc:8429
  response_headers:
  - H1:V1
  retry_status_codes:
  - 400
  - 500
  max_concurrent_requests: 500
  load_balancing_policy: first_available
  metric_labels:
    env: core
    team: dev
  username: vmuser-user-2
  password: generated-1
- url_map:
  - url_prefix:
    - http://vmselect-main-cluster.default.svc:8481
    src_paths:
    - /select/.*
    - /admin/.*
    headers:
    - 'Authorization: Basic c29tZS0xOnNvbWUtMg=='
  - url_prefix:
    - http://vminsert-main-cluster.default.svc:8480
    src_paths:
    - /insert/.*
    headers:
    - 'Authorization: Basic c29tZS0xOnNvbWUtMg=='
  name: user1
  default_url:
  - https://default1:8888/unsupported_url_handler
  - https://default2:8888/unsupported_url_handler
  tls_insecure_skip_verify: true
  tls_ca_file: /path/to/tls/root/ca
  tls_cert_file: /path/to/tls/cert
  tls_key_file: /path/to/tls/key
  tls_server_name: foo.bar.com
  ip_filters:
    allow_list:
    - 192.168.0.1/24
    deny_list:
    - 10.0.0.43
  headers:
  - 'X-Scope-OrgID: cba'
  response_headers:
  - 'X-Server-Hostname: b'
  discover_backend_ips: false
  retry_status_codes:
  - 503
  max_concurrent_requests: 150
  load_balancing_policy: least_loaded
  drop_src_path_prefix_parts: 2
  bearer_token: bearer
unauthorized_user:
  url_map:
  - src_paths:
    - /
    - /default
    url_prefix:
    - http://route-1
    - http://route-2
`,
	})

	// with duplicated users and broken links
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "user-1",
					Namespace:         "default",
					CreationTimestamp: metav1.Time{Time: time.Unix(123, 0)},
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "user-5-duplicate",
					Namespace:         "default",
					CreationTimestamp: metav1.Time{Time: time.Unix(150, 0)},
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "user-6-duplicate",
					Namespace:         "default",
					CreationTimestamp: metav1.Time{Time: time.Unix(135, 0)},
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-2",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-token-2"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-3-broken-crd-link",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-token-17"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test-not-found",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-3-missing-urls",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-token-15"),
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-10-non-exist-secret-ref",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					TokenRef: &corev1.SecretKeySelector{},
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{
								URL: "http://some",
							},
						},
					},
				},
			},
		},
		want: `users:
- url_prefix:
  - http://some-static
  name: user1
  bearer_token: bearer
- url_prefix:
  - http://vmagent-test.default.svc:8429
  bearer_token: bearer-token-2
`,
	})

	// with full unauthorizedUserAccessSpec
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
				UnauthorizedUserAccessSpec: &vmv1beta1.VMAuthUnauthorizedUserAccessSpec{
					URLMap: []vmv1beta1.UnauthorizedAccessConfigURLMap{
						{
							SrcPaths:  []string{"/api/v1/query", "/api/v1/query_range", "/api/v1/label/[^/]+/values"},
							SrcHosts:  []string{"app1.my-host.com"},
							URLPrefix: []string{"http://vmselect1:8481/select/42/prometheus", "http://vmselect2:8481/select/42/prometheus"},
							URLMapCommon: vmv1beta1.URLMapCommon{
								SrcQueryArgs:         []string{"AccountID=1", "ProjectID=2"},
								SrcHeaders:           []string{"AccountID: 1", "ProjectID: 2"},
								SrcQueryArgsMatchAll: ptr.To(true),
								SrcHeadersMatchAll:   ptr.To(true),
								DiscoverBackendIPs:   ptr.To(true),
								RequestHeaders:       []string{"X-Scope-OrgID: abc"},
								ResponseHeaders:      []string{"X-Server-Hostname: a"},
								RetryStatusCodes:     []int{500, 502},
								LoadBalancingPolicy:  ptr.To("first_available"),
							},
						},
						{
							SrcPaths:  []string{"/app1/.*"},
							URLPrefix: []string{"http://app1-backend/"},
							URLMapCommon: vmv1beta1.URLMapCommon{
								DropSrcPathPrefixParts: ptr.To(1),
							},
						},
					},
					MetricLabels: map[string]string{"label": "value"},
					URLPrefix:    []string{"http://some-url"},
					VMUserConfigOptions: vmv1beta1.VMUserConfigOptions{
						DefaultURLs: []string{"https://default1:8888/unsupported_url_handler", "https://default2:8888/unsupported_url_handler"},
						TLSConfig: &vmv1beta1.TLSConfig{
							CAFile:             "/path/to/tls/root/ca",
							CertFile:           "/path/to/tls/cert",
							KeyFile:            "/path/to/tls/key",
							ServerName:         "foo.bar.com",
							InsecureSkipVerify: true,
						},
						IPFilters: vmv1beta1.VMUserIPFilters{
							AllowList: []string{"192.168.0.1/24"},
							DenyList:  []string{"10.0.0.43"},
						},
						DiscoverBackendIPs:     ptr.To(false),
						Headers:                []string{"X-Scope-OrgID: cba"},
						ResponseHeaders:        []string{"X-Server-Hostname: b"},
						RetryStatusCodes:       []int{503},
						LoadBalancingPolicy:    ptr.To("least_loaded"),
						MaxConcurrentRequests:  ptr.To(150),
						DropSrcPathPrefixParts: ptr.To(2),
						DumpRequestOnErrors:    ptr.To(true),
					},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-1",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-2",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-token-2"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							QueryArgs: []vmv1beta1.QueryArg{
								{
									Name:   "foo",
									Values: []string{"bar"},
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
		},
		want: `users:
- url_prefix:
  - http://some-static
  name: user1
  bearer_token: bearer
- url_prefix:
  - http://vmagent-test.default.svc:8429?foo=bar
  bearer_token: bearer-token-2
unauthorized_user:
  url_map:
  - src_paths:
    - /api/v1/query
    - /api/v1/query_range
    - /api/v1/label/[^/]+/values
    src_hosts:
    - app1.my-host.com
    url_prefix:
    - http://vmselect1:8481/select/42/prometheus
    - http://vmselect2:8481/select/42/prometheus
    src_query_args:
    - AccountID=1
    - ProjectID=2
    src_headers:
    - 'AccountID: 1'
    - 'ProjectID: 2'
    src_query_args_match_all: true
    src_headers_match_all: true
    headers:
    - 'X-Scope-OrgID: abc'
    response_headers:
    - 'X-Server-Hostname: a'
    discover_backend_ips: true
    retry_status_codes:
    - 500
    - 502
    load_balancing_policy: first_available
  - src_paths:
    - /app1/.*
    url_prefix:
    - http://app1-backend/
    drop_src_path_prefix_parts: 1
  url_prefix: http://some-url
  metric_labels:
    label: value
  default_url:
  - https://default1:8888/unsupported_url_handler
  - https://default2:8888/unsupported_url_handler
  tls_insecure_skip_verify: true
  tls_ca_file: /path/to/tls/root/ca
  tls_cert_file: /path/to/tls/cert
  tls_key_file: /path/to/tls/key
  tls_server_name: foo.bar.com
  ip_filters:
    allow_list:
    - 192.168.0.1/24
    deny_list:
    - 10.0.0.43
  headers:
  - 'X-Scope-OrgID: cba'
  response_headers:
  - 'X-Server-Hostname: b'
  discover_backend_ips: false
  retry_status_codes:
  - 503
  max_concurrent_requests: 150
  load_balancing_policy: least_loaded
  drop_src_path_prefix_parts: 2
  dump_request_on_errors: true
`,
	})

	// with unsorted duplicates
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-vmauth",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "default-1",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-2"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static-2"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-1"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static-1"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user",
					Namespace: "default-2",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-3"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							Static: &vmv1beta1.StaticRef{URL: "http://some-static-3"},
							Paths:  []string{"/"},
						},
					},
				},
			},
			&corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{
					Name: "default",
				},
			},
			&corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{
					Name: "default-1",
				},
			},
			&corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{
					Name: "default-2",
				},
			},
		},
		want: `users:
- url_prefix:
  - http://some-static-2
  bearer_token: bearer-2
- url_prefix:
  - http://some-static-3
  bearer_token: bearer-3
- url_prefix:
  - http://some-static-1
  bearer_token: bearer-1
`,
	})

	// with vlsingle and vlagent refs
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "logs-refs",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
				UnauthorizedUserAccessSpec: &vmv1beta1.VMAuthUnauthorizedUserAccessSpec{
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VLSingle",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-1",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VLSingle",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-2",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer-token-2"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VLAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
			&vmv1.VLAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
			&vmv1.VLSingle{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
		},
		want: `users:
- url_prefix:
  - http://vlsingle-test.default.svc:9428
  name: user1
  bearer_token: bearer
- url_prefix:
  - http://vlagent-test.default.svc:9429
  bearer_token: bearer-token-2
unauthorized_user:
  url_prefix:
  - http://vlsingle-test.default.svc:9428
`,
	})

	// with vtagent ref
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "traces-agent-refs",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-1",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VTAgent",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/insert/opentelemetry/v1/traces"},
						},
					},
				},
			},
			&vmv1.VTAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
		},
		want: `users:
- url_map:
  - url_prefix:
    - http://vtagent-test.default.svc:10429
    src_paths:
    - /insert/opentelemetry/v1/traces
  name: user1
  bearer_token: bearer
`,
	})

	// with vlcluster refs
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "logs-cluster-refs",
				Namespace: "default",
			},
			Spec: vmv1beta1.VMAuthSpec{
				SelectAllByDefault: true,
			},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "user-1",
					Namespace: "default",
				},
				Spec: vmv1beta1.VMUserSpec{
					Name:        ptr.To("user1"),
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VLCluster/vlinsert",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/insert.*"},
						},
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VLCluster/vlselect",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/select.*"},
						},
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VLCluster/vlstorage",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/internal.*"},
						},
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMAnomaly",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:      "test",
									Namespace: "default",
								},
							},
							Paths: []string{"/anomaly.*"},
						},
					},
				},
			},
			&vmv1.VMAnomaly{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
			},
			&vmv1.VLCluster{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
				Spec: vmv1.VLClusterSpec{
					VLInsert:  &vmv1.VLInsert{},
					VLSelect:  &vmv1.VLSelect{},
					VLStorage: &vmv1.VLStorage{},
				},
			},
		},
		want: `users:
- url_map:
  - url_prefix:
    - http://vlinsert-test.default.svc:9481
    src_paths:
    - /insert.*
  - url_prefix:
    - http://vlselect-test.default.svc:9471
    src_paths:
    - /select.*
  - url_prefix:
    - http://vlstorage-test.default.svc:9491
    src_paths:
    - /internal.*
  - url_prefix:
    - http://vmanomaly-test.default.svc:8490
    src_paths:
    - /anomaly.*
  name: user1
  bearer_token: bearer
`,
	})

	// UseExtraService: CR without ServiceSpec falls back to <name>-additional-service suffix
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{Name: "test-vmauth", Namespace: "default"},
			Spec:       vmv1beta1.VMAuthSpec{SelectAllByDefault: true},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMSingle{
				ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{Name: "user-1", Namespace: "default"},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMSingle",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:            "test",
									Namespace:       "default",
									UseExtraService: true,
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
		},
		want: `users:
- url_prefix:
  - http://vmsingle-test-additional-service.default.svc:8428
  bearer_token: bearer
`,
	})

	// UseExtraService: CR with ServiceSpec uses the additional service name and port
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{Name: "test-vmauth", Namespace: "default"},
			Spec:       vmv1beta1.VMAuthSpec{SelectAllByDefault: true},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMSingle{
				ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"},
				Spec: vmv1beta1.VMSingleSpec{
					ServiceSpec: &vmv1beta1.AdditionalServiceSpec{
						EmbeddedObjectMetadata: vmv1beta1.EmbeddedObjectMetadata{Name: "my-extra-svc"},
						Spec: corev1.ServiceSpec{
							Ports: []corev1.ServicePort{
								{Name: "http", Port: 9999},
							},
						},
					},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{Name: "user-1", Namespace: "default"},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMSingle",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:            "test",
									Namespace:       "default",
									UseExtraService: true,
								},
							},
							Paths: []string{"/"},
						},
					},
				},
			},
		},
		want: `users:
- url_prefix:
  - http://my-extra-svc.default.svc:9999
  bearer_token: bearer
`,
	})

	// UseExtraService: cluster component uses the additional service
	f(opts{
		cr: &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{Name: "test-vmauth", Namespace: "default"},
			Spec:       vmv1beta1.VMAuthSpec{SelectAllByDefault: true},
		},
		predefinedObjects: []runtime.Object{
			&vmv1beta1.VMCluster{
				ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"},
				Spec: vmv1beta1.VMClusterSpec{
					VMInsert: &vmv1beta1.VMInsert{
						ServiceSpec: &vmv1beta1.AdditionalServiceSpec{
							Spec: corev1.ServiceSpec{
								Ports: []corev1.ServicePort{
									{Name: "http", Port: 18480},
								},
							},
						},
					},
					VMSelect:  &vmv1beta1.VMSelect{},
					VMStorage: &vmv1beta1.VMStorage{},
				},
			},
			&vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{Name: "user-1", Namespace: "default"},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To("bearer"),
					TargetRefs: []vmv1beta1.TargetRef{
						{
							CRD: &vmv1beta1.CRDRef{
								Kind: "VMCluster/vminsert",
								NamespacedName: vmv1beta1.NamespacedName{
									Name:            "test",
									Namespace:       "default",
									UseExtraService: true,
								},
							},
							Paths: []string{"/insert/.*"},
						},
					},
				},
			},
		},
		want: `users:
- url_map:
  - url_prefix:
    - http://vminsert-test-additional-service.default.svc:18480
    src_paths:
    - /insert/.*
  bearer_token: bearer
`,
	})
}

func TestBuildConfig_UnauthorizedUserAccessLog(t *testing.T) {
	cr := &vmv1beta1.VMAuth{}
	err := yaml.Unmarshal([]byte(`
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMAuth
metadata:
  name: example
  namespace: default
spec:
  unauthorizedUserAccessSpec:
    access_log: {}
`), cr)
	assert.NoError(t, err)
	assert.NoError(t, cr.Validate())

	ctx := context.TODO()
	testClient := k8stools.GetTestClientWithObjects(nil)
	pos, err := selectUsers(ctx, testClient, cr)
	assert.NoError(t, err)
	got, err := pos.buildConfig(ctx, testClient, cr, getAssetsCache(ctx, testClient, cr))
	assert.NoError(t, err)
	assert.Equal(t, "unauthorized_user:\n  access_log: {}\n", string(got))
}

func TestBuildConfig_MatchAllWithSkipRuntimeValidation(t *testing.T) {
	// webhook mode skips runtime validation
	build.SetSkipRuntimeValidation(true)
	defer build.SetSkipRuntimeValidation(false)

	ctx := context.TODO()
	cr := &vmv1beta1.VMAuth{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-auth",
			Namespace: "monitoring",
		},
		Spec: vmv1beta1.VMAuthSpec{
			SelectAllByDefault: true,
			DefaultTargetRefs: []vmv1beta1.TargetRef{
				{
					Name:   "tenant",
					Static: &vmv1beta1.StaticRef{URL: "http://vmselect:8481"},
					Paths:  []string{"/select/.+"},
				},
			},
		},
	}
	bad := &vmv1beta1.VMUser{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "bad",
			Namespace: "monitoring",
		},
		Spec: vmv1beta1.VMUserSpec{
			BearerToken: ptr.To("bad-token"),
			TargetRefs: []vmv1beta1.TargetRef{
				{
					Name: "tenant",
					URLMapCommon: vmv1beta1.URLMapCommon{
						SrcHeadersMatchAll: ptr.To(true),
					},
				},
			},
		},
	}
	// passes webhook, list may come from default ref
	assert.NoError(t, bad.Validate())
	ok := &vmv1beta1.VMUser{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ok",
			Namespace: "monitoring",
		},
		Spec: vmv1beta1.VMUserSpec{
			BearerToken: ptr.To("ok-token"),
			TargetRefs: []vmv1beta1.TargetRef{
				{
					Name: "tenant",
					URLMapCommon: vmv1beta1.URLMapCommon{
						SrcHeaders:         []string{"AccountID: 1", "ProjectID: 2"},
						SrcHeadersMatchAll: ptr.To(true),
					},
				},
			},
		},
	}
	testClient := k8stools.GetTestClientWithObjects([]runtime.Object{bad, ok})
	pos, err := selectUsers(ctx, testClient, cr)
	assert.NoError(t, err)
	got, err := pos.buildConfig(ctx, testClient, cr, getAssetsCache(ctx, testClient, cr))
	assert.NoError(t, err)
	assert.Equal(t, `users:
- url_map:
  - url_prefix:
    - http://vmselect:8481
    src_paths:
    - /select/.+
    src_headers:
    - 'AccountID: 1'
    - 'ProjectID: 2'
    src_headers_match_all: true
  bearer_token: ok-token
`, string(got))
}

func TestBuildConfig_GeneratedPasswords(t *testing.T) {
	type opts struct {
		name          string
		secretData    map[string][]byte
		specPassword  *string
		doNotGenerate bool
		wantGenerated bool
		wantPassword  *string
	}
	f := func(o opts) {
		t.Helper()
		t.Run(o.name, func(t *testing.T) {
			ctx := context.Background()
			cr := &vmv1beta1.VMAuth{
				ObjectMeta: metav1.ObjectMeta{Name: "vmauth", Namespace: "default"},
				Spec:       vmv1beta1.VMAuthSpec{SelectAllByDefault: true},
			}
			user := &vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{Name: "user", Namespace: "default"},
				Spec: vmv1beta1.VMUserSpec{
					GeneratePassword: !o.doNotGenerate,
					Password:         o.specPassword,
					TargetRefs:       []vmv1beta1.TargetRef{{Static: &vmv1beta1.StaticRef{URL: "http://backend:8428"}}},
				},
			}
			key := types.NamespacedName{Namespace: user.Namespace, Name: user.PrefixedName()}
			objects := []runtime.Object{user}
			if o.secretData != nil {
				objects = append(objects, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
					Data:       o.secretData,
				})
			}
			testClient := k8stools.GetTestClientWithObjects(objects)
			buildConfig := func() string {
				t.Helper()
				pos, err := selectUsers(ctx, testClient, cr)
				if err != nil {
					t.Fatal(err)
				}
				cfg, err := pos.buildConfig(ctx, testClient, cr, getAssetsCache(ctx, testClient, cr))
				if err != nil {
					t.Fatal(err)
				}
				return string(cfg)
			}

			cfg := buildConfig()
			secret := &corev1.Secret{}
			if err := testClient.Get(ctx, key, secret); err != nil {
				t.Fatal(err)
			}
			password, hasPassword := secret.Data["password"]
			switch {
			case o.wantGenerated:
				if len(password) != passwordLength {
					t.Fatalf("unexpected generated password length: got %d, want %d", len(password), passwordLength)
				}
			case o.wantPassword == nil:
				if hasPassword {
					t.Fatal("unexpected password key in the Secret")
				}
			default:
				if !hasPassword || string(password) != *o.wantPassword {
					t.Fatal("Secret does not contain the expected password")
				}
			}
			var config struct {
				Users []struct{ Password *string }
			}
			if err := yaml.Unmarshal([]byte(cfg), &config); err != nil {
				t.Fatal(err)
			}
			if len(config.Users) != 1 {
				t.Fatalf("unexpected number of users in the VMAuth config: got %d, want 1", len(config.Users))
			}
			configPassword := config.Users[0].Password
			if len(password) == 0 || (o.doNotGenerate && o.specPassword == nil) {
				if configPassword != nil {
					t.Fatal("unexpected password in the VMAuth config")
				}
			} else if configPassword == nil || *configPassword != string(password) {
				t.Fatal("VMAuth config does not use the password saved in the Secret")
			}
			if buildConfig() != cfg {
				t.Fatal("rebuilding the config changed the credentials")
			}
		})
	}

	f(opts{
		name:          "Fresh Secret, generates a password",
		wantGenerated: true,
	})
	f(opts{
		name:          "Existing Secret, generates a missing password",
		secretData:    map[string][]byte{"username": []byte("user")},
		wantGenerated: true,
	})
	f(opts{
		name:          "Existing Secret, generation disabled, no password set",
		secretData:    map[string][]byte{"username": []byte("user")},
		doNotGenerate: true,
	})
	f(opts{
		name:          "Existing Secret, generates a password for an empty password key",
		secretData:    map[string][]byte{"username": []byte("user"), "password": []byte("")},
		wantGenerated: true,
	})
	f(opts{
		name:          "Existing Secret, password key is set but empty, do not generate",
		secretData:    map[string][]byte{"username": []byte("user"), "password": []byte("")},
		doNotGenerate: true,
		wantPassword:  ptr.To(""),
	})
	f(opts{
		name:         "Existing Secret, save the password from spec",
		secretData:   map[string][]byte{"username": []byte("user")},
		specPassword: ptr.To("explicit"),
		wantPassword: ptr.To("explicit"),
	})
	f(opts{
		name:         "Existing Secret, replace the password from spec",
		secretData:   map[string][]byte{"username": []byte("user"), "password": []byte("stored")},
		specPassword: ptr.To("explicit"),
		wantPassword: ptr.To("explicit"),
	})
	f(opts{
		name:         "Existing Secret, replace the password with an empty value from spec",
		secretData:   map[string][]byte{"username": []byte("user"), "password": []byte("stored")},
		specPassword: ptr.To(""),
		wantPassword: ptr.To(""),
	})
	f(opts{
		name:          "Fresh Secret, generation disabled",
		doNotGenerate: true,
	})
	f(opts{
		name:          "Existing Secret, generation disabled, stored password is not used in config",
		secretData:    map[string][]byte{"username": []byte("user"), "password": []byte("stored")},
		doNotGenerate: true,
		wantPassword:  ptr.To("stored"),
	})
}

func TestCreateVMUserSecrets_AlreadyExists(t *testing.T) {
	f := func(name, toCreatePassword string, wantErr bool) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			existing := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "vmuser-user", Namespace: "default"},
				Data:       map[string][]byte{"username": []byte("user"), "password": []byte("stored")},
			}
			testClient := k8stools.GetTestClientWithObjects([]runtime.Object{existing})
			toCreate := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: existing.Name, Namespace: existing.Namespace},
				Data:       map[string][]byte{"username": []byte("user"), "password": []byte(toCreatePassword)},
			}
			err := createVMUserSecrets(ctx, testClient, []*corev1.Secret{toCreate})
			if wantErr != (err != nil) {
				t.Fatalf("unexpected error: %v, wantErr: %v", err, wantErr)
			}
			got := &corev1.Secret{}
			if err := testClient.Get(ctx, types.NamespacedName{Namespace: existing.Namespace, Name: existing.Name}, got); err != nil {
				t.Fatal(err)
			}
			if string(got.Data["password"]) != "stored" {
				t.Fatalf("unexpected password in the Secret: %q", got.Data["password"])
			}
		})
	}

	f("concurrently created Secret has the same credentials", "stored", false)
	f("concurrently created Secret has another generated password", "generated", true)
}

func TestBuildConfig_TLSSecretReadError(t *testing.T) {
	f := func(getErr error, wantErr bool, want string) {
		t.Helper()
		ctx := context.TODO()
		fns := k8stools.GetInterceptorsWithObjects(nil)
		fns.Get = func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, getOpts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok && key.Name == "backend-tls" {
				return getErr
			}
			return cl.Get(ctx, key, obj, getOpts...)
		}
		user := func(name string) *vmv1beta1.VMUser {
			return &vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
				Spec: vmv1beta1.VMUserSpec{
					BearerToken: ptr.To(name + "-token"),
					TargetRefs: []vmv1beta1.TargetRef{{
						Static: &vmv1beta1.StaticRef{URL: "https://backend"},
						Paths:  []string{"/"},
					}},
				},
			}
		}
		withTLS := user("with-tls")
		withTLS.Spec.TLSConfig = &vmv1beta1.TLSConfig{
			CA: vmv1beta1.SecretOrConfigMap{
				Secret: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "backend-tls"},
					Key:                  "ca.crt",
				},
			},
		}
		testClient := k8stools.GetTestClientWithObjectsAndInterceptors([]runtime.Object{user("no-tls"), withTLS}, fns)
		cr := &vmv1beta1.VMAuth{
			ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"},
			Spec:       vmv1beta1.VMAuthSpec{SelectAllByDefault: true},
		}
		pos, err := selectUsers(ctx, testClient, cr)
		assert.NoError(t, err)
		got, err := pos.buildConfig(ctx, testClient, cr, getAssetsCache(ctx, testClient, cr))
		if wantErr {
			assert.ErrorIs(t, err, getErr)
		} else {
			assert.NoError(t, err)
		}
		assert.Equal(t, want, string(got))
	}

	// secret cannot be read, users must not be dropped from the config
	f(k8serrors.NewInternalError(fmt.Errorf("etcd is not available")), true, "")

	// missing secret, only the user with the broken reference is skipped
	f(k8serrors.NewNotFound(corev1.Resource("secrets"), "backend-tls"), false, `users:
- url_prefix:
  - https://backend
  bearer_token: no-tls-token
`)
}
