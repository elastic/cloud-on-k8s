::::{dropdown} `helm upgrade` with Helm 4 fails with a field ownership conflict on `spec.nodeSets`
ECK versions before 3.6.0 are affected. The issue is fixed in ECK 3.6.0.

Helm 4 uses Server-Side Apply (SSA) by default for new installations. For upgrades, Helm 4 keeps the apply mode of the previous release. This issue affects only releases that use SSA, for example releases that you installed with Helm 4. Releases that you installed with Helm 3 continue to use client-side apply and are not affected.

When the ECK operator updates an {{es}} resource that Helm manages with SSA, the operator becomes the owner of `spec.nodeSets`. The next `helm upgrade` then fails, even when the chart values did not change:

```
UPGRADE FAILED: conflict occurred while applying object <namespace>/<name> elasticsearch.k8s.elastic.co/v1, Kind=Elasticsearch: Apply failed with 1 conflict: conflict with "elastic-operator" using elasticsearch.k8s.elastic.co/v1: .spec.nodeSets
```

If an `ElasticsearchAutoscaler` manages the cluster, the autoscaler also writes to `spec.nodeSets` on each change, so every `helm upgrade` conflicts.

For more information, check [Issue #8975](https://github.com/elastic/cloud-on-k8s/issues/8975) and [Issue #9632](https://github.com/elastic/cloud-on-k8s/issues/9632).

**Workaround**

If a Helm release that manages Elastic resources uses SSA, turn off SSA for that release:

```sh
helm upgrade <release> <chart> --server-side=false
```

With this option, Helm 4 uses client-side apply, the same as Helm 3.

Do not use `--force-conflicts` on clusters that an `ElasticsearchAutoscaler` manages. It resets the node count and resources that the autoscaler set to the chart values, and the autoscaler then changes them again.

After you upgrade to ECK 3.6.0, follow the Helm 4 migration steps in the ECK 3.6.0 documentation to use Server-Side Apply again.

::::
