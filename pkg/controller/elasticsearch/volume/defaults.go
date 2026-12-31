// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package volume

import (
	"path"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
)

var (
	DefaultPersistentVolumeSize = resource.MustParse("1Gi")

	// DefaultDataVolumeClaim is the default data volume claim for Elasticsearch pods.
	// We default to a 1GB persistent volume, using the default storage class.
	DefaultDataVolumeClaim = corev1.PersistentVolumeClaim{
		Name: ElasticsearchDataVolumeName,
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{
				corev1.ReadWriteOnce,
			},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: DefaultPersistentVolumeSize,
				},
			},
		},
	}
	DefaultDataVolumeMount = corev1.VolumeMount{
		Name:      ElasticsearchDataVolumeName,
		MountPath: ElasticsearchDataMountPath,
	}

	// DefaultVolumeClaimTemplates is the default volume claim templates for Elasticsearch pods
	DefaultVolumeClaimTemplates = []corev1.PersistentVolumeClaim{DefaultDataVolumeClaim}

	// DefaultLogsVolume is the default EmptyDir logs volume for Elasticsearch pods.
	DefaultLogsVolume = corev1.Volume{
		Name:     ElasticsearchLogsVolumeName,
		EmptyDir: &corev1.EmptyDirVolumeSource{},
	}
	// DefaultLogsVolumeMount is the default logs volume mount for the Elasticsearch container.
	DefaultLogsVolumeMount = corev1.VolumeMount{
		Name:      ElasticsearchLogsVolumeName,
		MountPath: ElasticsearchLogsMountPath,
	}
)

// StorageOverrideClaim returns the index of the claim that ApplyStorageOverride would target,
// along with true, or -1 and false when no qualifying claim exists. The targeted claim is the one
// named ElasticsearchDataVolumeName if present, and otherwise the single claim when exactly one
// is declared.
func StorageOverrideClaim(claims []corev1.PersistentVolumeClaim) (int, bool) {
	for i := range claims {
		if claims[i].Name == ElasticsearchDataVolumeName {
			return i, true
		}
	}
	if len(claims) == 1 {
		return 0, true
	}
	return -1, false
}

// ApplyStorageOverride returns claims with the storage request of the data claim set to storage.
//
// The data claim is identified by StorageOverrideClaim: named ElasticsearchDataVolumeName if
// present, otherwise the single claim when exactly one is declared.
//
// A nil storage means "do not override" and returns the input untouched, as does a claim list that
// is empty or that holds several claims none of which is the data claim. Otherwise the claims are
// deep-copied, so the result shares no state with the input: callers hold a NodeSet copied by
// value, whose slice header still points at the Elasticsearch resource's backing array.
func ApplyStorageOverride(claims []corev1.PersistentVolumeClaim, storage *resource.Quantity) []corev1.PersistentVolumeClaim {
	if storage == nil {
		return claims
	}
	targetIdx, ok := StorageOverrideClaim(claims)
	if !ok {
		return claims
	}

	out := make([]corev1.PersistentVolumeClaim, len(claims))
	for i := range claims {
		claims[i].DeepCopyInto(&out[i])
	}
	if out[targetIdx].Spec.Resources.Requests == nil {
		out[targetIdx].Spec.Resources.Requests = corev1.ResourceList{}
	}
	out[targetIdx].Spec.Resources.Requests[corev1.ResourceStorage] = storage.DeepCopy()
	return out
}

