// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package validation

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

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

func Test_checkMonitoringConfigs(t *testing.T) {
	monitoringRefs := []commonv1.ObjectSelector{{Name: "monitoring"}}
	tests := []struct {
		name     string
		logstash lsv1alpha1.Logstash
		want     []string
	}{
		{
			name: "no monitoring config",
		},
		{
			name: "valid config",
			logstash: lsv1alpha1.Logstash{Spec: lsv1alpha1.LogstashSpec{Monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, Config: &commonv1.Config{Data: map[string]any{"logging.level": "debug"}}},
			}}},
		},
		{
			name: "config without elasticsearchRefs: the Beat would not be deployed",
			logstash: lsv1alpha1.Logstash{Spec: lsv1alpha1.LogstashSpec{Monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{Config: &commonv1.Config{Data: map[string]any{"logging.level": "debug"}}},
			}}},
			want: []string{"spec.monitoring.metrics.config"},
		},
		{
			name: "config and configRef",
			logstash: lsv1alpha1.Logstash{Spec: lsv1alpha1.LogstashSpec{Monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: monitoringRefs, Config: &commonv1.Config{}, ConfigRef: &commonv1.ConfigSource{SecretName: "s"}},
			}}},
			want: []string{"spec.monitoring.logs.config", "spec.monitoring.logs.configRef"},
		},
		{
			name: "output other than elasticsearch",
			logstash: lsv1alpha1.Logstash{Spec: lsv1alpha1.LogstashSpec{Monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, Config: &commonv1.Config{Data: map[string]any{"output.kafka.hosts": []any{"kafka:9092"}}}},
			}}},
			want: []string{"spec.monitoring.metrics.config.output.kafka"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, err := range checkMonitoringConfigs(&tc.logstash) {
				got = append(got, err.Field)
			}
			assert.Equal(t, tc.want, got)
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
	sc := func(allowExpansion *bool) []client.Object {
		return []client.Object{&storagev1.StorageClass{
			Name:                 "default-sc",
			Annotations:          map[string]string{"storageclass.kubernetes.io/is-default-class": "true"},
			AllowVolumeExpansion: allowExpansion,
		}}
	}
	expandable := new(true)
	claim := func(size string, mutate func(*corev1.PersistentVolumeClaim)) corev1.PersistentVolumeClaim {
		c := corev1.PersistentVolumeClaim{
			Name: "logstash-data",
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
			Name:     "logstash-data",
			EmptyDir: &corev1.EmptyDirVolumeSource{},
		}}
		return ls
	}

	withDataVolumeAndClaims := func(claims ...corev1.PersistentVolumeClaim) *lsv1alpha1.Logstash {
		ls := withDataVolume()
		ls.Spec.VolumeClaimTemplates = claims
		return ls
	}
	pq := func(c *corev1.PersistentVolumeClaim) { c.Name = "pq" }
	noDataVolume := withClaims
	named := func(c *corev1.PersistentVolumeClaim) { c.Spec.StorageClassName = new("other") }
	namedSC := func(allowExpansion *bool) []client.Object {
		return []client.Object{&storagev1.StorageClass{Name: "other", AllowVolumeExpansion: allowExpansion}}
	}
	const (
		immutable  = pvcImmutableMsg
		decrease   = "decreasing storage size is not supported"
		noExpand   = "does not support volume expansion"
		noDefault  = "no default storage class found"
		listFailed = "list failed"
	)
	tests := []struct {
		name string
		// scs are the storage classes known to the client
		scs []client.Object
		// skipSCValidation disables storage class validation
		skipSCValidation bool
		listErr          bool
		getErr           bool
		current          *lsv1alpha1.Logstash
		proposed         *lsv1alpha1.Logstash
		// wantErrs holds one expected detail substring per returned error
		wantErrs []string
	}{
		{name: "no claims on both sides", scs: sc(expandable), current: withClaims(), proposed: withClaims()},
		{name: "explicit claim equal to default", scs: sc(expandable), current: withClaims(), proposed: withClaims(claim("1.5Gi", nil))},
		{name: "explicit claim equal to default does not query storage classes", current: withClaims(), proposed: withClaims(claim("1.5Gi", nil))},
		{name: "explicit claim with larger size", scs: sc(expandable), current: withClaims(), proposed: withClaims(claim("3Gi", nil))},
		{name: "larger size, storage class without expansion", scs: sc(nil), current: withClaims(), proposed: withClaims(claim("3Gi", nil)), wantErrs: []string{noExpand}},
		{name: "larger size, storage class validation disabled", skipSCValidation: true, current: withClaims(), proposed: withClaims(claim("3Gi", nil))},
		{name: "larger size, no default storage class", current: withClaims(), proposed: withClaims(claim("3Gi", nil)), wantErrs: []string{noDefault}},
		{name: "larger size, storage class lookup fails", scs: sc(expandable), listErr: true, current: withClaims(), proposed: withClaims(claim("3Gi", nil)), wantErrs: []string{listFailed}},
		{
			name: "explicit claim with storage class name", scs: sc(expandable), current: withClaims(),
			proposed: withClaims(claim("1.5Gi", named)),
			wantErrs: []string{immutable},
		},
		{name: "named storage class growth, class allows expansion", scs: namedSC(expandable), current: withClaims(), proposed: withClaims(claim("3Gi", named)), wantErrs: []string{immutable}},
		{name: "named storage class growth, class without expansion", scs: namedSC(nil), current: withClaims(), proposed: withClaims(claim("3Gi", named)), wantErrs: []string{immutable, noExpand}},
		{name: "named storage class growth, class not found", current: withClaims(), proposed: withClaims(claim("3Gi", named)), wantErrs: []string{immutable, "cannot retrieve storage class"}},
		{name: "named storage class growth, lookup fails", scs: namedSC(expandable), getErr: true, current: withClaims(), proposed: withClaims(claim("3Gi", named)), wantErrs: []string{immutable, "get failed"}},
		// A zero or unset request is rejected when it replaces a non-zero one, because CompareStorageRequests skips zero sizes.
		{name: "implicit to explicit claim with zero storage", scs: sc(expandable), current: withClaims(), proposed: withClaims(claim("0", nil)), wantErrs: []string{"must be greater than zero"}},
		{
			name: "implicit to explicit claim with empty requests", scs: sc(expandable), current: withClaims(),
			proposed: withClaims(claim("1Gi", func(c *corev1.PersistentVolumeClaim) { c.Spec.Resources.Requests = corev1.ResourceList{} })),
			wantErrs: []string{"must be greater than zero"},
		},
		{
			name: "implicit to explicit claim with nil requests", scs: sc(expandable), current: withClaims(),
			proposed: withClaims(claim("1Gi", func(c *corev1.PersistentVolumeClaim) { c.Spec.Resources.Requests = nil })),
			wantErrs: []string{"must be greater than zero"},
		},
		{
			// Claim order is not normalized: volumeClaimTemplates are immutable and order-sensitive in the StatefulSet.
			name: "implicit to explicit default claim listed before another claim", scs: sc(expandable),
			current:  withClaims(claim("1Gi", func(c *corev1.PersistentVolumeClaim) { c.Name = "pq" })),
			proposed: withClaims(claim("1.5Gi", nil), claim("1Gi", func(c *corev1.PersistentVolumeClaim) { c.Name = "pq" })),
			wantErrs: []string{immutable},
		},
		{name: "explicit to explicit zero storage", scs: sc(expandable), current: withClaims(claim("2Gi", nil)), proposed: withClaims(claim("0", nil)), wantErrs: []string{"must be greater than zero"}},
		{
			name: "explicit to explicit empty requests", scs: sc(expandable), current: withClaims(claim("2Gi", nil)),
			proposed: withClaims(claim("1Gi", func(c *corev1.PersistentVolumeClaim) { c.Spec.Resources.Requests = corev1.ResourceList{} })),
			wantErrs: []string{"must be greater than zero"},
		},
		{
			name: "explicit to explicit nil requests", scs: sc(expandable), current: withClaims(claim("2Gi", nil)),
			proposed: withClaims(claim("1Gi", func(c *corev1.PersistentVolumeClaim) { c.Spec.Resources.Requests = nil })),
			wantErrs: []string{"must be greater than zero"},
		},
		{
			name: "explicit to explicit zero storage on non-default claim", scs: sc(expandable),
			current:  withClaims(claim("1Gi", func(c *corev1.PersistentVolumeClaim) { c.Name = "pq" })),
			proposed: withClaims(claim("0", func(c *corev1.PersistentVolumeClaim) { c.Name = "pq" })),
			wantErrs: []string{"must be greater than zero"},
		},
		{
			name: "current claim with nil requests, unchanged", scs: sc(expandable),
			current:  withClaims(claim("1Gi", func(c *corev1.PersistentVolumeClaim) { c.Spec.Resources.Requests = nil })),
			proposed: withClaims(claim("1Gi", func(c *corev1.PersistentVolumeClaim) { c.Spec.Resources.Requests = nil })),
		},
		{
			name: "current claim with nil requests, repaired to positive", scs: sc(expandable),
			current:  withClaims(claim("1Gi", func(c *corev1.PersistentVolumeClaim) { c.Spec.Resources.Requests = nil })),
			proposed: withClaims(claim("2Gi", nil)),
		},
		{name: "implicit to explicit default claim after another claim, same size", scs: sc(expandable), current: withClaims(claim("1Gi", pq)), proposed: withClaims(claim("1Gi", pq), claim("1.5Gi", nil))},
		{name: "implicit to explicit default claim after another claim, larger size", scs: sc(expandable), current: withClaims(claim("1Gi", pq)), proposed: withClaims(claim("1Gi", pq), claim("3Gi", nil))},
		{name: "logstash-data pod volume on both sides, unchanged", scs: sc(expandable), current: withDataVolume(), proposed: withDataVolume()},
		{name: "logstash-data pod volume on both sides, explicit claim added", scs: sc(expandable), current: withDataVolume(), proposed: withDataVolumeAndClaims(claim("1.5Gi", nil)), wantErrs: []string{immutable, "can only have their storage requests increased"}},
		{
			name: "implicit to explicit claim with mismatched access modes", scs: sc(expandable), current: withClaims(),
			proposed: withClaims(claim("1.5Gi", func(c *corev1.PersistentVolumeClaim) {
				c.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}
			})),
			wantErrs: []string{immutable},
		},
		{
			name: "implicit to explicit claim with omitted access modes", scs: sc(expandable), current: withClaims(),
			proposed: withClaims(claim("1.5Gi", func(c *corev1.PersistentVolumeClaim) { c.Spec.AccessModes = nil })),
			wantErrs: []string{immutable},
		},
		{name: "multi-claim, one dropped to zero and another decreased", scs: sc(expandable), current: withClaims(claim("2Gi", pq), claim("2Gi", nil)), proposed: withClaims(claim("0", pq), claim("1Gi", nil)), wantErrs: []string{"must be greater than zero", decrease}},
		{name: "multi-claim, one dropped to zero and another grown on non-expandable class", scs: sc(nil), current: withClaims(claim("1Gi", pq), claim("2Gi", nil)), proposed: withClaims(claim("0", pq), claim("3Gi", nil)), wantErrs: []string{"must be greater than zero", noExpand}},
		{name: "multi-claim, one dropped to zero and another grown, storage class lookup fails", scs: sc(expandable), listErr: true, current: withClaims(claim("1Gi", pq), claim("2Gi", nil)), proposed: withClaims(claim("0", pq), claim("3Gi", nil)), wantErrs: []string{"must be greater than zero", listFailed}},
		{name: "multi-claim, one dropped to zero and another claim added", scs: sc(expandable), current: withClaims(claim("1Gi", pq)), proposed: withClaims(claim("0", pq), claim("2Gi", nil), claim("1Gi", func(c *corev1.PersistentVolumeClaim) { c.Name = "extra" })), wantErrs: []string{immutable, "must be greater than zero", "can only have their storage requests increased"}},
		{name: "multi-claim, both dropped to zero", scs: sc(expandable), current: withClaims(claim("1Gi", pq), claim("1Gi", nil)), proposed: withClaims(claim("0", pq), claim("0", nil)), wantErrs: []string{"must be greater than zero", "must be greater than zero"}},
		{name: "explicit claim with smaller size", scs: sc(expandable), current: withClaims(), proposed: withClaims(claim("1Gi", nil)), wantErrs: []string{decrease}},
		{name: "proposed pod template adds logstash-data volume", scs: sc(expandable), current: withClaims(), proposed: withDataVolume(), wantErrs: []string{immutable}},
		{name: "explicit claims increase", scs: sc(expandable), current: withClaims(claim("1Gi", nil)), proposed: withClaims(claim("2Gi", nil))},
		{name: "explicit claims decrease", scs: sc(expandable), current: withClaims(claim("2Gi", nil)), proposed: withClaims(claim("1Gi", nil)), wantErrs: []string{decrease}},
		// reverse transitions: the proposed object drops its explicit claim or pod volume
		{name: "remove explicit claim equal to default", scs: sc(expandable), current: withClaims(claim("1.5Gi", nil)), proposed: noDataVolume()},
		{name: "remove explicit claim below default", scs: sc(expandable), current: withClaims(claim("1Gi", nil)), proposed: noDataVolume()},
		{name: "remove explicit claim below default, storage class without expansion", scs: sc(nil), current: withClaims(claim("1Gi", nil)), proposed: noDataVolume(), wantErrs: []string{noExpand}},
		{name: "remove explicit claim above default", scs: sc(expandable), current: withClaims(claim("3Gi", nil)), proposed: noDataVolume(), wantErrs: []string{decrease}},
		{name: "remove logstash-data pod volume", scs: sc(expandable), current: withDataVolume(), proposed: noDataVolume(), wantErrs: []string{immutable, "volume claim templates can only have their storage requests increased"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			funcs := interceptor.Funcs{}
			if tt.listErr {
				funcs.List = func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
					return errors.New("list failed")
				}
			}
			if tt.getErr {
				funcs.Get = func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
					return errors.New("get failed")
				}
			}
			c := k8s.NewFakeClientBuilder(tt.scs...).WithInterceptorFuncs(funcs).Build()
			errs := checkPVCchanges(t.Context(), tt.current, tt.proposed, c, !tt.skipSCValidation)
			require.Len(t, errs, len(tt.wantErrs))
			for i, e := range errs {
				assert.Equal(t, "spec.volumeClaimTemplates", e.Field)
				assert.Contains(t, e.Detail, tt.wantErrs[i])
				// the reported value is what the user submitted, not the resolved claims
				assert.Equal(t, tt.proposed.Spec.VolumeClaimTemplates, e.BadValue)
			}
		})
	}
}
