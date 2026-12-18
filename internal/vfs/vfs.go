// Package vfs provides the unified virtual filesystem that merges every
// configured account under /<alias>/... paths.
package vfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

// Vfs routes unified paths under /<alias>/... to lazily opened provider
// implementations. The unified root lists configured accounts as virtual
// folders, and instantiated providers stay cached until Close or Reload.
type Vfs struct {
	store *config.Store

	mu        sync.Mutex
	providers map[string]providers.Provider
}

// Open creates a VFS backed by the accounts in store.
func Open(store *config.Store) *Vfs {
	return &Vfs{store: store, providers: map[string]providers.Provider{}}
}

// Store returns the underlying configuration store.
func (v *Vfs) Store() *config.Store { return v.store }

// Close closes all instantiated providers.
func (v *Vfs) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	for id, p := range v.providers {
		_ = p.Close()
		delete(v.providers, id)
	}
}

// Reload drops cached provider instances after account changes.
func (v *Vfs) Reload() { v.Close() }

// UnifiedPath joins an account alias and provider-relative path.
func UnifiedPath(alias, remote string) string {
	remote = model.NormalizePath(remote)
	if remote == "/" {
		return "/" + alias
	}
	return "/" + alias + remote
}

// Resolve splits a unified path into its account and provider-relative path.
// The virtual root "/" resolves to a zero Account and provider path "/" with a
// nil error, so callers handling root must check IsRoot or an empty Account.ID.
// Unknown aliases return ErrNotFound.
func (v *Vfs) Resolve(p string) (model.Account, string, error) {
	p = model.NormalizePath(p)
	if p == "/" {
		return model.Account{}, "/", nil
	}
	seg := strings.TrimPrefix(p, "/")
	alias, rest, _ := strings.Cut(seg, "/")
	for _, a := range v.store.Accounts() {
		if a.Alias == alias {
			return a, model.NormalizePath("/" + rest), nil
		}
	}
	return model.Account{}, "", fmt.Errorf("%w: %s", model.ErrNotFound, p)
}

// IsRoot reports whether p is the unified root.
func IsRoot(p string) bool { return model.NormalizePath(p) == "/" }

// Accounts lists configured accounts.
func (v *Vfs) Accounts() []model.Account { return v.store.Accounts() }

// Provider returns the cached provider instance for an account, creating it
// lazily from stored config and decrypted credentials on first use.
func (v *Vfs) Provider(accountID string) (providers.Provider, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if p, ok := v.providers[accountID]; ok {
		return p, nil
	}
	account, err := v.store.Account(accountID)
	if err != nil {
		return nil, err
	}
	creds, err := v.store.Credentials(account.ID)
	if err != nil {
		return nil, err
	}
	p, err := providers.Open(account, creds)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", account.Name, err)
	}
	v.providers[account.ID] = p
	return p, nil
}

func (v *Vfs) providerForPath(p string) (model.Account, string, providers.Provider, error) {
	account, remote, err := v.Resolve(p)
	if err != nil {
		return model.Account{}, "", nil, err
	}
	if account.ID == "" {
		return model.Account{}, "", nil, fmt.Errorf("%w: %s", model.ErrNotSupported, "operation not allowed on unified root")
	}
	prov, err := v.Provider(account.ID)
	if err != nil {
		return model.Account{}, "", nil, err
	}
	return account, remote, prov, nil
}

func decorate(account model.Account, remote string, f model.RemoteFile) model.RemoteFile {
	f.AccountID = account.ID
	f.AccountName = account.Name
	f.Provider = account.Provider
	f.Path = UnifiedPath(account.Alias, remote)
	if f.Kind == "" {
		f.Kind = model.KindFor(f.Name, f.MimeType, f.IsDir)
	}
	return f
}

func (v *Vfs) accountEntry(a model.Account) model.RemoteFile {
	return model.RemoteFile{
		Name:        a.Alias,
		Path:        "/" + a.Alias,
		IsDir:       true,
		Kind:        "folder",
		AccountID:   a.ID,
		AccountName: a.Name,
		Provider:    a.Provider,
		CreatedAt:   &a.CreatedAt,
		Extra:       map[string]string{"accountRoot": "true", "provider": a.Provider},
	}
}

func (v *Vfs) rootEntry() model.RemoteFile {
	n := time.Now().UTC()
	return model.RemoteFile{Name: "", Path: "/", IsDir: true, Kind: "folder", ModifiedAt: &n}
}

// List returns direct children of a unified path. The unified root lists every
// configured account as a virtual folder.
func (v *Vfs) List(ctx context.Context, p string) ([]model.RemoteFile, error) {
	p = model.NormalizePath(p)
	if p == "/" {
		accounts := v.store.Accounts()
		sort.SliceStable(accounts, func(i, j int) bool {
			return strings.ToLower(accounts[i].Alias) < strings.ToLower(accounts[j].Alias)
		})
		out := make([]model.RemoteFile, 0, len(accounts))
		for _, a := range accounts {
			out = append(out, v.accountEntry(a))
		}
		return out, nil
	}
	account, remote, err := v.Resolve(p)
	if err != nil {
		return nil, err
	}
	prov, err := v.Provider(account.ID)
	if err != nil {
		return nil, err
	}
	files, err := prov.List(ctx, remote)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", p, err)
	}
	out := make([]model.RemoteFile, 0, len(files))
	for _, f := range files {
		out = append(out, decorate(account, model.JoinRemote(remote, f.Name), f))
	}
	return out, nil
}