// IsDataPersistent returns true if Elasticsearch stores its data in PersistentVolumeClaims, and it therefore outlives the Pod.
func IsDataPersistent(claims []corev1.PersistentVolumeClaim, podSpec corev1.PodSpec, config *settings.CanonicalConfig) bool {
	data := struct {
		Paths []string `config:"path.data"`
	}{}
	if config != nil {
		if err := config.Unpack(&data); err != nil {
			return false
		}
	}
	if len(data.Paths) == 0 {
		data.Paths = []string{ElasticsearchDataMountPath}
	}
	// Elasticsearch accepts a list, and also a string with several paths
	paths := strings.Split(strings.Join(data.Paths, ","), ",")

	var mounts []corev1.VolumeMount
	for _, container := range podSpec.Containers {
		if container.Name == esv1.ElasticsearchContainerName {
			if mayOverrideDataPath(container) {
				return false
			}
			mounts = append(mounts, container.VolumeMounts...)
		}
	}
	// the default mount is only added to the Pod if its volume exists, and if neither its name nor its path is used by another one
	if !slices.ContainsFunc(mounts, func(mount corev1.VolumeMount) bool {
		return mount.Name == DefaultDataVolumeMount.Name || mount.MountPath == DefaultDataVolumeMount.MountPath
	}) {
		volumes := slices.Clone(podSpec.Volumes)
		for _, claim := range claims {
			volumes = append(volumes, corev1.Volume{Name: claim.Name})
		}
		mounts = AppendDefaultDataVolumeMount(mounts, volumes)
	}
	isPersistent := func(mount corev1.VolumeMount) bool {
		if strings.Contains(mount.SubPathExpr, "$(") {
			return false // the directory in the volume could be another one after the start
		}
		return slices.ContainsFunc(claims, func(claim corev1.PersistentVolumeClaim) bool {
			return claim.Name == mount.Name
		}) || slices.ContainsFunc(podSpec.Volumes, func(volume corev1.Volume) bool {
			return volume.Name == mount.Name && volume.PersistentVolumeClaim != nil
		})
	}

	return !slices.ContainsFunc(paths, func(dataPath string) bool {
		if strings.Contains(dataPath, "${") {
			return true // the actual path is only known to Elasticsearch, which replaces the variables
		}
		dataPath = path.Clean(strings.TrimSpace(dataPath))
		// the data path itself, or its closest parent directory, at which a volume is mounted
		var closest string
		for _, mount := range mounts {
			if mountPath := path.Clean(mount.MountPath); isInDirectory(dataPath, mountPath) && len(mountPath) > len(closest) {
				closest = mountPath
			}
		}
		// the volumes that are mounted below the data path also hold some of the data
		return closest == "" || slices.ContainsFunc(mounts, func(mount corev1.VolumeMount) bool {
			mountPath := path.Clean(mount.MountPath)
			return (mountPath == closest || isInDirectory(mountPath, dataPath)) && !isPersistent(mount)
		})
	})
}

// mayOverrideDataPath returns true if Elasticsearch may get path.data from the arguments or the environment variables of the
// container, which it prefers to its config, or if it may read another config. Their values are not always known here.
func mayOverrideDataPath(container corev1.Container) bool {
	variables := []string{esv1.PathData, "ES_SETTING_PATH_DATA", "ES_PATH_CONF"}
	javaOptions := []string{"ES_JAVA_OPTS", "CLI_JAVA_OPTS"}
	return slices.ContainsFunc(slices.Concat(container.Command, container.Args), func(arg string) bool {
		return strings.Contains(arg, esv1.PathData) || strings.Contains(arg, "$")
	}) || slices.ContainsFunc(container.Env, func(env corev1.EnvVar) bool {
		hasName := func(name string) bool { return strings.EqualFold(env.Name, name) }
		return strings.Contains(env.Value, esv1.PathData) || slices.ContainsFunc(variables, hasName) ||
			(env.ValueFrom != nil || strings.Contains(env.Value, "$(")) && slices.ContainsFunc(javaOptions, hasName)
	}) || slices.ContainsFunc(container.EnvFrom, func(source corev1.EnvFromSource) bool {
		return slices.ContainsFunc(slices.Concat(variables, javaOptions), func(name string) bool {
			return strings.HasPrefix(strings.ToUpper(name), strings.ToUpper(source.Prefix))
		})
	})
}

// isInDirectory returns true if the given clean path is the given directory, or is located in it.
func isInDirectory(cleanPath, directory string) bool {
	return strings.HasPrefix(cleanPath+"/", directory+"/")
}

// AppendDefaultDataVolumeMount appends a volume mount for the default data volume if the slice of volumes contains the default data volume.
func AppendDefaultDataVolumeMount(mounts []corev1.VolumeMount, volumes []corev1.Volume) []corev1.VolumeMount {
	for _, v := range volumes {
		if v.Name == ElasticsearchDataVolumeName {
			return append(mounts, DefaultDataVolumeMount)
		}
	}
	return mounts
}
