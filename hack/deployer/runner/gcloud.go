// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/elastic/cloud-on-k8s/v3/hack/deployer/exec"
	"github.com/elastic/cloud-on-k8s/v3/hack/deployer/runner/bucket"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/vault"
)

// externalAccountCredsFile returns the path from GOOGLE_APPLICATION_CREDENTIALS,
// verifying it points to a GCP Workload Identity Federation credential file ("type": "external_account").
func externalAccountCredsFile() (string, error) {
	rawPath := strings.TrimSpace(os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"))
	if rawPath == "" {
		return "", fmt.Errorf("GOOGLE_APPLICATION_CREDENTIALS must be set to an external_account WIF credential file")
	}
	credsPath, err := filepath.Abs(rawPath)
	if err != nil {
		return "", fmt.Errorf("resolving GOOGLE_APPLICATION_CREDENTIALS %q: %w", rawPath, err)
	}
	if err := bucket.ValidateShellArg(credsPath, "GOOGLE_APPLICATION_CREDENTIALS"); err != nil {
		return "", err
	}
	data, err := os.ReadFile(credsPath) //nolint:gosec
	if err != nil {
		return "", fmt.Errorf("reading GOOGLE_APPLICATION_CREDENTIALS %s: %w", credsPath, err)
	}
	var cred struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &cred); err != nil {
		return "", fmt.Errorf("parsing GOOGLE_APPLICATION_CREDENTIALS %s: %w", credsPath, err)
	}
	if cred.Type != "external_account" {
		return "", fmt.Errorf("GOOGLE_APPLICATION_CREDENTIALS (%q) has type %q (expected external_account)", credsPath, cred.Type)
	}
	return credsPath, nil
}

// authToGCP authenticates the deployer to the Google Cloud Platform using Workload Identity Federation
// (when asServiceAccount is true) or as an interactive user. In user mode the active gcloud account
// must be a personal account, so that GCP audit logs attribute actions to the developer.
//
//nolint:unparam
func authToGCP(
	client vault.Client, vaultPath string,
	asServiceAccount bool, configureDocker bool, gCloudProject string,
) error {
	if asServiceAccount {
		return authToGCPWithWIF(client, vaultPath, configureDocker, gCloudProject)
	}

	log.Println("Authenticating as user...")
	accounts, err := exec.NewCommand(`gcloud auth list "--format=value(account)"`).StdoutOnly().WithoutStreaming().Output()
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(accounts)) == 0 {
		if err := exec.NewCommand(fmt.Sprintf("gcloud config set project %s", gCloudProject)).Run(); err != nil {
			return err
		}
		if err := exec.NewCommand("gcloud auth login").Run(); err != nil {
			return err
		}
	}

	return validateActiveUserGCloudAccount()
}

func validateActiveUserGCloudAccount() error {
	activeAccount, err := exec.NewCommand(`gcloud auth list --filter=status:ACTIVE "--format=value(account)"`).StdoutOnly().WithoutStreaming().Output()
	if err != nil {
		return err
	}
	return validateUserGCloudAccount(strings.TrimSpace(activeAccount))
}

func validateUserGCloudAccount(account string) error {
	if account == "" {
		return errors.New(
			"no active gcloud account, but this plan requires user authentication; " +
				"select your personal account with `gcloud config set account <your-email>` or run `gcloud auth login`",
		)
	}
	if strings.HasSuffix(account, ".gserviceaccount.com") {
		return fmt.Errorf(
			"active gcloud account is service account %q, but this plan requires user authentication; "+
				"switch to your personal account (`gcloud config set account <your-email>` or `gcloud auth login`) "+
				"and optionally revoke the service account (`gcloud auth revoke %s`)",
			account, account,
		)
	}
	return nil
}

func authToGCPWithWIF(client vault.Client, vaultPath string, configureDocker bool, gCloudProject string) error {
	credsFile, err := externalAccountCredsFile()
	if err != nil {
		return err
	}

	if gCloudProject == "" {
		gCloudProject, err = vault.Get(client, vaultPath, GKEProjectVaultFieldName)
		if err != nil {
			return err
		}
	}
	if err := bucket.ValidateShellArg(gCloudProject, "GCP project"); err != nil {
		return err
	}

	log.Println("Authenticating with Workload Identity Federation external account...")
	if err := exec.NewCommand("gcloud auth login --cred-file=" + credsFile + " --force --quiet").Run(); err != nil {
		return err
	}

	if err := exec.NewCommand(fmt.Sprintf("gcloud config set project %s", gCloudProject)).Run(); err != nil {
		return err
	}

	if configureDocker {
		return exec.NewCommand("gcloud auth configure-docker").Run()
	}

	return nil
}
