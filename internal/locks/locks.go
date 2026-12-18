// Package locks implements SkyFiles' mandatory cross-surface lease manager.
//
// Leases are held in memory, protected by a mutex and expire after a
// configurable TTL. Every surface (UI, mount, daemon client) checks the same
// manager before overwriting, deleting or moving files that may be open in a
// different session.
package locks

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
)

const defaultTTL = 15 * time.Minute

// Lease is one active read or write lease on a unified VFS path.
type Lease struct {
	// ID is the unique lease identifier returned to holders.
	ID string
	// AccountID identifies the account that owns the leased path.
	AccountID string
	// Path is the normalized unified VFS path like /Drive/Docs/a.txt.
	Path string
	// Mode is either "read" or "write".
	Mode string
	// Surface identifies the client surface that acquired the lease (ui, webdav, fuse, cli, media).
	Surface string
	// SessionID groups leases owned by one client session.
	SessionID string
	// Owner is a human-readable holder label shown in lock conflict errors.
	Owner string
	// Version is the remote version observed when the lease was acquired.
	Version string
	// AcquiredAt is when the lease was created.
	AcquiredAt time.Time
	// ExpiresAt is when the lease expires; zero means it never expires.
	ExpiresAt time.Time
}

// Manager is a thread-safe in-memory lease manager with TTL expiry.
//
// All mutation and rename checks go through the same manager so that a lease
// held by one surface (for example an open WebDAV write handle) blocks a
// conflicting change from another surface before any data is modified. Leases
// owned by the same session do not conflict with each other.
type Manager struct {
	mu     sync.Mutex
	ttl    time.Duration
	leases map[string]*Lease
	now    func() time.Time
}

// NewManager returns a manager with the default 15 minute lease TTL.
func NewManager() *Manager {
	return &Manager{
		ttl:    defaultTTL,
		leases: map[string]*Lease{},
		now:    time.Now,
	}
}

// SetTTL changes the lifetime of new leases. A zero or negative duration
// disables automatic expiry (leases live until released).
func (m *Manager) SetTTL(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d < 0 {
		d = 0
	}
	m.ttl = d
}

func (m *Manager) expiry(now time.Time) time.Time {
	if m.ttl <= 0 {
		return time.Time{}
	}
	return now.Add(m.ttl)
}

func (m *Manager) pruneLocked(now time.Time) {
	for id, l := range m.leases {
		if !l.ExpiresAt.IsZero() && !now.Before(l.ExpiresAt) {
			delete(m.leases, id)
			debuglog.Logf("locks", "lease expired id=%s path=%s mode=%s surface=%s session=%s", l.ID, l.Path, l.Mode, l.Surface, l.SessionID)
		}
	}
}

func newLeaseID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failures are extraordinarily rare; fall back to time.
		return fmt.Sprintf("l_%d", time.Now().UnixNano())
	}
	return "l_" + hex.EncodeToString(b[:])
}

func cloneLease(l *Lease) *Lease {
	if l == nil {
		return nil
	}
	c := *l
	return &c
}

func lockedErr(l *Lease) *model.LockedError {
	holder := l.Owner
	if holder == "" {
		holder = l.SessionID
	}
	return &model.LockedError{
		Path:    l.Path,
		Holder:  holder,
		Mode:    l.Mode,
		Surface: l.Surface,
	}
}

func (m *Manager) newLeaseLocked(accountID, path, mode, surface, sessionID, owner, version string, now time.Time) *Lease {
	l := &Lease{
		ID:         newLeaseID(),
		AccountID:  accountID,
		Path:       path,
		Mode:       mode,
		Surface:    surface,
		SessionID:  sessionID,
		Owner:      owner,
		Version:    version,
		AcquiredAt: now,
		ExpiresAt:  m.expiry(now),
	}
	m.leases[l.ID] = l
	return l
}

// AcquireRead records a shared read lease. Reads are always allowed, even when
// another session currently holds a write lease.
func (m *Manager) AcquireRead(accountID, path, surface, sessionID, owner, version string) (*Lease, error) {
	path = model.NormalizePath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.pruneLocked(now)
	l := m.newLeaseLocked(accountID, path, "read", surface, sessionID, owner, version, now)
	debuglog.Logf("locks", "acquire read allowed id=%s path=%s surface=%s session=%s", l.ID, l.Path, l.Surface, l.SessionID)
	return cloneLease(l), nil
}

