package v1beta1

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateVMAlertmanagerConfigFail(t *testing.T) {
	f := func(src string, expectedReason string) {
		t.Helper()
		var amc VMAlertmanagerConfig
		assert.NoError(t, json.Unmarshal([]byte(src), &amc))
		if len(amc.Status.ParsingSpecError) > 0 {
			if strings.Contains(amc.Status.ParsingSpecError, expectedReason) {
				return
			}
			t.Fatalf("unexpected parsing error: %s", amc.Status.ParsingSpecError)
		}
		err := amc.Validate()
		if assert.Error(t, err, "expect error:\n%s\n got nil", expectedReason) {
			assert.Contains(t, err.Error(), expectedReason)
		}
	}

	f(`
{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "test-fail"
    },
    "spec": {
        "receivers": [
            {
                "name": "blackhole"
            }
        ],
        "route": {
            "receiver": "blackhole",
            "routes": [
                {
                    "receiver": "blackhole",
                    "routes": [
                        {
                            "match": {
                                "key": "value"
                            },
                            "match_re":{
                                "key": "value.+"
                            }
                        }
                    ]
                }
            ]
        }
    }
}
`, `unknown field "match"`)
	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "test-fail"
    },
    "spec": {
        "receivers": [
            {
                "name": "blackhole"
            }
        ],
        "route": {
            "receiver": "non-exist",
            "routes": [
                {
                    "receiver": "blackhole",
                    "routes": [
                        {
                            "matchers": [
                                "nested=env",
                                "{\"foo\"!~\"[0-9]+\"}"
                            ]
                        }
                    ]
                }
            ]
        }
    }
}`, `receiver="non-exist" for spec root not found at receivers`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "test-fail"
    },
    "spec": {
        "receivers": [
            {
                "name": "blackhole"
            }
        ],
        "route": {
            "receiver": "blackhole",
            "routes": [
                {
                    "receiver": "blackhole",
                    "routes": [
                        {
                            "matchers": [
                                "nested=env"
                            ],
                            "receiver": "non-exist"
                        }
                    ]
                }
            ]
        }
    }
}`, `subRoute=0 is not valid: nested route=0: undefined receiver "non-exist" used in route`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "test-fail"
    },
    "spec": {
        "receivers": [
            {
                "name": "blackhole"
            }
        ],
        "route": {
            "routes": [
                {
                    "receiver": "blackhole",
                    "routes": [
                        {
                            "matchers": [
                                "nested=env"
                            ]
                        }
                    ]
                }
            ]
        }
    }
}`, `root route receiver cannot be empty`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "test-fail"
    },
    "spec": {
        "receivers": [
            {
                "name": "blackhole"
            }
        ],
        "route": {
            "receiver": "blackhole",
            "mute_time_intervals": [
                "daily"
            ],
            "routes": [
                {
                    "receiver": "blackhole",
                    "routes": [
                        {
                            "matchers": [
                                "nested=env"
                            ]
                        }
                    ]
                }
            ]
        }
    }
}`, `undefined mute time interval "daily" used in root route`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "test-fail"
    },
    "spec": {
        "receivers": [
            {
                "name": "blackhole"
            }
        ],
        "time_intervals": [
            {
                "name": "daily",
                "time_intervals": [
                    {
                        "months": [
                            "may:august"
                        ]
                    }
                ]
            }
        ],
        "route": {
            "receiver": "blackhole",
            "mute_time_intervals": [
                "months"
            ],
            "active_time_intervals": [
                "daily"
            ],
            "routes": [
                {
                    "receiver": "blackhole",
                    "routes": [
                        {
                            "matchers": [
                                "nested=env"
                            ]
                        }
                    ]
                }
            ]
        }
    }
}`, `undefined mute time interval "months" used in root route`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "test-fail"
    },
    "spec": {
        "receivers": [
            {
                "name": "blackhole"
            }
        ],
        "route": {
            "receiver": "blackhole",
            "matchers": [
                "bad !~-124 matcher\""
            ],
            "routes": [
                {
                    "receiver": "blackhole",
                    "routes": [
                        {
                            "matchers": [
                                "nested=env"
                            ]
                        }
                    ]
                }
            ]
        }
    }
}`, `expected a comma or close brace`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "jira"
    },
    "spec": {
        "receivers": [
            {
                "name": "jira",
                "jira_configs": [
                    {
                        "api_url": "https://dc-url",
                        "project": "some",
                        "labels": [
                            "dev",
                            "default"
                        ]
                    }
                ]
            }
        ],
        "route": {
            "receiver": "jira"
        }
    }
}`, `receivers[0]: jira_configs[0]: missing required field 'issue_type'`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "teamsv2"
    },
    "spec": {
        "receivers": [
            {
                "name": "teams",
                "msteamsv2_configs": [
                    {
                        "webhook_url_secret": {
                            "name": "ms-access",
                            "key": "SECRET"
                        },
                        "webhook_url": "http://example.com",
                        "http_config": {
                            "authorization": {
                                "credentials": {
                                    "name": "jira-access",
                                    "key": "DC_KEY"
                                }
                            }
                        },
                        "title": "some",
                        "text": "alert notification"
                    }
                ]
            }
        ],
        "route": {
            "receiver": "teams"
        }
    }
}`, `receivers[0]: msteamsv2_configs[0]: at most one of webhook_url or webhook_url_secret must be configured`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "teamsv2"
    },
    "spec": {
        "receivers": [
            {
                "name": "teams",
                "msteamsv2_configs": [
                    {
                        "http_config": {
                            "authorization": {
                                "credentials": {
                                    "name": "jira-access",
                                    "key": "DC_KEY"
                                }
                            }
                        },
                        "title": "some",
                        "text": "alert notification"
                    }
                ]
            }
        ],
        "route": {
            "receiver": "teams"
        }
    }
}`, `receivers[0]: msteamsv2_configs[0]: webhook_url or webhook_url_secret must be configured`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "teamsv2"
    },
    "spec": {
        "receivers": [
            {
                "name": "teams",
                "msteamsv2_configs": [
                    {
                        "http_config": {
                            "authorization": {
                                "credentials": {
                                    "name": "jira-access",
                                    "key": "DC_KEY"
                                }
                            },
                            "tls_config": {
                                "insecure_skip_verify": true
                             }
                        },
                        "title": "some",
                        "text": "alert notification",
                        "webhook_url": "http://example.com"
                    }
                ]
            }
        ],
        "route": {
            "receiver": "teams"
        }
    }
}`, `unknown field "insecure_skip_verify"`)
}

