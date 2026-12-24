// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package kibanaresource

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	kbv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1"
	kbv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1alpha1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/kibana/network"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

const (
	defaultAPIKeySecretKey = "apiKey"
	defaultElasticUser     = "elastic"
	defaultHTTPTimeout     = 30 * time.Second
	maxErrorBodyBytes      = 4096
)

// ApplyRequest is the opaque payload sent to Kibana's PUT /internal/resources/{kind}/{id}.
type ApplyRequest struct {
	Spaces  []string        `json:"spaces,omitempty"`
	Managed bool            `json:"managed"`
	Body    json.RawMessage `json:"body"`
}

// APIError represents a non-2xx HTTP response from Kibana.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("kibana returned HTTP %d: %s", e.StatusCode, e.Message)
}

// IsPermanent returns true for client validation/conflict errors (4xx except 408/409/429)
// where retrying the exact same payload will not succeed.
func (e *APIError) IsPermanent() bool {
	if e.StatusCode < 400 || e.StatusCode >= 500 {
		return false
	}
	return e.StatusCode != http.StatusRequestTimeout &&
		e.StatusCode != http.StatusConflict &&
		e.StatusCode != http.StatusTooManyRequests
}

// KibanaClient performs stateless Apply and Delete calls against a Kibana instance.
type KibanaClient interface {
	Apply(ctx context.Context, kind, id string, req ApplyRequest) error
	Delete(ctx context.Context, kind, id string, spaces []string) error
}

// ClientProvider builds a KibanaClient for a given Kibana and optional per-resource auth Secret.
type ClientProvider func(ctx context.Context, c k8s.Client, kb kbv1.Kibana, authSecretRef *kbv1alpha1.SecretKeyRef, resourceNamespace string) (KibanaClient, error)

type httpKibanaClient struct {
	baseURL    string
	authHeader string
	httpClient *http.Client
}

// NewHTTPKibanaClient creates a KibanaClient targeting a Kibana Service managed by ECK.
func NewHTTPKibanaClient(
	ctx context.Context,
	c k8s.Client,
	kb kbv1.Kibana,
	authSecretRef *kbv1alpha1.SecretKeyRef,
	resourceNamespace string,
) (KibanaClient, error) {
	scheme := "https"
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}

	if kb.Spec.HTTP.TLS.SelfSignedCertificate.Disabled {
		scheme = "http"
		tlsConfig = nil
	} else {
		caPool, err := loadKibanaCA(ctx, c, kb)
		if err != nil {
			return nil, fmt.Errorf("failed to load Kibana HTTP CA certificate: %w", err)
		}
		tlsConfig.RootCAs = caPool
	}

	authHeader, err := resolveAuthHeader(ctx, c, kb, authSecretRef, resourceNamespace)
	if err != nil {
		return nil, err
	}

	baseURL := fmt.Sprintf("%s://%s.%s.svc:%d", scheme, kbv1.HTTPService(kb.Name), kb.Namespace, network.HTTPPort)
	return &httpKibanaClient{
		baseURL:    baseURL,
		authHeader: authHeader,
		httpClient: &http.Client{
			Timeout: defaultHTTPTimeout,
			Transport: &http.Transport{
				TLSClientConfig: tlsConfig,
			},
		},
	}, nil
}

// NewHTTPKibanaClientWithURL creates a KibanaClient against an explicit base URL (useful for tests).
func NewHTTPKibanaClientWithURL(baseURL, authHeader string, httpClient *http.Client) KibanaClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &httpKibanaClient{
		baseURL:    strings.TrimRight(baseURL, "/"),
		authHeader: authHeader,
		httpClient: httpClient,
	}
}

func (k *httpKibanaClient) Apply(ctx context.Context, kind, id string, payload ApplyRequest) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal apply payload: %w", err)
	}
	endpoint := fmt.Sprintf("%s/internal/resources/%s/%s", k.baseURL, url.PathEscape(kind), url.PathEscape(id))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("kbn-xsrf", "true")
	if k.authHeader != "" {
		req.Header.Set("Authorization", k.authHeader)
	}
	return k.do(req, false)
}

