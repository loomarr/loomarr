// Package secretstore holds the values the secret-key persistence role exchanges with its
// callers: the database-safe wrapped data-encryption key and the error a mismatched installation
// key reports. It depends on nothing, so the people/secretprotection domain and the aggregate
// store both build on it without importing each other.
package secretstore

import (
	"context"
	"errors"
	"time"
)

// ErrInstallationKeyMismatch means this database was initialized with a different installation
// key.
var ErrInstallationKeyMismatch = errors.New("secret protection: installation key does not match database")

// WrappedDataKey is the database-safe representation of one DEK.
type WrappedDataKey struct {
	ID        string
	Wrapped   string
	Active    bool
	CreatedAt time.Time
}

// DataKeyStore owns wrapped data-encryption key persistence. Raw key material never crosses this
// seam.
type DataKeyStore interface {
	EnsureInstallationKeyFingerprint(context.Context, string) error
	EnsureSecretDataKey(context.Context, WrappedDataKey) (WrappedDataKey, error)
	RotateSecretDataKey(context.Context, WrappedDataKey) error
	ListSecretDataKeys(context.Context) ([]WrappedDataKey, error)
	ReplaceWrappedDataKeys(context.Context, string, string, []WrappedDataKey) error
}
