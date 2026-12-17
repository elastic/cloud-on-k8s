// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package elasticsearch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/client"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/reconcile"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/services"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/sset"
	esuser "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/user"
	"github.com/elastic/cloud-on-k8s/v3/pkg/dev/portforward"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/net"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test"
)

func CheckHTTPConnectivityWithCA(es esv1.Elasticsearch, k *test.K8sClient, caCerts []*x509.Certificate) error {
	// Try to get operator client certificate if it exists
	clientCert, err := certificates.LoadOperatorClientCertIfExists(context.Background(), k.Client, esv1.ESNamer, es.Namespace, es.Name)
	if err != nil {
		return err
	}
	return checkHTTPConnectivity(context.Background(), es, k, caCerts, clientCert)
}

// CheckHTTPConnectivityWithClientCert returns an error unless every Elasticsearch node accepts a request presenting the
// given client certificate.
func CheckHTTPConnectivityWithClientCert(ctx context.Context, es esv1.Elasticsearch, k *test.K8sClient, clientCert *tls.Certificate) error {
	caCerts, err := k.GetHTTPCerts(esv1.ESNamer, es.Namespace, es.Name)
	if err != nil {
		return err
	}
	return checkHTTPConnectivity(ctx, es, k, caCerts, clientCert)
}

// CheckHTTPClientCertRejected returns an error unless every Elasticsearch node rejects, during the TLS handshake, a
// request presenting the given client certificate. Requests failing for another reason are not rejections.
func CheckHTTPClientCertRejected(ctx context.Context, es esv1.Elasticsearch, k *test.K8sClient, clientCert *tls.Certificate) error {
	caCerts, err := k.GetHTTPCerts(esv1.ESNamer, es.Namespace, es.Name)
	if err != nil {
		return err
	}
	return checkEveryNode(ctx, es, k, caCerts, clientCert, func(pod string, err error) error {
		switch {
		case err == nil:
			return fmt.Errorf("node %s accepted the client certificate", pod)
		case test.IsTLSRejection(err):
			return nil
		default:
			return fmt.Errorf("node %s did not reject the client certificate during the TLS handshake: %w", pod, err)
		}
	})
}

// checkHTTPConnectivity sends a request to every Elasticsearch node, trusting caCerts and presenting clientCert, if any.
func checkHTTPConnectivity(ctx context.Context, es esv1.Elasticsearch, k *test.K8sClient, caCerts []*x509.Certificate, clientCert *tls.Certificate) error {
	return checkEveryNode(ctx, es, k, caCerts, clientCert, func(_ string, err error) error {
		return err
	})
}

// checkEveryNode sends a request to every Elasticsearch node, trusting caCerts and presenting clientCert, if any, and
// returns the first error returned by check for the result of a request. It returns an error unless all the nodes are
// ready, so that a check cannot pass without reaching every node.
func checkEveryNode(ctx context.Context, es esv1.Elasticsearch, k *test.K8sClient, caCerts []*x509.Certificate, clientCert *tls.Certificate, check func(pod string, err error) error) error {
	password, err := k.GetElasticPassword(k8s.ExtractNamespacedName(&es))
	if err != nil {
		return err
	}
	user := client.BasicAuth{Name: esuser.ElasticUserName, Password: password}

	pods, err := sset.GetActualPodsForCluster(k.Client, es)
	if err != nil {
		return err
	}
	var dialer net.Dialer
	if test.Ctx().AutoPortForwarding {
		dialer = portforward.NewForwardingDialer()
	}
	v, err := version.Parse(es.Spec.Version)
	if err != nil {
		return err
	}

	available := reconcile.AvailableElasticsearchNodes(pods)
	if len(pods) == 0 || len(available) != len(pods) {
		return fmt.Errorf("%d/%d Elasticsearch nodes available", len(available), len(pods))
	}
	for _, p := range available {
		url := services.ElasticsearchPodURL(p)
		esClient := client.NewElasticsearchClient(
			dialer,
			k8s.ExtractNamespacedName(&es),
			client.NewStaticURLProvider(url),
			user,
			v,
			caCerts,
			clientCert,
			client.Timeout(ctx, es),
			true,
		)
		_, err := esClient.GetClusterInfo(ctx)
		esClient.Close()
		if err := check(p.Name, err); err != nil {
			return err
		}
	}
	return nil
}
