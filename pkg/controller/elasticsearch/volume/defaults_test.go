// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package volume

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
)

func makeClaim(name, storageSize string) corev1.PersistentVolumeClaim {
	pvc := corev1.PersistentVolumeClaim{Name: name}
	if storageSize != "" {
		pvc.Spec.Resources.Requests = corev1.ResourceList{
			corev1.ResourceStorage: resource.MustParse(storageSize),
		}
	}
	return pvc
}

func TestStorageOverrideClaim(t *testing.T) {
	tests := []struct {
		name      string
		claims    []corev1.PersistentVolumeClaim
		wantIdx   int
		wantFound bool
	}{
		{
			name:      "nil claims: not found",
			claims:    nil,
			wantIdx:   -1,
			wantFound: false,
		},
		{
			name:      "named data claim: returned first",
			claims:    []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "1Gi")},
			wantIdx:   0,
			wantFound: true,
		},
		{
			name: "named data claim among several: correct index returned",
			claims: []corev1.PersistentVolumeClaim{
				makeClaim("other", "2Gi"),
				makeClaim(ElasticsearchDataVolumeName, "1Gi"),
			},
			wantIdx:   1,
			wantFound: true,
		},
		{
			name:      "sole non-default-named claim: fallback returns it",
			claims:    []corev1.PersistentVolumeClaim{makeClaim("custom", "1Gi")},
			wantIdx:   0,
			wantFound: true,
		},
		{
			name: "multiple non-default-named claims: not found",
			claims: []corev1.PersistentVolumeClaim{
				makeClaim("custom-a", "1Gi"),
				makeClaim("custom-b", "2Gi"),
			},
			wantIdx:   -1,
			wantFound: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotIdx, gotFound := StorageOverrideClaim(tt.claims)
			assert.Equal(t, tt.wantIdx, gotIdx)
			assert.Equal(t, tt.wantFound, gotFound)
		})
	}
}

func TestApplyStorageOverride(t *testing.T) {
	size10Gi := resource.MustParse("10Gi")

	tests := []struct {
		name        string
		claims      []corev1.PersistentVolumeClaim
		storage     *resource.Quantity
		wantStorage map[string]string // claim name → expected storage string; "" means Requests is nil/absent
		wantSame    bool              // true when the returned slice must be the exact same input (no copy)
	}{
		{
			name:     "nil storage returns input untouched",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "1Gi")},
			storage:  nil,
			wantSame: true,
		},
		{
			name:     "nil claims returns nil",
			claims:   nil,
			storage:  &size10Gi,
			wantSame: true,
		},
		{
			name:        "named data claim is updated",
			claims:      []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "1Gi")},
			storage:     &size10Gi,
			wantStorage: map[string]string{ElasticsearchDataVolumeName: "10Gi"},
		},
		{
			name: "named data claim updated; other claims untouched",
			claims: []corev1.PersistentVolumeClaim{
				makeClaim("other", "2Gi"),
				makeClaim(ElasticsearchDataVolumeName, "1Gi"),
			},
			storage: &size10Gi,
			wantStorage: map[string]string{
				"other":                     "2Gi",
				ElasticsearchDataVolumeName: "10Gi",
			},
		},
		{
			name:        "sole non-default-named claim is updated",
			claims:      []corev1.PersistentVolumeClaim{makeClaim("custom-data", "1Gi")},
			storage:     &size10Gi,
			wantStorage: map[string]string{"custom-data": "10Gi"},
		},
		{
			name: "multiple non-default-named claims: returns untouched",
			claims: []corev1.PersistentVolumeClaim{
				makeClaim("custom-a", "1Gi"),
				makeClaim("custom-b", "2Gi"),
			},
			storage:  &size10Gi,
			wantSame: true,
		},
		{
			name:        "claim with nil Requests gets storage set",
			claims:      []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			storage:     &size10Gi,
			wantStorage: map[string]string{ElasticsearchDataVolumeName: "10Gi"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ApplyStorageOverride(tt.claims, tt.storage)

			if tt.wantSame {
				if len(tt.claims) > 0 {
					require.Len(t, got, len(tt.claims))
					assert.True(t, &got[0] == &tt.claims[0], "expected same backing array, not a copy")
				} else {
					assert.Nil(t, got)
				}
				return
			}

			require.Len(t, got, len(tt.wantStorage))
			// Verify tt.claims were deep copied
			assert.True(t, &got[0] != &tt.claims[0], "expected a new backing array, got the same slice")
			for _, claim := range got {
				wantSize, ok := tt.wantStorage[claim.Name]
				require.True(t, ok, "unexpected claim %q in output", claim.Name)
				gotSize := claim.Spec.Resources.Requests[corev1.ResourceStorage]
				assert.Equal(t, wantSize, gotSize.String())
			}

			// output must be a deep copy: mutating it must not affect the input
			for i := range got {
				if _, hasStorage := got[i].Spec.Resources.Requests[corev1.ResourceStorage]; hasStorage {
					mutated := resource.MustParse("99Gi")
					got[i].Spec.Resources.Requests[corev1.ResourceStorage] = mutated
				}
			}
			for _, orig := range tt.claims {
				if origSize, ok := orig.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
					assert.NotEqual(t, "99Gi", origSize.String(), "deep-copy must isolate output from input for claim %q", orig.Name)
				}
			}
		})
	}
}

