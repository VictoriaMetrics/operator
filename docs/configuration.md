---
weight: 4
title: Configuration
menu:
  docs:
    parent: "operator"
    weight: 4
aliases:
  - /operator/configuration/
  - /operator/configuration/index.html
tags:
  - kubernetes
  - logs
  - metrics
---

The operator is set up using [environment variables](https://docs.victoriametrics.com/operator/configuration/#environment-variables) and [command-line flags](https://docs.victoriametrics.com/operator/configuration/#flags).
Most environment variables control settings related to [Resources](https://docs.victoriametrics.com/operator/resources/), like CPU and memory defaults, image versions.
Command-line flags configure the operator itself, like leader election, TLS, webhook validation, and rate limits.

## Environment variables

Run this command {{% available_from "v0.57.0" "operator" %}} to see all environment variables your operator supports:
```sh 
OPERATOR_POD_NAME=$(kubectl get pod -l "app.kubernetes.io/name=victoria-metrics-operator"  -n vm -o jsonpath="{.items[0].metadata.name}");
kubectl exec -n vm "$OPERATOR_POD_NAME" -- /app --printDefaults 2>&1

# Output:
# KEY                   DEFAULT        REQUIRED    DESCRIPTION
# VM_METRICS_VERSION    v1.117.0       false       
# VM_LOGS_VERSION       v1.21.0        false 
# ... 
```

These are the latest operator environment variables:
{{% content "env.md" %}}

## Modify environment variables

To add environment variables to the operator, use the following [Kustomize](https://kustomize.io/)-based approach. 
This method assumes the operator was installed using the [Quick Start guide](https://docs.victoriametrics.com/operator/quick-start/#operator).
Alternatively, you can edit the manifest file directly. 
If you used Helm, apply the changes using Helm’s values configuration.

The example below customize CPU\Memory default limits for `VMSingle` resource.
The commands create a patch `add-operator-envs/patch.yaml` that adds environment variables to the operator deployment, 
a `add-operator-envs/kustomization.yaml` configuration to apply the patch, and then call `kustomize build` to rewrite the `operator-and-crds.yaml` file with the applied changes:
```sh
mkdir -p add-operator-envs;

cat <<'EOF' > add-operator-envs/patch.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: vm-operator
  namespace: vm
spec:
  template:
    spec:
      containers:
      - name: manager
        env:
        - name: VM_VMSINGLEDEFAULT_RESOURCE_LIMIT_MEM
          value: "3000Mi"
        - name: VM_VMSINGLEDEFAULT_RESOURCE_LIMIT_CPU
          value: "2400m"
EOF

cat <<'EOF' > add-operator-envs/kustomization.yaml
resources:
  - ../operator-and-crds.yaml

patches:
  - path: patch.yaml
    target:
      kind: Deployment
      name: vm-operator
EOF

kustomize build add-operator-envs -o operator-and-crds.yaml --load-restrictor=LoadRestrictionsNone;
cat operator-and-crds.yaml | grep -E -A 1 "VM_VMSINGLEDEFAULT_RESOURCE_LIMIT_MEM|VM_VMSINGLEDEFAULT_RESOURCE_LIMIT_CPU";

# Output:
#        - name: VM_VMSINGLEDEFAULT_RESOURCE_LIMIT_MEM
#          value: 3000Mi
#        - name: VM_VMSINGLEDEFAULT_RESOURCE_LIMIT_CPU
#          value: 2400m
```

Apply the changes to the operator deployment:
```
kubectl apply -f operator-and-crds.yaml;
kubectl -n vm rollout status deployment vm-operator --watch=true;

# Output:
# Waiting for deployment "vm-operator" rollout to finish: 1 old replicas are pending termination...
# Waiting for deployment "vm-operator" rollout to finish: 1 old replicas are pending termination...
# deployment "vm-operator" successfully rolled out
```

Run this command to print modified environment variables:
```sh
kubectl get deployment -n vm vm-operator \
    -o jsonpath='{range .spec.template.spec.containers[?(@.name=="manager")].env[*]}{.name}{"\n"}{end}';

# Output:
# WATCH_NAMESPACE
# VM_VMSINGLEDEFAULT_RESOURCE_LIMIT_MEM
# VM_VMSINGLEDEFAULT_RESOURCE_LIMIT_CPU
```

## Labels

Each managed by operator CRs resource has a set of labels, which is a result of `spec.managedMetadata.labels` and predefined immutable labels merge.
Immutable labels are needed to simplify dependent resources discovery and guarantee predictability in resources interconnection. List of immutable labels:

* `app.kubernetes.io/name`
* `app.kubernetes.io/instance`
* `app.kubernetes.io/component`
* `app.kubernetes.io/part-of`
* `managed-by`

In case if `spec.managedMetadata.labels` and immutable labels collision, least ones have higher priority.

## Flags

Run this command to see all flags your operator supports:
```sh 
OPERATOR_POD_NAME=$(kubectl get pod -l "app.kubernetes.io/name=victoria-metrics-operator"  -n vm -o jsonpath="{.items[0].metadata.name}");
kubectl exec -n vm "$OPERATOR_POD_NAME" -- /app --help 2>&1;

# Output:
# Usage of /app:
#   -client.burst int
#       defines K8s client burst (default 100)
# ...
```

These are the latest operator flags:
{{% content "flags.md" %}}

## Config reloader flags

These are the latest config reloader flags:
{{% content "config-reloader-flags.md" %}}

## Modify flags

To add flags to the operator, use the following [Kustomize](https://kustomize.io/)-based approach.
This method assumes the operator was installed using the [Quick Start guide](https://docs.victoriametrics.com/operator/quick-start/#operator).
Alternatively, you can edit the manifest file directly.
If you used Helm, apply the changes using Helm’s values configuration.

The example below shows how to change log level.
The commands create a patch `add-operator-flag/patch.yaml` that adds command line argument to the operator deployment,
a `add-operator-flag/kustomization.yaml` configuration to apply the patch, and then call `kustomize build` to rewrite the `operator-and-crds.yaml` file with the applied changes:
```sh
mkdir -p add-operator-flag;

cat <<'EOF' > add-operator-flag/patch.yaml
- op: add
  path: /spec/template/spec/containers/0/args/-
  value: '-zap-log-level=debug'
EOF

cat <<'EOF' > add-operator-flag/kustomization.yaml
resources:
  - ../operator-and-crds.yaml

patches:
  - path: patch.yaml
    target:
      kind: Deployment
      name: vm-operator
EOF

kustomize build add-operator-flag -o operator-and-crds.yaml --load-restrictor=LoadRestrictionsNone;
cat operator-and-crds.yaml | grep "zap-log-level";

# Output:
#        - -zap-log-level=debug
```

Apply the changes to the operator deployment:
```
kubectl apply -f operator-and-crds.yaml;
kubectl -n vm rollout status deployment vm-operator --watch=true;

# Output:
# Waiting for deployment "vm-operator" rollout to finish: 1 old replicas are pending termination...
# Waiting for deployment "vm-operator" rollout to finish: 1 old replicas are pending termination...
# deployment "vm-operator" successfully rolled out
```

Run this command to print modified flags variables:
```sh
kubectl get deployment -n vm vm-operator \
  -o jsonpath='{range .spec.template.spec.containers[?(@.name=="manager")]}{.args[*]}{end}{"\n"}'

# Output:
# --leader-elect --health-probe-bind-address=:8081 --metrics-bind-address=:8080 -zap-log-level=debug
```

## Scrape operator metrics

To collect the operator metrics, you can create a [VMServiceScrape](https://docs.victoriametrics.com/operator/resources/vmservicescrape/) resource.
Configure it to collects metrics from the pods that match the operator labels. 
Apply scrape config in `vm` namespace, same where the operator is running.

The example below works if you installed the operator using the [Quick Start - Operator](https://docs.victoriametrics.com/operator/quick-start/#operator) section.
You may need to update the match labels and\or namespace to fit your own operator setup.

```sh
cat <<'EOF' > operator-scrape.yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMServiceScrape
metadata:
  name: operator-service-scrape
  namespace: vm
spec:
  selector:
    matchLabels:
      # You might need to change the labels below
      app.kubernetes.io/instance: default
      app.kubernetes.io/name: victoria-metrics-operator
  endpoints:
    - port: http
  # Uncomment the lines below if the VMServiceScrape is applied in  a namespace
  # different from the one where the operator is running.
  # namespaceSelector:
  #  matchNames:
  #    - default
EOF

kubectl apply -f operator-scrape.yaml;
kubectl wait -n vm --for=jsonpath='{.status.updateStatus}'=operational vmservicescrape/operator-service-scrape;

# Output:
# vmservicescrape.operator.victoriametrics.com/operator-service-scrape created
# vmservicescrape.operator.victoriametrics.com/operator-service-scrape condition met
```

You can check if the operator metrics are collected correctly by using the vmagent UI.
Note, It may take a minute or two for vmagent to load the new scrape config and begin collecting the metrics.

You can find instructions for accessing the vmagent UI in the [Quick Start - Scraping](https://docs.victoriametrics.com/operator/quick-start/#scraping) section.

## Conversion of prometheus-operator objects

You can read detailed instructions about configuring prometheus-objects conversion in [this document](https://docs.victoriametrics.com/operator/integrations/prometheus/).

## Helm-charts

In [Helm charts](https://docs.victoriametrics.com/helm/) some important configuration parameters are implemented as separate flags in `values.yaml`:

### victoria-metrics-k8s-stack

For possible values refer to [parameters](https://docs.victoriametrics.com/helm/victoria-metrics-k8s-stack/#parameters).

Also, checkout [here possible ENV variables](https://docs.victoriametrics.com/operator/configuration/#environment-variables) to configure operator behaviour.
ENV variables can be set in the `victoria-metrics-operator.env` section.

```yaml
# values.yaml

victoria-metrics-operator:
  image:
    # -- Image repository
    repository: victoriametrics/operator
    # -- Image tag
    tag: v0.35.0
    # -- Image pull policy
    pullPolicy: IfNotPresent

  # -- Tells helm to remove CRD after chart remove
  cleanupCRD: true
  cleanupImage:
    repository: gcr.io/google_containers/hyperkube
    tag: v1.18.0
    pullPolicy: IfNotPresent

  operator:
    # -- By default, operator converts prometheus-operator objects.
    disable_prometheus_converter: false
    # -- Compare-options and sync-options for prometheus objects converted by operator for properly use with ArgoCD
    prometheus_converter_add_argocd_ignore_annotations: false
    # -- Enables ownership reference for converted prometheus-operator objects,
    # it will remove corresponding victoria-metrics objects in case of deletion prometheus one.
    enable_converter_ownership: false
    # -- By default, operator creates psp for its objects.
    psp_auto_creation_enabled: true

  # -- extra settings for the operator deployment. full list Ref: https://docs.victoriametrics.com/operator/vars
  env:
    # -- default version for vmsingle
    - name: VM_VMSINGLEDEFAULT_VERSION
      value: v1.136.0
    # -- container registry name prefix, e.g. docker.io
    - name: VM_CONTAINERREGISTRY
      value: ""
    # -- image for custom reloader
    - name: VM_CONFIG_RELOADER_IMAGE
      value: victoriametrics/operator:config-reloader-v0.32.0

  # By default, the operator will watch all the namespaces.
  # Specify a list of namespace names to restrict it.
  watchNamespaces: []

  # Count of operator instances (can be increased for HA mode)
  replicaCount: 1

  # -- VM operator log level
  # -- possible values: info and error.
  logLevel: "info"

  # -- Resource object
  resources:
    {}
    # limits:
    #   cpu: 120m
    #   memory: 320Mi
    # requests:
    #   cpu: 80m
    #   memory: 120Mi
```

### victoria-metrics-operator

For possible values refer to [parameters](https://docs.victoriametrics.com/helm/victoria-metrics-operator/#parameters).

Also, checkout [here possible ENV variables](https://docs.victoriametrics.com/operator/configuration/#environment-variables) to configure operator behaviour.
ENV variables can be set in the `env` section.

```yaml
# values.yaml

image:
  # -- Image repository
  repository: victoriametrics/operator
  # -- Image tag
  tag: v0.35.0
  # -- Image pull policy
  pullPolicy: IfNotPresent

operator:
  # -- By default, operator converts prometheus-operator objects.
  disable_prometheus_converter: false
  # -- Compare-options and sync-options for prometheus objects converted by operator for properly use with ArgoCD
  prometheus_converter_add_argocd_ignore_annotations: false
  # -- Enables ownership reference for converted prometheus-operator objects,
  # it will remove corresponding victoria-metrics objects in case of deletion prometheus one.
  enable_converter_ownership: false
  # -- By default, operator creates psp for its objects.
  psp_auto_creation_enabled: true

# -- extra settings for the operator deployment. full list Ref: https://docs.victoriametrics.com/operator/vars
env:
  # -- default version for vmsingle
  - name: VM_VMSINGLEDEFAULT_VERSION
    value: v1.136.0
  # -- container registry name prefix, e.g. docker.io
  - name: VM_CONTAINERREGISTRY
    value: ""
  # -- image for custom reloader
  - name: VM_CONFIG_RELOADER_IMAGE
    value: victoriametrics/operator:config-reloader-v0.32.0

# By default, the operator will watch all the namespaces.
# Specify a list of namespace names to restrict it.
watchNamespaces: []

# Count of operator instances (can be increased for HA mode)
replicaCount: 1

# -- VM operator log level
# -- possible values: info and error.
logLevel: "info"

# -- Resource object
resources:
  {}
  # limits:
  #   cpu: 120m
  #   memory: 320Mi
  # requests:
  #   cpu: 80m
  #   memory: 120Mi
```

## Namespaced mode

By default, the operator will watch all namespaces, but it can be configured to watch only specific namespace or multiple namespaces.

If you want to override this behavior, specify the namespace:

- in the `WATCH_NAMESPACE` environment variable, as a comma-separated list of namespace names;
- in the `watchNamespaces` list in the `values.yaml` file of Helm charts (see the chart version's values for older releases).

See [installing with access to a single namespace](https://docs.victoriametrics.com/operator/setup/#installing-with-access-to-a-single-namespace)
for a Helm installation when cluster-scoped resources are managed by an administrator.

In namespaced mode, the operator has the following limitations:
- it cannot make any cluster wide API calls and cannot create cluster-scoped objects such as `ClusterRole` and `ClusterRoleBinding`.
  `VMAgent` and `VMSingle` that use the operator-managed ServiceAccount get a `Role` and `RoleBinding` at each watched namespace.
  Other components that need cluster-wide access, such as `VLAgent`, must be granted permissions manually via a custom `serviceAccountName`.
- it ignores `...NamespaceSelector` fields at `VMAgent`, `VMSingle`, `VMAlert`, `VMAlertmanager`, `VMAuth` and `VMAnomaly`, and uses `WATCH_NAMESPACE` value for object matching.
- if `VMAgent` or `VMSingle` uses the operator-managed ServiceAccount, it ignores `namespaceSelector` of scrape objects and discovers targets only at the scrape object's namespace, and it doesn't select `VMNodeScrape` objects.
  Set a custom `serviceAccountName` with the required permissions to remove these limits.
- it cannot detect if a `StorageClass` allows volume expansion, so PVCs are not expanded automatically.
  Resize PVCs manually or add the `operator.victoriametrics.com/pvc-allow-volume-expansion: "true"` annotation to them.

At each watched namespace operator must have a set of required permissions, an example for a single namespace can be found at [this file](https://github.com/VictoriaMetrics/operator/blob/master/config/examples/operator_rbac_for_single_namespace.yaml).

## Dry-run mode

The `-dry-run` flag, or the `DRY_RUN=true` environment variable, checks what the operator would change in the cluster without changing anything.
For example, use it to check an operator upgrade or changes to custom resources before applying them.

In dry-run mode the operator:

- performs the same [startup checks](https://docs.victoriametrics.com/operator/setup/#custom-resource-definitions) as in normal mode,
  so it exits with an error if the CRD of an enabled controller is missing or the operator has no `list` or `watch` permission on it;
- reconciles every existing object of the enabled controllers once, in the namespaces from `WATCH_NAMESPACE`, or in all namespaces if it is not set;
- sends every create, update, patch and delete request with [server-side dry-run](https://kubernetes.io/docs/reference/using-api/api-concepts/#dry-run).
  The API server checks each request against RBAC, resource quotas, object validation and admission webhooks, but does not persist it.
  Each request is logged with the `dry-run:` prefix, for example `dry-run: Update`. Updates of most objects are also logged with the changed fields, for example `spec_diff`;
- exits after reconciling all objects. The exit code is `0` if all objects were reconciled,
  and `1` if any reconcile or object list failed, or the run was interrupted.
  Failures are logged with the `reconcile failed` and `failed to list objects` messages.

Dry-run requests are authorized like normal requests, so the operator needs the same RBAC permissions as in normal mode.

Run it as a Kubernetes `Job` with the same image, ServiceAccount, environment variables and flags as the operator `Deployment`,
so it checks the same configuration. A `Deployment` restarts the operator after each run.
The webhook and leader election are not needed in dry-run mode. For example:

```yaml
apiVersion: batch/v1
kind: Job
metadata:
  name: vm-operator-dry-run
  namespace: vm
spec:
  backoffLimit: 0
  template:
    spec:
      # the ServiceAccount of the operator Deployment
      serviceAccountName: <operator-service-account>
      restartPolicy: Never
      containers:
        - name: manager
          image: victoriametrics/operator:<version>
          # copy flags and environment variables, such as WATCH_NAMESPACE, from the operator Deployment
          args:
            - -dry-run
```

Dry-run mode has the following limitations:

- it does not wait for workloads and child objects to become ready, and does not perform rolling updates, since the changes are not persisted;
- objects created during the dry run do not exist for the next reconcile steps and for other objects.
  For example, a `VMServiceScrape` created for a new `VMSingle` is not selected by `VMAgent` during the same dry run;
- the reconcile of an object stops at the first rejected request, so later requests for this object are not checked;
- pods are not created, so checks that apply to pods, such as [Pod Security admission](https://kubernetes.io/docs/concepts/security/pod-security-admission/) in `enforce` mode,
  `LimitRange` and quotas for CPU and memory, are not performed.

## IPv6 mode

By default, VM services are accepting only IPv4 TCP and UDP traffic..

To allow accepting IPv6 traffic set `VM_ENABLETCP6` environment variable to `true`.
With this option set all VM components and config reloaders become IPv6-compatible.

## Monitoring of cluster components

By default, operator creates [VMServiceScrape](https://docs.victoriametrics.com/operator/resources/vmservicescrape/) 
object for each component that it manages.

You can disable this behaviour with `VM_DISABLESELFSERVICESCRAPECREATION` environment variable:

```shell
VM_DISABLESELFSERVICESCRAPECREATION=false
```

Also, you can override default configuration for self-scraping with `ServiceScrapeSpec` field in each deployable resource 
(`vmcluster/select`, `vmcluster/insert`, `vmcluster/storage`, `vmagent`, `vmalert`, `vmalertmanager`, `vmauth`, `vmsingle`):

## CRD Validation

Operator supports validation admission webhook [docs](https://kubernetes.io/docs/reference/access-authn-authz/extensible-admission-controllers/)

It checks resources configuration and returns errors to caller before resource will be created at kubernetes api.
This should reduce errors and simplify debugging.

Validation hooks at operator side must be enabled with flags:

```sh
./operator
    --webhook.enable
    # optional configuration for certDir and tls names.
    --webhook.certDir=/tmp/k8s-webhook-server/serving-certs/
    --webhook.keyName=tls.key
    --webhook.certName=tls.crt
```

You have to mount correct certificates at give directory.
It can be simplified with cert-manager and kustomize command:

```sh
kustomize build config/deployments/webhook/
```

### Requirements

- Valid certificate with key must be provided to operator
- Valid CABundle must be added to the `ValidatingWebhookConfiguration`


### Useful links

- [k8s admission webhooks](https://kubernetes.io/docs/reference/access-authn-authz/admission-controllers/)

## HPA 
VictoriaMetrics operator can create and manage Kubernetes [HorizontalPodAutoscaler](https://kubernetes.io/docs/tasks/run-application/horizontal-pod-autoscale/) objects for selected VictoriaMetrics components. Configure HPA in VictoriaMetrics custom resources instead of creating `HorizontalPodAutoscaler` objects manually - the operator needs to know that a workload is autoscaled so it can preserve autoscaler-managed replica counts during reconciliation.

The operator owns generated `HorizontalPodAutoscaler` objects and keeps them synchronized with the `hpa` section of VictoriaMetrics custom resources, sets the correct `scaleTargetRef`, adds owner references and removes stale HPA objects when the CR spec changes.

### Supported resources

HPA configuration is available for:

- `VMAgent` through `spec.hpa`.
- `VMAuth` through `spec.hpa`.
- `VMCluster` components through `spec.vmselect.hpa`, `spec.vminsert.hpa`, `spec.vmstorage.hpa` and request load balancer `spec.requestsLoadBalancer.spec.hpa`.
- `VLCluster` components through `spec.vlselect.hpa`, `spec.vlinsert.hpa`, `spec.vlstorage.hpa` and request load balancer `spec.requestsLoadBalancer.spec.hpa`.
- `VTCluster` components through `spec.select.hpa`, `spec.insert.hpa`, `spec.storage.hpa` and request load balancer `spec.requestsLoadBalancer.spec.hpa`.
- `VMEstimator` select component through `spec.select.hpa`.
- `VMDistributed`:
  - `VMAuth` through `spec.vmauth.spec.hpa`.
  - zone `VMAgent` through `spec.zoneCommon.vmagent.spec.hpa` and `spec.zones[].vmagent.spec.hpa`.
  - zone `VMCluster` components through `vmselect.hpa`, `vminsert.hpa`, `vmstorage.hpa` and `requestsLoadBalancer.spec.hpa` in `spec.zoneCommon.vmcluster.spec` and `spec.zones[].vmcluster.spec`.
- `VLDistributed`:
  - `VMAuth` through `spec.vmauth.spec.hpa`.
  - zone `VLCluster` components through `vlselect.hpa`, `vlinsert.hpa`, `vlstorage.hpa` and `requestsLoadBalancer.spec.hpa` in `spec.zoneCommon.vlcluster.spec` and `spec.zones[].vlcluster.spec`.

### Configuration

The `hpa` section embeds Kubernetes `autoscaling/v2` HorizontalPodAutoscaler spec fields:

- `minReplicas` - minimum number of replicas. Defaults to `1` when omitted.
- `maxReplicas` - maximum number of replicas.
- `metrics` - metric sources used for scaling decisions.
- `behavior` - scaling behavior configuration.

The operator sets `scaleTargetRef` automatically, so it must not be specified in the VictoriaMetrics custom resource.

Example for `VMAgent`:

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMAgent
metadata:
  name: example
spec:
  remoteWrite:
    - url: http://vmsingle-example:8429/api/v1/write
  hpa:
    minReplicas: 2
    maxReplicas: 5
    metrics:
      - type: Resource
        resource:
          name: cpu
          target:
            type: Utilization
            averageUtilization: 80
```

Example for `VMCluster` `vminsert`:

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMCluster
metadata:
  name: example
spec:
  retentionPeriod: "1"
  replicationFactor: 1
  vmstorage:
    replicaCount: 1
    storageDataPath: /vm-data
  vmselect:
    replicaCount: 1
  vminsert:
    replicaCount: 2
    hpa:
      minReplicas: 2
      maxReplicas: 10
      metrics:
        - type: Resource
          resource:
            name: cpu
            target:
              type: Utilization
              averageUtilization: 75
```

### Notes

- HPA requires metrics API data, usually from [metrics-server](https://github.com/kubernetes-sigs/metrics-server) for CPU and memory resource metrics.
- For `vmselect`, enabling HPA disables `vmselect` to `vmselect` communication. Without HPA, the operator builds a static `-selectNode` list from `replicaCount`. HPA changes replica count outside the CR, so keeping that static peer list would require StatefulSet restarts on each scale event and could leave stale or missing `vmselect` peers.
- For `vmstorage`, downscaling is not supported.
- HPA and VPA may interact unexpectedly when both manage the same workload.

## VPA

VictoriaMetrics operator can create and manage [VerticalPodAutoscaler](https://github.com/kubernetes/autoscaler/tree/master/vertical-pod-autoscaler) objects for selected VictoriaMetrics components - the operator needs to know that a workload is vertically autoscaled so it can set the correct `targetRef`, add owner references, validate required policy fields and remove stale VPA objects when the CR spec changes.

The operator owns generated `VerticalPodAutoscaler` objects and keeps them synchronized with the `vpa` section of VictoriaMetrics custom resources.

### Prerequisites

VPA is not part of Kubernetes core. Install Vertical Pod Autoscaler CRDs and controller before using `vpa` sections.

Enable VPA support in the operator:

```sh
VM_VPA_API_ENABLED=true
```

If VPA support is disabled and a VictoriaMetrics custom resource contains `vpa`, reconciliation fails with validation error.

### Supported resources

VPA configuration is available for:

- `VMAgent`, `VMAuth`, `VMSingle`, `VMAlert`, `VMAlertmanager` and `VMAnomaly` through `spec.vpa`.
- `VLAgent`, `VLSingle`, `VTAgent` and `VTSingle` through `spec.vpa`.
- `VMCluster` components through `spec.vmselect.vpa`, `spec.vminsert.vpa` and `spec.vmstorage.vpa`.
- `VLCluster` components through `spec.vlselect.vpa`, `spec.vlinsert.vpa` and `spec.vlstorage.vpa`.
- `VTCluster` components through `spec.select.vpa`, `spec.insert.vpa` and `spec.storage.vpa`.
- `VMEstimator` components through `spec.storage.vpa` and `spec.select.vpa`.
- `VMDistributed`:
  - `VMAuth` through `spec.vmauth.spec.vpa`.
  - zone `VMSingle` through `spec.zoneCommon.vmsingle.spec.vpa` and `spec.zones[].vmsingle.spec.vpa`.
  - zone `VMCluster` components through `vmselect.vpa`, `vminsert.vpa` and `vmstorage.vpa` in `spec.zoneCommon.vmcluster.spec` and `spec.zones[].vmcluster.spec`.
- `VLDistributed`:
  - `VMAuth` through `spec.vmauth.spec.vpa`.
  - zone `VLAgent` through `spec.zoneCommon.vlagent.spec.vpa` and `spec.zones[].vlagent.spec.vpa`.
  - zone `VLSingle` through `spec.zoneCommon.vlsingle.spec.vpa` and `spec.zones[].vlsingle.spec.vpa`.
  - zone `VLCluster` components through `vlselect.vpa`, `vlinsert.vpa` and `vlstorage.vpa` in `spec.zoneCommon.vlcluster.spec` and `spec.zones[].vlcluster.spec`.

### Configuration

The `vpa` section embeds Kubernetes VPA spec fields:

- `updatePolicy` - controls how VPA applies resource changes to pods.
- `resourcePolicy` - controls recommendations and limits per container.
- `recommenders` - optional custom VPA recommender selectors.

The operator sets `targetRef` automatically, so it must not be specified in the VictoriaMetrics custom resource.

`updatePolicy.updateMode` and at least one `resourcePolicy.containerPolicies` entry are required.

Example for `VMAuth`:

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMAuth
metadata:
  name: example
spec:
  selectAllByDefault: true
  vpa:
    updatePolicy:
      updateMode: Auto
    resourcePolicy:
      containerPolicies:
        - containerName: vmauth
          minAllowed:
            cpu: 100m
            memory: 128Mi
          maxAllowed:
            cpu: "1"
            memory: 1Gi
```

Example for `VMCluster` `vmselect`:

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMCluster
metadata:
  name: example
spec:
  retentionPeriod: "1"
  replicationFactor: 1
  vmstorage:
    replicaCount: 1
    storageDataPath: /vm-data
  vminsert:
    replicaCount: 1
  vmselect:
    replicaCount: 2
    vpa:
      updatePolicy:
        updateMode: Auto
      resourcePolicy:
        containerPolicies:
          - containerName: vmselect
            controlledResources:
              - cpu
              - memory
            minAllowed:
              cpu: 250m
              memory: 256Mi
            maxAllowed:
              cpu: "2"
              memory: 4Gi
```

### Notes

- VPA `Auto` and `Recreate` modes can evict pods to apply recommendations. Configure PodDisruptionBudgets and replicas for availability.
- Use `updateMode: Off` when you need recommendations only.
- HPA and VPA may interact unexpectedly when both manage the same workload.

---

The following legacy links are retained for historical reference.

###### List of command-line flags

Moved to [operator/configuration/#flags](https://docs.victoriametrics.com/operator/configuration/#flags)
