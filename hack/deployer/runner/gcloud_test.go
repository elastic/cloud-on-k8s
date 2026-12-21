// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package runner

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExternalAccountCredsFile(t *testing.T) {
	dir := t.TempDir()

	extPath := filepath.Join(dir, "external.json")
	require.NoError(t, os.WriteFile(extPath, []byte(`{"type":"external_account","audience":"//iam.googleapis.com/projects/123/locations/global/workloadIdentityPools/pool/providers/bk"}`), 0o600))

	saPath := filepath.Join(dir, "sa.json")
	require.NoError(t, os.WriteFile(saPath, []byte(`{"type":"service_account"}`), 0o600))

	invalidJSONPath := filepath.Join(dir, "bad.json")
	require.NoError(t, os.WriteFile(invalidJSONPath, []byte(`not-json`), 0o600))

	tests := []struct {
		name    string
		envVal  string
		want    string
		wantErr string
	}{
		{
			name:    "unset env var returns error",
			envVal:  "",
			wantErr: "GOOGLE_APPLICATION_CREDENTIALS must be set",
		},
		{
			name:   "external_account credentials file",
			envVal: extPath,
			want:   extPath,
		},
		{
			name:    "service_account credentials file returns error",
			envVal:  saPath,
			wantErr: "expected external_account",
		},
		{
			name:    "missing file returns error",
			envVal:  filepath.Join(dir, "missing.json"),
			wantErr: "reading GOOGLE_APPLICATION_CREDENTIALS",
		},
		{
			name:    "invalid json returns error",
			envVal:  invalidJSONPath,
			wantErr: "parsing GOOGLE_APPLICATION_CREDENTIALS",
		},
		{
			name:    "unsafe shell characters rejected",
			envVal:  "/tmp/bad;rm -rf /",
			wantErr: "invalid characters",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", tt.envVal)
			got, err := externalAccountCredsFile()
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func Test_validateUserGCloudAccount(t *testing.T) {
	tests := []struct {
		name    string
		account string
		wantErr bool
	}{
		{
			name:    "personal user account",
			account: "user@elastic.co",
		},
		{
			name:    "service account rejected",
			account: "k8s-operator-ci@elastic-cloud-dev.iam.gserviceaccount.com",
			wantErr: true,
		},
		{
			name:    "no active account rejected",
			account: "",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateUserGCloudAccount(tt.account)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}
