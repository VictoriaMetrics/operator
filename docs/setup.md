---
weight: 2
title: Setup
menu:
  docs:
    parent: "operator"
    weight: 2
aliases:
  - /operator/setup/
  - /operator/setup/index.html
tags:
  - kubernetes
  - logs
  - metrics
---
## Installing by helm-charts

You can use one of the following official helm-charts with `vmoperator`:

- [victoria-metrics-operator helm-chart](https://docs.victoriametrics.com/helm/victoria-metrics-operator/)
- [victoria-metrics-k8s-stack helm chart](https://docs.victoriametrics.com/helm/victoria-metrics-k8s-stack/)
  (includes the `victoria-metrics-operator` helm-chart and other components for full-fledged k8s monitoring, is an alternative for [kube-prometheus-stack](https://github.com/prometheus-community/helm-charts/tree/main/charts/kube-prometheus-stack)).

For installing VictoriaMetrics operator with helm-chart follow the instructions from README of the corresponding helm-chart
([this](https://docs.victoriametrics.com/helm/victoria-metrics-operator/)
or [this](https://docs.victoriametrics.com/helm/victoria-metrics-k8s-stack/)).

in addition, you can use [quickstart guide](https://docs.victoriametrics.com/operator/quick-start/) for
installing VictoriaMetrics operator with helm-chart.

### Installing with access to a single namespace

Setting the operator's watch namespace limits reconciliation, but does not give the installer permission to create cluster-scoped resources.
Ask your cluster administrator to create the namespace, install the CRDs from the matching operator release,
and provision a ServiceAccount with the required RBAC.
Use the [single namespace RBAC example](https://github.com/VictoriaMetrics/operator/blob/master/config/examples/operator_rbac_for_single_namespace.yaml)
as a reference for the watched namespace. The Helm chart enables leader election. In the operator's namespace,
have the administrator create the [leader election Role](https://github.com/VictoriaMetrics/operator/blob/master/config/rbac/leader_election_role.yaml)
and grant it to the pre-provisioned ServiceAccount using the [RoleBinding example](https://github.com/VictoriaMetrics/operator/blob/master/config/rbac/leader_election_role_binding.yaml).

For example, if all resources and the operator reside in a pre-existing namespace named `monitoring`,
have the administrator set the leader election Role and RoleBinding namespace to `monitoring` and the binding's
ServiceAccount subject to `vm-operator` in `monitoring`. Once the administrator has provisioned the ServiceAccount
and bound the required Roles, use the following values with the standalone `victoria-metrics-operator` chart:

```yaml
# namespaced-values.yaml
watchNamespaces:
  - monitoring
crds:
  enabled: false
  plain: false
rbac:
  create: false
  aggregatedClusterRoles:
    enabled: false
serviceAccount:
  create: false
  name: vm-operator
admissionWebhooks:
  enabled: false
```

The example omits chart-managed admission webhooks, so it does not provide webhook validation.
If webhook validation is required by your cluster policy, ask the administrator to manage the installation with webhooks enabled instead.
The administrator must also manage CRD upgrades and RBAC updates when upgrading the operator.

Add the chart repository as described in the chart's installation instructions and use the existing namespace when installing:

```sh
helm upgrade --install vm-operator vm/victoria-metrics-operator \
  --namespace monitoring -f namespaced-values.yaml
```

See [namespaced mode](https://docs.victoriametrics.com/operator/configuration/#namespaced-mode) for its limitations,
including the restrictions on cluster-wide discovery and automatic PVC expansion.

### Installing without Internet access

Download a pinned version of the packaged chart on a machine with Internet access.
The published package includes its chart dependencies, so there is no need to download them in the restricted environment.

```sh
helm repo add vm https://victoriametrics.github.io/helm-charts/
helm repo update
helm search repo vm/victoria-metrics-operator --versions

CHART_VERSION=0.69.0 # replace with the chart version you intend to install
helm pull vm/victoria-metrics-operator --version "$CHART_VERSION"
```

Transfer the downloaded chart archive to the machine used for installation.
Mirror the container images required by the chart and the components you intend to deploy to a registry reachable by the cluster nodes.
Preserve their repository paths and tags. For example, mirror `victoriametrics/operator`
to `registry.example.com/victoriametrics/operator` and use:

```yaml
# registry-values.yaml
global:
  image:
    registry: registry.example.com
imagePullSecrets:
  - name: registry-credentials
```

The chart sets the registry for its container images and passes it to the operator through `VM_CONTAINERREGISTRY`.
The operator uses this prefix for its default component images, including the config reloader.
Explicit image references with their own registry and custom sidecars or init containers may need separate overrides.
The registry must contain all images and tags used by your configuration, including any enabled Helm hook jobs.
Use the component image versions for the chosen operator release, not necessarily the chart version.

Create the target namespace before installation, or ask your cluster administrator to create it.
If the registry requires authentication, provision the named image pull Secret in that namespace before installation.
The Helm chart's `imagePullSecrets` applies to chart-managed pods, not to the pods created by the operator.
Set `spec.imagePullSecrets` on your VictoriaMetrics custom resources (or the relevant component spec)
and provision the corresponding Secrets in their namespaces. Omit the pull secret references for a registry that does not require authentication.

Render the chart locally first to inspect its images and resources.
Install directly from the archive rather than referencing the online Helm repository:

```sh
CHART_VERSION=0.69.0 # use the downloaded version
helm template vm-operator "./victoria-metrics-operator-${CHART_VERSION}.tgz" \
  --namespace monitoring -f registry-values.yaml
helm upgrade --install vm-operator "./victoria-metrics-operator-${CHART_VERSION}.tgz" \
  --namespace monitoring -f registry-values.yaml
```

If access is also limited to one namespace, supply `-f namespaced-values.yaml` from the previous section to both commands,
after the administrator has prepared the cluster.

## Installing by Manifest

Obtain release from releases page:
[https://github.com/VictoriaMetrics/operator/releases](https://github.com/VictoriaMetrics/operator/releases)

We suggest use the latest release.

```sh
# Get latest release version from https://github.com/VictoriaMetrics/operator/releases/latest
export VM_VERSION=`basename $(curl -fs -o/dev/null -w %{redirect_url} https://github.com/VictoriaMetrics/operator/releases/latest)`

# Download manifest with webhook (requires CertManager to be preinstalled)
wget -O install.yaml https://github.com/VictoriaMetrics/operator/releases/download/$VM_VERSION/install-with-webhook.yaml

# Or download manifest without webhook
wget -O install.yaml https://github.com/VictoriaMetrics/operator/releases/download/$VM_VERSION/install-no-webhook.yaml
```

Operator use `vm` namespace, but you can install it to specific namespace with command:

```sh
sed -i "s/namespace: vm/namespace: YOUR_NAMESPACE/g" install.yaml
```

and apply it:

```sh
kubectl apply -f install.yaml
```

Check the status of operator

```sh
kubectl get pods -n YOUR_NAMESPACE

#NAME                           READY   STATUS    RESTARTS   AGE
#vm-operator-667dfbff55-cbvkf   1/1     Running   0          101s
```

## Installing by Kustomize

You can install operator using [Kustomize](https://kustomize.io/) by pointing to the remote kustomization file.

```sh
# Get latest release version from https://github.com/VictoriaMetrics/operator/releases/latest
export VM_VERSION=`basename $(curl -fs -o/dev/null -w %{redirect_url} https://github.com/VictoriaMetrics/operator/releases/latest)`
export NAMESPACE="whatever-namespace"

# Overlay "base-with-webhook" installs operator with webhook (requires CertManager to be preinstalled). Replace "base-with-webhook" with "default"
export OVERLAY="base-with-webhook"

cat << EOF > kustomization.yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
- github.com/VictoriaMetrics/operator/config/${OVERLAY}?ref=${VM_VERSION}

namespace: ${NAMESPACE}

images:
- name: manager
  newName: victoriametrics/operator
  newTag: ${VM_VERSION}
EOF
```

You can change [operator configuration](https://docs.victoriametrics.com/operator/setup/#configuring), or use your custom namespace see [kustomize-example](https://github.com/YuriKravetc/yurikravetc.github.io/tree/main/Operator/kustomize-example).

Build template

```sh
kustomize build . -o monitoring.yaml
```

Apply manifests

```sh
kubectl apply -f monitoring.yaml
```

Check the status of operator

```sh
kubectl get pods -n whatever-namespace

#NAME                           READY   STATUS    RESTARTS   AGE
#vm-operator-667dfbff55-cbvkf   1/1     Running   0          101s
```

## Installing by OLM

### Installing to K8s

VictoriaMetrics operator OLM package is available at [OperatorHub](https://operatorhub.io/operator/victoriametrics-operator).
Installation instructions are available there.

### Installing to Openshift

Create `Subscription` manifest with `installPlanApproval` set to `Manual` to prevent unexpected upgrades.

```yaml
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: victoriametrics-operator
  namespace: vm
spec:
  channel: beta
  installPlanApproval: Manual
  name: victoriametrics-operator
  source: community-operators
  sourceNamespace: openshift-marketplace
  startingCSV: victoriametrics-operator.v0.46.4
```

Apply manifest

```shell
oc apply -f manifest.yaml
```

After some time operator should be up and running in `vm` namespace

```shell
oc get pods -n vm
```

### Run locally

OLM bundles for published releases are produced by the release workflow.

## Custom resource definitions

The operator checks at startup that, for every enabled controller:

- its CRD is installed in the cluster;
- the operator has `list` and `watch` permissions on it. These are checked cluster-wide,
  or in each namespace from `WATCH_NAMESPACE` if it is set.

If any check fails, the operator exits with an error that names the controller and the missing CRD or permission.

To fix it, either:

- install the CRDs and RBAC rules that ship with the same operator release. Upgrade them together with the operator,
  since new releases may add new CRDs;
- or disable the controllers you do not use with the `-controller.disableReconcileFor` flag.
  For example, `-controller.disableReconcileFor=VTAgent`.
  Child controllers still require the CRDs of their parent objects. For example, `VMServiceScrape` objects are
  selected by `VMAgent`, so the `VMAgent` CRD must stay installed.

Besides `list` and `watch`, controllers need `get` and write access to their objects and to any `status`
or `finalizers` subresources they use. These permissions are not checked at startup.
If they are missing, reconciliation of the affected objects fails with a `Forbidden` error.
The RBAC rules that ship with the operator release include the permissions required by each controller.
See `config/rbac/role.yaml` at the tag of your operator release for the required rules,
for example [v0.75.2](https://github.com/VictoriaMetrics/operator/blob/v0.75.2/config/rbac/role.yaml).

Prometheus Operator CRDs, such as `ServiceMonitor` or `PrometheusRule`, are an exception.
If they are missing, the operator disables the respective [converter controllers](https://docs.victoriametrics.com/operator/integrations/prometheus/) automatically.
If they are installed and the converter controller is enabled, the operator requires `list` and `watch` permissions on them,
like for its own CRDs.

To check write permissions and changes to existing objects before an upgrade, run the operator in [dry-run mode](https://docs.victoriametrics.com/operator/configuration/#dry-run-mode).

## CPU architectures

Both operator and VictoriaMetrics have full support for the following architectures:
* amd64
* arm64 (aarch64)
* ppc64le
* s390x

No additional configuration is required for non-standard CPU architectures.

## Configuring

You can read detailed instructions about operator configuring in [this document](https://docs.victoriametrics.com/operator/configuration/).
