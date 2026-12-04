// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package validation

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"

	lsv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/logstash/v1alpha1"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
)

func TestCheckNameLength(t *testing.T) {
	testCases := []struct {
		name         string
		logstashName string
		wantErr      bool
		wantErrMsg   string
	}{
		{
			name:         "valid configuration",
			logstashName: "test-logstash",
			wantErr:      false,
		},
		{
			name:         "long Logstash name",
			logstashName: "extremely-long-winded-and-unnecessary-name-for-logstash",
			wantErr:      true,
			wantErrMsg:   "name exceeds maximum allowed length",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ls := lsv1alpha1.Logstash{
				Name:      tc.logstashName,
				Namespace: "test",
				Spec:      lsv1alpha1.LogstashSpec{},
			}

			errList := checkNameLength(&ls)
			assert.Equal(t, tc.wantErr, len(errList) > 0)
		})
	}
}

func TestCheckNoUnknownFields(t *testing.T) {
	type args struct {
		prev *lsv1alpha1.Logstash
		curr *lsv1alpha1.Logstash
	}
	tests := []struct {
		name string
		args args
		want field.ErrorList
	}{
		{
			name: "No downgrade",
			args: args{
				prev: &lsv1alpha1.Logstash{Spec: lsv1alpha1.LogstashSpec{Version: "7.17.0"}},
				curr: &lsv1alpha1.Logstash{Spec: lsv1alpha1.LogstashSpec{Version: "8.6.1"}},
			},
			want: nil,
		},
		{
			name: "Downgrade NOK",
			args: args{
				prev: &lsv1alpha1.Logstash{Spec: lsv1alpha1.LogstashSpec{Version: "8.6.1"}},
				curr: &lsv1alpha1.Logstash{Spec: lsv1alpha1.LogstashSpec{Version: "8.5.0"}},
			},
			want: field.ErrorList{&field.Error{Type: field.ErrorTypeForbidden, Field: "spec.version", BadValue: "", Detail: "Version downgrades are not supported"}},
		},
		{
			name: "Downgrade with override OK",
			args: args{
				prev: &lsv1alpha1.Logstash{Spec: lsv1alpha1.LogstashSpec{Version: "8.6.1"}},
				curr: &lsv1alpha1.Logstash{Annotations: map[string]string{
					commonv1.DisableDowngradeValidationAnnotation: "true",
				}, Spec: lsv1alpha1.LogstashSpec{Version: "8.5.0"}},
			},
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equalf(t, tt.want, checkNoDowngrade(tt.args.prev, tt.args.curr), "checkNoDowngrade(%v, %v)", tt.args.prev, tt.args.curr)
		})
	}
}

func Test_checkSingleConfigSource(t *testing.T) {
	tests := []struct {
		name     string
		logstash lsv1alpha1.Logstash
		wantErr  bool
	}{
		{
			name: "configRef absent, config present",
			logstash: lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{
					Config: &commonv1.Config{},
				},
			},
			wantErr: false,
		},
		{
			name: "config absent, configRef present",
			logstash: lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{
					ConfigRef: &commonv1.ConfigSource{},
				},
			},
			wantErr: false,
		},
		{
			name: "neither present",
			logstash: lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{},
			},
			wantErr: false,
		},
		{
			name: "both present",
			logstash: lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{
					Config:    &commonv1.Config{},
					ConfigRef: &commonv1.ConfigSource{},
				},
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := checkSingleConfigSource(&tc.logstash)
			assert.Equal(t, tc.wantErr, len(got) > 0)
		})
	}
}

func Test_checkSinglePipelineSource(t *testing.T) {
	tests := []struct {
		name     string
		logstash lsv1alpha1.Logstash
		wantErr  bool
	}{
		{
			name: "pipelinesRef absent, pipelines present",
			logstash: lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{
					Pipelines: []commonv1.Config{},
				},
			},
			wantErr: false,
		},
		{
			name: "pipelines absent, pipelinesRef present",
			logstash: lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{
					PipelinesRef: &commonv1.ConfigMapOrSecretSource{},
				},
			},
			wantErr: false,
		},
		{
			name: "neither present",
			logstash: lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{},
			},
			wantErr: false,
		},
		{
			name: "both present",
			logstash: lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{
					Pipelines:    []commonv1.Config{},
					PipelinesRef: &commonv1.ConfigMapOrSecretSource{},
				},
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := checkSinglePipelineSource(&tc.logstash)
			assert.Equal(t, tc.wantErr, len(got) > 0)
		})
	}
}

