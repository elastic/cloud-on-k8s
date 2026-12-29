// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package test

import (
	"errors"
	"net"
)

// IsTLSRejection returns true when err reports a TLS alert sent by the server, such as bad_certificate, which rejects
// the TLS handshake.
func IsTLSRejection(err error) bool {
	var opErr *net.OpError
	// crypto/tls reports the alerts sent by the server as remote errors
	return errors.As(err, &opErr) && opErr.Op == "remote error"
}
