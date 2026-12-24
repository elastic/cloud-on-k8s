// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package net

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSameEndpoint(t *testing.T) {
	const svcURL = "https://es-es-http.ns.svc:9200"
	tests := []struct {
		name string
		a, b string
		want bool
	}{
		{name: "same URL", a: svcURL, b: svcURL, want: true},
		{name: "trailing slash", a: svcURL + "/", b: svcURL, want: true},
		{name: "scheme and hostname case", a: "HTTPS://ES-ES-HTTP.NS.SVC:9200", b: svcURL, want: true},
		{name: "default https port", a: "https://es.example.com:443", b: "https://es.example.com", want: true},
		{name: "default http port", a: "http://es.example.com:80", b: "http://es.example.com", want: true},
		{name: "default port of the other scheme", a: "https://es.example.com:80", b: "https://es.example.com"},
		{name: "default port with a path", a: "https://es.example.com:443/es", b: "https://es.example.com/es/", want: true},
		{name: "different path", a: "https://es.example.com/es", b: "https://es.example.com/other", want: true},
		{name: "path on one URL only", a: svcURL + "/foo", b: svcURL, want: true},
		{name: "path with a different port", a: "https://es-es-http.ns.svc:9201/foo", b: svcURL},
		{name: "IPv6 host with the default port", a: "https://[::1]:443", b: "https://[::1]", want: true},
		{name: "different host", a: "https://external.example.com:9200", b: svcURL},
		{name: "different port", a: "https://es-es-http.ns.svc:9201", b: svcURL},
		{name: "different scheme", a: "http://es-es-http.ns.svc:9200", b: svcURL},
		{name: "<name>.<namespace> of the Service", a: "https://es-es-http.ns:9200", b: svcURL, want: true},
		{name: "<name>.<namespace> of the Service, reversed", a: svcURL, b: "https://es-es-http.ns:9200", want: true},
		{name: "<name>.<namespace> of the Service, different case and slash", a: "HTTPS://ES-ES-HTTP.NS:9200/", b: svcURL, want: true},
		{name: "<name>.<namespace> of the Service, different port", a: "https://es-es-http.ns:9201", b: svcURL},
		{name: "<name>.<namespace> of the Service, different scheme", a: "http://es-es-http.ns:9200", b: svcURL},
		{name: "<name>.<namespace> of another Service", a: "https://other-es-http.ns:9200", b: svcURL},
		{name: "<name>.<namespace> of another namespace", a: "https://es-es-http.other:9200", b: svcURL},
		{name: "<name> alone", a: "https://es-es-http:9200", b: svcURL},
		{name: "cluster domain", a: "https://es-es-http.ns.svc.cluster.local:9200", b: svcURL},
		{name: "svc suffix on more than <name>.<namespace>", a: "https://es.example.com:9200", b: "https://es.example.com.svc:9200"},
		{name: "three labels without the svc suffix", a: "https://a.b:9200", b: "https://a.b.c:9200"},
		{name: "four labels ending in svc", a: "https://x.y.z", b: "https://x.y.z.svc"},
		{name: "empty URL", a: "", b: svcURL},
		{name: "no scheme", a: "es-es-http.ns.svc:9200", b: svcURL},
		{name: "no hostname", a: "https://:9200", b: svcURL},
		{name: "unparsable URL", a: "https://es-es-http.ns.svc:port", b: svcURL},
		{name: "both empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, SameEndpoint(tt.a, tt.b))
		})
	}
}