func TestValidateVMAlertmanagerConfigOk(t *testing.T) {
	f := func(src string) {
		t.Helper()
		var amc VMAlertmanagerConfig
		assert.NoError(t, json.Unmarshal([]byte(src), &amc))
		assert.Empty(t, amc.Status.ParsingSpecError)
		assert.NoError(t, amc.Validate())
	}
	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "slack"
    },
    "spec": {
        "receivers": [
            {
                "name": "slack",
                "slack_configs": [
                    {
                        "api_url": {
                            "key": "secret",
                            "name": "slack-hook"
                        },
                        "fields": [
                            {
                                "title": "some-title",
                                "value": "text"
                            }
                        ],
                        "actions": [
                            {
                                "type": "some",
                                "text": "template",
                                "name": "click",
                                "confirm": {
                                    "text": "button"
                                }
                            }
                        ]
                    }
                ]
            },
            {
                "name": "slack-2",
                "slack_configs": [
                    {
                        "api_url": {
                            "key": "secret",
                            "name": "slack-hook"
                        }
                    }
                ]
            }
        ],
        "time_intervals": [
            {
                "name": "daily",
                "time_intervals": [
                    {
                        "years": [
                            "2018:2025"
                        ]
                    }
                ]
            }
        ],
        "route": {
            "receiver": "slack",
            "active_time_intervals": [
                "daily"
            ],
            "routes": [
                {
                    "receiver": "slack-2",
                    "routes": [
                        {
                            "matchers": [
                                "nested=env"
                            ]
                        }
                    ]
                }
            ]
        }
    }
}`)
	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "email"
    },
    "spec": {
        "receivers": [
            {
                "name": "email",
                "email_configs": [
                    {
                        "require_tls": false,
                        "smarthost": "host:993",
                        "to": "some@email.com",
                        "from": "notification@example.com"
                    }
                ]
            }
        ],
        "time_intervals": [
            {
                "name": "daily",
                "time_intervals": [
                    {
                        "years": [
                            "2018:2025"
                        ]
                    }
                ]
            }
        ],
        "route": {
            "receiver": "email"
        }
    }
}`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "webhook"
    },
    "spec": {
        "time_intervals": [
            {
                "name": "dom-working",
                "time_intervals": [
                    {
                        "weekdays": [
                            "0:5"
                        ],
                        "times": [
                            {
                                "start_time": "08:00",
                                "end_time": "18:06"
                            }
                        ]
                    }
                ]
            },
            {
                "name": "dom-holidays",
                "time_intervals": [
                    {
                        "days_of_month": [
                            "3","1","5"
                        ]
                    }
                ]
            }
        ],
        "receivers": [
            {
                "name": "webhook",
                "webhook_configs": [
                    {
                        "url": "http://non-secret"
                    },
                    {
                        "url_secret": {
                            "name": "hook",
                            "key": "secret_url"
                        }
                    }
                ]
            }
        ],
        "route": {
            "receiver": "webhook",
            "routes": [
                {
                    "matchers": [
                        "team=\"week\""
                    ],
                    "receiver": "webhook",
                    "mute_time_intervals": [
                        "dom-working"
                    ]
                },
                {
                    "matchers": [
                        "team=\"daily\""
                    ],
                    "receiver": "webhook",
                    "active_time_intervals": [
                        "dom-working"
                    ]
                }
            ]
        }
    }
}`)
	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "webex"
    },
    "spec": {
        "receivers": [
            {
                "name": "webex",
                "webex_configs": [
                    {
                        "room_id": "dev-team",
                        "http_config": {
                            "authorization": {
                                "credentials": {
                                    "key": "WEBEX_SECRET",
                                    "name": "webex-access"
                                }
                            }
                        }
                    }
                ]
            }
        ],
        "route": {
            "receiver": "webex"
        }
    }
}`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "msteams"
    },
    "spec": {
        "receivers": [
            {
                "name": "teams",
                "msteams_configs": [
                    {
                        "webhook_url": "https://open-for-all.example"
                    },
                    {
                        "webhook_url_secret": {
                            "name": "teams-access",
                            "key": "secret-url"
                        }
                    }
                ]
            }
        ],
        "route": {
            "receiver": "teams"
        }
    }
}`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "sns"
    },
    "spec": {
        "receivers": [
            {
                "name": "sns-arn",
                "sns_configs": [
                    {
                        "target_arn": "some"
                    },
                    {
                        "topic_arn": "topic"
                    }
                ]
            },
            {
                "name": "sns-phone",
                "sns_configs": [
                    {
                        "phone_number": "1234",
                        "sigv4": {
                            "region": "eu-west-1",
                            "profile": "dev"
                        }
                    }
                ]
            }
        ],
        "route": {
            "receiver": "sns-arn",
            "routes": [
                {
                    "matchers": [
                        "test=\"team\"",
                        "type=\"phone\"",
                        "{\"cloud.account.name\"=\"prod\"}"
                    ],
                    "receiver": "sns-phone"
                }
            ]
        }
    }
}`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "discord"
    },
    "spec": {
        "receivers": [
            {
                "name": "ds",
                "discord_configs": [
                    {
                        "webhook_url": "https://open-for-all.example"
                    },
                    {
                        "webhook_url_secret": {
                            "name": "ds-access",
                            "key": "SECRET_URL"
                        }
                    }
                ]
            }
        ],
        "route": {
            "receiver": "ds"
        }
    }
}`)
	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "pushover"
    },
    "spec": {
        "receivers": [
            {
                "name": "po",
                "pushover_configs": [
                    {
                        "token": {
                            "name": "po-access",
                            "key": "TOKEN"
                        },
                        "user_key": {
                            "name": "po-access",
                            "key": "USER_KEY"
                        }
                    }
                ]
            }
        ],
        "route": {
            "receiver": "po"
        }
    }
}`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "victorops"
    },
    "spec": {
        "receivers": [
            {
                "name": "vo",
                "victorops_configs": [
                    {
                        "api_key": {
                            "name": "vo-access",
                            "key": "SECRET_URL"
                        },
                        "routing_key": "CRITICAL",
                        "custom_fields": {
                            "key": "value"
                        }
                    }
                ]
            }
        ],
        "route": {
            "receiver": "vo"
        }
    }
}`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "msteams"
    },
    "spec": {
        "receivers": [
            {
                "name": "wc",
                "msteams_configs": [
                    {
                        "webhook_url": "https://open-for-all.example"
                    },
                    {
                        "webhook_url_secret": {
                            "name": "teams-access",
                            "key": "secret-url"
                        }
                    }
                ]
            }
        ],
        "route": {
            "receiver": "wc"
        }
    }
}`)
	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "pagerduty"
    },
    "spec": {
        "receivers": [
            {
                "name": "pd",
                "pagerduty_configs": [
                    {
                        "routing_key": {
                            "name": "pd-access",
                            "key": "secret"
                        }
                    },
                    {
                        "service_key": {
                            "name": "pd-access",
                            "key": "secret"
                        }
                    }
                ]
            }
        ],
        "route": {
            "receiver": "pd"
        }
    }
}`)
	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "telegram"
    },
    "spec": {
        "receivers": [
            {
                "name": "tg",
                "telegram_configs": [
                    {
                        "bot_token": {
                            "name": "tg-access",
                            "key": "secret"
                        },
                        "chat_id": 1234,
                        "parse_mode": "HTML",
                        "message_thread_id": 15
                    }
                ]
            }
        ],
        "route": {
            "receiver": "tg"
        }
    }
}`)
	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "jira"
    },
    "spec": {
        "receivers": [
            {
                "name": "jira",
                "jira_configs": [
                    {
                        "api_url": "https://dc-url",
                        "http_config": {
                            "authorization": {
                                "credentials": {
                                    "name": "jira-access",
                                    "key": "DC_KEY"
                                }
                            }
                        },
                        "project": "some",
                        "issue_type": "BUG",
                        "labels": [
                            "dev",
                            "default"
                        ]
                    }
                ]
            }
        ],
        "route": {
            "receiver": "jira"
        }
    }
}`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "teamsv2"
    },
    "spec": {
        "receivers": [
            {
                "name": "teams",
                "msteamsv2_configs": [
                    {
                        "webhook_url": "https://dc-url",
                        "http_config": {
                            "authorization": {
                                "credentials": {
                                    "name": "jira-access",
                                    "key": "DC_KEY"
                                }
                            }
                        },
                        "title": "some",
                        "text": "alert notification"
                    }
                ]
            }
        ],
        "route": {
            "receiver": "teams"
        }
    }
}`)

	f(`{
    "apiVersion": "v1",
    "kind": "VMAlertmanagerConfig",
    "metadata": {
        "name": "teamsv2"
    },
    "spec": {
        "receivers": [
            {
                "name": "teams",
                "msteamsv2_configs": [
                    {
                        "webhook_url_secret": {
                            "name": "ms-access",
                            "key": "SECRET"
                        },
                        "http_config": {
                            "authorization": {
                                "credentials": {
                                    "name": "jira-access",
                                    "key": "DC_KEY"
                                }
                            }
                        },
                        "title": "some",
                        "text": "alert notification"
                    }
                ]
            }
        ],
        "route": {
            "receiver": "teams"
        }
    }
}`)
}