// Stat returns metadata for a unified path.
func (v *Vfs) Stat(ctx context.Context, p string) (model.RemoteFile, error) {
	p = model.NormalizePath(p)
	if p == "/" {
		return v.rootEntry(), nil
	}
	account, remote, err := v.Resolve(p)
	if err != nil {
		return model.RemoteFile{}, err
	}
	prov, err := v.Provider(account.ID)
	if err != nil {
		return model.RemoteFile{}, err
	}
	f, err := prov.Stat(ctx, remote)
	if err != nil {
		return model.RemoteFile{}, fmt.Errorf("stat %s: %w", p, err)
	}
	return decorate(account, remote, f), nil
}

// ReadRange reads bytes from a unified path through its provider.
func (v *Vfs) ReadRange(ctx context.Context, p string, offset, length int64) ([]byte, error) {
	_, remote, prov, err := v.providerForPath(p)
	if err != nil {
		return nil, err
	}
	return prov.ReadRange(ctx, remote, offset, length)
}

// Upload writes r to a unified path.
func (v *Vfs) Upload(ctx context.Context, p string, r io.Reader, size int64, overwrite bool) error {
	_, remote, prov, err := v.providerForPath(p)
	if err != nil {
		return err
	}
	return prov.Upload(ctx, remote, r, size, overwrite)
}

// Mkdir creates a directory at a unified path.
func (v *Vfs) Mkdir(ctx context.Context, p string) error {
	_, remote, prov, err := v.providerForPath(p)
	if err != nil {
		return err
	}
	if remote == "/" {
		return model.ErrAlreadyExists
	}
	return prov.Mkdir(ctx, remote)
}

// Delete removes a file or folder (recursively) at a unified path.
func (v *Vfs) Delete(ctx context.Context, p string) error {
	_, remote, prov, err := v.providerForPath(p)
	if err != nil {
		return err
	}
	if remote == "/" {
		return model.ErrNotSupported
	}
	return prov.Delete(ctx, remote)
}

// Move renames/moves an entry within the same account.
func (v *Vfs) Move(ctx context.Context, src, dst string) error {
	a1, r1, p1, err := v.providerForPath(src)
	if err != nil {
		return err
	}
	a2, r2, _, err := v.providerForPath(dst)
	if err != nil {
		return err
	}
	if a1.ID != a2.ID {
		return fmt.Errorf("%w: moving between accounts requires copy", model.ErrNotSupported)
	}
	if r1 == "/" || r2 == "/" {
		return model.ErrNotSupported
	}
	return p1.Move(ctx, r1, r2)
}

// Copy copies an entry within the same account.
func (v *Vfs) Copy(ctx context.Context, src, dst string) error {
	a1, r1, p1, err := v.providerForPath(src)
	if err != nil {
		return err
	}
	a2, r2, _, err := v.providerForPath(dst)
	if err != nil {
		return err
	}
	if a1.ID != a2.ID {
		return fmt.Errorf("%w: copying between accounts requires streaming copy", model.ErrNotSupported)
	}
	if r1 == "/" || r2 == "/" {
		return model.ErrNotSupported
	}
	return p1.Copy(ctx, r1, r2)
}

// Quota returns storage usage for an account.
func (v *Vfs) Quota(ctx context.Context, accountID string) (model.Quota, error) {
	prov, err := v.Provider(accountID)
	if err != nil {
		return model.Quota{}, err
	}
	return prov.Quota(ctx)
}

// Search searches by name under path. When path is "/" it searches every
// account. Providers with native search are preferred; otherwise a bounded
// breadth-first walk is used.
func (v *Vfs) Search(ctx context.Context, p, query string, limit int) ([]model.RemoteFile, error) {
	p = model.NormalizePath(p)
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return []model.RemoteFile{}, nil
	}
	if limit <= 0 {
		limit = 200
	}
	if p == "/" {
		out := []model.RemoteFile{}
		for _, a := range v.store.Accounts() {
			remaining := limit - len(out)
			if remaining <= 0 {
				break
			}
			found, err := v.searchAccount(ctx, a, "/", q, remaining)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return out, err
				}
				continue
			}
			out = append(out, found...)
		}
		return out, nil
	}
	a, remote, err := v.Resolve(p)
	if err != nil {
		return nil, err
	}
	return v.searchAccount(ctx, a, remote, q, limit)
}

func (v *Vfs) searchAccount(ctx context.Context, a model.Account, remote, q string, limit int) ([]model.RemoteFile, error) {
	prov, err := v.Provider(a.ID)
	if err != nil {
		return nil, err
	}
	found, err := prov.Search(ctx, remote, q, limit)
	if err == nil {
		out := make([]model.RemoteFile, 0, len(found))
		for _, f := range found {
			out = append(out, decorate(a, model.NormalizePath(f.Path), f))
		}
		return out, nil
	}
	if !errors.Is(err, model.ErrNotSupported) {
		return nil, err
	}
	// Bounded breadth-first fallback for providers without native search.
	out := []model.RemoteFile{}
	type item struct {
		path  string
		depth int
	}
	queue := []item{{remote, 0}}
	visited := 0
	for len(queue) > 0 && len(out) < limit && visited < 2500 {
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		default:
		}
		cur := queue[0]
		queue = queue[1:]
		visited++
		entries, err := prov.List(ctx, cur.path)
		if err != nil {
			continue
		}
		for _, f := range entries {
			fp := model.JoinRemote(cur.path, f.Name)
			if strings.Contains(strings.ToLower(f.Name), q) {
				out = append(out, decorate(a, fp, f))
				if len(out) >= limit {
					break
				}
			}
			if f.IsDir && cur.depth < 6 {
				queue = append(queue, item{fp, cur.depth + 1})
			}
		}
	}
	return out, nil
}