func Test_checkPipelinesRefSource(t *testing.T) {
	tests := []struct {
		name     string
		logstash lsv1alpha1.Logstash
		wantErr  bool
	}{
		{
			name:    "nil pipelinesRef",
			wantErr: false,
		},
		{
			name: "secretName only",
			logstash: lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{
					PipelinesRef: &commonv1.ConfigMapOrSecretSource{
						SecretName: "my-secret",
					},
				},
			},
			wantErr: false,
		},
		{
			name: "configMapName only",
			logstash: lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{
					PipelinesRef: &commonv1.ConfigMapOrSecretSource{
						ConfigMapName: "my-cm",
					},
				},
			},
			wantErr: false,
		},
		{
			name: "both secretName and configMapName",
			logstash: lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{
					PipelinesRef: &commonv1.ConfigMapOrSecretSource{
						SecretName:    "my-secret",
						ConfigMapName: "my-cm",
					},
				},
			},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := checkPipelinesRefSource(&tc.logstash)
			assert.Equal(t, tc.wantErr, len(got) > 0)
		})
	}
}

func Test_checkSupportedVersion(t *testing.T) {
	for _, tt := range []struct {
		name    string
		version string
		wantErr bool
	}{
		{
			name:    "below min supported",
			version: "8.5.0",
			wantErr: true,
		},
		{
			name:    "above max supported",
			version: "42.0.0",
			wantErr: true,
		},
		{
			name:    "above min supported",
			version: "8.12.0",
			wantErr: false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := lsv1alpha1.Logstash{
				Spec: lsv1alpha1.LogstashSpec{
					Version: tt.version,
				},
			}
			got := checkSupportedVersion(&a)
			assert.Equal(t, tt.wantErr, len(got) > 0)
		})
	}
}

