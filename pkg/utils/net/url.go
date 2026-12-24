// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package net

import (
	"net/url"
	"strings"
)

// SameEndpoint returns true when both URLs have the same scheme, hostname and port, ignoring the case of the scheme and
// hostname, an explicit default port, and the path. URLs that cannot be parsed, or that have no scheme or hostname,
// never match.
//
// <name>.<namespace> also matches <name>.<namespace>.svc, in either URL. The other aliases of a Kubernetes Service
// hostname do not: <name>.<namespace>.svc.cluster.local, as the cluster domain is configurable, and <name> alone, as it
// resolves in the namespace of the caller.
func SameEndpoint(a, b string) bool {
	ua, ok := parseEndpoint(a)
	if !ok {
		return false
	}
	ub, ok := parseEndpoint(b)
	if !ok {
		return false
	}
	if ua.scheme != ub.scheme || ua.port != ub.port {
		return false
	}
	return ua.hostname == ub.hostname || isServiceAlias(ua.hostname, ub.hostname) || isServiceAlias(ub.hostname, ua.hostname)
}

// endpoint holds the normalized parts of a URL.
type endpoint struct {
	scheme, hostname, port string
}

func parseEndpoint(rawURL string) (endpoint, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return endpoint{}, false
	}
	e := endpoint{
		scheme:   strings.ToLower(u.Scheme),
		hostname: strings.ToLower(u.Hostname()),
		port:     u.Port(),
	}
	if e.port == "" {
		switch e.scheme {
		case "https":
			e.port = "443"
		case "http":
			e.port = "80"
		}
	}
	return e, true
}

// isServiceAlias returns true when serviceHostname is <name>.<namespace>.svc and hostname is <name>.<namespace>.
func isServiceAlias(serviceHostname, hostname string) bool {
	name, found := strings.CutSuffix(serviceHostname, ".svc")
	return found && name == hostname && strings.Count(name, ".") == 1
}