func TestHTTPConfig_ValidateHTTPHeaders(t *testing.T) {
	f := func(headers map[string]HTTPHeaderConfig, wantErr bool) {
		t.Helper()
		err := (&HTTPConfig{HTTPHeaders: headers}).validate()
		if wantErr {
			assert.Error(t, err)
		} else {
			assert.NoError(t, err)
		}
	}

	// no headers
	f(nil, false)

	// custom header is allowed
	f(map[string]HTTPHeaderConfig{
		"X-Custom-Header": {Values: []string{"foo"}},
	}, false)

	// reserved header is rejected regardless of case
	f(map[string]HTTPHeaderConfig{
		"authorization": {Values: []string{"Bearer token"}},
	}, true)
	f(map[string]HTTPHeaderConfig{
		"Content-Type": {Values: []string{"application/json"}},
	}, true)
}

func TestHTTPConfig_ValidateArbitraryFSAccess(t *testing.T) {
	f := func(c *HTTPConfig, wantErr bool) {
		t.Helper()
		err := c.validateArbitraryFSAccess()
		if wantErr {
			assert.Error(t, err)
		} else {
			assert.NoError(t, err)
		}
	}

	f(nil, false)

	// header backed by a value/secret only: no filesystem access
	f(&HTTPConfig{
		HTTPHeaders: map[string]HTTPHeaderConfig{
			"X-Custom-Header": {Values: []string{"foo"}},
		},
	}, false)

	// header reading from a file on disk is arbitrary filesystem access
	f(&HTTPConfig{
		HTTPHeaders: map[string]HTTPHeaderConfig{
			"X-Custom-Header": {Files: []string{"/etc/passwd"}},
		},
	}, true)
}