func Test_checkEsRefsAssociations(t *testing.T) {
	type args struct {
		b *lsv1alpha1.Logstash
	}
	tests := []struct {
		name    string
		args    args
		wantErr bool
	}{
		{
			name: "no ref: OK",
			args: args{
				b: &lsv1alpha1.Logstash{},
			},
			wantErr: false,
		},
		{
			name: "mix secret named and named refs: OK",
			args: args{
				b: &lsv1alpha1.Logstash{
					Spec: lsv1alpha1.LogstashSpec{
						ElasticsearchRefs: []lsv1alpha1.ElasticsearchCluster{
							{
								SecretName:  "bla",
								ClusterName: "test",
							},
							{
								Name: "bla", Namespace: "blub",
								ClusterName: "test2",
							},
						},
					},
				},
			},
			wantErr: false,
		},
		{
			name: "secret named ref with a name: NOK",
			args: args{
				b: &lsv1alpha1.Logstash{
					Spec: lsv1alpha1.LogstashSpec{
						ElasticsearchRefs: []lsv1alpha1.ElasticsearchCluster{
							{
								SecretName: "bla", Name: "bla",
								ClusterName: "test",
							},
						},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "no name or secret name with namespace: NOK",
			args: args{
				b: &lsv1alpha1.Logstash{
					Spec: lsv1alpha1.LogstashSpec{
						ElasticsearchRefs: []lsv1alpha1.ElasticsearchCluster{
							{
								Namespace:   "blub",
								ClusterName: "test",
							},
						},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "no name or secret name with serviceName: NOK",
			args: args{
				b: &lsv1alpha1.Logstash{
					Spec: lsv1alpha1.LogstashSpec{
						ElasticsearchRefs: []lsv1alpha1.ElasticsearchCluster{
							{
								ServiceName: "ble",
								ClusterName: "test",
							},
						},
					},
				},
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checkAssociations(tt.args.b)
			assert.Equal(t, tt.wantErr, len(got) > 0)
		})
	}
}

func Test_checkESRefsNamed(t *testing.T) {
	type args struct {
		b *lsv1alpha1.Logstash
	}
	tests := []struct {
		name    string
		args    args
		wantErr bool
	}{
		{
			name: "no ref: OK",
			args: args{
				b: &lsv1alpha1.Logstash{},
			},
			wantErr: false,
		},
		{
			name: "one ref, missing clusterName: NOK",
			args: args{
				b: &lsv1alpha1.Logstash{
					Spec: lsv1alpha1.LogstashSpec{
						ElasticsearchRefs: []lsv1alpha1.ElasticsearchCluster{
							{
								Name: "bla", Namespace: "blub",
							},
						},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "multiple refs, each with clusterName: OK",
			args: args{
				b: &lsv1alpha1.Logstash{
					Spec: lsv1alpha1.LogstashSpec{
						ElasticsearchRefs: []lsv1alpha1.ElasticsearchCluster{
							{
								Name: "bla", Namespace: "blub",
								ClusterName: "bla",
							},
							{
								Name: "bla", Namespace: "blub",
								ClusterName: "blub",
							},
						},
					},
				},
			},
			wantErr: false,
		},
		{
			name: "multiple refs, one missing clusterName: NOK",
			args: args{
				b: &lsv1alpha1.Logstash{
					Spec: lsv1alpha1.LogstashSpec{
						ElasticsearchRefs: []lsv1alpha1.ElasticsearchCluster{
							{
								Name: "bla", Namespace: "blub",
								ClusterName: "",
							},
							{
								Name: "bla", Namespace: "blub",
								ClusterName: "default",
							},
						},
					},
				},
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checkESRefsNamed(tt.args.b)
			assert.Equal(t, tt.wantErr, len(got) > 0)
		})
	}
}

func Test_checkPauseOrchestrationAnnotation(t *testing.T) {
	testCases := []struct {
		name    string
		ls      *lsv1alpha1.Logstash
		wantErr bool
	}{
		{
			name: "pause-orchestration false",
			ls: &lsv1alpha1.Logstash{
				Annotations: map[string]string{commonv1.PauseOrchestrationAnnotation: "false"},
			},
			wantErr: false,
		},
		{
			name: "pause-orchestration true",
			ls: &lsv1alpha1.Logstash{
				Annotations: map[string]string{commonv1.PauseOrchestrationAnnotation: "true"},
			},
			wantErr: false,
		},
		{
			name: "pause-orchestration invalid",
			ls: &lsv1alpha1.Logstash{
				Annotations: map[string]string{commonv1.PauseOrchestrationAnnotation: "True"},
			},
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			errList := commonv1.CheckPauseOrchestrationAnnotation(tc.ls)
			assert.Equal(t, tc.wantErr, len(errList) > 0)
		})
	}
}

func Test_checkPVCchanges(t *testing.T) {
	expandable := true
	defaultSC := func(allowExpansion *bool) *storagev1.StorageClass {
		return &storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "default-sc",
				Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"},
			},
			AllowVolumeExpansion: allowExpansion,
		}
	}
	claim := func(size string, mutate func(*corev1.PersistentVolumeClaim)) corev1.PersistentVolumeClaim {
		c := corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: "logstash-data"},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(size)},
				},
			},
		}
		if mutate != nil {
			mutate(&c)
		}
		return c
	}
	withClaims := func(claims ...corev1.PersistentVolumeClaim) *lsv1alpha1.Logstash {
		return &lsv1alpha1.Logstash{Spec: lsv1alpha1.LogstashSpec{VolumeClaimTemplates: claims}}
	}
	withDataVolume := func() *lsv1alpha1.Logstash {
		ls := &lsv1alpha1.Logstash{}
		ls.Spec.PodTemplate.Spec.Volumes = []corev1.Volume{{
			Name:         "logstash-data",
			VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
		}}
		return ls
	}

	tests := []struct {
		name     string
		sc       *storagev1.StorageClass
		current  *lsv1alpha1.Logstash
		proposed *lsv1alpha1.Logstash
		wantErr  bool
	}{
		{name: "no claims on both sides", sc: defaultSC(&expandable), current: withClaims(), proposed: withClaims()},
		{name: "explicit claim equal to default", sc: defaultSC(&expandable), current: withClaims(), proposed: withClaims(claim("1.5Gi", nil))},
		{name: "explicit claim with larger size", sc: defaultSC(&expandable), current: withClaims(), proposed: withClaims(claim("3Gi", nil))},
		{name: "larger size, storage class without expansion", sc: defaultSC(nil), current: withClaims(), proposed: withClaims(claim("3Gi", nil)), wantErr: true},
		{
			name: "explicit claim with storage class name", sc: defaultSC(&expandable), current: withClaims(),
			proposed: withClaims(claim("1.5Gi", func(c *corev1.PersistentVolumeClaim) { c.Spec.StorageClassName = ptr.To("other") })),
			wantErr:  true,
		},
		{name: "explicit claim with smaller size", sc: defaultSC(&expandable), current: withClaims(), proposed: withClaims(claim("1Gi", nil)), wantErr: true},
		{name: "proposed pod template adds logstash-data volume", sc: defaultSC(&expandable), current: withClaims(), proposed: withDataVolume(), wantErr: true},
		{name: "explicit claims increase", sc: defaultSC(&expandable), current: withClaims(claim("1Gi", nil)), proposed: withClaims(claim("2Gi", nil))},
		{name: "explicit claims decrease", sc: defaultSC(&expandable), current: withClaims(claim("2Gi", nil)), proposed: withClaims(claim("1Gi", nil)), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := k8s.NewFakeClient(tt.sc)
			errs := checkPVCchanges(context.Background(), tt.current, tt.proposed, client, true)
			if !tt.wantErr {
				assert.Empty(t, errs)
				return
			}
			assert.NotEmpty(t, errs)
			// the reported value is what the user submitted, not the resolved claims
			for _, e := range errs {
				assert.Equal(t, tt.proposed.Spec.VolumeClaimTemplates, e.BadValue)
			}
		})
	}
}
