// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package logstash

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	toolsevents "k8s.io/client-go/tools/events"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	logstashv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/logstash/v1alpha1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/logstash/pipelines"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

func Test_buildPipeline(t *testing.T) {
	for _, tt := range []struct {
		name         string
		pipelines    []commonv1.Config
		pipelinesRef *commonv1.ConfigMapOrSecretSource
		client       k8s.Client
		want         *pipelines.Config
		wantErr      bool
	}{
		{
			name: "no user pipeline",
			want: defaultPipeline,
		},
		{
			name: "pipeline populated",
			pipelines: []commonv1.Config{
				{Data: map[string]any{"pipeline.id": "main"}},
			},
			want: pipelines.MustParse([]byte(`- "pipeline.id": "main"`)),
		},
		{
			name: "pipelinesref populated - no secret",
			pipelinesRef: &commonv1.ConfigMapOrSecretSource{
				SecretName: "my-secret-pipeline",
			},
			client:  k8s.NewFakeClient(),
			want:    pipelines.EmptyConfig(),
			wantErr: true,
		},
		{
			name: "pipelinesref populated - no secret key",
			pipelinesRef: &commonv1.ConfigMapOrSecretSource{
				SecretName: "my-secret-pipeline",
			},
			client: k8s.NewFakeClient(&corev1.Secret{
				Name: "my-secret-pipeline",
			}),
			want:    pipelines.EmptyConfig(),
			wantErr: true,
		},
		{
			name: "pipelinesref populated - malformed config",
			pipelinesRef: &commonv1.ConfigMapOrSecretSource{
				SecretName: "my-secret-pipeline-2",
			},
			client: k8s.NewFakeClient(&corev1.Secret{
				Name: "my-secret-pipeline-2",
				Data: map[string][]byte{"pipelines.yml": []byte("something:bad:value")},
			}),
			want:    pipelines.EmptyConfig(),
			wantErr: true,
		},
		{
			name: "pipelinesref populated",
			pipelinesRef: &commonv1.ConfigMapOrSecretSource{
				SecretName: "my-secret-pipeline-2",
			},
			client: k8s.NewFakeClient(&corev1.Secret{
				Name: "my-secret-pipeline-2",
				Data: map[string][]byte{"pipelines.yml": []byte(`- "pipeline.id": "main"`)},
			}),
			want: pipelines.MustParse([]byte(`- "pipeline.id": "main"`)),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			params := Params{
				Context:       context.Background(),
				Client:        tt.client,
				EventRecorder: &toolsevents.FakeRecorder{},
				Watches:       watches.NewDynamicWatches("testCtr"),
				Logstash: logstashv1alpha1.Logstash{
					Spec: logstashv1alpha1.LogstashSpec{
						Pipelines:    tt.pipelines,
						PipelinesRef: tt.pipelinesRef,
					},
				},
			}

			gotYaml, gotErr := buildPipeline(params)
			diff, err := tt.want.Diff(pipelines.MustParse(gotYaml))
			if diff {
				t.Errorf("buildPipeline() got unexpected differences: %v", err)
			}

			require.Equal(t, tt.wantErr, gotErr != nil)
		})
	}
}