// AcquireWrite records a write lease. It fails with *model.LockedError if any
// non-expired lease exists on the exact path held by another session.
func (m *Manager) AcquireWrite(accountID, path, surface, sessionID, owner, version string) (*Lease, error) {
	path = model.NormalizePath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.pruneLocked(now)
	for _, l := range m.leases {
		if l.AccountID != accountID || l.Path != path {
			continue
		}
		if l.SessionID == sessionID {
			continue
		}
		debuglog.Warnf("locks", "acquire write denied path=%s surface=%s session=%s holderSurface=%s holderMode=%s holderSession=%s", path, surface, sessionID, l.Surface, l.Mode, l.SessionID)
		return nil, lockedErr(l)
	}
	l := m.newLeaseLocked(accountID, path, "write", surface, sessionID, owner, version, now)
	debuglog.Logf("locks", "acquire write allowed id=%s path=%s surface=%s session=%s", l.ID, l.Path, l.Surface, l.SessionID)
	return cloneLease(l), nil
}

// Renew extends a lease from now using the configured TTL. It returns an error
// wrapping model.ErrNotFound if the lease is unknown, already released or
// expired.
func (m *Manager) Renew(leaseID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.pruneLocked(now)
	l, ok := m.leases[leaseID]
	if !ok {
		return fmt.Errorf("%w: lease %s", model.ErrNotFound, leaseID)
	}
	l.ExpiresAt = m.expiry(now)
	return nil
}

// Release drops a lease. Releasing an unknown or already released lease is a
// no-op so surfaces can clean up safely.
func (m *Manager) Release(leaseID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.leases[leaseID]; ok {
		debuglog.Logf("locks", "release id=%s path=%s mode=%s surface=%s session=%s", l.ID, l.Path, l.Mode, l.Surface, l.SessionID)
	}
	delete(m.leases, leaseID)
	return nil
}

// ReleaseSession drops every lease owned by sessionID.
func (m *Manager) ReleaseSession(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	released := 0
	for id, l := range m.leases {
		if l.SessionID == sessionID {
			delete(m.leases, id)
			released++
		}
	}
	if released > 0 {
		debuglog.Logf("locks", "release session session=%s leases=%d", sessionID, released)
	}
}

// Get returns a copy of a non-expired lease.
func (m *Manager) Get(leaseID string) (*Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(m.now())
	l, ok := m.leases[leaseID]
	if !ok {
		return nil, false
	}
	return cloneLease(l), true
}

// List returns the public view of all active leases, pruning stale entries
// first. Results are ordered by acquisition time and then by lease ID.
func (m *Manager) List() []model.LeaseInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(m.now())
	out := make([]model.LeaseInfo, 0, len(m.leases))
	for _, l := range m.leases {
		out = append(out, model.LeaseInfo{
			ID:         l.ID,
			AccountID:  l.AccountID,
			Path:       l.Path,
			Mode:       l.Mode,
			Surface:    l.Surface,
			SessionID:  l.SessionID,
			Owner:      l.Owner,
			AcquiredAt: l.AcquiredAt,
			ExpiresAt:  l.ExpiresAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].AcquiredAt.Equal(out[j].AcquiredAt) {
			return out[i].AcquiredAt.Before(out[j].AcquiredAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// pathContains reports whether child is parent or a descendant of parent.
func pathContains(parent, child string) bool {
	if child == parent {
		return true
	}
	if parent == "/" {
		return strings.HasPrefix(child, "/")
	}
	return strings.HasPrefix(child, parent+"/")
}

// CheckMutation verifies that overwriting or deleting path from sessionID does
// not interfere with another session's lease. When recursive is true, leases
// on descendants also block the operation (used for directory deletes).
func (m *Manager) CheckMutation(accountID, path, surface, sessionID string, recursive bool) error {
	path = model.NormalizePath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(m.now())
	for _, l := range m.leases {
		if l.AccountID != accountID || l.SessionID == sessionID {
			continue
		}
		if l.Path == path || (recursive && pathContains(path, l.Path)) {
			debuglog.Warnf("locks", "checkMutation blocked path=%s recursive=%t surface=%s session=%s holderSurface=%s holderMode=%s holderPath=%s", path, recursive, surface, sessionID, l.Surface, l.Mode, l.Path)
			return lockedErr(l)
		}
	}
	return nil
}

// CheckRename verifies that moving src to dst does not affect a lease from a
// different session, whether on src or dst or any descendant of either.
func (m *Manager) CheckRename(accountID, src, dst, surface, sessionID string) error {
	src = model.NormalizePath(src)
	dst = model.NormalizePath(dst)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(m.now())
	for _, l := range m.leases {
		if l.AccountID != accountID || l.SessionID == sessionID {
			continue
		}
		if pathContains(src, l.Path) || pathContains(dst, l.Path) {
			debuglog.Warnf("locks", "checkRename blocked src=%s dst=%s surface=%s session=%s holderSurface=%s holderMode=%s holderPath=%s", src, dst, surface, sessionID, l.Surface, l.Mode, l.Path)
			return lockedErr(l)
		}
	}
	return nil
}