func TestVMAlertmanagerConfig_ValidateArbitraryFSAccessWithoutHTTPConfig(t *testing.T) {
	cr := &VMAlertmanagerConfig{
		Spec: VMAlertmanagerConfigSpec{
			Receivers: []Receiver{
				{
					Name:            "slack",
					SlackConfigs:    []SlackConfig{{Channel: "#example"}},
					WebhookConfigs:  []WebhookConfig{{}},
					OpsGenieConfigs: []OpsGenieConfig{{}},
				},
			},
		},
	}
	assert.NoError(t, cr.ValidateArbitraryFSAccess())
}

func TestValidateAlertmanagerConfigSpecEventRecorderOutputNames(t *testing.T) {
	const unnamed = `route:
  receiver: blackhole
receivers:
- name: blackhole
event_recorder:
  file_outputs:
  - path: /tmp/events.jsonl
  stdout_outputs:
  - {}
`
	const named = `route:
  receiver: blackhole
receivers:
- name: blackhole
event_recorder:
  file_outputs:
  - name: events
    path: /tmp/events.jsonl
  stdout_outputs:
  - name: stdout
`
	const duplicated = `route:
  receiver: blackhole
receivers:
- name: blackhole
event_recorder:
  webhook_outputs:
  - name: hook
    url: https://example.com/a
  - name: hook
    url: https://example.com/b
`

	// alertmanager v0.35.0 and newer require output names
	assert.ErrorContains(t, ValidateAlertmanagerConfigSpec([]byte(unnamed)), "event_recorder file output requires a name")
	assert.NoError(t, ValidateAlertmanagerConfigSpec([]byte(named)))
	assert.ErrorContains(t, ValidateAlertmanagerConfigSpec([]byte(duplicated)), `output name "hook" is duplicated`)

	// alertmanager older than v0.35.0 rejects output names
	assert.NoError(t, ValidateAlertmanagerConfigSpecWithoutEventRecorderNames([]byte(unnamed)))
	assert.ErrorContains(t, ValidateAlertmanagerConfigSpecWithoutEventRecorderNames([]byte(named)), "event_recorder.file_outputs[0].name requires alertmanager v0.35.0 or newer")

	// unknown alertmanager version accepts both, other errors are still reported
	assert.NoError(t, validateAlertmanagerConfigSpecAnyVersion([]byte(unnamed)))
	assert.NoError(t, validateAlertmanagerConfigSpecAnyVersion([]byte(named)))
	assert.ErrorContains(t, validateAlertmanagerConfigSpecAnyVersion([]byte(duplicated)), `output name "hook" is duplicated`)
	assert.ErrorContains(t, validateAlertmanagerConfigSpecAnyVersion([]byte(unnamed+"unknown_field: 1\n")), "field unknown_field not found")
	assert.ErrorContains(t, validateAlertmanagerConfigSpecAnyVersion([]byte("event_recorder: [")), "yaml")
}