func Test_getUserPipeline(t *testing.T) {
	logstashNsn := types.NamespacedName{Namespace: "ns", Name: "logstash"}
	secretWatchName := pipelines.SecretRefWatchName(logstashNsn)
	cmWatchName := pipelines.ConfigMapRefWatchName(logstashNsn)
	inlinePipelines := []commonv1.Config{
		{Data: map[string]any{"pipeline.id": "main"}},
	}

	for _, tt := range []struct {
		name                  string
		pipelines             []commonv1.Config
		pipelinesRef          *commonv1.ConfigMapOrSecretSource
		client                k8s.Client
		existingSecretWatches []string
		existingCMWatches     []string
		want                  *pipelines.Config
		wantErr               bool
		wantSecretWatches     []string
		wantCMWatches         []string
	}{
		{
			name: "no user pipeline",
			want: nil,
		},
		{
			name:      "pipelines populated",
			pipelines: inlinePipelines,
			want:      pipelines.MustParse([]byte(`- "pipeline.id": "main"`)),
		},
		{
			name:                  "pipelines populated - removes the secret watch of a previous pipelinesRef",
			pipelines:             inlinePipelines,
			existingSecretWatches: []string{secretWatchName},
			want:                  pipelines.MustParse([]byte(`- "pipeline.id": "main"`)),
		},
		{
			name:              "pipelines populated - removes the configmap watch of a previous pipelinesRef",
			pipelines:         inlinePipelines,
			existingCMWatches: []string{cmWatchName},
			want:              pipelines.MustParse([]byte(`- "pipeline.id": "main"`)),
		},
		{
			name:                  "pipelines and pipelinesref populated - pipelines win and the pipelinesref watches are removed",
			pipelines:             inlinePipelines,
			pipelinesRef:          &commonv1.ConfigMapOrSecretSource{SecretName: "my-secret-pipeline"},
			client:                k8s.NewFakeClient(),
			existingSecretWatches: []string{secretWatchName},
			existingCMWatches:     []string{cmWatchName},
			want:                  pipelines.MustParse([]byte(`- "pipeline.id": "main"`)),
		},
		{
			name:              "pipelinesref populated - no secret",
			pipelinesRef:      &commonv1.ConfigMapOrSecretSource{SecretName: "my-secret-pipeline"},
			client:            k8s.NewFakeClient(),
			wantErr:           true,
			wantSecretWatches: []string{secretWatchName},
		},
		{
			name:         "pipelinesref populated - secret",
			pipelinesRef: &commonv1.ConfigMapOrSecretSource{SecretName: "my-secret-pipeline"},
			client: k8s.NewFakeClient(&corev1.Secret{
				Namespace: "ns",
				Name:      "my-secret-pipeline",
				Data:      map[string][]byte{"pipelines.yml": []byte(`- "pipeline.id": "main"`)},
			}),
			want:              pipelines.MustParse([]byte(`- "pipeline.id": "main"`)),
			wantSecretWatches: []string{secretWatchName},
		},
		{
			name:         "pipelinesref populated - configmap",
			pipelinesRef: &commonv1.ConfigMapOrSecretSource{ConfigMapName: "my-configmap-pipeline"},
			client: k8s.NewFakeClient(&corev1.ConfigMap{
				Namespace: "ns",
				Name:      "my-configmap-pipeline",
				Data:      map[string]string{"pipelines.yml": `- "pipeline.id": "main"`},
			}),
			want:          pipelines.MustParse([]byte(`- "pipeline.id": "main"`)),
			wantCMWatches: []string{cmWatchName},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := watches.NewDynamicWatches("testCtr")
			for _, existingWatch := range tt.existingSecretWatches {
				require.NoError(t, w.Secrets.AddHandler(watches.NamedWatch[*corev1.Secret]{Name: existingWatch}))
			}
			for _, existingWatch := range tt.existingCMWatches {
				require.NoError(t, w.ConfigMaps.AddHandler(watches.NamedWatch[*corev1.ConfigMap]{Name: existingWatch}))
			}
			params := Params{
				Context:       context.Background(),
				Client:        tt.client,
				EventRecorder: &toolsevents.FakeRecorder{},
				Watches:       w,
				Logstash: logstashv1alpha1.Logstash{
					Namespace: logstashNsn.Namespace,
					Name:      logstashNsn.Name,
					Spec: logstashv1alpha1.LogstashSpec{
						Pipelines:    tt.pipelines,
						PipelinesRef: tt.pipelinesRef,
					},
				},
			}

			got, gotErr := getUserPipeline(params)
			require.Equal(t, tt.wantErr, gotErr != nil)
			require.Equal(t, tt.want, got)
			require.ElementsMatch(t, tt.wantSecretWatches, w.Secrets.Registrations())
			require.ElementsMatch(t, tt.wantCMWatches, w.ConfigMaps.Registrations())
		})
	}
}
