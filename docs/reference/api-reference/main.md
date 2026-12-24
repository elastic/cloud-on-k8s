---
mapped_pages:
  - https://www.elastic.co/guide/en/cloud-on-k8s/current/k8s-api-reference.html
navigation_title: current
applies_to:
  deployment:
    eck: preview
---
% Generated documentation. Please do not edit.

# {{eck}} API Reference for main [k8s-api-reference-main]

## Packages
* [agent.k8s.elastic.co/v1alpha1](#agentk8selasticcov1alpha1)
* [apm.k8s.elastic.co/v1](#apmk8selasticcov1)
* [apm.k8s.elastic.co/v1beta1](#apmk8selasticcov1beta1)
* [autoops.k8s.elastic.co/v1alpha1](#autoopsk8selasticcov1alpha1)
* [autoscaling.k8s.elastic.co/v1alpha1](#autoscalingk8selasticcov1alpha1)
* [beat.k8s.elastic.co/v1beta1](#beatk8selasticcov1beta1)
* [common.k8s.elastic.co/v1](#commonk8selasticcov1)
* [common.k8s.elastic.co/v1alpha1](#commonk8selasticcov1alpha1)
* [common.k8s.elastic.co/v1beta1](#commonk8selasticcov1beta1)
* [elasticsearch.k8s.elastic.co/v1](#elasticsearchk8selasticcov1)
* [elasticsearch.k8s.elastic.co/v1beta1](#elasticsearchk8selasticcov1beta1)
* [enterprisesearch.k8s.elastic.co/v1](#enterprisesearchk8selasticcov1)
* [enterprisesearch.k8s.elastic.co/v1beta1](#enterprisesearchk8selasticcov1beta1)
* [kibana.k8s.elastic.co/v1](#kibanak8selasticcov1)
* [kibana.k8s.elastic.co/v1beta1](#kibanak8selasticcov1beta1)
* [logstash.k8s.elastic.co/v1alpha1](#logstashk8selasticcov1alpha1)
* [maps.k8s.elastic.co/v1alpha1](#mapsk8selasticcov1alpha1)
* [packageregistry.k8s.elastic.co/v1alpha1](#packageregistryk8selasticcov1alpha1)
* [stackconfigpolicy.k8s.elastic.co/v1alpha1](#stackconfigpolicyk8selasticcov1alpha1)


% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## agent.k8s.elastic.co/v1alpha1 [#agentk8selasticcov1alpha1]

Package v1alpha1 contains API Schema definitions for the agent v1alpha1 API group

### Resource Types
- [Agent](#agent)



### Agent  [#agent]

Agent is the Schema for the Agents API.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `agent.k8s.elastic.co/v1alpha1` |
| *`kind`* __string__ | `Agent` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[AgentSpec](#agentspec)__ |  |


### AgentMode (string)  [#agentmode]



:::{admonition} Appears In:
* [AgentSpec](#agentspec)

:::



### AgentSpec  [#agentspec]

AgentSpec defines the desired state of the Agent

:::{admonition} Appears In:
* [Agent](#agent)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of the Agent. |
| *`elasticsearchRefs`* __[Output](#output) array__ | ElasticsearchRefs is a reference to a list of Elasticsearch clusters running in the same Kubernetes cluster.<br>Due to existing limitations, only a single ES cluster is currently supported. |
| *`image`* __string__ | Image is the Agent Docker image to deploy. Version has to match the Agent in the image. |
| *`config`* __[Config](#config)__ | Config holds the Agent configuration. At most one of [`Config`, `ConfigRef`] can be specified. |
| *`configRef`* __[ConfigSource](#configsource)__ | ConfigRef contains a reference to an existing Kubernetes Secret holding the Agent configuration.<br>Agent settings must be specified as yaml, under a single "agent.yml" entry. At most one of [`Config`, `ConfigRef`]<br>can be specified. |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | SecureSettings is a list of references to Kubernetes Secrets containing sensitive configuration options for the Agent.<br>Secrets data can be then referenced in the Agent config using the Secret's keys or as specified in `Entries` field of<br>each SecureSetting. |
| *`serviceAccountName`* __string__ | ServiceAccountName is used to check access from the current resource to an Elasticsearch resource in a different namespace.<br>Can only be used if ECK is enforcing RBAC on references. |
| *`resources`* __[Resources](#resources)__ | Resources provides a shorthand to set CPU and Memory resources on the Agent container. When set, these<br>values override any CPU or memory resource settings specified in the DaemonSet, Deployment, or StatefulSet<br>PodTemplate for the primary Agent container. To set resources on other containers, use the PodTemplate. |
| *`daemonSet`* __[DaemonSetSpec](#daemonsetspec)__ | DaemonSet specifies the Agent should be deployed as a DaemonSet, and allows providing its spec.<br>Cannot be used along with `deployment` or `statefulSet`. |
| *`deployment`* __[DeploymentSpec](#deploymentspec)__ | Deployment specifies the Agent should be deployed as a Deployment, and allows providing its spec.<br>Cannot be used along with `daemonSet` or `statefulSet`. |
| *`statefulSet`* __[StatefulSetSpec](#statefulsetspec)__ | StatefulSet specifies the Agent should be deployed as a StatefulSet, and allows providing its spec.<br>Cannot be used along with `daemonSet` or `deployment`. |
| *`revisionHistoryLimit`* __integer__ | RevisionHistoryLimit is the number of revisions to retain to allow rollback in the underlying DaemonSet or Deployment or StatefulSet. |
| *`http`* __[HTTPConfigWithClientOptions](#httpconfigwithclientoptions)__ | HTTP holds the HTTP layer configuration for the Agent in Fleet mode with Fleet Server enabled.<br>Set tls.client.authentication to true to require connecting Elastic Agents to present a client<br>certificate (requires an Enterprise license and Elastic Agent 8.19.19+, 9.3.8+, 9.4.4+, or 9.5.0+). |
| *`mode`* __[AgentMode](#agentmode)__ | Mode specifies the runtime mode for the Agent. The configuration can be specified locally through<br>`config` or `configRef` (`standalone` mode), or come from Fleet during runtime (`fleet` mode). Starting with<br>version 8.13.0 Fleet-managed agents support advanced configuration via a local configuration file.<br>See https://www.elastic.co/docs/reference/fleet/advanced-kubernetes-managed-by-fleet<br>Defaults to `standalone` mode. |
| *`fleetServerEnabled`* __boolean__ | FleetServerEnabled determines whether this Agent will launch Fleet Server. Don't set unless `mode` is set to `fleet`. |
| *`policyID`* __string__ | PolicyID determines into which Agent Policy this Agent will be enrolled.<br>This field will become mandatory in a future release, default policies are deprecated since 8.1.0. |
| *`spaceID`* __string__ | SpaceID is the ID of the Space where the Agent Policy is defined.<br>When empty, the default Space is used. Only effective for Kibana version 9.1.0+. |
| *`kibanaRef`* __[ObjectSelector](#objectselector)__ | KibanaRef is a reference to Kibana where Fleet should be set up and this Agent should be enrolled. Don't set<br>unless `mode` is set to `fleet`. |
| *`fleetServerRef`* __[FleetServerSelector](#fleetserverselector)__ | FleetServerRef is a reference to Fleet Server that this Agent should connect to obtain its configuration.<br>Don't set unless `mode` is set to `fleet`.<br>References to Fleet servers running outside the Kubernetes cluster using the `secretName` attribute are not supported. |


### DaemonSetSpec  [#daemonsetspec]



:::{admonition} Appears In:
* [AgentSpec](#agentspec)

:::

| Field | Description |
| --- | --- |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ |  |
| *`updateStrategy`* __[DaemonSetUpdateStrategy](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#daemonsetupdatestrategy-v1-apps)__ |  |


### DeploymentSpec  [#deploymentspec]



:::{admonition} Appears In:
* [AgentSpec](#agentspec)

:::

| Field | Description |
| --- | --- |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ |  |
| *`replicas`* __integer__ |  |
| *`strategy`* __[DeploymentStrategy](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#deploymentstrategy-v1-apps)__ |  |


### Output  [#output]



:::{admonition} Appears In:
* [AgentSpec](#agentspec)

:::

| Field | Description |
| --- | --- |
| *`ElasticsearchSelector`* __[ElasticsearchSelector](#elasticsearchselector)__ |  |
| *`outputName`* __string__ |  |


### StatefulSetSpec  [#statefulsetspec]



:::{admonition} Appears In:
* [AgentSpec](#agentspec)

:::

| Field | Description |
| --- | --- |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ |  |
| *`replicas`* __integer__ |  |
| *`serviceName`* __string__ |  |
| *`podManagementPolicy`* __[PodManagementPolicyType](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podmanagementpolicytype-v1-apps)__ | PodManagementPolicy controls how pods are created during initial scale up,<br>when replacing pods on nodes, or when scaling down. The default policy is<br>`Parallel`, where pods are created in parallel to match the desired scale<br>without waiting, and on scale down will delete all pods at once.<br>The alternative policy is `OrderedReady`, the default for vanilla kubernetes<br>StatefulSets, where pods are created in increasing order in increasing order<br>(pod-0, then pod-1, etc.) and the controller will wait until each pod is ready before<br>continuing. When scaling down, the pods are removed in the opposite order. |
| *`volumeClaimTemplates`* __[PersistentVolumeClaim](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#persistentvolumeclaim-v1-core) array__ | VolumeClaimTemplates is a list of persistent volume claims to be used by each Pod.<br>Every claim in this list must have a matching volumeMount in one of the containers defined in the PodTemplate.<br>Items defined here take precedence over any default claims added by the operator with the same name. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## apm.k8s.elastic.co/v1 [#apmk8selasticcov1]

Package v1 contains API schema definitions for managing APM Server resources.

### Resource Types
- [ApmServer](#apmserver)



### ApmServer  [#apmserver]

ApmServer represents an APM Server resource in a Kubernetes cluster.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `apm.k8s.elastic.co/v1` |
| *`kind`* __string__ | `ApmServer` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[ApmServerSpec](#apmserverspec)__ |  |


### ApmServerSpec  [#apmserverspec]

ApmServerSpec holds the specification of an APM Server.

:::{admonition} Appears In:
* [ApmServer](#apmserver)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of the APM Server. |
| *`image`* __string__ | Image is the APM Server Docker image to deploy. |
| *`count`* __integer__ | Count of APM Server instances to deploy. |
| *`config`* __[Config](#config)__ | Config holds the APM Server configuration. See: https://www.elastic.co/docs/solutions/observability/apm/apm-server/configure |
| *`http`* __[HTTPConfig](#httpconfig)__ | HTTP holds the HTTP layer configuration for the APM Server resource. |
| *`elasticsearchRef`* __[ElasticsearchSelector](#elasticsearchselector)__ | ElasticsearchRef is a reference to the output Elasticsearch cluster running in the same Kubernetes cluster. |
| *`kibanaRef`* __[ObjectSelector](#objectselector)__ | KibanaRef is a reference to a Kibana instance running in the same Kubernetes cluster.<br>It allows APM agent central configuration management in Kibana. |
| *`resources`* __[Resources](#resources)__ | Resources provides a shorthand to set CPU and Memory resources on the APM Server container. When set, these<br>values override any CPU or memory resource settings specified in the PodTemplate for the primary APM Server<br>container. To set resources on other containers, use the PodTemplate. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on) for the APM Server pods. |
| *`revisionHistoryLimit`* __integer__ | RevisionHistoryLimit is the number of revisions to retain to allow rollback in the underlying Deployment. |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | SecureSettings is a list of references to Kubernetes secrets containing sensitive configuration options for APM Server. |
| *`serviceAccountName`* __string__ | ServiceAccountName is used to check access from the current resource to a resource (for ex. Elasticsearch) in a different namespace.<br>Can only be used if ECK is enforcing RBAC on references. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## apm.k8s.elastic.co/v1beta1 [#apmk8selasticcov1beta1]

Package v1beta1 contains API schema definitions for managing APM Server resources.

### Resource Types
- [ApmServer](#apmserver)



### ApmServer  [#apmserver]

ApmServer represents an APM Server resource in a Kubernetes cluster.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `apm.k8s.elastic.co/v1beta1` |
| *`kind`* __string__ | `ApmServer` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[ApmServerSpec](#apmserverspec)__ |  |


### ApmServerSpec  [#apmserverspec]

ApmServerSpec holds the specification of an APM Server.

:::{admonition} Appears In:
* [ApmServer](#apmserver)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of the APM Server. |
| *`image`* __string__ | Image is the APM Server Docker image to deploy. |
| *`count`* __integer__ | Count of APM Server instances to deploy. |
| *`config`* __[Config](#config)__ | Config holds the APM Server configuration. See: https://www.elastic.co/docs/solutions/observability/apm/apm-server/configure |
| *`http`* __[HTTPConfig](#httpconfig)__ | HTTP holds the HTTP layer configuration for the APM Server resource. |
| *`elasticsearchRef`* __[ObjectSelector](#objectselector)__ | ElasticsearchRef is a reference to the output Elasticsearch cluster running in the same Kubernetes cluster. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on) for the APM Server pods. |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | SecureSettings is a list of references to Kubernetes secrets containing sensitive configuration options for APM Server. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## autoops.k8s.elastic.co/v1alpha1 [#autoopsk8selasticcov1alpha1]

Package v1alpha1 contains API schema definitions for managing AutoOpsAgentPolicy resources.

### Resource Types
- [AutoOpsAgentPolicy](#autoopsagentpolicy)



### AutoOpsAgentPolicy  [#autoopsagentpolicy]

AutoOpsAgentPolicy represents an Elastic AutoOps Policy resource in a Kubernetes cluster.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `autoops.k8s.elastic.co/v1alpha1` |
| *`kind`* __string__ | `AutoOpsAgentPolicy` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[AutoOpsAgentPolicySpec](#autoopsagentpolicyspec)__ |  |


### AutoOpsAgentPolicySpec  [#autoopsagentpolicyspec]



:::{admonition} Appears In:
* [AutoOpsAgentPolicy](#autoopsagentpolicy)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of the AutoOpsAgentPolicy. |
| *`resourceSelector`* __[LabelSelector](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#labelselector-v1-meta)__ | ResourceSelector is a label selector for the resources to be configured.<br>Any Elasticsearch instances that match the selector will be configured to send data to AutoOps. |
| *`namespaceSelector`* __[LabelSelector](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#labelselector-v1-meta)__ | NamespaceSelector is a namespace selector for the resources to be configured.<br>Any Elasticsearch instances that belong to the selected namespaces will be configured to send data to AutoOps. |
| *`autoOpsRef`* __[AutoOpsRef](#autoopsref)__ | AutoOpsRef defines a reference to a secret containing connection details for AutoOps via Cloud Connect. |
| *`image`* __string__ | Image is the AutoOps Agent Docker image to deploy. |
| *`resources`* __[Resources](#resources)__ | Resources provides a shorthand to set CPU and Memory resources on the AutoOps Agent container.<br>When set, these values override any CPU or memory resource settings specified in the PodTemplate for<br>the primary AutoOps Agent container. To set resources on other containers, use the PodTemplate. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on) for the Agent pods |
| *`revisionHistoryLimit`* __integer__ | RevisionHistoryLimit is the number of revisions to retain to allow rollback in the underlying Deployment. |
| *`serviceAccountName`* __string__ | ServiceAccountName is used to check access to Elasticsearch resources in different namespaces.<br>Can only be used if ECK is enforcing RBAC on references (--enforce-rbac-on-refs flag).<br>The service account must have "get" permission on elasticsearch.k8s.elastic.co/elasticsearches<br>in the target namespaces. |
| *`config`* __[Config](#config)__ | Config holds additional OpenTelemetry collector configuration for the AutoOps agent.<br>User-supplied settings are merged between the operator baseline defaults and the<br>operator-owned mandatory settings, which always take final precedence. This allows<br>tuning knobs such as the sending_queue sizing, appending custom metricbeat modules,<br>or defining additional exporters and pipelines. Supplying at least one autoops_es<br>module replaces the operator's built-in modules entirely, giving full control over<br>which metricsets are collected and at what period. Elasticsearch connection details<br>(hosts, SSL), OTLP endpoint and authorization, and the healthcheck extension are<br>always injected by the operator and cannot be overridden.<br>At most one of [`config`, `configRef`] can be specified. |
| *`configRef`* __[ConfigSource](#configsource)__ | ConfigRef references a Kubernetes Secret holding the AutoOps agent configuration<br>under the `autoops_es.yml` key. Applies the same merge semantics as `config`.<br>At most one of [`config`, `configRef`] can be specified. |


### AutoOpsRef  [#autoopsref]

AutoOpsRef defines a reference to a secret containing connection details for AutoOps via Cloud Connect.

:::{admonition} Appears In:
* [AutoOpsAgentPolicySpec](#autoopsagentpolicyspec)

:::

| Field | Description |
| --- | --- |
| *`secretName`* __string__ | SecretName references a Secret containing connection details for external AutoOps.<br>Required when connecting via Cloud Connect. The secret must contain:<br>- `cloud-connected-mode-api-key`: Cloud Connected Mode API key<br>- `autoops-otel-url`: AutoOps OpenTelemetry endpoint URL<br>- `cloud-connected-mode-api-url`: (optional) Cloud Connected Mode API URL<br>This field cannot be used in combination with `name`. |







% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## autoscaling.k8s.elastic.co/v1alpha1 [#autoscalingk8selasticcov1alpha1]

Package v1alpha1 contains API schema definitions for managing ElasticsearchAutoscaler resources.

### Resource Types
- [ElasticsearchAutoscaler](#elasticsearchautoscaler)



### ElasticsearchAutoscaler  [#elasticsearchautoscaler]

ElasticsearchAutoscaler represents an ElasticsearchAutoscaler resource in a Kubernetes cluster.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `autoscaling.k8s.elastic.co/v1alpha1` |
| *`kind`* __string__ | `ElasticsearchAutoscaler` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[ElasticsearchAutoscalerSpec](#elasticsearchautoscalerspec)__ |  |


### ElasticsearchAutoscalerSpec  [#elasticsearchautoscalerspec]

ElasticsearchAutoscalerSpec holds the specification of an Elasticsearch autoscaler resource.

:::{admonition} Appears In:
* [ElasticsearchAutoscaler](#elasticsearchautoscaler)

:::

| Field | Description |
| --- | --- |
| *`elasticsearchRef`* __[ElasticsearchRef](#elasticsearchref)__ |  |
| *`pollingPeriod`* __[Duration](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#duration-v1-meta)__ | PollingPeriod is the period at which to synchronize with the Elasticsearch autoscaling API. |


### ElasticsearchRef  [#elasticsearchref]

ElasticsearchRef is a reference to an Elasticsearch cluster that exists in the same namespace.

:::{admonition} Appears In:
* [ElasticsearchAutoscalerSpec](#elasticsearchautoscalerspec)

:::

| Field | Description |
| --- | --- |
| *`name`* __string__ | Name is the name of the Elasticsearch resource to scale automatically. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## beat.k8s.elastic.co/v1beta1 [#beatk8selasticcov1beta1]

Package v1beta1 contains API Schema definitions for the beat v1beta1 API group

### Resource Types
- [Beat](#beat)



### Beat  [#beat]

Beat is the Schema for the Beats API.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `beat.k8s.elastic.co/v1beta1` |
| *`kind`* __string__ | `Beat` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[BeatSpec](#beatspec)__ |  |


### BeatSpec  [#beatspec]

BeatSpec defines the desired state of a Beat.

:::{admonition} Appears In:
* [Beat](#beat)

:::

| Field | Description |
| --- | --- |
| *`type`* __string__ | Type is the type of the Beat to deploy (filebeat, metricbeat, heartbeat, auditbeat, journalbeat, packetbeat, and so on).<br>Any string can be used, but well-known types will have the image field defaulted and have the appropriate<br>Elasticsearch roles created automatically. It also allows for dashboard setup when combined with a `KibanaRef`. |
| *`version`* __string__ | Version of the Beat. |
| *`elasticsearchRef`* __[ElasticsearchSelector](#elasticsearchselector)__ | ElasticsearchRef is a reference to an Elasticsearch cluster running in the same Kubernetes cluster. |
| *`kibanaRef`* __[ObjectSelector](#objectselector)__ | KibanaRef is a reference to a Kibana instance running in the same Kubernetes cluster.<br>It allows automatic setup of dashboards and visualizations. |
| *`image`* __string__ | Image is the Beat Docker image to deploy. Version and Type have to match the Beat in the image. |
| *`config`* __[Config](#config)__ | Config holds the Beat configuration. At most one of [`Config`, `ConfigRef`] can be specified. |
| *`configRef`* __[ConfigSource](#configsource)__ | ConfigRef contains a reference to an existing Kubernetes Secret holding the Beat configuration.<br>Beat settings must be specified as yaml, under a single "beat.yml" entry. At most one of [`Config`, `ConfigRef`]<br>can be specified. |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | SecureSettings is a list of references to Kubernetes Secrets containing sensitive configuration options for the Beat.<br>Secrets data can be then referenced in the Beat config using the Secret's keys or as specified in `Entries` field of<br>each SecureSetting. |
| *`serviceAccountName`* __string__ | ServiceAccountName is used to check access from the current resource to Elasticsearch resource in a different namespace.<br>Can only be used if ECK is enforcing RBAC on references. |
| *`resources`* __[Resources](#resources)__ | Resources provides a shorthand to set CPU and Memory resources on the Beat container. When set, these<br>values override any CPU or memory resource settings specified in the DaemonSet or Deployment PodTemplate for<br>the primary Beat container. To set resources on other containers, use the PodTemplate. |
| *`daemonSet`* __[DaemonSetSpec](#daemonsetspec)__ | DaemonSet specifies the Beat should be deployed as a DaemonSet, and allows providing its spec.<br>Cannot be used along with `deployment`. If both are absent a default for the Type is used. |
| *`deployment`* __[DeploymentSpec](#deploymentspec)__ | Deployment specifies the Beat should be deployed as a Deployment, and allows providing its spec.<br>Cannot be used along with `daemonSet`. If both are absent a default for the Type is used. |
| *`monitoring`* __[Monitoring](#monitoring)__ | Monitoring enables you to collect and ship logs and metrics for this Beat.<br>Metricbeat and/or Filebeat sidecars are configured and send monitoring data to an<br>Elasticsearch monitoring cluster running in the same Kubernetes cluster. |
| *`revisionHistoryLimit`* __integer__ | RevisionHistoryLimit is the number of revisions to retain to allow rollback in the underlying DaemonSet or Deployment. |


### DaemonSetSpec  [#daemonsetspec]



:::{admonition} Appears In:
* [BeatSpec](#beatspec)

:::

| Field | Description |
| --- | --- |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ |  |
| *`updateStrategy`* __[DaemonSetUpdateStrategy](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#daemonsetupdatestrategy-v1-apps)__ |  |


### DeploymentSpec  [#deploymentspec]



:::{admonition} Appears In:
* [BeatSpec](#beatspec)

:::

| Field | Description |
| --- | --- |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ |  |
| *`replicas`* __integer__ |  |
| *`strategy`* __[DeploymentStrategy](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#deploymentstrategy-v1-apps)__ |  |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## common.k8s.elastic.co/v1 [#commonk8selasticcov1]

Package v1 contains API schema definitions for common types used by all resources.







### AuthenticationMode (string)  [#authenticationmode]

AuthenticationMode controls how a component authenticates to Elasticsearch.

:::{admonition} Appears In:
* [ElasticsearchSelector](#elasticsearchselector)

:::



### ClientOptions  [#clientoptions]

ClientOptions configures client certificate authentication for incoming connections.

:::{admonition} Appears In:
* [TLSWithClientOptions](#tlswithclientoptions)

:::

| Field | Description |
| --- | --- |
| *`authentication`* __boolean__ | Authentication enables client authentication (enterprise-only feature). |
| *`certificateAuthorities`* __[ConfigMapRef](#configmapref)__ | CertificateAuthorities is a reference to a config map with a `ca.crt` file holding one or more PEM-encoded<br>CA certificates. Client certificates issued by these CAs are trusted when client authentication is required<br>(enterprise-only feature). All certificates must be CA certificates (with the BasicConstraints extension set to<br>CA:TRUE). If any of them is not, none of the certificates in the config map are trusted. Other PEM blocks are ignored. |


### Condition  [#condition]

Condition represents the ECK resource's condition.

:::{admonition} Appears In:
* [Conditions](#conditions)

:::

| Field | Description |
| --- | --- |
| *`type`* __[ConditionType](#conditiontype)__ |  |
| *`status`* __[ConditionStatus](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#conditionstatus-v1-core)__ |  |
| *`lastTransitionTime`* __[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#time-v1-meta)__ |  |
| *`message`* __string__ |  |


### ConditionType (string)  [#conditiontype]

ConditionType defines the condition of a resource.

:::{admonition} Appears In:
* [Condition](#condition)

:::



### Conditions ([Condition](#condition))  [#conditions]



:::{admonition} Appears In:
* [ElasticsearchStatus](#elasticsearchstatus)
* [LogstashStatus](#logstashstatus)

:::

| Field | Description |
| --- | --- |
| *`type`* __[ConditionType](#conditiontype)__ |  |
| *`status`* __[ConditionStatus](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#conditionstatus-v1-core)__ |  |
| *`lastTransitionTime`* __[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#time-v1-meta)__ |  |
| *`message`* __string__ |  |


### Config  [#config]

Config represents untyped YAML configuration.

:::{admonition} Appears In:
* [AgentSpec](#agentspec)
* [ApmServerSpec](#apmserverspec)
* [AutoOpsAgentPolicySpec](#autoopsagentpolicyspec)
* [BeatSpec](#beatspec)
* [ElasticsearchConfigPolicySpec](#elasticsearchconfigpolicyspec)
* [EnterpriseSearchSpec](#enterprisesearchspec)
* [EnterpriseSearchSpec](#enterprisesearchspec)
* [IndexTemplates](#indextemplates)
* [KibanaBackgroundTasks](#kibanabackgroundtasks)
* [KibanaConfigPolicySpec](#kibanaconfigpolicyspec)
* [KibanaSpec](#kibanaspec)
* [LogsMonitoring](#logsmonitoring)
* [LogstashSpec](#logstashspec)
* [MapsSpec](#mapsspec)
* [MetricsMonitoring](#metricsmonitoring)
* [NodeSet](#nodeset)
* [PackageRegistrySpec](#packageregistryspec)
* [Search](#search)

:::



### ConfigMapOrSecretSource  [#configmaporsecretsource]

ConfigMapOrSecretSource references configuration stored in either a Kubernetes Secret or a ConfigMap.
At most one of [secretName, configMapName] might be specified.

:::{admonition} Appears In:
* [LogstashSpec](#logstashspec)

:::

| Field | Description |
| --- | --- |
| *`secretName`* __string__ | SecretName is the name of the secret. |
| *`configMapName`* __string__ | ConfigMapName is the name of the config map. |


### ConfigMapRef  [#configmapref]

ConfigMapRef is a reference to a config map that exists in the same namespace as the referring resource.

:::{admonition} Appears In:
* [ClientOptions](#clientoptions)
* [ConfigMapOrSecretSource](#configmaporsecretsource)
* [TLSOptions](#tlsoptions)
* [TLSWithClientOptions](#tlswithclientoptions)
* [TransportTLSOptions](#transporttlsoptions)

:::

| Field | Description |
| --- | --- |
| *`configMapName`* __string__ | ConfigMapName is the name of the config map. |


### ConfigSource  [#configsource]

ConfigSource references configuration settings.

:::{admonition} Appears In:
* [AgentSpec](#agentspec)
* [AutoOpsAgentPolicySpec](#autoopsagentpolicyspec)
* [BeatSpec](#beatspec)
* [EnterpriseSearchSpec](#enterprisesearchspec)
* [EnterpriseSearchSpec](#enterprisesearchspec)
* [LogsMonitoring](#logsmonitoring)
* [LogstashSpec](#logstashspec)
* [MapsSpec](#mapsspec)
* [MetricsMonitoring](#metricsmonitoring)
* [PackageRegistrySpec](#packageregistryspec)

:::

| Field | Description |
| --- | --- |
| *`secretName`* __string__ | SecretName is the name of the secret. |




### ElasticsearchSelector  [#elasticsearchselector]

ElasticsearchSelector defines a reference to an Elasticsearch cluster managed by the operator
or a Secret describing an external cluster not managed by the operator.

:::{admonition} Appears In:
* [ApmServerSpec](#apmserverspec)
* [BeatSpec](#beatspec)
* [ElasticsearchCluster](#elasticsearchcluster)
* [EnterpriseSearchSpec](#enterprisesearchspec)
* [KibanaSpec](#kibanaspec)
* [MapsSpec](#mapsspec)
* [Output](#output)

:::

| Field | Description |
| --- | --- |
| *`namespace`* __string__ | Namespace of the Kubernetes object. If empty, defaults to the current namespace. |
| *`name`* __string__ | Name of an existing Kubernetes object corresponding to an Elastic resource managed by ECK. |
| *`serviceName`* __string__ | ServiceName is the name of an existing Kubernetes service which is used to make requests to the referenced<br>object. It has to be in the same namespace as the referenced resource. If left empty, the default HTTP service of<br>the referenced resource is used. |
| *`secretName`* __string__ | SecretName is the name of an existing Kubernetes secret that contains connection information for associating an<br>Elastic resource not managed by the operator.<br>The referenced secret must contain the following:<br>- `url`: the URL to reach the Elastic resource<br>- `username`: the username of the user to be authenticated to the Elastic resource<br>- `password`: the password of the user to be authenticated to the Elastic resource<br>- `ca.crt`: the CA certificate in PEM format (optional)<br>- `api-key`: the key to authenticate against the Elastic resource instead of a username and password (supported only for `elasticsearchRefs` in AgentSpec and in BeatSpec)<br>This field cannot be used in combination with the other fields name, namespace or serviceName. |
| *`clientCertificateSecretName`* __string__ | ClientCertificateSecretName is the name of an existing Kubernetes secret containing a client certificate<br>(tls.crt) and private key (tls.key) for client authentication to the referenced resource.<br>This field is only relevant when the referenced Elasticsearch cluster has client authentication enabled.<br>If not specified and the referenced resource requires client authentication, ECK will auto-generate a<br>client certificate. When authenticationMode is PKI, ECK binds the Elasticsearch role mapping to the<br>public key of this certificate. |
| *`authenticationMode`* __[AuthenticationMode](#authenticationmode)__ | AuthenticationMode controls how this component authenticates to Elasticsearch.<br>Credentials uses a service account token or a username and password. This is used when the field is omitted.<br>PKI uses the TLS client certificate instead, and requires Elasticsearch 9.6.0+ with<br>spec.http.tls.client.authentication and spec.auth.pki.enabled. Otherwise the association remains Pending.<br>PKI is rejected for Enterprise Search and for Fleet-managed Elastic Agents and Fleet Server, and requires<br>Elastic Maps Server 9.6.0+. |


### FleetServerSelector  [#fleetserverselector]

FleetServerSelector defines a reference to a Fleet Server managed by the operator
or a Secret describing an external Fleet Server not managed by the operator.

:::{admonition} Appears In:
* [AgentSpec](#agentspec)

:::

| Field | Description |
| --- | --- |
| *`namespace`* __string__ | Namespace of the Kubernetes object. If empty, defaults to the current namespace. |
| *`name`* __string__ | Name of an existing Kubernetes object corresponding to an Elastic resource managed by ECK. |
| *`serviceName`* __string__ | ServiceName is the name of an existing Kubernetes service which is used to make requests to the referenced<br>object. It has to be in the same namespace as the referenced resource. If left empty, the default HTTP service of<br>the referenced resource is used. |
| *`secretName`* __string__ | SecretName is the name of an existing Kubernetes secret that contains connection information for associating an<br>Elastic resource not managed by the operator.<br>The referenced secret must contain the following:<br>- `url`: the URL to reach the Elastic resource<br>- `username`: the username of the user to be authenticated to the Elastic resource<br>- `password`: the password of the user to be authenticated to the Elastic resource<br>- `ca.crt`: the CA certificate in PEM format (optional)<br>- `api-key`: the key to authenticate against the Elastic resource instead of a username and password (supported only for `elasticsearchRefs` in AgentSpec and in BeatSpec)<br>This field cannot be used in combination with the other fields name, namespace or serviceName. |
| *`clientCertificateSecretName`* __string__ | ClientCertificateSecretName is the name of an existing Kubernetes secret containing a client certificate<br>(tls.crt) and private key (tls.key) for client authentication to the referenced Fleet Server.<br>This field is only relevant when the referenced Fleet Server has client authentication enabled.<br>If not specified and the referenced Fleet Server requires client authentication, ECK will auto-generate a<br>client certificate.<br>This field can only be used when referencing a Fleet Server managed by ECK (via name); it cannot be<br>combined with secretName. |


### HTTPConfig  [#httpconfig]

HTTPConfig holds the HTTP layer configuration for resources.

:::{admonition} Appears In:
* [ApmServerSpec](#apmserverspec)
* [EnterpriseSearchSpec](#enterprisesearchspec)
* [EnterpriseSearchSpec](#enterprisesearchspec)
* [KibanaSpec](#kibanaspec)
* [MapsSpec](#mapsspec)
* [PackageRegistrySpec](#packageregistryspec)

:::

| Field | Description |
| --- | --- |
| *`service`* __[ServiceTemplate](#servicetemplate)__ | Service defines the template for the associated Kubernetes Service object. |
| *`tls`* __[TLSOptions](#tlsoptions)__ | TLS defines options for configuring TLS for HTTP. |


### HTTPConfigWithClientOptions  [#httpconfigwithclientoptions]

HTTPConfigWithClientOptions holds the HTTP layer configuration for resources.

:::{admonition} Appears In:
* [AgentSpec](#agentspec)
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`service`* __[ServiceTemplate](#servicetemplate)__ | Service defines the template for the associated Kubernetes Service object. |
| *`tls`* __[TLSWithClientOptions](#tlswithclientoptions)__ | TLS defines options for configuring TLS for HTTP. |






### KeyToPath  [#keytopath]

KeyToPath defines how to map a key in a Secret object to a filesystem path.

:::{admonition} Appears In:
* [SecretSource](#secretsource)

:::

| Field | Description |
| --- | --- |
| *`key`* __string__ | Key is the key contained in the secret. |
| *`path`* __string__ | Path is the relative file path to map the key to.<br>Path must not be an absolute file path and must not contain any ".." components. |


### LocalObjectSelector  [#localobjectselector]

LocalObjectSelector defines a reference to a Kubernetes object corresponding to an Elastic resource managed by the operator

:::{admonition} Appears In:
* [KibanaSpec](#kibanaspec)
* [RemoteCluster](#remotecluster)

:::

| Field | Description |
| --- | --- |
| *`namespace`* __string__ | Namespace of the Kubernetes object. If empty, defaults to the current namespace. |
| *`name`* __string__ | Name of an existing Kubernetes object corresponding to an Elastic resource managed by ECK. |
| *`serviceName`* __string__ | ServiceName is the name of an existing Kubernetes service which is used to make requests to the referenced<br>object. It has to be in the same namespace as the referenced resource. If left empty, the default HTTP service of<br>the referenced resource is used. |


### LogsMonitoring  [#logsmonitoring]

LogsMonitoring holds a list of Elasticsearch clusters which receive logs data from
associated resources.

:::{admonition} Appears In:
* [Monitoring](#monitoring)

:::

| Field | Description |
| --- | --- |
| *`elasticsearchRefs`* __[ObjectSelector](#objectselector) array__ | ElasticsearchRefs is a reference to a list of monitoring Elasticsearch clusters running in the same Kubernetes cluster.<br>Due to existing limitations, only a single Elasticsearch cluster is currently supported. |
| *`config`* __[Config](#config)__ | Config holds Filebeat settings merged into the configuration generated by the operator. It requires<br>`elasticsearchRefs`, and changing it restarts the pods.<br>Lists, such as `filebeat.inputs`, are appended, except in a `filebeat.modules` entry for a module the operator<br>configures: that entry is merged into the operator's, at most one is allowed per module, and its lists, such as<br>`var.paths`, replace the operator's. To disable a fileset, set `enabled: false` on it.<br>Only the Elasticsearch output can be configured. Its connection settings (hosts, credentials, TLS), those of the<br>operator's modules, and `cloud` are managed by the operator and cannot be set.<br>With an ECK-managed monitoring cluster, a custom index must match `filebeat-*`.<br>At most one of [`config`, `configRef`] can be specified. |
| *`configRef`* __[ConfigSource](#configsource)__ | ConfigRef references a Secret holding the Filebeat configuration under the `filebeat.yml` key.<br>It follows the same rules as `config`, and changing the Secret restarts the pods too.<br>At most one of [`config`, `configRef`] can be specified. |


### MetricsMonitoring  [#metricsmonitoring]

MetricsMonitoring holds a list of Elasticsearch clusters which receive monitoring data from
associated resources.

:::{admonition} Appears In:
* [Monitoring](#monitoring)

:::

| Field | Description |
| --- | --- |
| *`elasticsearchRefs`* __[ObjectSelector](#objectselector) array__ | ElasticsearchRefs is a reference to a list of monitoring Elasticsearch clusters running in the same Kubernetes cluster.<br>Due to existing limitations, only a single Elasticsearch cluster is currently supported. |
| *`config`* __[Config](#config)__ | Config holds Metricbeat settings merged into the configuration generated by the operator. It requires<br>`elasticsearchRefs`, and changing it restarts the pods.<br>Lists are appended, except in a `metricbeat.modules` entry for a module the operator configures: that entry is<br>merged into the operator's, at most one is allowed per module, and its lists replace the operator's.<br>Only the Elasticsearch output can be configured. Its connection settings (hosts, credentials, TLS), those of the<br>operator's modules, and `cloud` are managed by the operator and cannot be set.<br>With `xpack.enabled: true`, the required metricsets are always collected and `output.elasticsearch.index` does not apply.<br>At most one of [`config`, `configRef`] can be specified. |
| *`configRef`* __[ConfigSource](#configsource)__ | ConfigRef references a Secret holding the Metricbeat configuration under the `metricbeat.yml` key.<br>It follows the same rules as `config`, and changing the Secret restarts the pods too.<br>At most one of [`config`, `configRef`] can be specified. |


### Monitoring  [#monitoring]

Monitoring holds references to both the metrics, and logs Elasticsearch clusters for
configuring stack monitoring.

:::{admonition} Appears In:
* [BeatSpec](#beatspec)
* [ElasticsearchSpec](#elasticsearchspec)
* [KibanaSpec](#kibanaspec)
* [LogstashSpec](#logstashspec)

:::

| Field | Description |
| --- | --- |
| *`metrics`* __[MetricsMonitoring](#metricsmonitoring)__ | Metrics holds references to Elasticsearch clusters which receive monitoring data from this resource. |
| *`logs`* __[LogsMonitoring](#logsmonitoring)__ | Logs holds references to Elasticsearch clusters which receive log data from an associated resource. |


### ObjectSelector  [#objectselector]

ObjectSelector defines a reference to a Kubernetes object which can be an Elastic resource managed by the operator
or a Secret describing an external Elastic resource not managed by the operator.

:::{admonition} Appears In:
* [AgentSpec](#agentspec)
* [ApmServerSpec](#apmserverspec)
* [BeatSpec](#beatspec)
* [ElasticsearchSelector](#elasticsearchselector)
* [EnterpriseSearchSpec](#enterprisesearchspec)
* [FleetServerSelector](#fleetserverselector)
* [KibanaSpec](#kibanaspec)
* [LogsMonitoring](#logsmonitoring)
* [MetricsMonitoring](#metricsmonitoring)

:::

| Field | Description |
| --- | --- |
| *`namespace`* __string__ | Namespace of the Kubernetes object. If empty, defaults to the current namespace. |
| *`name`* __string__ | Name of an existing Kubernetes object corresponding to an Elastic resource managed by ECK. |
| *`serviceName`* __string__ | ServiceName is the name of an existing Kubernetes service which is used to make requests to the referenced<br>object. It has to be in the same namespace as the referenced resource. If left empty, the default HTTP service of<br>the referenced resource is used. |
| *`secretName`* __string__ | SecretName is the name of an existing Kubernetes secret that contains connection information for associating an<br>Elastic resource not managed by the operator.<br>The referenced secret must contain the following:<br>- `url`: the URL to reach the Elastic resource<br>- `username`: the username of the user to be authenticated to the Elastic resource<br>- `password`: the password of the user to be authenticated to the Elastic resource<br>- `ca.crt`: the CA certificate in PEM format (optional)<br>- `api-key`: the key to authenticate against the Elastic resource instead of a username and password (supported only for `elasticsearchRefs` in AgentSpec and in BeatSpec)<br>This field cannot be used in combination with the other fields name, namespace or serviceName. |


### PodDisruptionBudgetTemplate  [#poddisruptionbudgettemplate]

PodDisruptionBudgetTemplate defines the template for creating a PodDisruptionBudget.

:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[PodDisruptionBudgetSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#poddisruptionbudgetspec-v1-policy)__ | Spec is the specification of the PDB. |


### ResourceAllocations  [#resourceallocations]

ResourceAllocations holds optional CPU and memory quantities that the
shorthand Resources field applies to the main container's Requests or Limits.
Using pointers lets callers distinguish "no override" (nil) from "override
with a zero quantity" (non-nil pointing to a zero value).

:::{admonition} Appears In:
* [NodeSetResources](#nodesetresources)
* [Resources](#resources)

:::

| Field | Description |
| --- | --- |
| *`cpu`* __[Quantity](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#quantity-resource-api)__ | CPU overrides the main container's CPU request/limit when the parent Resources<br>is merged into a PodTemplate. A nil value means "do not override": any CPU<br>value already set on the main container in the PodTemplate is passed through<br>unchanged. Setting this field to nil does not unset a CPU value present in<br>the PodTemplate; to remove it, edit the PodTemplate's container resources.<br>A non-nil value wins over the PodTemplate's CPU, including an explicit zero quantity. |
| *`memory`* __[Quantity](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#quantity-resource-api)__ | Memory overrides the main container's memory request/limit when the parent<br>Resources is merged into a PodTemplate. A nil value means "do not override":<br>any memory value already set on the main container in the PodTemplate is<br>passed through unchanged. Setting this field to nil does not unset a memory<br>value present in the PodTemplate; to remove it, edit the PodTemplate's<br>container resources.<br>A non-nil value wins over the PodTemplate's memory, including an explicit zero quantity. |


### Resources  [#resources]

Resources is a shorthand for setting CPU and memory requests and limits on
the main application container of a pod-owning CRD. It is a simplified
alternative to the nested podTemplate.spec.containers[name=<main>].resources
path: any non-nil CPU or memory value in Requests or Limits is written to the
main container's resources at reconcile time, overriding any value already
present in the PodTemplate for the same key. Non-CPU/memory resource keys
(for example ephemeral-storage) and all other container fields set via
PodTemplate are preserved as-is.

:::{admonition} Appears In:
* [AgentSpec](#agentspec)
* [ApmServerSpec](#apmserverspec)
* [AutoOpsAgentPolicySpec](#autoopsagentpolicyspec)
* [BeatSpec](#beatspec)
* [EnterpriseSearchSpec](#enterprisesearchspec)
* [KibanaBackgroundTasks](#kibanabackgroundtasks)
* [KibanaSpec](#kibanaspec)
* [LogstashSpec](#logstashspec)
* [MapsSpec](#mapsspec)
* [NodeSetResources](#nodesetresources)
* [PackageRegistrySpec](#packageregistryspec)

:::

| Field | Description |
| --- | --- |
| *`limits`* __[ResourceAllocations](#resourceallocations)__ | Limits is the shorthand for the main container's CPU and memory limits. |
| *`requests`* __[ResourceAllocations](#resourceallocations)__ | Requests is the shorthand for the main container's CPU and memory requests. |


### SecretRef  [#secretref]

SecretRef is a reference to a secret that exists in the same namespace.

:::{admonition} Appears In:
* [ConfigMapOrSecretSource](#configmaporsecretsource)
* [ConfigSource](#configsource)
* [FileRealmSource](#filerealmsource)
* [RoleSource](#rolesource)
* [TLSOptions](#tlsoptions)
* [TLSWithClientOptions](#tlswithclientoptions)
* [TransportTLSOptions](#transporttlsoptions)

:::

| Field | Description |
| --- | --- |
| *`secretName`* __string__ | SecretName is the name of the secret. |


### SecretSource  [#secretsource]

SecretSource defines a data source based on a Kubernetes Secret.

:::{admonition} Appears In:
* [AgentSpec](#agentspec)
* [ApmServerSpec](#apmserverspec)
* [BeatSpec](#beatspec)
* [ElasticsearchConfigPolicySpec](#elasticsearchconfigpolicyspec)
* [ElasticsearchSpec](#elasticsearchspec)
* [KibanaConfigPolicySpec](#kibanaconfigpolicyspec)
* [KibanaSpec](#kibanaspec)
* [LogstashSpec](#logstashspec)
* [StackConfigPolicySpec](#stackconfigpolicyspec)

:::

| Field | Description |
| --- | --- |
| *`secretName`* __string__ | SecretName is the name of the secret. |
| *`entries`* __[KeyToPath](#keytopath) array__ | Entries define how to project each key-value pair in the secret to filesystem paths.<br>If not defined, all keys will be projected to similarly named paths in the filesystem.<br>If defined, only the specified keys will be projected to the corresponding paths. |


### SelfSignedCertificate  [#selfsignedcertificate]

SelfSignedCertificate holds configuration for the self-signed certificate generated by the operator.

:::{admonition} Appears In:
* [TLSOptions](#tlsoptions)
* [TLSWithClientOptions](#tlswithclientoptions)

:::

| Field | Description |
| --- | --- |
| *`subjectAltNames`* __[SubjectAlternativeName](#subjectalternativename) array__ | SubjectAlternativeNames is a list of SANs to include in the generated HTTP TLS certificate. |
| *`disabled`* __boolean__ | Disabled indicates that the provisioning of the self-signed certificate should be disabled. |




### ServiceTemplate  [#servicetemplate]

ServiceTemplate defines the template for a Kubernetes Service.

:::{admonition} Appears In:
* [HTTPConfig](#httpconfig)
* [HTTPConfigWithClientOptions](#httpconfigwithclientoptions)
* [LogstashService](#logstashservice)
* [RemoteClusterServer](#remoteclusterserver)
* [TransportConfig](#transportconfig)

:::

| Field | Description |
| --- | --- |
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[ServiceSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#servicespec-v1-core)__ | Spec is the specification of the service. |


### SubjectAlternativeName  [#subjectalternativename]

SubjectAlternativeName represents a SAN entry in a x509 certificate.

:::{admonition} Appears In:
* [SelfSignedCertificate](#selfsignedcertificate)
* [TransportTLSOptions](#transporttlsoptions)

:::

| Field | Description |
| --- | --- |
| *`dns`* __string__ | DNS is the DNS name of the subject. |
| *`ip`* __string__ | IP is the IP address of the subject. |


### TLSOptions  [#tlsoptions]

TLSOptions holds TLS configuration options.

:::{admonition} Appears In:
* [HTTPConfig](#httpconfig)
* [LogstashService](#logstashservice)
* [TLSWithClientOptions](#tlswithclientoptions)

:::

| Field | Description |
| --- | --- |
| *`selfSignedCertificate`* __[SelfSignedCertificate](#selfsignedcertificate)__ | SelfSignedCertificate allows configuring the self-signed certificate generated by the operator. |
| *`certificate`* __[SecretRef](#secretref)__ | Certificate is a reference to a Kubernetes secret that contains the certificate and private key for enabling TLS.<br>The referenced secret should contain the following:<br><br>- `ca.crt`: The certificate authority (optional).<br>- `tls.crt`: The certificate (or a chain).<br>- `tls.key`: The private key to the first certificate in the certificate chain. |
| *`certificateAuthorities`* __[ConfigMapRef](#configmapref)__ | CertificateAuthorities is a reference to a config map with a `ca.crt` file that contains one or more<br>x509 certificates for trusted authorities in PEM format. The operator appends them to the CA bundle it<br>hands out to clients of this resource, such as associated resources and Stack Monitoring Beats.<br>Use it if the CA that issued the certificate in `certificate` is not part of `ca.crt` in that secret.<br>Clients trust only the resulting bundle. Changes to it restart associated resources that trust it.<br>Only certificates are used, other PEM blocks are ignored. |


### TLSWithClientOptions  [#tlswithclientoptions]

TLSWithClientOptions extends TLSOptions with client authentication settings.

:::{admonition} Appears In:
* [HTTPConfigWithClientOptions](#httpconfigwithclientoptions)

:::

| Field | Description |
| --- | --- |
| *`selfSignedCertificate`* __[SelfSignedCertificate](#selfsignedcertificate)__ | SelfSignedCertificate allows configuring the self-signed certificate generated by the operator. |
| *`certificate`* __[SecretRef](#secretref)__ | Certificate is a reference to a Kubernetes secret that contains the certificate and private key for enabling TLS.<br>The referenced secret should contain the following:<br><br>- `ca.crt`: The certificate authority (optional).<br>- `tls.crt`: The certificate (or a chain).<br>- `tls.key`: The private key to the first certificate in the certificate chain. |
| *`certificateAuthorities`* __[ConfigMapRef](#configmapref)__ | CertificateAuthorities is a reference to a config map with a `ca.crt` file that contains one or more<br>x509 certificates for trusted authorities in PEM format. The operator appends them to the CA bundle it<br>hands out to clients of this resource, such as associated resources and Stack Monitoring Beats.<br>Use it if the CA that issued the certificate in `certificate` is not part of `ca.crt` in that secret.<br>Clients trust only the resulting bundle. Changes to it restart associated resources that trust it.<br>Only certificates are used, other PEM blocks are ignored. |
| *`client`* __[ClientOptions](#clientoptions)__ | Client holds client configuration options. |





% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## common.k8s.elastic.co/v1alpha1 [#commonk8selasticcov1alpha1]

Package v1alpha1 contains API schema definitions for common types used by all resources.




















% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## common.k8s.elastic.co/v1beta1 [#commonk8selasticcov1beta1]

Package v1beta1 contains API schema definitions for common types used by all resources.





### Config  [#config]

Config represents untyped YAML configuration.

:::{admonition} Appears In:
* [ApmServerSpec](#apmserverspec)
* [KibanaSpec](#kibanaspec)
* [NodeSet](#nodeset)

:::



### HTTPConfig  [#httpconfig]

HTTPConfig holds the HTTP layer configuration for resources.

:::{admonition} Appears In:
* [ApmServerSpec](#apmserverspec)
* [ElasticsearchSpec](#elasticsearchspec)
* [KibanaSpec](#kibanaspec)

:::

| Field | Description |
| --- | --- |
| *`service`* __[ServiceTemplate](#servicetemplate)__ | Service defines the template for the associated Kubernetes Service object. |
| *`tls`* __[TLSOptions](#tlsoptions)__ | TLS defines options for configuring TLS for HTTP. |


### KeyToPath  [#keytopath]

KeyToPath defines how to map a key in a Secret object to a filesystem path.

:::{admonition} Appears In:
* [SecretSource](#secretsource)

:::

| Field | Description |
| --- | --- |
| *`key`* __string__ | Key is the key contained in the secret. |
| *`path`* __string__ | Path is the relative file path to map the key to.<br>Path must not be an absolute file path and must not contain any ".." components. |


### ObjectSelector  [#objectselector]

ObjectSelector defines a reference to a Kubernetes object.

:::{admonition} Appears In:
* [ApmServerSpec](#apmserverspec)
* [KibanaSpec](#kibanaspec)

:::

| Field | Description |
| --- | --- |
| *`name`* __string__ | Name of the Kubernetes object. |
| *`namespace`* __string__ | Namespace of the Kubernetes object. If empty, defaults to the current namespace. |


### PodDisruptionBudgetTemplate  [#poddisruptionbudgettemplate]

PodDisruptionBudgetTemplate defines the template for creating a PodDisruptionBudget.

:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[PodDisruptionBudgetSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#poddisruptionbudgetspec-v1beta1-policy)__ | Spec is the specification of the PDB. |


### SecretRef  [#secretref]

SecretRef is a reference to a secret that exists in the same namespace.

:::{admonition} Appears In:
* [TLSOptions](#tlsoptions)

:::

| Field | Description |
| --- | --- |
| *`secretName`* __string__ | SecretName is the name of the secret. |


### SecretSource  [#secretsource]

SecretSource defines a data source based on a Kubernetes Secret.

:::{admonition} Appears In:
* [ApmServerSpec](#apmserverspec)
* [ElasticsearchSpec](#elasticsearchspec)
* [KibanaSpec](#kibanaspec)

:::

| Field | Description |
| --- | --- |
| *`secretName`* __string__ | SecretName is the name of the secret. |
| *`entries`* __[KeyToPath](#keytopath) array__ | Entries define how to project each key-value pair in the secret to filesystem paths.<br>If not defined, all keys will be projected to similarly named paths in the filesystem.<br>If defined, only the specified keys will be projected to the corresponding paths. |


### SelfSignedCertificate  [#selfsignedcertificate]

SelfSignedCertificate holds configuration for the self-signed certificate generated by the operator.

:::{admonition} Appears In:
* [TLSOptions](#tlsoptions)

:::

| Field | Description |
| --- | --- |
| *`subjectAltNames`* __[SubjectAlternativeName](#subjectalternativename) array__ | SubjectAlternativeNames is a list of SANs to include in the generated HTTP TLS certificate. |
| *`disabled`* __boolean__ | Disabled indicates that the provisioning of the self-signed certifcate should be disabled. |


### ServiceTemplate  [#servicetemplate]

ServiceTemplate defines the template for a Kubernetes Service.

:::{admonition} Appears In:
* [HTTPConfig](#httpconfig)

:::

| Field | Description |
| --- | --- |
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[ServiceSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#servicespec-v1-core)__ | Spec is the specification of the service. |


### SubjectAlternativeName  [#subjectalternativename]

SubjectAlternativeName represents a SAN entry in a x509 certificate.

:::{admonition} Appears In:
* [SelfSignedCertificate](#selfsignedcertificate)

:::

| Field | Description |
| --- | --- |
| *`dns`* __string__ | DNS is the DNS name of the subject. |
| *`ip`* __string__ | IP is the IP address of the subject. |


### TLSOptions  [#tlsoptions]

TLSOptions holds TLS configuration options.

:::{admonition} Appears In:
* [HTTPConfig](#httpconfig)

:::

| Field | Description |
| --- | --- |
| *`selfSignedCertificate`* __[SelfSignedCertificate](#selfsignedcertificate)__ | SelfSignedCertificate allows configuring the self-signed certificate generated by the operator. |
| *`certificate`* __[SecretRef](#secretref)__ | Certificate is a reference to a Kubernetes secret that contains the certificate and private key for enabling TLS.<br>The referenced secret should contain the following:<br><br>- `ca.crt`: The certificate authority (optional).<br>- `tls.crt`: The certificate (or a chain).<br>- `tls.key`: The private key to the first certificate in the certificate chain. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## elasticsearch.k8s.elastic.co/v1 [#elasticsearchk8selasticcov1]

Package v1 contains API schema definitions for managing Elasticsearch resources.

### Resource Types
- [Elasticsearch](#elasticsearch)



### Auth  [#auth]

Auth contains user authentication and authorization security settings for Elasticsearch.

:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`roles`* __[RoleSource](#rolesource) array__ | Roles to propagate to the Elasticsearch cluster. |
| *`fileRealm`* __[FileRealmSource](#filerealmsource) array__ | FileRealm to propagate to the Elasticsearch cluster. |
| *`disableElasticUser`* __boolean__ | DisableElasticUser disables the default elastic user that is created by ECK. |
| *`pki`* __[PKIRealm](#pkirealm)__ | PKI configures the ECK-managed PKI realm. |




### ChangeBudget  [#changebudget]

ChangeBudget defines the constraints to consider when applying changes to the Elasticsearch cluster.

:::{admonition} Appears In:
* [UpdateStrategy](#updatestrategy)

:::

| Field | Description |
| --- | --- |
| *`maxUnavailable`* __integer__ | MaxUnavailable is the maximum number of Pods that can be unavailable (not ready) during the update due to<br>circumstances under the control of the operator. Setting a negative value will disable this restriction.<br>Defaults to 1 if not specified. |
| *`maxSurge`* __integer__ | MaxSurge is the maximum number of new Pods that can be created exceeding the original number of Pods defined in<br>the specification. MaxSurge is only taken into consideration when scaling up. Setting a negative value will<br>disable the restriction. Defaults to unbounded if not specified. |




### DownscaleOperation  [#downscaleoperation]

DownscaleOperation provides details about in progress downscale operations.
**This API is in technical preview and may be changed or removed in a future release.**

:::{admonition} Appears In:
* [InProgressOperations](#inprogressoperations)

:::

| Field | Description |
| --- | --- |
| *`lastUpdatedTime`* __[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#time-v1-meta)__ |  |
| *`nodes`* __[DownscaledNode](#downscalednode) array__ | Nodes which are scheduled to be removed from the cluster. |
| *`stalled`* __boolean__ | Stalled represents a state where no progress can be made.<br>It is only available for clusters managed with the Elasticsearch shutdown API. |


### DownscaledNode  [#downscalednode]

DownscaledNode provides an overview of in progress changes applied by the operator to remove Elasticsearch nodes from the cluster.
**This API is in technical preview and may be changed or removed in a future release.**

:::{admonition} Appears In:
* [DownscaleOperation](#downscaleoperation)

:::

| Field | Description |
| --- | --- |
| *`name`* __string__ | Name of the Elasticsearch node that should be removed. |
| *`shutdownStatus`* __string__ | Shutdown status as returned by the Elasticsearch shutdown API.<br>If the Elasticsearch shutdown API is not available, the shutdown status is then inferred from the remaining<br>shards on the nodes, as observed by the operator. |
| *`explanation`* __string__ | Explanation provides details about an in progress node shutdown. It is only available for clusters managed with the<br>Elasticsearch shutdown API. |


### Elasticsearch  [#elasticsearch]

Elasticsearch represents an Elasticsearch resource in a Kubernetes cluster.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `elasticsearch.k8s.elastic.co/v1` |
| *`kind`* __string__ | `Elasticsearch` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[ElasticsearchSpec](#elasticsearchspec)__ |  |
| *`status`* __[ElasticsearchStatus](#elasticsearchstatus)__ |  |


### ElasticsearchHealth (string)  [#elasticsearchhealth]

ElasticsearchHealth is the health of the cluster as returned by the health API.

:::{admonition} Appears In:
* [ElasticsearchStatus](#elasticsearchstatus)

:::



### ElasticsearchOrchestrationPhase (string)  [#elasticsearchorchestrationphase]

ElasticsearchOrchestrationPhase is the phase Elasticsearch is in from the controller point of view.

:::{admonition} Appears In:
* [ElasticsearchStatus](#elasticsearchstatus)

:::



### ElasticsearchSpec  [#elasticsearchspec]

ElasticsearchSpec holds the specification of an Elasticsearch cluster.

:::{admonition} Appears In:
* [Elasticsearch](#elasticsearch)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of Elasticsearch. |
| *`image`* __string__ | Image is the Elasticsearch Docker image to deploy. |
| *`remoteClusterServer`* __[RemoteClusterServer](#remoteclusterserver)__ | RemoteClusterServer specifies if the remote cluster server should be enabled.<br>This must be enabled if this cluster is a remote cluster which is expected to be accessed using API key authentication. |
| *`http`* __[HTTPConfigWithClientOptions](#httpconfigwithclientoptions)__ | HTTP holds HTTP layer settings for Elasticsearch. |
| *`transport`* __[TransportConfig](#transportconfig)__ | Transport holds transport layer settings for Elasticsearch. |
| *`nodeSets`* __[NodeSet](#nodeset) array__ | NodeSets allow specifying groups of Elasticsearch nodes sharing the same configuration and Pod templates.<br>The list is keyed by nodeSet name so that Server-Side Apply tracks field ownership per nodeSet<br>and per field. Without this the list would default to atomic, and any write by the operator<br>(for example the autoscaling controller updating a node count) would claim ownership of the<br>whole nodeSets tree, conflicting with tools such as Helm that manage the rest of the spec. |
| *`updateStrategy`* __[UpdateStrategy](#updatestrategy)__ | UpdateStrategy specifies how updates to the cluster should be performed. |
| *`podDisruptionBudget`* __[PodDisruptionBudgetTemplate](#poddisruptionbudgettemplate)__ | PodDisruptionBudget provides access to the default Pod disruption budget(s) for the Elasticsearch cluster.<br>The behavior depends on the license level.<br>With a Basic license or if podDisruptionBudget.spec is not empty:<br>  The default budget doesn't allow any Pod to be removed in case the cluster is not green or if there is only one node of type `data` or `master`.<br>  In all other cases the default podDisruptionBudget sets `minAvailable` equal to the total number of nodes minus 1.<br>With an Enterprise license and if podDisruptionBudget.spec is empty:<br>  The default budget is split into multiple budgets, each targeting a specific node role type allowing additional disruptions<br>  for certain roles according to the health status of the cluster.<br>    Example:<br>      All data roles (excluding frozen): allows disruptions only when the cluster is green.<br>      All other roles: allows disruptions only when the cluster is yellow or green.<br>To disable, set `podDisruptionBudget` to the empty value (`{}` in YAML). |
| *`auth`* __[Auth](#auth)__ | Auth contains user authentication and authorization security settings for Elasticsearch. |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | SecureSettings is a list of references to Kubernetes secrets containing sensitive configuration options for Elasticsearch. |
| *`plugins`* __[PluginsSpec](#pluginsspec)__ | Plugins declares the Elasticsearch plugins to install on every node of the cluster.<br>The operator renders them into the elasticsearch-plugins.yml file, which Elasticsearch<br>uses on startup to install, upgrade and remove plugins.<br>Any plugin that is installed but not listed here is removed, including plugins baked into a custom image.<br>Requires Elasticsearch 8.17.0 or later. |
| *`serviceAccountName`* __string__ | ServiceAccountName is used to check access from the current resource to a resource (for ex. a remote Elasticsearch cluster) in a different namespace.<br>Can only be used if ECK is enforcing RBAC on references. |
| *`remoteClusters`* __[RemoteCluster](#remotecluster) array__ | RemoteClusters enables you to establish uni-directional connections to a remote Elasticsearch cluster. |
| *`volumeClaimDeletePolicy`* __[VolumeClaimDeletePolicy](#volumeclaimdeletepolicy)__ | VolumeClaimDeletePolicy sets the policy for handling deletion of PersistentVolumeClaims for all NodeSets.<br>Possible values are DeleteOnScaledownOnly and DeleteOnScaledownAndClusterDeletion. Defaults to DeleteOnScaledownAndClusterDeletion. |
| *`monitoring`* __[Monitoring](#monitoring)__ | Monitoring enables you to collect and ship log and monitoring data of this Elasticsearch cluster.<br>See https://www.elastic.co/docs/deploy-manage/monitor/stack-monitoring.<br>Metricbeat and Filebeat are deployed in the same Pod as sidecars and each one sends data to one or two different<br>Elasticsearch monitoring clusters running in the same Kubernetes cluster. |
| *`revisionHistoryLimit`* __integer__ | RevisionHistoryLimit is the number of revisions to retain to allow rollback in the underlying StatefulSets. |


### ElasticsearchStatus  [#elasticsearchstatus]

ElasticsearchStatus represents the observed state of Elasticsearch.

:::{admonition} Appears In:
* [Elasticsearch](#elasticsearch)

:::

| Field | Description |
| --- | --- |
| *`availableNodes`* __integer__ | AvailableNodes is the number of available instances. |
| *`version`* __string__ | Version of the stack resource currently running. During version upgrades, multiple versions may run<br>in parallel: this value specifies the lowest version currently running. |
| *`health`* __[ElasticsearchHealth](#elasticsearchhealth)__ |  |
| *`phase`* __[ElasticsearchOrchestrationPhase](#elasticsearchorchestrationphase)__ |  |
| *`conditions`* __[Conditions](#conditions)__ | Conditions holds the current service state of an Elasticsearch cluster.<br>ResourcesAwareManagement reports whether the operator could compute CPU, memory, and storage<br>for the Elasticsearch Desired Nodes API. Present only for Elasticsearch 8.3 and later.<br>True means resources were calculated and the operator will attempt to publish Desired Nodes when<br>Elasticsearch is reachable. False means calculation failed for at least one NodeSet; the operator<br>then attempts to clear Desired Nodes when Elasticsearch is reachable. The condition reflects<br>resource calculation, not whether a Desired Nodes API call has already succeeded. The Elasticsearch<br>resource is still reconciled. |
| *`inProgressOperations`* __[InProgressOperations](#inprogressoperations)__ | InProgressOperations represents changes being applied by the operator to the Elasticsearch cluster.<br>**This API is in technical preview and may be changed or removed in a future release.** |
| *`observedGeneration`* __integer__ | ObservedGeneration is the most recent generation observed for this Elasticsearch cluster.<br>It corresponds to the metadata generation, which is updated on mutation by the API Server.<br>If the generation observed in status diverges from the generation in metadata, the Elasticsearch<br>controller has not yet processed the changes contained in the Elasticsearch specification. |


### FieldSecurity  [#fieldsecurity]



:::{admonition} Appears In:
* [Search](#search)

:::

| Field | Description |
| --- | --- |
| *`grant`* __string array__ |  |
| *`except`* __string array__ |  |


### FileRealmSource  [#filerealmsource]

FileRealmSource references users to create in the Elasticsearch cluster.

:::{admonition} Appears In:
* [Auth](#auth)

:::

| Field | Description |
| --- | --- |
| *`secretName`* __string__ | SecretName is the name of the secret. |


### InProgressOperations  [#inprogressoperations]

InProgressOperations provides details about in progress changes applied by the operator on the Elasticsearch cluster.
**This API is in technical preview and may be changed or removed in a future release.**

:::{admonition} Appears In:
* [ElasticsearchStatus](#elasticsearchstatus)

:::

| Field | Description |
| --- | --- |
| *`downscale`* __[DownscaleOperation](#downscaleoperation)__ |  |
| *`upgrade`* __[UpgradeOperation](#upgradeoperation)__ |  |
| *`upscale`* __[UpscaleOperation](#upscaleoperation)__ |  |


### NewNode  [#newnode]



:::{admonition} Appears In:
* [UpscaleOperation](#upscaleoperation)

:::

| Field | Description |
| --- | --- |
| *`name`* __string__ | Name of the Elasticsearch node that should be added to the cluster. |
| *`status`* __[NewNodeStatus](#newnodestatus)__ | NewNodeStatus states if a new node is being created, or if the upscale is delayed. |
| *`message`* __string__ | Optional message to explain why a node may not be immediately added. |


### NewNodeStatus (string)  [#newnodestatus]

NewNodeStatus provides details about the status of nodes which are expected to be created and added to the Elasticsearch cluster.
**This API is in technical preview and may be changed or removed in a future release.**

:::{admonition} Appears In:
* [NewNode](#newnode)

:::







### NodeSet  [#nodeset]

NodeSet is the specification for a group of Elasticsearch nodes sharing the same configuration and a Pod template.

:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`name`* __string__ | Name of this set of nodes. Becomes a part of the Elasticsearch node.name setting. |
| *`config`* __[Config](#config)__ | Config holds the Elasticsearch configuration. |
| *`count`* __integer__ | Count of Elasticsearch nodes to deploy.<br>If the node set is managed by an autoscaling policy the initial value is automatically set by the autoscaling controller. |
| *`resources`* __[NodeSetResources](#nodesetresources)__ | Resources specifies the resource requests and limits (CPU and Memory only) for the Elasticsearch nodes in this NodeSet. When set, these override the resource requests and limits set in the PodTemplate for the primary Elasticsearch container. To set the resources for other containers, use the PodTemplate.Spec.Containers[].Resources field.<br>It also carries the storage request applied to this NodeSet's data volume claim. |
| *`zoneAwareness`* __[ZoneAwareness](#zoneawareness)__ | ZoneAwareness enables automatic topology-aware scheduling and shard-awareness configuration. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on) for the Pods belonging to this NodeSet. |
| *`volumeClaimTemplates`* __[PersistentVolumeClaim](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#persistentvolumeclaim-v1-core) array__ | VolumeClaimTemplates is a list of persistent volume claims to be used by each Pod in this NodeSet.<br>Every claim in this list must have a matching volumeMount in one of the containers defined in the PodTemplate.<br>Items defined here take precedence over any default claims added by the operator with the same name. |


### NodeSetResources  [#nodesetresources]

NodeSetResources extends the shared CPU/memory shorthand with the storage request applied to
this NodeSet's data volume claim.

Storage deliberately sits alongside Requests and Limits rather than inside them. Every field of
commonv1.ResourceAllocations is a main container override, applied via
PodTemplateBuilder.WithResourcesAndOverrides, whereas Storage targets a volume claim. Keeping
them apart also avoids a meaningless limits.storage, since a PersistentVolumeClaim has no
storage limit.

:::{admonition} Appears In:
* [NodeSet](#nodeset)

:::

| Field | Description |
| --- | --- |
| *`limits`* __[ResourceAllocations](#resourceallocations)__ | Limits is the shorthand for the main container's CPU and memory limits. |
| *`requests`* __[ResourceAllocations](#resourceallocations)__ | Requests is the shorthand for the main container's CPU and memory requests. |
| *`storage`* __[Quantity](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#quantity-resource-api)__ | Storage overrides the storage request of this NodeSet's data volume claim: the claim named<br>"elasticsearch-data" if present, otherwise the single claim when exactly one is declared. A<br>nil value means "do not override", so any storage request already set in<br>VolumeClaimTemplates is passed through unchanged. A non-nil value wins over the claim's own<br>request.<br><br>This is the field the autoscaling controller writes. Keeping it out of VolumeClaimTemplates<br>leaves that list, and therefore the storage class and access modes, owned solely by whoever<br>declares it. |


### PKIRealm  [#pkirealm]

PKIRealm configures the ECK-managed PKI realm.

:::{admonition} Appears In:
* [Auth](#auth)

:::

| Field | Description |
| --- | --- |
| *`enabled`* __boolean__ | Enabled specifies whether to configure the ECK-managed PKI realm, which components with<br>elasticsearchRef.authenticationMode: PKI use to authenticate with their TLS client certificate.<br>Requires Elasticsearch 9.6.0+ and spec.http.tls.client.authentication. |


### Plugin  [#plugin]

Plugin is a single Elasticsearch plugin.

:::{admonition} Appears In:
* [PluginsSpec](#pluginsspec)

:::

| Field | Description |
| --- | --- |
| *`id`* __string__ | ID is the name of the plugin.<br>For a custom plugin, it must match the name declared in the plugin descriptor, otherwise Elasticsearch fails to start. |
| *`location`* __string__ | Location is the URL, file:// path or Maven coordinates of a custom plugin.<br>Required for any plugin that is not an official Elastic plugin, otherwise Elasticsearch fails to start.<br>Leave it empty for official plugins. |


### PluginsSpec  [#pluginsspec]

PluginsSpec holds the content of the elasticsearch-plugins.yml file.

:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`items`* __[Plugin](#plugin) array__ | Items is the list of plugins to install. |
| *`proxy`* __string__ | Proxy is an optional HTTP proxy, in host:port form, used to download plugins. |


### RemoteCluster  [#remotecluster]

RemoteCluster declares a remote Elasticsearch cluster connection.

:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`name`* __string__ | Name is the name of the remote cluster as it is set in the Elasticsearch settings.<br>The name is expected to be unique for each remote clusters. |
| *`elasticsearchRef`* __[LocalObjectSelector](#localobjectselector)__ | ElasticsearchRef is a reference to an Elasticsearch cluster running within the same k8s cluster. |
| *`apiKey`* __[RemoteClusterAPIKey](#remoteclusterapikey)__ | APIKey can be used to enable remote cluster access using Cross-Cluster API keys: https://www.elastic.co/docs/api/elasticsearch/operation/operation-security-create-cross-cluster-api-key |


### RemoteClusterAPIKey  [#remoteclusterapikey]

RemoteClusterAPIKey defines a remote cluster API Key.

:::{admonition} Appears In:
* [RemoteCluster](#remotecluster)

:::

| Field | Description |
| --- | --- |
| *`access`* __[RemoteClusterAccess](#remoteclusteraccess)__ | Access is the name of the API Key. It is automatically generated if not set or empty. |


### RemoteClusterAccess  [#remoteclusteraccess]

RemoteClusterAccess models the API key specification as documented in https://www.elastic.co/docs/api/elasticsearch/operation/operation-security-create-cross-cluster-api-key

:::{admonition} Appears In:
* [RemoteClusterAPIKey](#remoteclusterapikey)

:::

| Field | Description |
| --- | --- |
| *`search`* __[Search](#search)__ |  |
| *`replication`* __[Replication](#replication)__ |  |


### RemoteClusterServer  [#remoteclusterserver]



:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`enabled`* __boolean__ |  |
| *`service`* __[ServiceTemplate](#servicetemplate)__ | Service defines the template for the remote cluster server Service object. |


### Replication  [#replication]



:::{admonition} Appears In:
* [RemoteClusterAccess](#remoteclusteraccess)

:::

| Field | Description |
| --- | --- |
| *`names`* __string array__ |  |


### RoleSource  [#rolesource]

RoleSource references roles to create in the Elasticsearch cluster.

:::{admonition} Appears In:
* [Auth](#auth)

:::

| Field | Description |
| --- | --- |
| *`secretName`* __string__ | SecretName is the name of the secret. |


### Search  [#search]



:::{admonition} Appears In:
* [RemoteClusterAccess](#remoteclusteraccess)

:::

| Field | Description |
| --- | --- |
| *`names`* __string array__ |  |
| *`field_security`* __[FieldSecurity](#fieldsecurity)__ |  |
| *`query`* __[Config](#config)__ |  |
| *`allow_restricted_indices`* __boolean__ |  |


### SelfSignedTransportCertificates  [#selfsignedtransportcertificates]

SelfSignedTransportCertificates holds configuration for the self-signed certificates generated by the operator.

:::{admonition} Appears In:
* [TransportTLSOptions](#transporttlsoptions)

:::

| Field | Description |
| --- | --- |
| *`disabled`* __boolean__ | Disabled indicates that provisioning of the self-signed certificates should be disabled. |


### TransportConfig  [#transportconfig]

TransportConfig holds the transport layer settings for Elasticsearch.

:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`service`* __[ServiceTemplate](#servicetemplate)__ | Service defines the template for the associated Kubernetes Service object. |
| *`tls`* __[TransportTLSOptions](#transporttlsoptions)__ | TLS defines options for configuring TLS on the transport layer. |


### TransportTLSOptions  [#transporttlsoptions]



:::{admonition} Appears In:
* [TransportConfig](#transportconfig)

:::

| Field | Description |
| --- | --- |
| *`otherNameSuffix`* __string__ | OtherNameSuffix when defined will be prefixed with the Pod name and used as the common name,<br>and the first DNSName, as well as an OtherName required by Elasticsearch in the Subject Alternative Name<br>extension of each Elasticsearch node's transport TLS certificate.<br>Example: if set to "node.cluster.local", the generated certificate will have its otherName set to "<pod_name>.node.cluster.local". |
| *`subjectAltNames`* __[SubjectAlternativeName](#subjectalternativename) array__ | SubjectAlternativeNames is a list of SANs to include in the generated node transport TLS certificates. |
| *`certificate`* __[SecretRef](#secretref)__ | Certificate is a reference to a Kubernetes secret that contains the CA certificate<br>and private key for generating node certificates.<br>The referenced secret should contain the following:<br><br>- `ca.crt`: The CA certificate in PEM format.<br>- `ca.key`: The private key for the CA certificate in PEM format. |
| *`certificateAuthorities`* __[ConfigMapRef](#configmapref)__ | CertificateAuthorities is a reference to a config map that contains one or more x509 certificates for<br>trusted authorities in PEM format. The certificates need to be in a file called `ca.crt`. |
| *`selfSignedCertificates`* __[SelfSignedTransportCertificates](#selfsignedtransportcertificates)__ | SelfSignedCertificates allows configuring the self-signed certificate generated by the operator. |


### UpdateStrategy  [#updatestrategy]

UpdateStrategy specifies how updates to the cluster should be performed.

:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`changeBudget`* __[ChangeBudget](#changebudget)__ | ChangeBudget defines the constraints to consider when applying changes to the Elasticsearch cluster. |


### UpgradeOperation  [#upgradeoperation]

UpgradeOperation provides an overview of the pending or in progress changes applied by the operator to update the Elasticsearch nodes in the cluster.
**This API is in technical preview and may be changed or removed in a future release.**

:::{admonition} Appears In:
* [InProgressOperations](#inprogressoperations)

:::

| Field | Description |
| --- | --- |
| *`lastUpdatedTime`* __[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#time-v1-meta)__ |  |
| *`nodes`* __[UpgradedNode](#upgradednode) array__ | Nodes that must be restarted for upgrade. |


### UpgradedNode  [#upgradednode]

UpgradedNode provides details about the status of nodes which are expected to be updated.
**This API is in technical preview and may be changed or removed in a future release.**

:::{admonition} Appears In:
* [UpgradeOperation](#upgradeoperation)

:::

| Field | Description |
| --- | --- |
| *`name`* __string__ | Name of the Elasticsearch node that should be upgraded. |
| *`status`* __string__ | Status states if the node is either in the process of being deleted for an upgrade,<br>or blocked by a predicate or another condition stated in the message field. |
| *`message`* __string__ | Optional message to explain why a node may not be immediately restarted for upgrade. |
| *`predicate`* __string__ | Predicate is the name of the predicate currently preventing this node from being deleted for an upgrade. |


### UpscaleOperation  [#upscaleoperation]

UpscaleOperation provides an overview of in progress changes applied by the operator to add Elasticsearch nodes to the cluster.
**This API is in technical preview and may be changed or removed in a future release.**

:::{admonition} Appears In:
* [InProgressOperations](#inprogressoperations)

:::

| Field | Description |
| --- | --- |
| *`lastUpdatedTime`* __[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#time-v1-meta)__ |  |
| *`nodes`* __[NewNode](#newnode) array__ | Nodes expected to be added by the operator. |


### VolumeClaimDeletePolicy (string)  [#volumeclaimdeletepolicy]

VolumeClaimDeletePolicy describes the delete policy for handling PersistentVolumeClaims that hold Elasticsearch data.
Inspired by https://github.com/kubernetes/enhancements/pull/2440

:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::



### ZoneAwareness  [#zoneawareness]

ZoneAwareness configures topology-aware scheduling and shard-awareness defaults for a NodeSet.
The operator provides sensible defaults for topology spread constraints (maxSkew=1,
whenUnsatisfiable=DoNotSchedule). To customize these, provide a matching topology spread
constraint via podTemplate.spec.topologySpreadConstraints with the same topologyKey.

:::{admonition} Appears In:
* [NodeSet](#nodeset)

:::

| Field | Description |
| --- | --- |
| *`topologyKey`* __string__ | TopologyKey is the key of node labels used for zone-aware placement.<br>Defaults to "topology.kubernetes.io/zone". |
| *`zones`* __string array__ | Zones optionally restrict scheduling to the listed topology values.<br>If empty, Pods can be scheduled in any topology value for the selected topologyKey. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## elasticsearch.k8s.elastic.co/v1beta1 [#elasticsearchk8selasticcov1beta1]

Package v1beta1 contains API schema definitions for managing Elasticsearch resources.

### Resource Types
- [Elasticsearch](#elasticsearch)



### ChangeBudget  [#changebudget]

ChangeBudget defines the constraints to consider when applying changes to the Elasticsearch cluster.

:::{admonition} Appears In:
* [UpdateStrategy](#updatestrategy)

:::

| Field | Description |
| --- | --- |
| *`maxUnavailable`* __integer__ | MaxUnavailable is the maximum number of pods that can be unavailable (not ready) during the update due to<br>circumstances under the control of the operator. Setting a negative value will disable this restriction.<br>Defaults to 1 if not specified. |
| *`maxSurge`* __integer__ | MaxSurge is the maximum number of new pods that can be created exceeding the original number of pods defined in<br>the specification. MaxSurge is only taken into consideration when scaling up. Setting a negative value will<br>disable the restriction. Defaults to unbounded if not specified. |




### Elasticsearch  [#elasticsearch]

Elasticsearch represents an Elasticsearch resource in a Kubernetes cluster.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `elasticsearch.k8s.elastic.co/v1beta1` |
| *`kind`* __string__ | `Elasticsearch` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[ElasticsearchSpec](#elasticsearchspec)__ |  |
| *`status`* __[ElasticsearchStatus](#elasticsearchstatus)__ |  |


### ElasticsearchHealth (string)  [#elasticsearchhealth]

ElasticsearchHealth is the health of the cluster as returned by the health API.

:::{admonition} Appears In:
* [ElasticsearchStatus](#elasticsearchstatus)

:::



### ElasticsearchOrchestrationPhase (string)  [#elasticsearchorchestrationphase]

ElasticsearchOrchestrationPhase is the phase Elasticsearch is in from the controller point of view.

:::{admonition} Appears In:
* [ElasticsearchStatus](#elasticsearchstatus)

:::



### ElasticsearchSpec  [#elasticsearchspec]

ElasticsearchSpec holds the specification of an Elasticsearch cluster.

:::{admonition} Appears In:
* [Elasticsearch](#elasticsearch)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of Elasticsearch. |
| *`image`* __string__ | Image is the Elasticsearch Docker image to deploy. |
| *`http`* __[HTTPConfig](#httpconfig)__ | HTTP holds HTTP layer settings for Elasticsearch. |
| *`nodeSets`* __[NodeSet](#nodeset) array__ | NodeSets allow specifying groups of Elasticsearch nodes sharing the same configuration and Pod templates. |
| *`updateStrategy`* __[UpdateStrategy](#updatestrategy)__ | UpdateStrategy specifies how updates to the cluster should be performed. |
| *`podDisruptionBudget`* __[PodDisruptionBudgetTemplate](#poddisruptionbudgettemplate)__ | PodDisruptionBudget provides access to the default pod disruption budget for the Elasticsearch cluster.<br>The default budget selects all cluster pods and sets `maxUnavailable` to 1. To disable, set `PodDisruptionBudget`<br>to the empty value (`{}` in YAML). |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | SecureSettings is a list of references to Kubernetes secrets containing sensitive configuration options for Elasticsearch. |


### ElasticsearchStatus  [#elasticsearchstatus]

ElasticsearchStatus defines the observed state of Elasticsearch

:::{admonition} Appears In:
* [Elasticsearch](#elasticsearch)

:::

| Field | Description |
| --- | --- |
| *`health`* __[ElasticsearchHealth](#elasticsearchhealth)__ |  |
| *`phase`* __[ElasticsearchOrchestrationPhase](#elasticsearchorchestrationphase)__ |  |




### NodeSet  [#nodeset]

NodeSet is the specification for a group of Elasticsearch nodes sharing the same configuration and a Pod template.

:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`name`* __string__ | Name of this set of nodes. Becomes a part of the Elasticsearch node.name setting. |
| *`config`* __[Config](#config)__ | Config holds the Elasticsearch configuration. |
| *`count`* __integer__ | Count of Elasticsearch nodes to deploy. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on) for the Pods belonging to this NodeSet. |
| *`volumeClaimTemplates`* __[PersistentVolumeClaim](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#persistentvolumeclaim-v1-core) array__ | VolumeClaimTemplates is a list of persistent volume claims to be used by each Pod in this NodeSet.<br>Every claim in this list must have a matching volumeMount in one of the containers defined in the PodTemplate.<br>Items defined here take precedence over any default claims added by the operator with the same name. |


### UpdateStrategy  [#updatestrategy]

UpdateStrategy specifies how updates to the cluster should be performed.

:::{admonition} Appears In:
* [ElasticsearchSpec](#elasticsearchspec)

:::

| Field | Description |
| --- | --- |
| *`changeBudget`* __[ChangeBudget](#changebudget)__ | ChangeBudget defines the constraints to consider when applying changes to the Elasticsearch cluster. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## enterprisesearch.k8s.elastic.co/v1 [#enterprisesearchk8selasticcov1]

Package v1beta1 contains API schema definitions for managing Enterprise Search resources.

### Resource Types
- [EnterpriseSearch](#enterprisesearch)



### EnterpriseSearch  [#enterprisesearch]

EnterpriseSearch is a Kubernetes CRD to represent Enterprise Search.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `enterprisesearch.k8s.elastic.co/v1` |
| *`kind`* __string__ | `EnterpriseSearch` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[EnterpriseSearchSpec](#enterprisesearchspec)__ |  |


### EnterpriseSearchSpec  [#enterprisesearchspec]

EnterpriseSearchSpec holds the specification of an Enterprise Search resource.

:::{admonition} Appears In:
* [EnterpriseSearch](#enterprisesearch)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of Enterprise Search. |
| *`image`* __string__ | Image is the Enterprise Search Docker image to deploy. |
| *`count`* __integer__ | Count of Enterprise Search instances to deploy. |
| *`config`* __[Config](#config)__ | Config holds the Enterprise Search configuration. |
| *`configRef`* __[ConfigSource](#configsource)__ | ConfigRef contains a reference to an existing Kubernetes Secret holding the Enterprise Search configuration.<br>Configuration settings are merged and have precedence over settings specified in `config`. |
| *`http`* __[HTTPConfig](#httpconfig)__ | HTTP holds the HTTP layer configuration for Enterprise Search resource. |
| *`elasticsearchRef`* __[ElasticsearchSelector](#elasticsearchselector)__ | ElasticsearchRef is a reference to the Elasticsearch cluster running in the same Kubernetes cluster. |
| *`resources`* __[Resources](#resources)__ | Resources provides a shorthand to set CPU and Memory resources on the Enterprise Search container. When set,<br>these values override any CPU or memory resource settings specified in the PodTemplate for the primary<br>Enterprise Search container. To set resources on other containers, use the PodTemplate. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on)<br>for the Enterprise Search pods. |
| *`revisionHistoryLimit`* __integer__ | RevisionHistoryLimit is the number of revisions to retain to allow rollback in the underlying Deployment. |
| *`serviceAccountName`* __string__ | ServiceAccountName is used to check access from the current resource to a resource (for ex. Elasticsearch) in a different namespace.<br>Can only be used if ECK is enforcing RBAC on references. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## enterprisesearch.k8s.elastic.co/v1beta1 [#enterprisesearchk8selasticcov1beta1]

Package v1beta1 contains API schema definitions for managing Enterprise Search resources.

### Resource Types
- [EnterpriseSearch](#enterprisesearch)



### EnterpriseSearch  [#enterprisesearch]

EnterpriseSearch is a Kubernetes CRD to represent Enterprise Search.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `enterprisesearch.k8s.elastic.co/v1beta1` |
| *`kind`* __string__ | `EnterpriseSearch` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[EnterpriseSearchSpec](#enterprisesearchspec)__ |  |


### EnterpriseSearchSpec  [#enterprisesearchspec]

EnterpriseSearchSpec holds the specification of an Enterprise Search resource.

:::{admonition} Appears In:
* [EnterpriseSearch](#enterprisesearch)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of Enterprise Search. |
| *`image`* __string__ | Image is the Enterprise Search Docker image to deploy. |
| *`count`* __integer__ | Count of Enterprise Search instances to deploy. |
| *`config`* __[Config](#config)__ | Config holds the Enterprise Search configuration. |
| *`configRef`* __[ConfigSource](#configsource)__ | ConfigRef contains a reference to an existing Kubernetes Secret holding the Enterprise Search configuration.<br>Configuration settings are merged and have precedence over settings specified in `config`. |
| *`http`* __[HTTPConfig](#httpconfig)__ | HTTP holds the HTTP layer configuration for Enterprise Search resource. |
| *`elasticsearchRef`* __[ObjectSelector](#objectselector)__ | ElasticsearchRef is a reference to the Elasticsearch cluster running in the same Kubernetes cluster. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on)<br>for the Enterprise Search pods. |
| *`serviceAccountName`* __string__ | ServiceAccountName is used to check access from the current resource to a resource (for ex. Elasticsearch) in a different namespace.<br>Can only be used if ECK is enforcing RBAC on references. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## kibana.k8s.elastic.co/v1 [#kibanak8selasticcov1]

Package v1 contains API schema definitions for managing Kibana resources.

### Resource Types
- [Kibana](#kibana)



### Kibana  [#kibana]

Kibana represents a Kibana resource in a Kubernetes cluster.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `kibana.k8s.elastic.co/v1` |
| *`kind`* __string__ | `Kibana` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[KibanaSpec](#kibanaspec)__ |  |


### KibanaBackgroundTasks  [#kibanabackgroundtasks]

KibanaBackgroundTasks defines the configuration for the Kibana background tasks pool.
When set, ECK creates a dedicated Deployment with node.roles: ["background_tasks"] and
pins the primary (UI) Deployment to node.roles: ["ui"].
Requires an Enterprise license.

:::{admonition} Appears In:
* [KibanaSpec](#kibanaspec)

:::

| Field | Description |
| --- | --- |
| *`count`* __integer__ | Count of background task Kibana instances. When nil, ECK does not manage the replica count<br>of the Deployment, allowing an HPA to target it directly. |
| *`config`* __[Config](#config)__ | Config holds Kibana configuration specific to the background tasks pool.<br>The node.roles setting is managed by ECK and must not be set here. |
| *`resources`* __[Resources](#resources)__ | Resources provides a shorthand to set CPU and Memory resources on the Kibana container in the<br>background tasks pool. When set, these values override any CPU or memory resource settings<br>specified in PodTemplate for the primary Kibana container. To set resources on other containers,<br>use PodTemplate. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options for the background tasks pool pods.<br>It is applied as a strategic-merge overlay on top of spec.podTemplate. |




### KibanaSpec  [#kibanaspec]

KibanaSpec holds the specification of a Kibana instance.

:::{admonition} Appears In:
* [Kibana](#kibana)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of Kibana. |
| *`image`* __string__ | Image is the Kibana Docker image to deploy. |
| *`count`* __integer__ | Count of Kibana instances to deploy. |
| *`elasticsearchRef`* __[ElasticsearchSelector](#elasticsearchselector)__ | ElasticsearchRef is a reference to an Elasticsearch cluster running in the same Kubernetes cluster. |
| *`packageRegistryRef`* __[LocalObjectSelector](#localobjectselector)__ | PackageRegistryRef is a reference to an Elastic Package Registry running in the same Kubernetes cluster. |
| *`enterpriseSearchRef`* __[ObjectSelector](#objectselector)__ | EnterpriseSearchRef is a reference to an EnterpriseSearch running in the same Kubernetes cluster.<br>Kibana provides the default Enterprise Search UI starting version 7.14. |
| *`config`* __[Config](#config)__ | Config holds the Kibana configuration. See: https://www.elastic.co/docs/reference/kibana/configuration-reference |
| *`http`* __[HTTPConfig](#httpconfig)__ | HTTP holds the HTTP layer configuration for Kibana. |
| *`resources`* __[Resources](#resources)__ | Resources provides a shorthand to set CPU and Memory resources on the Kibana container. When set, these<br>values override any CPU or memory resource settings specified in the PodTemplate for the primary Kibana<br>container. To set resources on other containers, use the PodTemplate. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on) for the Kibana pods |
| *`revisionHistoryLimit`* __integer__ | RevisionHistoryLimit is the number of revisions to retain to allow rollback in the underlying Deployment. |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | SecureSettings is a list of references to Kubernetes secrets containing sensitive configuration options for Kibana. |
| *`serviceAccountName`* __string__ | ServiceAccountName is used to check access from the current resource to a resource (for ex. Elasticsearch) in a different namespace.<br>Can only be used if ECK is enforcing RBAC on references. |
| *`monitoring`* __[Monitoring](#monitoring)__ | Monitoring enables you to collect and ship log and monitoring data of this Kibana.<br>See https://www.elastic.co/docs/deploy-manage/monitor/stack-monitoring.<br>Metricbeat and Filebeat are deployed in the same Pod as sidecars and each one sends data to one or two different<br>Elasticsearch monitoring clusters running in the same Kubernetes cluster. |
| *`backgroundTasks`* __[KibanaBackgroundTasks](#kibanabackgroundtasks)__ | BackgroundTasks, when set, runs background task execution (node.roles: ["background_tasks"])<br>in a dedicated Deployment and pins the primary Deployment to node.roles: ["ui"].<br>When nil, Kibana runs a single Deployment with all roles.<br>Requires Kibana >= 8.16.0 and an Enterprise license. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## kibana.k8s.elastic.co/v1beta1 [#kibanak8selasticcov1beta1]

Package v1beta1 contains API schema definitions for managing Kibana resources.

### Resource Types
- [Kibana](#kibana)



### Kibana  [#kibana]

Kibana represents a Kibana resource in a Kubernetes cluster.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `kibana.k8s.elastic.co/v1beta1` |
| *`kind`* __string__ | `Kibana` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[KibanaSpec](#kibanaspec)__ |  |


### KibanaSpec  [#kibanaspec]

KibanaSpec holds the specification of a Kibana instance.

:::{admonition} Appears In:
* [Kibana](#kibana)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of Kibana. |
| *`image`* __string__ | Image is the Kibana Docker image to deploy. |
| *`count`* __integer__ | Count of Kibana instances to deploy. |
| *`elasticsearchRef`* __[ObjectSelector](#objectselector)__ | ElasticsearchRef is a reference to an Elasticsearch cluster running in the same Kubernetes cluster. |
| *`config`* __[Config](#config)__ | Config holds the Kibana configuration. See: https://www.elastic.co/docs/reference/kibana/configuration-reference |
| *`http`* __[HTTPConfig](#httpconfig)__ | HTTP holds the HTTP layer configuration for Kibana. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on) for the Kibana pods |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | SecureSettings is a list of references to Kubernetes secrets containing sensitive configuration options for Kibana. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## logstash.k8s.elastic.co/v1alpha1 [#logstashk8selasticcov1alpha1]

Package v1alpha1 contains API Schema definitions for the logstash v1alpha1 API group

### Resource Types
- [Logstash](#logstash)



### ElasticsearchCluster  [#elasticsearchcluster]

ElasticsearchCluster is a named reference to an Elasticsearch cluster which can be used in a Logstash pipeline.

:::{admonition} Appears In:
* [LogstashSpec](#logstashspec)

:::

| Field | Description |
| --- | --- |
| *`ElasticsearchSelector`* __[ElasticsearchSelector](#elasticsearchselector)__ |  |
| *`clusterName`* __string__ | ClusterName is an alias for the cluster to be used to refer to the Elasticsearch cluster in Logstash<br>configuration files, and will be used to identify "named clusters" in Logstash |


### Logstash  [#logstash]

Logstash is the Schema for the logstashes API



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `logstash.k8s.elastic.co/v1alpha1` |
| *`kind`* __string__ | `Logstash` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[LogstashSpec](#logstashspec)__ |  |
| *`status`* __[LogstashStatus](#logstashstatus)__ |  |


### LogstashHealth (string)  [#logstashhealth]



:::{admonition} Appears In:
* [LogstashStatus](#logstashstatus)

:::



### LogstashService  [#logstashservice]



:::{admonition} Appears In:
* [LogstashSpec](#logstashspec)

:::

| Field | Description |
| --- | --- |
| *`name`* __string__ |  |
| *`service`* __[ServiceTemplate](#servicetemplate)__ | Service defines the template for the associated Kubernetes Service object. |
| *`tls`* __[TLSOptions](#tlsoptions)__ | TLS defines options for configuring TLS.<br>Logstash uses a single certificate, which is issued according to the TLS options of the `api` Service.<br>For any other Service, only `selfSignedCertificate` is taken into account: unless it is disabled,<br>its `subjectAltNames` and the DNS names and IP addresses of the Service are added to that certificate,<br>so that it can also be used by the Logstash inputs exposed through the Service. The certificate and its key<br>are available in the Logstash container in the `/mnt/elastic-internal/http-certs` directory.<br>`certificate` and `certificateAuthorities` are ignored for Services other than `api`.<br>If the `tls.certificate` Secret of the `api` Service contains a certificate (`tls.crt`, `tls.key`), it is used<br>as it is and nothing is added to it for the other Services. If it only contains a CA (`ca.crt`, `ca.key`),<br>the certificate is issued from this CA and includes the names of the other Services.<br>If TLS is disabled for the `api` Service only, a certificate is still issued for the other Services:<br>disable the self-signed certificate of each Service to have no certificate. |


### LogstashSpec  [#logstashspec]

LogstashSpec defines the desired state of Logstash

:::{admonition} Appears In:
* [Logstash](#logstash)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of the Logstash. |
| *`count`* __integer__ |  |
| *`image`* __string__ | Image is the Logstash Docker image to deploy. Version and Type have to match the Logstash in the image. |
| *`elasticsearchRefs`* __[ElasticsearchCluster](#elasticsearchcluster) array__ | ElasticsearchRefs are references to Elasticsearch clusters running in the same Kubernetes cluster. |
| *`config`* __[Config](#config)__ | Config holds the Logstash configuration. At most one of [`Config`, `ConfigRef`] can be specified. |
| *`configRef`* __[ConfigSource](#configsource)__ | ConfigRef contains a reference to an existing Kubernetes Secret holding the Logstash configuration.<br>Logstash settings must be specified as yaml, under a single "logstash.yml" entry. At most one of [`Config`, `ConfigRef`]<br>can be specified. |
| *`pipelines`* __[Config](#config) array__ | Pipelines holds the Logstash Pipelines. At most one of [`Pipelines`, `PipelinesRef`] can be specified. |
| *`pipelinesRef`* __[ConfigMapOrSecretSource](#configmaporsecretsource)__ | PipelinesRef contains a reference to an existing Kubernetes Secret or ConfigMap holding the Logstash Pipelines.<br>Logstash pipelines must be specified as yaml, under a single "pipelines.yml" entry. At most one of [`Pipelines`, `PipelinesRef`]<br>can be specified. Within PipelinesRef, at most one of [`secretName`, `configMapName`] can be set. |
| *`services`* __[LogstashService](#logstashservice) array__ | Services contains details of services that Logstash should expose - similar to the HTTP layer configuration for the<br>rest of the stack, but also applicable for more use cases than the metrics API, as logstash may need to<br>be opened up for other services: Beats, TCP, UDP, etc, inputs. |
| *`monitoring`* __[Monitoring](#monitoring)__ | Monitoring enables you to collect and ship log and monitoring data of this Logstash.<br>Metricbeat and Filebeat are deployed in the same Pod as sidecars and each one sends data to one or two different<br>Elasticsearch monitoring clusters running in the same Kubernetes cluster. |
| *`resources`* __[Resources](#resources)__ | Resources provides a shorthand to set CPU and Memory resources on the Logstash container. When set, these<br>values override any CPU or memory resource settings specified in the PodTemplate for the primary Logstash<br>container. To set resources on other containers, use the PodTemplate. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options for the Logstash pods. |
| *`revisionHistoryLimit`* __integer__ | RevisionHistoryLimit is the number of revisions to retain to allow rollback in the underlying StatefulSet. |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | SecureSettings is a list of references to Kubernetes Secrets containing sensitive configuration options for the Logstash.<br>Secrets data can be then referenced in the Logstash config using the Secret's keys or as specified in `Entries` field of<br>each SecureSetting. |
| *`serviceAccountName`* __string__ | ServiceAccountName is used to check access from the current resource to Elasticsearch resource in a different namespace.<br>Can only be used if ECK is enforcing RBAC on references. |
| *`updateStrategy`* __[StatefulSetUpdateStrategy](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#statefulsetupdatestrategy-v1-apps)__ | UpdateStrategy is a StatefulSetUpdateStrategy. The default type is "RollingUpdate". |
| *`volumeClaimTemplates`* __[PersistentVolumeClaim](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#persistentvolumeclaim-v1-core) array__ | VolumeClaimTemplates is a list of persistent volume claims to be used by each Pod.<br>Every claim in this list must have a matching volumeMount in one of the containers defined in the PodTemplate.<br>Items defined here take precedence over any default claims added by the operator with the same name. |


### LogstashStatus  [#logstashstatus]

LogstashStatus defines the observed state of Logstash

:::{admonition} Appears In:
* [Logstash](#logstash)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of the stack resource currently running. During version upgrades, multiple versions may run<br>in parallel: this value specifies the lowest version currently running. |
| *`expectedNodes`* __integer__ |  |
| *`availableNodes`* __integer__ |  |
| *`health`* __[LogstashHealth](#logstashhealth)__ |  |
| *`observedGeneration`* __integer__ | ObservedGeneration is the most recent generation observed for this Logstash instance.<br>It corresponds to the metadata generation, which is updated on mutation by the API Server.<br>If the generation observed in status diverges from the generation in metadata, the Logstash<br>controller has not yet processed the changes contained in the Logstash specification. |
| *`selector`* __string__ |  |
| *`conditions`* __[Conditions](#conditions)__ | Conditions holds the current service state of the Logstash. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## maps.k8s.elastic.co/v1alpha1 [#mapsk8selasticcov1alpha1]

Package v1alpha1 contains API schema definitions for managing Elastic Maps Server resources.

### Resource Types
- [ElasticMapsServer](#elasticmapsserver)
- [ElasticMapsServerList](#elasticmapsserverlist)



### ElasticMapsServer  [#elasticmapsserver]

ElasticMapsServer represents an Elastic Map Server resource in a Kubernetes cluster.

:::{admonition} Appears In:
* [ElasticMapsServerList](#elasticmapsserverlist)

:::

| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `maps.k8s.elastic.co/v1alpha1` |
| *`kind`* __string__ | `ElasticMapsServer` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[MapsSpec](#mapsspec)__ |  |


### ElasticMapsServerList  [#elasticmapsserverlist]

ElasticMapsServerList contains a list of ElasticMapsServer



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `maps.k8s.elastic.co/v1alpha1` |
| *`kind`* __string__ | `ElasticMapsServerList` | 
| *`metadata`* __[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`items`* __[ElasticMapsServer](#elasticmapsserver) array__ |  |


### MapsSpec  [#mapsspec]

MapsSpec holds the specification of an Elastic Maps Server instance.

:::{admonition} Appears In:
* [ElasticMapsServer](#elasticmapsserver)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of Elastic Maps Server. |
| *`image`* __string__ | Image is the Elastic Maps Server Docker image to deploy. |
| *`count`* __integer__ | Count of Elastic Maps Server instances to deploy. |
| *`elasticsearchRef`* __[ElasticsearchSelector](#elasticsearchselector)__ | ElasticsearchRef is a reference to an Elasticsearch cluster running in the same Kubernetes cluster. |
| *`config`* __[Config](#config)__ | Config holds the ElasticMapsServer configuration. See: https://www.elastic.co/docs/explore-analyze/visualize/maps/maps-connect-to-ems#elastic-maps-server-configuration |
| *`configRef`* __[ConfigSource](#configsource)__ | ConfigRef contains a reference to an existing Kubernetes Secret holding the Elastic Maps Server configuration.<br>Configuration settings are merged and have precedence over settings specified in `config`. |
| *`http`* __[HTTPConfig](#httpconfig)__ | HTTP holds the HTTP layer configuration for Elastic Maps Server. |
| *`resources`* __[Resources](#resources)__ | Resources provides a shorthand to set CPU and Memory resources on the Elastic Maps Server container. When set,<br>these values override any CPU or memory resource settings specified in the PodTemplate for the primary Elastic<br>Maps Server container. To set resources on other containers, use the PodTemplate. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on) for the Elastic Maps Server pods |
| *`revisionHistoryLimit`* __integer__ | RevisionHistoryLimit is the number of revisions to retain to allow rollback in the underlying Deployment. |
| *`serviceAccountName`* __string__ | ServiceAccountName is used to check access from the current resource to a resource (for ex. Elasticsearch) in a different namespace.<br>Can only be used if ECK is enforcing RBAC on references. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## packageregistry.k8s.elastic.co/v1alpha1 [#packageregistryk8selasticcov1alpha1]

Package v1alpha1 contains API schema definitions for managing Elastic Package Registry resources.

### Resource Types
- [PackageRegistry](#packageregistry)
- [PackageRegistryList](#packageregistrylist)



### PackageRegistry  [#packageregistry]

PackageRegistry represents an Elastic Package Registry resource in a Kubernetes cluster.

:::{admonition} Appears In:
* [PackageRegistryList](#packageregistrylist)

:::

| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `packageregistry.k8s.elastic.co/v1alpha1` |
| *`kind`* __string__ | `PackageRegistry` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[PackageRegistrySpec](#packageregistryspec)__ |  |
| *`status`* __[PackageRegistryStatus](#packageregistrystatus)__ |  |


### PackageRegistryList  [#packageregistrylist]

PackageRegistryList contains a list of PackageRegistry



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `packageregistry.k8s.elastic.co/v1alpha1` |
| *`kind`* __string__ | `PackageRegistryList` | 
| *`metadata`* __[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`items`* __[PackageRegistry](#packageregistry) array__ |  |


### PackageRegistrySpec  [#packageregistryspec]

PackageRegistrySpec holds the specification of an Elastic Package Registry instance.

:::{admonition} Appears In:
* [PackageRegistry](#packageregistry)

:::

| Field | Description |
| --- | --- |
| *`version`* __string__ | Version of Elastic Package Registry. |
| *`image`* __string__ | Image is the Elastic Package Registry Docker image to deploy. |
| *`count`* __integer__ | Count of Elastic Package Registry instances to deploy. |
| *`config`* __[Config](#config)__ | Config holds the PackageRegistry configuration. See: https://github.com/elastic/package-registry/blob/main/config.reference.yml |
| *`configRef`* __[ConfigSource](#configsource)__ | ConfigRef contains a reference to an existing Kubernetes Secret holding the Elastic Package Registry configuration.<br>Configuration settings are merged and have precedence over settings specified in `config`. |
| *`http`* __[HTTPConfig](#httpconfig)__ | HTTP holds the HTTP layer configuration for Elastic Package Registry. |
| *`resources`* __[Resources](#resources)__ | Resources provides a shorthand to set CPU and Memory resources on the Elastic Package Registry container.<br>When set, these values override any CPU or memory resource settings specified in the PodTemplate for the<br>primary Elastic Package Registry container. To set resources on other containers, use the PodTemplate. |
| *`podTemplate`* __[PodTemplateSpec](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#podtemplatespec-v1-core)__ | PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on) for the Elastic Package Registry pods |
| *`revisionHistoryLimit`* __integer__ | RevisionHistoryLimit is the number of revisions to retain to allow rollback in the underlying Deployment. |


### PackageRegistryStatus  [#packageregistrystatus]

PackageRegistryStatus defines the observed state of Elastic Package Registry

:::{admonition} Appears In:
* [PackageRegistry](#packageregistry)

:::

| Field | Description |
| --- | --- |
| *`observedGeneration`* __integer__ | ObservedGeneration is the most recent generation observed for this Elastic Package Registry.<br>It corresponds to the metadata generation, which is updated on mutation by the API Server.<br>If the generation observed in status diverges from the generation in metadata, the Elastic Package Registry<br>controller has not yet processed the changes contained in the Elastic Package Registry specification. |



% TODO add function to crd-ref-docs return anchor used in links docs-v3 does not seem to produce valid markdown anchors
## stackconfigpolicy.k8s.elastic.co/v1alpha1 [#stackconfigpolicyk8selasticcov1alpha1]

Package v1alpha1 contains API schema definitions for managing StackConfigPolicy resources.

### Resource Types
- [StackConfigPolicy](#stackconfigpolicy)



### ElasticsearchConfigPolicySpec  [#elasticsearchconfigpolicyspec]



:::{admonition} Appears In:
* [StackConfigPolicySpec](#stackconfigpolicyspec)

:::

| Field | Description |
| --- | --- |
| *`clusterSettings`* __[Config](#config)__ | ClusterSettings holds the Elasticsearch cluster settings (/_cluster/settings) |
| *`snapshotRepositories`* __[Config](#config)__ | SnapshotRepositories holds the Snapshot Repositories settings (/_snapshot) |
| *`snapshotLifecyclePolicies`* __[Config](#config)__ | SnapshotLifecyclePolicies holds the Snapshot Lifecycle Policies settings (/_slm/policy) |
| *`securityRoleMappings`* __[Config](#config)__ | SecurityRoleMappings holds the Role Mappings settings (/_security/role_mapping) |
| *`securityRoles`* __[Config](#config)__ | SecurityRoles holds the Role definitions (/_security/role).<br>Roles defined here are merged into the roles.yml file mounted into Elasticsearch pods. |
| *`indexLifecyclePolicies`* __[Config](#config)__ | IndexLifecyclePolicies holds the Index Lifecycle policies settings (/_ilm/policy) |
| *`ingestPipelines`* __[Config](#config)__ | IngestPipelines holds the Ingest Pipelines settings (/_ingest/pipeline) |
| *`indexTemplates`* __[IndexTemplates](#indextemplates)__ | IndexTemplates holds the Index and Component Templates settings |
| *`config`* __[Config](#config)__ | Config holds the settings that go into elasticsearch.yml. |
| *`secretMounts`* __[SecretMount](#secretmount) array__ | SecretMounts are additional Secrets that need to be mounted into the Elasticsearch pods. |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | SecureSettings are additional Secrets that contain data to be configured to Elasticsearch's keystore. |




### IndexTemplates  [#indextemplates]



:::{admonition} Appears In:
* [ElasticsearchConfigPolicySpec](#elasticsearchconfigpolicyspec)

:::

| Field | Description |
| --- | --- |
| *`componentTemplates`* __[Config](#config)__ | ComponentTemplates holds the Component Templates settings (/_component_template) |
| *`composableIndexTemplates`* __[Config](#config)__ | ComposableIndexTemplates holds the Index Templates settings (/_index_template) |


### KibanaConfigPolicySpec  [#kibanaconfigpolicyspec]



:::{admonition} Appears In:
* [StackConfigPolicySpec](#stackconfigpolicyspec)

:::

| Field | Description |
| --- | --- |
| *`config`* __[Config](#config)__ | Config holds the settings that go into kibana.yml. |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | SecureSettings are additional Secrets that contain data to be configured to Kibana's keystore. |








### SecretMount  [#secretmount]

SecretMount contains information about additional secrets to be mounted to the elasticsearch pods

:::{admonition} Appears In:
* [ElasticsearchConfigPolicySpec](#elasticsearchconfigpolicyspec)

:::

| Field | Description |
| --- | --- |
| *`secretName`* __string__ | SecretName denotes the name of the secret that needs to be mounted to the elasticsearch pod |
| *`mountPath`* __string__ | MountPath denotes the path to which the secret should be mounted to inside the elasticsearch pod |


### StackConfigPolicy  [#stackconfigpolicy]

StackConfigPolicy represents a StackConfigPolicy resource in a Kubernetes cluster.



| Field | Description |
| --- | --- |
| *`apiVersion`* __string__ | `stackconfigpolicy.k8s.elastic.co/v1alpha1` |
| *`kind`* __string__ | `StackConfigPolicy` | 
| *`metadata`* __[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)__ | Refer to Kubernetes API documentation for fields of `metadata`. |
| *`spec`* __[StackConfigPolicySpec](#stackconfigpolicyspec)__ |  |


### StackConfigPolicySpec  [#stackconfigpolicyspec]



:::{admonition} Appears In:
* [StackConfigPolicy](#stackconfigpolicy)

:::

| Field | Description |
| --- | --- |
| *`resourceSelector`* __[LabelSelector](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#labelselector-v1-meta)__ |  |
| *`weight`* __integer__ | Weight determines the priority of this policy when multiple policies target the same resource.<br>Higher weight values take precedence. Defaults to 0. |
| *`secureSettings`* __[SecretSource](#secretsource) array__ | Deprecated: SecureSettings only applies to Elasticsearch and is deprecated. It must be set per application instead. |
| *`elasticsearch`* __[ElasticsearchConfigPolicySpec](#elasticsearchconfigpolicyspec)__ |  |
| *`kibana`* __[KibanaConfigPolicySpec](#kibanaconfigpolicyspec)__ |  |
| *`variablesFrom`* __[VariableSource](#variablesource) array__ | VariablesFrom references ConfigMaps or Secrets from which substitution variables are loaded.<br>Each source's keys become variables that can be referenced as ${VAR} in the Elasticsearch and Kibana spec fields.<br>Sources without a namespace default to the policy's namespace; cross-namespace sources are only<br>permitted for policies deployed in the operator namespace.<br>Later entries take precedence over earlier ones on key conflicts.<br>If no sources are specified, no variable substitution is performed and ${VAR} expressions are left as-is.<br>Only keys present in a source are substituted; any other ${...} expression (including native<br>ES references such as ${ENV} or ${foo.bar}) is left verbatim so it can be resolved by<br>Elasticsearch at runtime. Use ${VAR:-default} to supply a fallback for an optional key.<br>Values from sources are JSON-escaped before substitution and are limited to string-typed<br>fields: numeric, boolean, and object fields cannot be templated because ConfigMap and Secret<br>values are always strings and the intended target type cannot be inferred. |


### VariableSource  [#variablesource]

VariableSource references a ConfigMap or Secret from which variables are loaded for substitution.

:::{admonition} Appears In:
* [StackConfigPolicySpec](#stackconfigpolicyspec)

:::

| Field | Description |
| --- | --- |
| *`kind`* __[VariableSourceKind](#variablesourcekind)__ | Kind is the type of the source, either ConfigMap or Secret. |
| *`name`* __string__ | Name is the name of the ConfigMap or Secret. |
| *`namespace`* __string__ | Namespace is the namespace of the ConfigMap or Secret.<br>When empty, the StackConfigPolicy's own namespace is used.<br>Cross-namespace references are only permitted for policies<br>deployed in the operator namespace; all other policies must<br>reference sources in their own namespace. |
| *`optional`* __boolean__ | Optional indicates whether the source is optional. When true,<br>a missing ConfigMap or Secret is silently ignored instead of<br>causing a reconciliation error. |


### VariableSourceKind (string)  [#variablesourcekind]

VariableSourceKind is the type of source for variable substitution.

:::{admonition} Appears In:
* [VariableSource](#variablesource)

:::



