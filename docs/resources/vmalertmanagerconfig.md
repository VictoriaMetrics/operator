---
weight: 4
title: VMAlertmanagerConfig
menu:
  docs:
    identifier: operator-cr-vmalertmanagerconfig
    parent: operator-cr
    weight: 4
aliases:
  - /operator/resources/vmalertmanagerconfig/
  - /operator/resources/vmalertmanagerconfig/index.html
tags:
  - kubernetes
  - metrics
  - logs
---
`VMAlertmanagerConfig` defines who gets notified about the alerts of one namespace.
It has routes, receivers, inhibition rules and time intervals, and lets application teams manage them without access to the shared Alertmanager configuration.

It doesn't start anything by itself. The operator adds it to the configuration of every
[VMAlertmanager](https://docs.victoriametrics.com/operator/resources/vmalertmanager/) that selects it.

<a id="usage"></a>

## Quick example

The first resource runs Alertmanager and selects every `VMAlertmanagerConfig` in the cluster.
The second one sends emails about `warning` and `critical` alerts from the namespace `production`:

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMAlertmanager
metadata:
  name: example
  namespace: monitoring
spec:
  selectAllByDefault: true
---
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMAlertmanagerConfig
metadata:
  name: blog
  namespace: production
spec:
  route:
    receiver: email
    group_by: ["alertname"]
    matchers:
      - severity =~ "warning|critical"
  receivers:
    - name: email
      email_configs:
        - to: some-email@example.com
          from: alerting@example.com
          smarthost: example.com:25
```

Check that it was applied. An empty `SYNC ERROR` means that no `VMAlertmanager` has rejected it:

```sh
kubectl -n production get vmalertmanagerconfig blog
```

## Configuration

The fields of `spec` follow the [Alertmanager configuration](https://prometheus.io/docs/alerting/latest/configuration/), including the `snake_case` names:

| Field | Defines |
|---|---|
| `spec.route` | Which alerts to handle, how to group them and which receiver to use. Nested routes are set at `spec.route.routes` |
| `spec.receivers` | Where to send notifications: email, Slack, PagerDuty, webhook and [others](https://docs.victoriametrics.com/operator/api/#v1beta1-receiver) |
| `spec.inhibit_rules` | Which alerts to mute while other alerts are firing |
| `spec.time_intervals` | Named time intervals, used by `mute_time_intervals` and `active_time_intervals` of a route |

Names of receivers and time intervals must be defined in the same `VMAlertmanagerConfig`. It can't use a receiver from the base configuration
of the `VMAlertmanager` or from another `VMAlertmanagerConfig`.

There is no `global` section. Set global options in the [base configuration](https://docs.victoriametrics.com/operator/resources/vmalertmanager/#configuration) of the `VMAlertmanager`.

### Selecting it from a VMAlertmanager

`VMAlertmanager` selects nothing by default. See
[VMAlertmanagerConfig resources](https://docs.victoriametrics.com/operator/resources/vmalertmanager/#vmalertmanagerconfig-resources)
for the selectors and [Configuration precedence](https://docs.victoriametrics.com/operator/resources/vmalertmanager/#configuration-precedence)
for how the result is combined with the base configuration.

<a id="special-case"></a>

### Which alerts it receives

The operator adds the matcher `namespace = "<namespace of the VMAlertmanagerConfig>"` to `spec.route` and to both sides of every inhibition rule.
**Alerts without this `namespace` label are not matched**, even if they match the other matchers.
This keeps teams from receiving or muting the alerts of each other.

If your alerts have no `namespace` label, change this behavior at the `VMAlertmanager`:

- `spec.enforcedNamespaceLabel` uses another label in routes. Inhibition rules still use `namespace`;
- `spec.disableNamespaceMatcher: true` removes the matcher from routes and inhibition rules.

The operator also sets `continue: true` for `spec.route`, so an alert can reach several `VMAlertmanagerConfig` resources.
Set `spec.disableRouteContinueEnforce: true` at the `VMAlertmanager` to use the value from `spec.route.continue`.

### Credentials for receivers

Keep tokens and passwords in a `Secret` in the namespace of the `VMAlertmanagerConfig`, and refer to its key:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: pagerduty
  namespace: production
stringData:
  routing-key: my-routing-key
---
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMAlertmanagerConfig
metadata:
  name: on-call
  namespace: production
spec:
  route:
    receiver: pagerduty
  receivers:
    - name: pagerduty
      pagerduty_configs:
        - routing_key:
            name: pagerduty
            key: routing-key
```

<a id="validation"></a>

## Troubleshooting

An invalid `VMAlertmanagerConfig` is skipped and the rest of the Alertmanager configuration keeps working.
For example, this resource is skipped because the PagerDuty receiver has no `routing_key`:

```yaml
# invalid
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMAlertmanagerConfig
metadata:
  name: invalid-config
  namespace: default
spec:
  route:
    receiver: pagerduty
  receivers:
    - name: pagerduty
      pagerduty_configs:
        - url: http://example.com
```

The error is in the `SYNC ERROR` column of `kubectl get vmalertmanagerconfig`, which shows `status.reason`:

```text
receivers[0]: pagerduty_configs[0]: one of 'routing_key' or 'service_key' must be configured
```

> `status.updateStatus` stays `operational` for a skipped resource. It is `failed` only when the operator can't parse `spec`.
> Always check `status.reason` or `status.conditions`.

`status.conditions` has one condition for each `VMAlertmanager` that selects the resource, so you can see which of them accepted it:

```yaml
status:
  updateStatus: operational
  reason: "receivers[0]: pagerduty_configs[0]: one of 'routing_key' or 'service_key' must be configured"
  conditions:
    - type: example.monitoring.vmalertmanager.victoriametrics.com/Applied
      status: "False"
      reason: ConfigParsedAndApplied
      message: "receivers[0]: pagerduty_configs[0]: one of 'routing_key' or 'service_key' must be configured"
```

| Symptom | Cause | Fix |
|---|---|---|
| `status.conditions` is empty | No `VMAlertmanager` selects the resource | Check the [selection rules](https://docs.victoriametrics.com/operator/resources/vmalertmanager/#selection-rules) |
| A condition has `status: "False"` | The resource is invalid and was skipped | Fix the error from `message` |
| The resource is applied, but there are no notifications | Alerts have no `namespace` label or it has another value | See [Which alerts it receives](https://docs.victoriametrics.com/operator/resources/vmalertmanagerconfig/#which-alerts-it-receives) |
| The resource is applied, but there are no notifications for some alerts | A route of the base configuration matched them first | See [Configuration precedence](https://docs.victoriametrics.com/operator/resources/vmalertmanager/#configuration-precedence) |

To reject invalid resources at `kubectl apply`, enable [CRD validation](https://docs.victoriametrics.com/operator/configuration/#crd-validation).

## Examples

Nested routes, an inhibition rule and a time interval that mutes `warning` alerts on weekends:

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMAlertmanagerConfig
metadata:
  name: example
  namespace: production
spec:
  route:
    receiver: email
    group_by: ["alertname"]
    group_wait: 30s
    group_interval: 5m
    repeat_interval: 1h
    routes:
      - receiver: webhook
        matchers:
          - severity = "critical"
      - receiver: email
        matchers:
          - severity = "warning"
        mute_time_intervals:
          - weekends
  receivers:
    - name: email
      email_configs:
        - to: some-email@example.com
          from: alerting@example.com
          smarthost: example.com:25
    - name: webhook
      webhook_configs:
        - url: http://alert-receiver.default.svc:8080/
  inhibit_rules:
    - source_matchers:
        - severity = "critical"
      target_matchers:
        - severity = "warning"
      equal: ["alertname"]
  time_intervals:
    - name: weekends
      time_intervals:
        - weekdays: ["saturday", "sunday"]
```

## Related resources

- [VMAlertmanager](https://docs.victoriametrics.com/operator/resources/vmalertmanager/) runs Alertmanager and selects `VMAlertmanagerConfig` resources
- [VMRule](https://docs.victoriametrics.com/operator/resources/vmrule/) defines the alerts
- [Namespace isolation](https://docs.victoriametrics.com/operator/security/#namespace-isolation-with-enforced-labels) describes sharing one monitoring stack between teams

<a id="specification"></a>

## API reference

- [VMAlertmanagerConfigSpec](https://docs.victoriametrics.com/operator/api/#v1beta1-vmalertmanagerconfigspec) lists all the fields
- [Receiver](https://docs.victoriametrics.com/operator/api/#v1beta1-receiver) lists the supported notification integrations
- [Route](https://docs.victoriametrics.com/operator/api/#v1beta1-route) lists the routing options
