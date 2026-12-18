// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package validation

import (
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	common "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	commonversion "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	essettings "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/settings"
	esversion "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

const (
	zoneAwarenessAffinityDoesNotExistWarningMsg = "Zone awareness injects an Exists requirement for the topology key; DoesNotExist on the same key makes this node selector term unsatisfiable, though other OR'd terms may still allow scheduling"
	zoneAwarenessAffinityNotInWarningMsg        = "Zone awareness may conflict with required node affinity using NotIn on the topology key; this can make pods unschedulable depending on node labels"
	managedFalseDeprecationWarningMsg           = "eck.k8s.elastic.co/managed is deprecated, use eck.k8s.elastic.co/pause-orchestration instead"
	masterDiscoveryNodeSetNameWarningMsg        = "This nodeSet name is the name of the master discovery service, which is not created; the seed hosts are the IPs of the master nodes instead of the DNS name of this service"
	pluginsInitContainerWarningMsg              = "Init containers that run elasticsearch-plugin fail when spec.plugins is set; move these plugins to spec.plugins"
)

var warnings = []validation{
	deprecatedStackVersionWarning,
	shorthandResourcesOverrideWarning,
	validZoneAwarenessAffinityWarnings,
	managedFalseDeprecationWarning,
	pluginsWarnings,
	masterDiscoveryNodeSetNameWarning,
}

// masterDiscoveryNodeSetNameWarning warns about a nodeSet whose headless service has the same name as the master
// discovery service. It is a warning and not an error: such a nodeSet may exist in a cluster created before the
// master discovery service was introduced, and a nodeSet cannot be renamed.
func masterDiscoveryNodeSetNameWarning(es esv1.Elasticsearch) field.ErrorList {
	nodeSetName, isConflict := es.MasterDiscoveryServiceNameConflict()
	if !isConflict {
		return nil
	}
	for i, nodeSet := range es.Spec.NodeSets {
		if nodeSet.Name == nodeSetName {
			return field.ErrorList{field.Invalid(
				field.NewPath("spec").Child("nodeSets").Index(i).Child("name"),
				nodeSetName,
				masterDiscoveryNodeSetNameWarningMsg,
			)}
		}
	}
	return nil
}

// deprecatedStackVersionWarning returns a field error when the stack version is deprecated (EOL).
func deprecatedStackVersionWarning(es esv1.Elasticsearch) field.ErrorList {
	deprecationWarning, _ := commonv1.CheckDeprecatedStackVersion(es.Spec.Version)
	if deprecationWarning == "" {
		return nil
	}
	return field.ErrorList{field.Invalid(field.NewPath("spec").Child("version"), es.Spec.Version, deprecationWarning)}
}

// shorthandResourcesOverrideWarning emits one warning per NodeSet where the
// shorthand spec.nodeSets[i].resources CPU/memory values overlap with resources
// already set on the Elasticsearch container in spec.nodeSets[i].podTemplate.
// Shorthand values take precedence at reconciliation time, so overlap means the
// PodTemplate values are silently shadowed; the warning prompts the user to
// pick one source of truth.
//
// NodeSets driven by an autoscaling policy are warned about too, even though the shorthand there is
// written by the autoscaling controller rather than the user. The overlap is exactly the case the
// autoscaling contract asks users to avoid, the shadowed values are the user's own, and removing
// them from the manifest resolves it without turning autoscaling off.
func shorthandResourcesOverrideWarning(es esv1.Elasticsearch) field.ErrorList {
	var out field.ErrorList
	for i := range es.Spec.NodeSets {
		nodeSet := es.Spec.NodeSets[i]
		warning := commonv1.PodTemplateResourcesOverrideWarning(
			fmt.Sprintf("spec.nodeSets[%d].resources", i),
			fmt.Sprintf("spec.nodeSets[%d].podTemplate", i),
			esv1.ElasticsearchContainerName,
			nodeSet.Resources.ContainerResources(),
			nodeSet.PodTemplate,
		)
		if warning == "" {
			continue
		}
		out = append(out, field.Invalid(
			field.NewPath("spec").Child("nodeSets").Index(i).Child("resources"),
			nodeSet.Resources,
			warning,
		))
	}
	return out
}

// managedFalseDeprecationWarning returns a field error when the deprecated eck.k8s.elastic.co/managed annotation is used.
func managedFalseDeprecationWarning(es esv1.Elasticsearch) field.ErrorList {
	// Using common.ManagedAnnotation here creates an import cycle and fails go vet.
	if value, exists := es.Annotations["eck.k8s.elastic.co/managed"]; exists {
		return field.ErrorList{field.Invalid(
			field.NewPath("metadata").Child("annotations").Key("eck.k8s.elastic.co/managed"),
			value, managedFalseDeprecationWarningMsg)}
	}
	return nil
}

// pluginsWarnings warns about init containers that run elasticsearch-plugin when spec.plugins is set.
// They run after the operator linked elasticsearch-plugins.yml into the config dir, and elasticsearch-plugin
// refuses to install or remove plugins while that file exists.
func pluginsWarnings(es esv1.Elasticsearch) field.ErrorList {
	if !es.HasPlugins() {
		return nil
	}
	var out field.ErrorList
	for i, nodeSet := range es.Spec.NodeSets {
		for j, c := range nodeSet.PodTemplate.Spec.InitContainers {
			if !runsElasticsearchPlugin(c) {
				continue
			}
			out = append(out, field.Invalid(
				field.NewPath("spec").Child("nodeSets").Index(i).Child("podTemplate", "spec", "initContainers").Index(j),
				c.Name,
				pluginsInitContainerWarningMsg,
			))
		}
	}
	return out
}

func runsElasticsearchPlugin(c corev1.Container) bool {
	callsPlugin := func(s string) bool { return strings.Contains(s, "elasticsearch-plugin") }
	return slices.ContainsFunc(c.Command, callsPlugin) || slices.ContainsFunc(c.Args, callsPlugin)
}

// validateReservedPKIRealmInPolicyConfig rejects enabling the ECK-managed PKI realm while the StackConfigPolicy
// Elasticsearch config applied to the cluster uses the realm name eck_managed_pki, in any realm type, or its realm
// order. The StackConfigPolicy controller stops updating that config once PKI is enabled, but the config it wrote before
// is still merged into elasticsearch.yml, where a duplicate realm name or order would stop Elasticsearch from starting.
func validateReservedPKIRealmInPolicyConfig(ctx context.Context, c k8s.Client, es esv1.Elasticsearch) (field.ErrorList, error) {
	if !es.Spec.Auth.PKI.Enabled {
		return nil, nil
	}
	policyConfig, err := essettings.GetStackConfigPolicyElasticsearchConfig(ctx, c, es)
	if err != nil || policyConfig == nil {
		return nil, err
	}
	errs := commonv1.CheckReservedPKIRealmConfig(field.NewPath("spec").Child("elasticsearch").Child("config"), policyConfig)
	if len(errs) == 0 {
		return nil, nil
	}
	return field.ErrorList{field.Invalid(
		field.NewPath("spec").Child("auth", "pki", "enabled"),
		true,
		fmt.Sprintf("the StackConfigPolicy Elasticsearch config applied to this cluster clashes with the ECK-managed PKI realm: %s", errs.ToAggregate()),
	)}, nil
}

// fipsState tracks the state of FIPS mode across NodeSets for warnings generation.
type fipsState struct {
	fipsEnabledCount                int
	parseableNodeSetCount           int
	hasUserProvidedKeystorePassword bool
	keystorePasswordOverrideUnknown bool
}

// fipsWarnings emits warnings when FIPS mode is inconsistent across NodeSets or
// when managed keystore passwords are unsupported for the requested version.
// It uses the same keystore password override detection as reconciliation
// (explicit env and envFrom), which may perform API reads against c. Missing
// envFrom refs are treated as unknown override status to keep warning paths
// non-blocking for admission.
func fipsWarnings(ctx context.Context, c k8s.Client, es esv1.Elasticsearch) (field.ErrorList, error) {
	state, err := collectFIPSState(ctx, c, es)
	if err != nil {
		return nil, err
	}

	var warnings field.ErrorList
	if state.fipsEnabledCount > 0 && state.fipsEnabledCount < state.parseableNodeSetCount {
		// Attach the warning to the nodeSets path since the inconsistency is per-NodeSet.
		warnings = append(warnings, field.Invalid(field.NewPath("spec").Child("nodeSets"), es.Spec.NodeSets, inconsistentFIPSModeWarningMsg))
	}

	ver, err := commonversion.Parse(es.Spec.Version)
	if err != nil {
		// Surface the parse failure as a warning for callers that evaluate warnings in isolation;
		// ValidateElasticsearch runs supportedVersion first, so this duplicates admission only if
		// validations are skipped.
		warnings = append(warnings, field.Invalid(field.NewPath("spec").Child("version"), es.Spec.Version, parseVersionErrMsg))
		return warnings, nil //nolint:nilerr // version parse failures are admission warnings, not returned as validation errors
	}

	if state.fipsEnabledCount > 0 &&
		!state.hasUserProvidedKeystorePassword &&
		!state.keystorePasswordOverrideUnknown &&
		ver.LT(esversion.KeystorePasswordMinVersion) {
		warnings = append(warnings, field.Invalid(field.NewPath("spec").Child("version"), es.Spec.Version, fipsManagedKeystoreUnsupportedWarningMsg))
	}
	return warnings, nil
}

// collectFIPSState gathers NodeSet-level state related to FIPS mode for warnings generation.
// It evaluates each NodeSet with the StackConfigPolicy Elasticsearch config overlaid
// so warnings match the effective FIPS setting used at reconciliation time.
// NotFound errors while resolving envFrom refs are downgraded to "override
// status unknown" for warning-only admission behavior.
func collectFIPSState(ctx context.Context, c k8s.Client, es esv1.Elasticsearch) (fipsState, error) {
	state := fipsState{}
	hasUserPwd, err := essettings.AnyNodeSetHasUserProvidedKeystorePassword(ctx, c, es.Namespace, es.Spec.NodeSets)
	state.hasUserProvidedKeystorePassword = hasUserPwd
	if err != nil {
		if apierrors.IsNotFound(err) {
			state.keystorePasswordOverrideUnknown = true
		} else {
			return fipsState{}, err
		}
	}

	policyConfig, err := essettings.GetStackConfigPolicyElasticsearchConfig(ctx, c, es)
	if err != nil {
		return fipsState{}, err
	}

	for _, nodeSet := range es.Spec.NodeSets {
		userConfig := map[string]any{}
		if nodeSet.Config != nil {
			userConfig = nodeSet.Config.Data
		}
		// Since this code path is only used for warnings, we are going to ignore any errors
		// in this whole block and continue to the next nodeSet.
		canonicalConfig, err := common.NewCanonicalConfigFrom(userConfig)
		if err != nil {
			continue
		}
		state.parseableNodeSetCount++
		if err := canonicalConfig.MergeWith(policyConfig); err != nil {
			continue
		}
		if essettings.IsFIPSEnabled(canonicalConfig) {
			state.fipsEnabledCount++
		}
	}
	return state, nil
}

// validZoneAwarenessAffinityWarnings produces warnings for required node affinity that
// may conflict with zone-awareness topology labels:
//   - DoesNotExist on the topology key makes the containing node selector term
//     unsatisfiable because the operator injects an Exists requirement for the same key.
//     When multiple terms are OR'd, other terms may still allow scheduling, so this is a
//     warning rather than a hard error.
//   - NotIn on the topology key may make pods unschedulable depending on actual node
//     labels, but cannot be fully validated without cluster topology knowledge.
func validZoneAwarenessAffinityWarnings(es esv1.Elasticsearch) field.ErrorList {
	doesNotExist := findNodeSelectorExpressionsForZoneAwarenessTopologyKey(es, corev1.NodeSelectorOpDoesNotExist)
	notIn := findNodeSelectorExpressionsForZoneAwarenessTopologyKey(es, corev1.NodeSelectorOpNotIn)
	warnings := make(field.ErrorList, 0, len(doesNotExist)+len(notIn))
	for _, ref := range doesNotExist {
		warnings = append(warnings, field.Invalid(ref.path, ref.topologyKey, zoneAwarenessAffinityDoesNotExistWarningMsg))
	}
	for _, ref := range notIn {
		warnings = append(warnings, field.Invalid(ref.path, ref.topologyKey, zoneAwarenessAffinityNotInWarningMsg))
	}
	return warnings
}

// settingsWarningsAndErrors validates the config of each NodeSet. Unsupported settings are warnings. Invalid config and,
// if PKI is enabled, settings that clash with the ECK-managed PKI realm deny admission.
func settingsWarningsAndErrors(es esv1.Elasticsearch) (admission.Warnings, field.ErrorList) {
	var (
		admissionWarnings admission.Warnings
		errs              field.ErrorList
	)
	for i, nodeSet := range es.Spec.NodeSets {
		if nodeSet.Config == nil {
			continue
		}
		configPath := field.NewPath("spec").Child("nodeSets").Index(i).Child("config")
		config, err := common.NewCanonicalConfigFrom(nodeSet.Config.Data)
		if err != nil {
			errs = append(errs, field.Invalid(configPath, nodeSet.Config, cfgInvalidMsg))
			continue
		}
		admissionWarnings = append(admissionWarnings, essettings.ConfigWarnings(configPath, config)...)
		if es.Spec.Auth.PKI.Enabled {
			// only with PKI, so clusters without PKI that use the reserved realm settings are not made invalid
			errs = append(errs, commonv1.CheckReservedPKIRealmConfig(configPath, config)...)
		}
	}
	return admissionWarnings, errs
}
