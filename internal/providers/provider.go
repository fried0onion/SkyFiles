// Package providers defines the cloud-provider contract and registry.
package providers

import (
	"context"
	"io"
	"sync"

	"github.com/fried0onion/SkyFiles/internal/model"
)

// Provider is the interface every cloud backend implements. Implementations
// must be safe for concurrent use and must return model sentinel errors
// (ErrNotFound, ErrAlreadyExists, ...) wrapped with %w where appropriate.
type Provider interface {
	// Test verifies connectivity and credentials and returns a short account
	// label (email, user name, bucket, ...).
	Test(ctx context.Context) (string, error)
	// List returns direct children of path (not recursive). Path is "/" for root.
	List(ctx context.Context, path string) ([]model.RemoteFile, error)
	// Stat returns metadata for path. Root "/" must always exist.
	Stat(ctx context.Context, path string) (model.RemoteFile, error)
	// ReadRange returns up to length bytes starting at offset. It must not
	// read more than needed, and must return fewer bytes only at EOF.
	ReadRange(ctx context.Context, path string, offset, length int64) ([]byte, error)
	// Upload writes r to path, creating or replacing the file. With
	// overwrite=false it must return ErrAlreadyExists without modifying an
	// existing destination. Implementations must not expose partial content at
	// path.
	Upload(ctx context.Context, path string, r io.Reader, size int64, overwrite bool) error
	// Mkdir creates one directory at path. The provider root and existing
	// entries must report ErrAlreadyExists.
	Mkdir(ctx context.Context, path string) error
	// Delete removes a file, or a directory recursively. The provider root
	// cannot be deleted and must report ErrNotSupported.
	Delete(ctx context.Context, path string) error
	// Move renames src to dst within one provider. Destination conflicts must
	// report ErrAlreadyExists, and moving a root path is not supported.
	Move(ctx context.Context, src, dst string) error
	// Copy duplicates src to dst within one provider without overwriting an
	// existing destination, which must report ErrAlreadyExists.
	Copy(ctx context.Context, src, dst string) error
	// Quota reports provider storage usage. Providers without a usage API may
	// return unknown values (-1 used, 0 total) with a nil error.
	Quota(ctx context.Context) (model.Quota, error)
	// Search optionally searches under path. Providers without a native search
	// may return ErrNotSupported; the VFS performs a bounded fallback walk.
	Search(ctx context.Context, path, query string, limit int) ([]model.RemoteFile, error)
	// Close releases provider resources; it must be safe to call more than once.
	Close() error
}

// ThumbnailProvider is optionally implemented by providers that can serve a
// provider-generated preview image (for example Google Drive thumbnailLink).
// The returned bytes are transient and are never uploaded anywhere.
type ThumbnailProvider interface {
	Thumbnail(ctx context.Context, path string) (data []byte, mimeType string, err error)
}

// Factory constructs a provider from account config and decrypted credentials.
type Factory func(account model.Account, secrets map[string]string) (Provider, error)

// Registration binds a provider spec to its factory.
type Registration struct {
	// Spec is the metadata shown during account onboarding, and New constructs
	// provider instances from an account plus decrypted secrets.
	Spec model.ProviderSpec
	New  Factory
}

var (
	regMu sync.RWMutex
	regs  = map[string]Registration{}
	order []string
)

// Register adds a provider implementation. It is intended to be called from
// init() functions.
func Register(reg Registration) {
	regMu.Lock()
	defer regMu.Unlock()
	if _, exists := regs[reg.Spec.ID]; !exists {
		order = append(order, reg.Spec.ID)
	}
	regs[reg.Spec.ID] = reg
}

// Specs returns all registered provider specs in registration order.
func Specs() []model.ProviderSpec {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]model.ProviderSpec, 0, len(order))
	for _, id := range order {
		out = append(out, regs[id].Spec)
	}
	return out
}

// Spec returns the spec for one provider id.
func Spec(id string) (model.ProviderSpec, bool) {
	regMu.RLock()
	defer regMu.RUnlock()
	r, ok := regs[id]
	return r.Spec, ok
}

// Open instantiates a provider. Credentials are decrypted secret fields only.
func Open(account model.Account, secrets map[string]string) (Provider, error) {
	regMu.RLock()
	reg, ok := regs[account.Provider]
	regMu.RUnlock()
	if !ok {
		return nil, &model.PathError{Op: "open provider", Path: account.Provider, Err: model.ErrNotSupported}
	}
	return reg.New(account, secrets)
}

// FieldValue returns the field value preferring secret data when the field is
// marked secret, otherwise account.Config.
func FieldValue(spec model.ProviderSpec, account model.Account, secrets map[string]string, key string) string {
	for _, f := range spec.Fields {
		if f.Key != key {
			continue
		}
		if f.Secret {
			return secrets[key]
		}
	}
	return account.Config[key]
}
