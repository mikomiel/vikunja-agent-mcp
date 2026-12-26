package config

import (
	"bytes"
	"crypto/x509"
	"errors"
	"fmt"
	"strings"
)

const maxCAFileBytes = 1 << 20

// LoadRoots returns the certificate authorities of this host and those in the PEM file that
// VIKUNJA_CA_FILE names. Without the variable it returns nil, which stands for those of the host.
func LoadRoots(environment Environment) (*x509.CertPool, error) {
	value, set := environment("VIKUNJA_CA_FILE")
	if !set {
		return nil, nil
	}
	path := strings.TrimSpace(value)
	if path == "" {
		return nil, errors.New("VIKUNJA_CA_FILE is set but blank: give it a value or remove it")
	}
	content, err := readLimited(path, maxCAFileBytes+1)
	if err != nil {
		return nil, fmt.Errorf("VIKUNJA_CA_FILE: %w", err)
	}
	if len(content) > maxCAFileBytes {
		return nil, fmt.Errorf("VIKUNJA_CA_FILE: the file is larger than %d bytes", maxCAFileBytes)
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool() // A host without a store of its own, such as a small container.
	}
	// Some Windows editors start a file with a byte order mark, which would hide the first certificate.
	if !roots.AppendCertsFromPEM(bytes.TrimPrefix(content, []byte("\ufeff"))) {
		return nil, errors.New("VIKUNJA_CA_FILE: the file holds no certificate in PEM format")
	}
	return roots, nil
}