func TestIsDataPersistent(t *testing.T) {
	withEnv := func(name, value string) corev1.PodSpec {
		return corev1.PodSpec{Containers: []corev1.Container{{Name: esv1.ElasticsearchContainerName, Env: []corev1.EnvVar{{Name: name, Value: value}}}}}
	}
	withEnvFrom := func(prefix string) corev1.PodSpec {
		return corev1.PodSpec{Containers: []corev1.Container{{Name: esv1.ElasticsearchContainerName, EnvFrom: []corev1.EnvFromSource{{Prefix: prefix}}}}}
	}
	esContainer := func(mounts ...corev1.VolumeMount) corev1.PodSpec {
		return corev1.PodSpec{Containers: []corev1.Container{{Name: "elasticsearch", VolumeMounts: mounts}}}
	}
	withVolume := func(podSpec corev1.PodSpec, name string, source corev1.VolumeSource) corev1.PodSpec {
		podSpec.Volumes = append(podSpec.Volumes, corev1.Volume{Name: name, VolumeSource: source})
		return podSpec
	}
	emptyDir := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}

	tests := []struct {
		name     string
		claims   []corev1.PersistentVolumeClaim
		podSpec  corev1.PodSpec
		dataPath any // in the config, if set
		want     bool
	}{
		{
			name:   "default data claim",
			claims: []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			want:   true,
		},
		{
			name:    "default data claim mounted at the data path",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: esContainer(DefaultLogsVolumeMount, DefaultDataVolumeMount),
			want:    true,
		},
		{
			name:    "claim with a custom name mounted at the data path, and a default volume that is not mounted",
			claims:  []corev1.PersistentVolumeClaim{makeClaim("custom", "")},
			podSpec: withVolume(esContainer(corev1.VolumeMount{Name: "custom", MountPath: ElasticsearchDataMountPath}), ElasticsearchDataVolumeName, emptyDir),
			want:    true,
		},
		{
			name:    "claim with a custom name mounted at the data path, but not spelled as the default one",
			claims:  []corev1.PersistentVolumeClaim{makeClaim("custom", "")},
			podSpec: esContainer(corev1.VolumeMount{Name: "custom", MountPath: ElasticsearchDataMountPath + "/"}),
			want:    true,
		},
		{
			name:    "claim with a custom name mounted at the data path",
			claims:  []corev1.PersistentVolumeClaim{makeClaim("custom", "")},
			podSpec: esContainer(corev1.VolumeMount{Name: "custom", MountPath: ElasticsearchDataMountPath}),
			want:    true,
		},
		{
			name: "existing claim used as a Pod volume",
			podSpec: withVolume(esContainer(), ElasticsearchDataVolumeName, corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "existing"},
			}),
			want: true,
		},
		{
			name:    "emptyDir",
			podSpec: withVolume(esContainer(DefaultDataVolumeMount), ElasticsearchDataVolumeName, emptyDir),
		},
		{
			name: "hostPath: the Pod can move to another host",
			podSpec: withVolume(esContainer(), ElasticsearchDataVolumeName, corev1.VolumeSource{
				HostPath: &corev1.HostPathVolumeSource{Path: "/data"},
			}),
		},
		{
			name: "generic ephemeral volume: the claim is deleted with the Pod",
			podSpec: withVolume(esContainer(), ElasticsearchDataVolumeName, corev1.VolumeSource{
				Ephemeral: &corev1.EphemeralVolumeSource{VolumeClaimTemplate: &corev1.PersistentVolumeClaimTemplate{}},
			}),
		},
		{
			name:    "emptyDir for the data and a claim for the logs",
			claims:  []corev1.PersistentVolumeClaim{makeClaim("logs", "")},
			podSpec: withVolume(esContainer(corev1.VolumeMount{Name: "logs", MountPath: ElasticsearchLogsMountPath}), ElasticsearchDataVolumeName, emptyDir),
		},
		{
			name:    "data claim, but another volume is mounted at the data path",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withVolume(esContainer(corev1.VolumeMount{Name: "scratch", MountPath: ElasticsearchDataMountPath}), "scratch", emptyDir),
		},
		{
			name: "claim mounted at the data path of a sidecar only",
			podSpec: corev1.PodSpec{Containers: []corev1.Container{
				{Name: "sidecar", VolumeMounts: []corev1.VolumeMount{{Name: "custom", MountPath: ElasticsearchDataMountPath}}},
			}},
			claims: []corev1.PersistentVolumeClaim{makeClaim("custom", "")},
		},
		{
			name: "no data volume at all",
		},
		{
			name:     "claim mounted at another data path",
			claims:   []corev1.PersistentVolumeClaim{makeClaim("custom", "")},
			podSpec:  esContainer(corev1.VolumeMount{Name: "custom", MountPath: "/other/"}),
			dataPath: "/other",
			want:     true,
		},
		{
			name:     "default data claim, but the data path is not in a volume",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec:  esContainer(DefaultDataVolumeMount),
			dataPath: "/other",
		},
		{
			name:     "default data path in the config",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			dataPath: ElasticsearchDataMountPath + "/",
			want:     true,
		},
		{
			name:     "directory of the default data claim",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			dataPath: ElasticsearchDataMountPath + "/nodes",
			want:     true,
		},
		{
			name:     "relative to the default data claim, but not in it",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			dataPath: ElasticsearchDataMountPath + "/../other",
		},
		{
			name:     "same prefix as the default data path, but not in the claim",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			dataPath: ElasticsearchDataMountPath + "2",
		},
		{
			name:     "emptyDir mounted in the default data claim",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec:  withVolume(esContainer(corev1.VolumeMount{Name: "scratch", MountPath: ElasticsearchDataMountPath + "/nodes"}), "scratch", emptyDir),
			dataPath: ElasticsearchDataMountPath + "/nodes",
		},
		{
			name:    "emptyDir mounted below the default data path: Elasticsearch 7 stores its data there",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withVolume(esContainer(corev1.VolumeMount{Name: "scratch", MountPath: ElasticsearchDataMountPath + "/nodes/"}), "scratch", emptyDir),
		},
		{
			name:     "emptyDir mounted between the default data claim and the data path",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec:  withVolume(esContainer(DefaultDataVolumeMount, corev1.VolumeMount{Name: "scratch", MountPath: ElasticsearchDataMountPath + "/nodes/"}), "scratch", emptyDir),
			dataPath: ElasticsearchDataMountPath + "/nodes/0",
		},
		{
			name:    "claim mounted below the default data path",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, ""), makeClaim("custom", "")},
			podSpec: esContainer(corev1.VolumeMount{Name: "custom", MountPath: ElasticsearchDataMountPath + "/nodes"}),
			want:    true,
		},
		{
			name:    "emptyDir mounted next to the default data path",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withVolume(esContainer(corev1.VolumeMount{Name: "scratch", MountPath: ElasticsearchDataMountPath + "2"}), "scratch", emptyDir),
			want:    true,
		},
		{
			name:    "default data claim mounted elsewhere: it is not mounted at the default data path anymore",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: esContainer(corev1.VolumeMount{Name: ElasticsearchDataVolumeName, MountPath: "/other"}),
		},
		{
			name:    "default data claim mounted elsewhere, and another claim at the default data path",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, ""), makeClaim("custom", "")},
			podSpec: esContainer(corev1.VolumeMount{Name: ElasticsearchDataVolumeName, MountPath: "/other"}, corev1.VolumeMount{Name: "custom", MountPath: ElasticsearchDataMountPath}),
			want:    true,
		},
		{
			name:     "variable in the data path: Elasticsearch replaces it, the actual path is not known",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			dataPath: ElasticsearchDataMountPath + "/${DATA_DIR}",
		},
		{
			name:    "data path in an environment variable: Elasticsearch prefers it to its config",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnv("path.data", "/other"),
		},
		{
			name:    "data path in an environment variable with the other spelling",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnv("ES_SETTING_PATH_DATA", "/other"),
		},
		{
			name:    "another setting in an environment variable",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnv("path.logs", "/other"),
			want:    true,
		},
		{
			name:    "data path in an environment variable with another case: Elasticsearch only needs the prefix to be upper case",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnv("ES_SETTING_Path_data", "/other"),
		},
		{
			name:    "data path in a Java system property",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnv("CLI_JAVA_OPTS", "-Des.path.data=/other"),
		},
		{
			name:    "environment variables with unknown names",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnvFrom(""),
		},
		{
			name:    "environment variables whose names could start like the data path",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnvFrom("path."),
		},
		{
			name:    "environment variables whose names could start like the data path, with the other spelling",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnvFrom("ES_SETTING_path"),
		},
		{
			name:    "environment variables whose names start differently",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnvFrom("AWS_"),
			want:    true,
		},
		{
			name:    "data path in the arguments",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: corev1.PodSpec{Containers: []corev1.Container{{Name: esv1.ElasticsearchContainerName, Args: []string{"-Epath.data=/other"}}}},
		},
		{
			name:    "data path in the command",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: corev1.PodSpec{Containers: []corev1.Container{{Name: esv1.ElasticsearchContainerName, Command: []string{"bash", "-c", "elasticsearch -E path.data=/other"}}}},
		},
		{
			name:    "arguments in a variable: they could contain the data path",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: corev1.PodSpec{Containers: []corev1.Container{{Name: esv1.ElasticsearchContainerName, Env: []corev1.EnvVar{{Name: "ES_ARGS", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{Key: "any"}}}}, Args: []string{"eswrapper", "$(ES_ARGS)"}}}},
		},
		{
			name:    "arguments in a variable of the shell",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: corev1.PodSpec{Containers: []corev1.Container{{Name: esv1.ElasticsearchContainerName, Command: []string{"bash", "-c", "elasticsearch $ES_ARGS"}}}},
		},
		{
			name:    "arguments without a variable",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: corev1.PodSpec{Containers: []corev1.Container{{Name: esv1.ElasticsearchContainerName, Args: []string{"eswrapper", "-Ecluster.name=test"}}}},
			want:    true,
		},
		{
			name:    "Java options of a Secret: they could contain the data path",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: corev1.PodSpec{Containers: []corev1.Container{{Name: esv1.ElasticsearchContainerName, Env: []corev1.EnvVar{{Name: "CLI_JAVA_OPTS", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{Key: "any"}}}}}}},
		},
		{
			name:    "Java options in another variable, Elasticsearch 7",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnv("ES_JAVA_OPTS", "-Xms2g $(MORE_OPTS)"),
		},
		{
			name:    "Java options without a variable",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnv("ES_JAVA_OPTS", "-Xms2g -Xmx2g"),
			want:    true,
		},
		{
			name:    "another variable of a Secret",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: corev1.PodSpec{Containers: []corev1.Container{{Name: esv1.ElasticsearchContainerName, Env: []corev1.EnvVar{{Name: "AWS_REGION", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{Key: "any"}}}}}}},
			want:    true,
		},
		{
			name:    "another directory for the config",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnv("ES_PATH_CONF", "/other"),
		},
		{
			name:    "environment variables whose names could start like the Java options",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: withEnvFrom("CLI_"),
		},
		{
			name:    "data path of a sidecar",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sidecar", Args: []string{"-Epath.data=/other"}}}},
			want:    true,
		},
		{
			name:    "directory in the data claim that depends on a variable: it could be another one after the start",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: esContainer(corev1.VolumeMount{Name: ElasticsearchDataVolumeName, MountPath: ElasticsearchDataMountPath, SubPathExpr: "$(POD_UID)"}),
		},
		{
			name:    "directory in the data claim",
			claims:  []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			podSpec: esContainer(corev1.VolumeMount{Name: ElasticsearchDataVolumeName, MountPath: ElasticsearchDataMountPath, SubPathExpr: "elasticsearch"}),
			want:    true,
		},
		{
			name:     "several data paths in one string, one of them is not in a claim",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			dataPath: ElasticsearchDataMountPath + "/a,/other",
		},
		{
			name:     "several data paths in one string, all of them in a claim",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, ""), makeClaim("custom", "")},
			podSpec:  esContainer(corev1.VolumeMount{Name: "custom", MountPath: "/other"}),
			dataPath: ElasticsearchDataMountPath + ", /other",
			want:     true,
		},
		{
			name:     "several data paths, all of them in a claim",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, ""), makeClaim("custom", "")},
			podSpec:  esContainer(corev1.VolumeMount{Name: "custom", MountPath: "/other"}),
			dataPath: []string{ElasticsearchDataMountPath, "/other"},
			want:     true,
		},
		{
			name:     "several data paths, one of them is not in a claim",
			claims:   []corev1.PersistentVolumeClaim{makeClaim(ElasticsearchDataVolumeName, "")},
			dataPath: []string{ElasticsearchDataMountPath, "/other"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := settings.NewCanonicalConfig()
			if tt.dataPath != nil {
				config = settings.MustCanonicalConfig(map[string]any{esv1.PathData: tt.dataPath})
			}
			assert.Equal(t, tt.want, IsDataPersistent(tt.claims, tt.podSpec, config))
		})
	}
}
