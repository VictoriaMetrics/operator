---
weight: 3
title: Istio
menu:
  docs:
    parent: operator-integrations
    weight: 3
---


In this guide, we'll walk through deploying and using VictoriaMetrics with [Istio](https://istio.io/) [service mesh](https://en.wikipedia.org/wiki/Service_mesh).
Istio is a tool that helps manage network traffic between your applications in Kubernetes.
We'll start with a simple setup and gradually add more advanced configurations,
covering common challenges and best practices along the way.
We recommend using the minimal viable configuration that meets your needs to avoid unnecessary complexity.

## Prerequisites

Before we dive into the details, let's set up a test Kubernetes cluster with VictoriaMetrics and Istio.
This setup will be the foundation for the rest of the tutorial, so make sure to follow each step carefully.
We'll install Istio first without enabling the mesh network. Later, we'll enable it in permissive mode and then strict mode,
showing how to adapt VictoriaMetrics to work with each setting.
Then, we proceed by installing a basic VictoriaMetrics setup, as outlined in the [Quick Start](https://docs.victoriametrics.com/operator/quick-start/) documentation.

Create a test Kubernetes cluster using [Kind](https://kind.sigs.k8s.io/):
```sh
kind create cluster --name=istio;

# Output:
# ...
# Set kubectl context to "kind-istio"
# You can now use your cluster with:
#
# kubectl cluster-info --context kind-istio
```

Install Istio:
```sh
curl -L https://istio.io/downloadIstio | ISTIO_VERSION=1.32.1 sh -;
./istio-1.32.1/bin/istioctl install --set profile=minimal -y;

# Output:
# ...
# ✔ Istio core installed ⛵️
# ✔ Istiod installed 🧠
# ✔ Installation complete
```
These commands download and install Istio service mesh with the `minimal` profile, which deploys only `istiod` and no gateways.

On OpenShift, install the [OpenShift Service Mesh](https://docs.redhat.com/en/documentation/red_hat_openshift_service_mesh/latest/html-single/installing/index) operator instead
and create `Istio` and `IstioCNI` resources.

Now, install:
- VictoriaMetrics [operator](https://docs.victoriametrics.com/operator/quick-start/#operator)
- VictoriaMetrics [storage](https://docs.victoriametrics.com/operator/quick-start/#storage)
- VictoriaMetrics [agent and demo-app](https://docs.victoriametrics.com/operator/quick-start/#scraping)

## Ambient mode

In [ambient mode](https://istio.io/latest/docs/ambient/overview/), Istio handles network traffic management using a proxy on each node (Layer 4) 
and optionally another proxy for each namespace (Layer 7).
You don't need to make any changes to your applications or VictoriaMetrics pods if you're using ambient mode. 
So, you can skip the next sections as they solely related to [sidecar mode](https://istio.io/latest/docs/setup/).

Label the namespaces of VictoriaMetrics components, the operator (assuming it's running in the `vm-operator` namespace) and the clients to add them to the mesh:

```sh
kubectl label namespace vm istio.io/dataplane-mode=ambient;
kubectl label namespace vm-operator istio.io/dataplane-mode=ambient;
```

Pods keep running as before and need no restart or sidecar.
The operator needs no special settings either:

- `appProtocol` hints are not used. `ztunnel` proxies at Layer 4 and does not detect protocols, so `vminsert` and `vmselect` connect to `vmstorage` without handshake timeouts.
- With a mesh-wide `STRICT` `PeerAuthentication`, `VMAgent` scrapes pod IPs over plain `http`: `ztunnel` wraps the traffic in mTLS. `serviceScrapeSpec` with `tlsConfig` and the `VMAgent` certificate patch from the strict policy are not needed.
- `waitForConfigReload` on `VMAuth` works without a `PeerAuthentication` override, as long as the operator namespace is in the mesh. `ztunnel` rejects plain-text requests from namespaces outside the mesh in `STRICT` mode, and the reconcile fails with `timed out waiting for ... to reload config`.
- Do not mix sidecar and ambient pods of the same components in `STRICT` mode. A sidecar pod sends plain text to an ambient pod, and `ztunnel` rejects it with `explicitly denied by: istio-system/istio_converted_static_strict`. Remove the sidecars before you switch.

## Permissive policy

Everything should work without any changes as long as both 
the application and the VictoriaMetrics pods are using a permissive [peer authentication policy](https://istio.io/latest/docs/tasks/security/authentication/authn-policy/).
In this mode, Istio proxy sidecar will attempt to secure traffic when possible. 
However, scraping requests from VMAgent will still be sent as plain text.

Here we just check that everything works as expected.
If you followed the [prerequisites](https://docs.victoriametrics.com/operator/integrations/istio/#prerequisites) steps, 
VictoriaMetrics and Istio should already be installed and running in your Kubernetes cluster.
However, at this point, traffic is not yet flowing through the service mesh. 
To enable the mesh, create a PeerAuthentication policy and ensure Istio sidecar injection is enabled in the namespaces `default` and `vm`:

Create the policy:
```sh
cat <<'EOF' > global-peer-authentication.yaml
apiVersion: security.istio.io/v1
kind: PeerAuthentication
metadata:
  name: default
  namespace: istio-system
spec:
  mtls:
    mode: PERMISSIVE
EOF

kubectl -n istio-system apply -f global-peer-authentication.yaml;

# Output:
# peerauthentication.security.istio.io/default created
```
The `default` policy in the `istio-system` namespace is unique because it applies mesh-wide to all services.
It configures the authentication mode as `PERMISSIVE`, enabling both unencrypted and encrypted traffic.

Run the following commands to enable Istio sidecar injection:
```sh
kubectl label namespace default istio-injection=enabled;
kubectl label namespace vm istio-injection=enabled;

# Output:
# namespace/default labeled
# namespace/vm labeled
```
Applying the `istio-injection=enabled` label signals Istio to inject the sidecar proxy into every pod launched in these namespaces. 
This allows your workloads to seamlessly join the service mesh without modifying pod specifications.

Re-deploy services:
```sh
kubectl -n vm rollout restart deployment vm-operator;
kubectl -n vm rollout status deployment vm-operator --watch=true;

kubectl -n vm rollout restart deployment vmsingle-demo;
kubectl -n vm rollout status deployment vmsingle-demo  --watch=true;

kubectl -n vm rollout restart deployment vmagent-demo; 
kubectl -n vm rollout status deployment vmagent-demo  --watch=true;

kubectl -n default rollout restart deployment demo-app; 
kubectl -n default rollout status deployment demo-app  --watch=true;

# Output:
# ...
# deployment "vm-operator" successfully rolled out
# ...
# deployment "vmsingle-demo" successfully rolled out
# ...
# deployment "vmagent-demo" successfully rolled out
# ...
# deployment "demo-app" successfully rolled out
```

To verify that Istio sidecars have been properly injected into the pods, run:
```sh
kubectl get pods --all-namespaces  -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{range .spec.containers[*]}- {.name}{"\n"}{end}{"\n"}{end}'

# Output:
# demo-app-5b65b4d975-h47g6
# - main
# - istio-proxy
#
# istiod-7f898458c5-pq878
# - discovery
#
# ...
# vmsingle-demo-7f5dd5cfd9-pspj2
# - vmsingle
# - istio-proxy
```
At this point, pods in the `vm` and `default` namespaces have the istio-proxy injected.
Pods in other namespaces do not.

Let's check `VMAgent` istio-proxy logs to verify that it is scraping metrics from the demo app (make sure access logging is enabled on Istio side):
```sh
DEMO_APP_POD=$(kubectl get pod -n default -l "app.kubernetes.io/name=demo-app" -o jsonpath="{.items[0].metadata.name}");
DEMO_APP_POD_IP=$(kubectl get pod -n default ${DEMO_APP_POD} -o jsonpath='{.status.podIP}');
VMAGENT_POD_NAME=$(kubectl get pod -n vm -l "app.kubernetes.io/name=vmagent" -o jsonpath="{.items[0].metadata.name}");

kubectl -n vm logs -f "${VMAGENT_POD_NAME}" -c istio-proxy 2>&1 | grep "${DEMO_APP_POD_IP}";

# Output:
# [2025-05-25T11:46:50.187Z] "GET /metrics HTTP/1.1" 200 - via_upstream - "-" 0 43 2 1 "-" "vm_promscrape" "c5e5b566-d179-9e29-b02f-2c20382ae353" "10.244.0.13:8080" "10.244.0.13:8080" PassthroughCluster 10.244.0.12:57118 10.244.0.13:8080 10.244.0.12:57114 - allow_any
```
You can also check out the `VMAgent` UI by following the steps outlined in the [Quick Start - Scraping](https://docs.victoriametrics.com/operator/quick-start/#scraping) section.

## Partially strict policy

By default, `VMAgent` sends scrape requests directly to pod IP:PORT.
Istio doesn’t support `STRICT` mode for direct pod-to-pod traffic.
Instead, Istio expects traffic to go through Kubernetes Services to ensure security and [identity checks](https://istio.io/latest/docs/concepts/security/#istio-identity).

Still, we can enable `STRICT` mode across the cluster, except for the `vm` namespace.
We’ll also configure `VMAgent` to act like an Istio sidecar and use Istio certificates to encrypt traffic.
Even though `VMAgent` won’t verify the destination’s certificates (so it’s not full mTLS),
it will still encrypt the traffic and let you collect metrics from your apps.
This setup handles 99% of use cases and should work for most setups.

To do this, set `STRICT` mode for all namespaces, but keep the `vm` namespace in `PERMISSIVE` mode:
```sh
cat <<'EOF' > global-peer-authentication.yaml
apiVersion: security.istio.io/v1
kind: PeerAuthentication
metadata:
  name: default
  namespace: istio-system
spec:
  mtls:
    mode: STRICT
EOF

cat <<'EOF' > vm-ns-peer-authentication.yaml
apiVersion: security.istio.io/v1
kind: PeerAuthentication
metadata:
  name: demo
  namespace: vm
spec:
  mtls:
    mode: PERMISSIVE
EOF

kubectl -n istio-system apply -f global-peer-authentication.yaml;
kubectl -n vm apply -f vm-ns-peer-authentication.yaml;

# Output:
# peerauthentication.security.istio.io/default configured
# peerauthentication.security.istio.io/demo created
```

At this point, scraping metrics from `demo-app` will stop working.
The Istio sidecar in `demo-app` will block plain HTTP requests from `VMAgent` with a 503 error:
```sh
DEMO_APP_POD=$(kubectl get pod -n default -l "app.kubernetes.io/name=demo-app" -o jsonpath="{.items[0].metadata.name}");
DEMO_APP_POD_IP=$(kubectl get pod -n default ${DEMO_APP_POD} -o jsonpath='{.status.podIP}');
VMAGENT_POD_NAME=$(kubectl get pod -n vm -l "app.kubernetes.io/name=vmagent" -o jsonpath="{.items[0].metadata.name}");

kubectl -n vm logs -f "${VMAGENT_POD_NAME}" -c istio-proxy 2>&1 | grep "${DEMO_APP_POD_IP}";

# Output:
#[2025-05-25T11:50:20.173Z] "GET /metrics HTTP/1.1" 503 UC upstream_reset_before_response_started{connection_termination} - "-" 0 95 1 - "-" "vm_promscrape" "bd84c1bc-67c2-98fa-b0bf-1da879935bf0" "10.244.0.13:8080" "10.244.0.13:8080" PassthroughCluster 10.244.0.12:47602 10.244.0.13:8080 10.244.0.12:57114 - allow_any
```

To fix this, we’ll mount Istio-provided certificates into `VMAgent`.
We’ll create a Kustomize patch to update the `VMAgent` deployment with the needed certificate settings.
In the end, you’ll still apply `vmagent-demo.yaml` like usual, so you can also just edit the file directly:
```sh
mkdir -p vmagent-with-istio-certs;

cat <<'EOF' > vmagent-with-istio-certs/patch.yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMAgent
metadata:
  name: demo
  namespace: vm
spec:
  podMetadata:
    annotations:
      proxy.istio.io/config: |  # configure an env variable `OUTPUT_CERTS` to write certificates to the given folder
        proxyMetadata:
          OUTPUT_CERTS: /etc/istio-certs
      sidecar.istio.io/userVolumeMount: '[{"name": "istio-certs", "mountPath": "/etc/istio-certs"}]'
  volumeMounts:
    - mountPath: /etc/istio-certs/
      name: istio-certs
      readOnly: true
  volumes:
    - emptyDir:
        medium: Memory
      name: istio-certs
EOF

cat <<'EOF' > vmagent-with-istio-certs/kustomization.yaml
resources:
  - ../vmagent-demo.yaml

patches:
  - path: patch.yaml
    target:
      kind: VMAgent
      name: demo
EOF

kustomize build vmagent-with-istio-certs -o vmagent-demo.yaml --load-restrictor=LoadRestrictionsNone;
cat vmagent-demo.yaml;

# Output:
# apiVersion: operator.victoriametrics.com/v1beta1
# kind: VMAgent
# ...
```

Now, deploy the updated `VMAgent`:
```sh
kubectl -n vm apply -f vmagent-demo.yaml;
kubectl -n vm wait --for=jsonpath='{.status.updateStatus}'=operational vmagent/demo;
kubectl -n vm rollout status deployment vmagent-demo  --watch=true;

# Output:
# vmagent.operator.victoriametrics.com/demo configured
# vmagent.operator.victoriametrics.com/demo condition met
# deployment "vmagent-demo" successfully rolled out
```

Next, update the demo-app `VMServiceScrape` to use the Istio certificates:
```sh

mkdir -p demo-app-scrape-with-tls;

cat <<'EOF' > demo-app-scrape-with-tls/patch.yaml
- op: replace
  path: /spec/endpoints/0/scheme
  value: https
- op: add
  path: /spec/endpoints/0/tlsConfig
  value:
    caFile: /etc/istio-certs/root-cert.pem
    certFile: /etc/istio-certs/cert-chain.pem
    insecureSkipVerify: true
    keyFile: /etc/istio-certs/key.pem

EOF

cat <<'EOF' > demo-app-scrape-with-tls/kustomization.yaml
resources:
  - ../demo-app-scrape.yaml

patches:
  - path: patch.yaml
    target:
      kind: VMServiceScrape
      name: demo-app-service-scrape
EOF

kustomize build demo-app-scrape-with-tls -o demo-app-scrape.yaml --load-restrictor=LoadRestrictionsNone;
cat demo-app-scrape.yaml;

# Output:
# apiVersion: operator.victoriametrics.com/v1beta1
# kind: VMServiceScrape
# ...
```

At this point, everything should be working again.
Metrics from `demo-app` are now scraped over HTTPS using Istio certificates.
Metrics from `vmagent-demo` and `vmsingle-demo` are still scraped over plain HTTP,
because they run in `PERMISSIVE` mode.
Remote writes use mTLS, since `VMAgent` sends data to the `vmsingle` service.

Be sure to update all VMServiceScrape resources that target pods running in `STRICT` mode.
[Be sure not to use tlsConfig](https://istio.io/latest/docs/ops/integrations/prometheus/#tls-settings) for resources that run in `PERMISSIVE` mode.

**Note**: Do not enable VictoriaMetrics component TLS (`-tls`, `-cluster.tls`, etc.) on ports that already use Istio mTLS.
The traffic would be encrypted twice: the sidecar can't read the inner TLS stream, so HTTP metrics and routing are lost, and certificates must be managed in two places.
Let the sidecar encrypt the traffic and keep the application ports plain.
If you must keep application-level TLS on a port, set `appProtocol: https` (or `tcp`) on it with `serviceSpec`,
so the sidecar doesn't try to parse the encrypted stream as HTTP.

## VMCluster

`vminsert` and `vmselect` talk to `vmstorage` over a binary RPC protocol on ports `8400` and `8401`.
If a Service port has no `appProtocol` and its name doesn't follow the [Istio naming scheme](https://istio.io/latest/docs/ops/configuration/traffic-management/protocol-selection/),
the sidecar [detects the protocol automatically](https://istio.io/latest/docs/ops/configuration/traffic-management/protocol-selection/#automatic-protocol-selection).
This detection can stall these connections, because the server waits for the client hello.
`vmselect` and `vminsert` then fail sporadically with errors like:

```
503: error occured during search: cannot fetch query results from vmstorage nodes: cannot perform search on vmstorage vmstorage-demo-0.vmstorage-demo.vm:8401:
cannot obtain connection from a pool: cannot perform "vmselect" handshake with server "vmstorage-demo-0.vmstorage-demo.vm:8401":
cannot read success response after sending hello: cannot read message with size 2: read tcp4 10.244.2.4:56728->10.244.1.4:8401: i/o timeout; read only 0 bytes
```

```
cannot dial storageNode "vmstorage-demo-0.vmstorage-demo.vm:8400": handshake error: cannot read success response after sending hello: ... i/o timeout; read only 0 bytes
```

The operator sets `appProtocol: tcp` on the `vminsert` and `vmselect` ports of the `vmstorage` Service by default, as well as on the `clusternative` ports of `vminsert` and `vmselect`. Other ports are left unchanged as they are not relying on protocol detection.

Custom appProtocols can be set using `serviceSpec`:

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMCluster
metadata:
  name: demo
  namespace: vm
spec:
  vmstorage:
    serviceSpec:
      useAsDefault: true
      spec:
        clusterIP: None
        publishNotReadyAddresses: true
        ports:
          - name: http
            port: 8482
            targetPort: 8482
            protocol: TCP
          - name: vminsert
            port: 8400
            targetPort: 8400
            protocol: TCP
            appProtocol: tcp
          - name: vmselect
            port: 8401
            targetPort: 8401
            protocol: TCP
            appProtocol: tcp
```

Restart `vminsert` and `vmselect` pods after the change, so they drop already pooled broken connections.

With older operator versions, also set `appProtocol: tcp` on the optional `clusterNativeListenPort` of `vminsert` or `vmselect` using `serviceSpec`.

## VMAuth and headless Services

In sidecar mode, Envoy does not track the endpoints of a headless Service (`clusterIP: None`).
It connects to the IP address the client has dialed, with no health checking or endpoint updates.
The operator creates headless Services for `vmselect`, `vmstorage` and the storage and select components of `VLCluster` and `VTCluster`.

`VMAuth` keeps idle keep-alive connections to its sidecar, and the sidecar binds each of them to the IP address it saw at connect time.
When the backend pod restarts and gets a new IP, a pooled connection can keep pointing at the old one.
The sidecar answers requests on it with `503 URX,UF` after a `connection_timeout` of about 30 seconds.
`VMAuth` sees a valid HTTP response and keeps the connection.
The stuck connection is picked again whenever the other connections are busy.
As a result, about 1 request per minute fails for several minutes after the restart.
It recovers only after the connection is idle for longer than `-idleConnTimeout` (50s by default) or after `VMAuth` is restarted.

Route `VMAuth` to a regular `ClusterIP` Service instead. Envoy discovers its endpoints and drops old pods at once.
Add an additional Service to the component and make the `VMUser` target use it:

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMCluster
metadata:
  name: demo
  namespace: vm
spec:
  vmselect:
    serviceSpec:
      spec:
        type: ClusterIP
---
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMUser
metadata:
  name: demo
  namespace: vm
spec:
  bearerToken: demo
  targetRefs:
    - crd:
        kind: VMCluster/vmselect
        name: demo
        namespace: vm
        useExtraService: true
      paths: ["/select/0/prometheus/.*"]
```

The operator creates the `vmselect-demo-additional-service` Service and the `VMUser` points to it.
`vmselect` pod IP changes no longer cause failed requests.

## Strict policy

With `STRICT` mode in every namespace (including the one with VictoriaMetrics components), sidecars reject all plain-text traffic.
Traffic that goes through Kubernetes Services (`remoteWrite`, queries, `vmstorage` ports, `vmalertmanager` gossip) is already encrypted by the sidecars and keeps working.
Two things send plain-text requests directly to pod IPs and break:

1. Scrapes of operator-managed components by `VMAgent`.
1. Operator requests to the `config-reloader` port, when `waitForConfigReload` is enabled on `VMAuth`.

Set `STRICT` mode for the whole mesh and remove the `PERMISSIVE` override from the [previous section](#partially-strict-policy):

```sh
kubectl -n vm delete peerauthentication demo;
```

Give `VMAgent` Istio certificates by applying the `VMAgent` patch from the [previous section](#partially-strict-policy).

Without more changes, every scrape of a pod in `STRICT` mode fails with `503`.
The operator generates a plain `http` scrape for each component,
so set `scheme` and `tlsConfig` for it via `serviceScrapeSpec.endpoints`, otherwise every scrape would fail with `503` error in `STRICT` mode.
The operator keeps endpoints defined by the user (matched by `port` name) and fills in only the missing `path`.
The `config-reloader` sidecar is scraped by `targetPort: reloader-http`, so it needs its own endpoint.

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMAuth
metadata:
  name: demo
  namespace: vm
spec:
  serviceScrapeSpec:
    endpoints:
      - port: http
        scheme: https
        tlsConfig:
          caFile: /etc/istio-certs/root-cert.pem
          certFile: /etc/istio-certs/cert-chain.pem
          keyFile: /etc/istio-certs/key.pem
          insecureSkipVerify: true
      - targetPort: reloader-http
        path: /metrics
        scheme: https
        tlsConfig:
          caFile: /etc/istio-certs/root-cert.pem
          certFile: /etc/istio-certs/cert-chain.pem
          keyFile: /etc/istio-certs/key.pem
          insecureSkipVerify: true
```

Apply the same `endpoints` to every component that runs in a `STRICT` namespace.
Only the `http` endpoint is needed for components without `config-reloader`.
`VMSingle` runs `config-reloader` only if `ingestOnlyMode: false`, or relabeling or stream aggregation rules are set.

The operator also adds its own plain-text `config-reloader` endpoint to the scrape, and it does not merge it with the endpoint from `serviceScrapeSpec`.
This endpoint stays down in `STRICT` mode, with a `503` error.
Exclude the jobs ending with `-reloader-http` from `up == 0` alerts.
The `config-reloader` metrics are still collected through the endpoint you defined.

To use `waitForConfigReload` the operator must reach the `config-reloader` port `8435`.
The operator usually runs outside the mesh, so allow plain-text traffic on this port only:

```sh
cat <<'EOF' | kubectl apply -f -
apiVersion: security.istio.io/v1
kind: PeerAuthentication
metadata:
  name: vmauth-reloader
  namespace: vm
spec:
  selector:
    matchLabels:
      app.kubernetes.io/name: vmauth
  mtls:
    mode: STRICT
  portLevelMtls:
    8435:
      mode: PERMISSIVE
EOF
```

Without it the operator fails with `timed out waiting for vm/demo to reload config`.
`VMAgent` still scrapes this port over mTLS, because a `PERMISSIVE` port accepts both.
Skip this step if `waitForConfigReload` is disabled.

Pod probes keep working, because Istio rewrites them to go through the sidecar agent.

## Scrape Istio metrics

Istio exposes metrics from two places: the control plane (`istiod`) and the `istio-proxy` sidecar of every mesh pod.
Both endpoints are plain text, so `VMAgent` scrapes them the same way in `PERMISSIVE` and `STRICT` mode.

Here is an example of `VMServiceScrape` for `istiod`:

```sh
cat <<'EOF' > istiod-scrape.yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMServiceScrape
metadata:
  name: istiod
  namespace: vm
spec:
  namespaceSelector:
    matchNames:
      - istio-system
  selector:
    matchLabels:
      istio: pilot
  endpoints:
    - port: http-monitoring
EOF

kubectl -n vm apply -f istiod-scrape.yaml;

# Output:
# vmservicescrape.operator.victoriametrics.com/istiod created
```

Scrape the sidecars with a `VMPodScrape`. Every `istio-proxy` container declares the `http-envoy-prom` port (`15090`):

```sh
cat <<'EOF' > istio-proxies-scrape.yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMPodScrape
metadata:
  name: istio-proxies
  namespace: vm
spec:
  namespaceSelector:
    any: true
  selector:
    matchExpressions:
      - key: istio-prometheus-ignore
        operator: DoesNotExist
  podMetricsEndpoints:
    - port: http-envoy-prom
      path: /stats/prometheus
EOF

kubectl -n vm apply -f istio-proxies-scrape.yaml;

# Output:
# vmpodscrape.operator.victoriametrics.com/istio-proxies created
```

See [official Istio samples for Prometheus operator](https://github.com/istio/istio/blob/master/samples/addons/extras/prometheus-operator.yaml) and [secure version](https://github.com/istio/istio/blob/master/samples/addons/extras/prometheus-secure-metrics.yaml) for more details.

The Quick Start sets `spec.selectAllByDefault: true` on `VMAgent`, so no additional configuration is needed. If you restrict which namespaces VMAgent searches, make sure that both `podScrapeNamespaceSelector` and `serviceScrapeNamespaceSelector` match the vm namespace.
If you limit `VMAgent` with `podScrapeNamespaceSelector` and `serviceScrapeNamespaceSelector`, include `vm` there.

Once the targets are up, [Istio standard metrics](https://istio.io/latest/docs/reference/config/metrics/) such as `istio_requests_total`,
`istio_request_duration_milliseconds_bucket`, `istio_tcp_sent_bytes_total`, `envoy_*` proxy statistics 
and the `pilot_*` control plane metrics would be available.

Each sidecar adds hundreds of series (`istio_requests_total` alone has one series per source, destination and response code),
so scrape only the namespaces you need if cardinality matters.
To skip a single pod, label it with `istio-prometheus-ignore`.