func (k *httpKibanaClient) Delete(ctx context.Context, kind, id string, spaces []string) error {
	endpoint := fmt.Sprintf("%s/internal/resources/%s/%s", k.baseURL, url.PathEscape(kind), url.PathEscape(id))
	if len(spaces) > 0 {
		q := url.Values{}
		for _, s := range spaces {
			q.Add("spaces", s)
		}
		endpoint = endpoint + "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("kbn-xsrf", "true")
	if k.authHeader != "" {
		req.Header.Set("Authorization", k.authHeader)
	}
	return k.do(req, true)
}

func (k *httpKibanaClient) do(req *http.Request, ignoreNotFound bool) error {
	resp, err := k.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if ignoreNotFound && resp.StatusCode == http.StatusNotFound {
		return nil
	}

	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &APIError{StatusCode: resp.StatusCode, Message: msg}
}

func loadKibanaCA(ctx context.Context, c k8s.Client, kb kbv1.Kibana) (*x509.CertPool, error) {
	var certSecret corev1.Secret
	secretName := certificates.PublicCertsSecretName(kbv1.KBNamer, kb.Name)
	if err := c.Get(ctx, types.NamespacedName{Namespace: kb.Namespace, Name: secretName}, &certSecret); err != nil {
		return nil, err
	}
	caPEM, ok := certSecret.Data[certificates.CAFileName]
	if !ok || len(caPEM) == 0 {
		return nil, fmt.Errorf("CA certificate %q missing from secret %s/%s", certificates.CAFileName, kb.Namespace, secretName)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("failed to parse CA certificate from secret %s/%s", kb.Namespace, secretName)
	}
	return pool, nil
}

func resolveAuthHeader(
	ctx context.Context,
	c k8s.Client,
	kb kbv1.Kibana,
	authSecretRef *kbv1alpha1.SecretKeyRef,
	resourceNamespace string,
) (string, error) {
	if authSecretRef != nil {
		var secret corev1.Secret
		if err := c.Get(ctx, types.NamespacedName{Namespace: resourceNamespace, Name: authSecretRef.Name}, &secret); err != nil {
			return "", fmt.Errorf("failed to read authSecretRef %s/%s: %w", resourceNamespace, authSecretRef.Name, err)
		}
		key := authSecretRef.Key
		if key == "" {
			key = defaultAPIKeySecretKey
		}
		apiKey := strings.TrimSpace(string(secret.Data[key]))
		if apiKey == "" {
			return "", fmt.Errorf("key %q missing or empty in authSecretRef %s/%s", key, resourceNamespace, authSecretRef.Name)
		}
		return "ApiKey " + apiKey, nil
	}

	if !kb.Spec.ElasticsearchRef.IsSet() {
		return "", errors.New("kibana has no elasticsearchRef and no spec.authSecretRef was provided")
	}
	esRef := kb.Spec.ElasticsearchRef.WithDefaultNamespace(kb.Namespace)
	var userSecret corev1.Secret
	secretName := esv1.ElasticUserSecret(esRef.Name)
	if err := c.Get(ctx, types.NamespacedName{Namespace: esRef.Namespace, Name: secretName}, &userSecret); err != nil {
		return "", fmt.Errorf("failed to read elastic user secret %s/%s: %w", esRef.Namespace, secretName, err)
	}
	password := string(userSecret.Data[defaultElasticUser])
	if password == "" {
		return "", fmt.Errorf("elastic user password missing from secret %s/%s", esRef.Namespace, secretName)
	}
	// Standard HTTP Basic auth header for the internal elastic user.
	req, _ := http.NewRequest(http.MethodGet, "http://localhost", nil)
	req.SetBasicAuth(defaultElasticUser, password)
	return req.Header.Get("Authorization"), nil
}
