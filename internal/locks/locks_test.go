package locks

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
)

const testPath = "/Drive/Docs/a.txt"

func TestSharedReads(t *testing.T) {
	m := NewManager()
	l1, err := m.AcquireRead("acc1", testPath, "ui", "s1", "Alice", "v1")
	if err != nil {
		t.Fatalf("read1: %v", err)
	}
	l2, err := m.AcquireRead("acc1", testPath, "fuse", "s2", "Bob", "v1")
	if err != nil {
		t.Fatalf("read2: %v", err)
	}
	if l1.ID == l2.ID {
		t.Fatalf("lease ids should differ")
	}
	if l1.Path != testPath || l1.Mode != "read" || l1.AccountID != "acc1" {
		t.Fatalf("unexpected lease: %+v", l1)
	}
	if got := len(m.List()); got != 2 {
		t.Fatalf("list = %d want 2", got)
	}
}

func TestReadBlocksForeignWrite(t *testing.T) {
	m := NewManager()
	if _, err := m.AcquireRead("acc1", testPath, "ui", "s1", "Alice", "v1"); err != nil {
		t.Fatal(err)
	}
	_, err := m.AcquireWrite("acc1", testPath, "fuse", "s2", "Bob", "v1")
	if err == nil {
		t.Fatal("expected lock conflict")
	}
	var le *model.LockedError
	if !errors.As(err, &le) {
		t.Fatalf("expected LockedError, got %T %v", err, err)
	}
	if !errors.Is(err, model.ErrLocked) {
		t.Fatalf("expected ErrLocked, got %v", err)
	}
	if le.Holder != "Alice" || le.Surface != "ui" || le.Path != testPath || le.Mode != "read" {
		t.Fatalf("unexpected lock info: %+v", le)
	}
	// A different path is allowed.
	if _, err := m.AcquireWrite("acc1", "/Drive/other.txt", "fuse", "s2", "Bob", ""); err != nil {
		t.Fatalf("different path should succeed: %v", err)
	}
	// A different account with same path is independent.
	if _, err := m.AcquireWrite("acc2", testPath, "fuse", "s2", "Bob", ""); err != nil {
		t.Fatalf("different account should succeed: %v", err)
	}
}

func TestWriteAllowsForeignRead(t *testing.T) {
	m := NewManager()
	if _, err := m.AcquireWrite("acc1", testPath, "ui", "s1", "Alice", "v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AcquireRead("acc1", testPath, "fuse", "s2", "Bob", "v1"); err != nil {
		t.Fatalf("foreign read during write should succeed: %v", err)
	}
}

func TestWriteBlocksForeignWrite(t *testing.T) {
	m := NewManager()
	if _, err := m.AcquireWrite("acc1", testPath, "ui", "s1", "Alice", "v1"); err != nil {
		t.Fatal(err)
	}
	_, err := m.AcquireWrite("acc1", testPath, "fuse", "s2", "Bob", "v1")
	var le *model.LockedError
	if !errors.As(err, &le) || le.Mode != "write" {
		t.Fatalf("expected write LockedError, got %v", err)
	}
}

func TestSameSessionAcquire(t *testing.T) {
	m := NewManager()
	r, err := m.AcquireRead("acc1", testPath, "ui", "s1", "Alice", "v1")
	if err != nil {
		t.Fatal(err)
	}
	w, err := m.AcquireWrite("acc1", testPath, "fuse", "s1", "Alice", "v1")
	if err != nil {
		t.Fatalf("same session write after read: %v", err)
	}
	w2, err := m.AcquireWrite("acc1", testPath, "fuse", "s1", "Alice", "v1")
	if err != nil {
		t.Fatalf("same session re-acquire write: %v", err)
	}
	if r.ID == w.ID || w.ID == w2.ID {
		t.Fatal("lease ids should be unique")
	}
	if err := m.CheckMutation("acc1", testPath, "fuse", "s1", true); err != nil {
		t.Fatalf("same session mutation should be allowed: %v", err)
	}
	if err := m.CheckRename("acc1", testPath, "/Drive/b.txt", "fuse", "s1"); err != nil {
		t.Fatalf("same session rename should be allowed: %v", err)
	}
}

func TestCheckMutationRecursive(t *testing.T) {
	m := NewManager()
	if _, err := m.AcquireRead("acc1", "/Drive/Docs/a.txt", "ui", "s1", "Alice", "v1"); err != nil {
		t.Fatal(err)
	}
	// Non-recursive mutation of the folder itself is allowed (the lease is on a child).
	if err := m.CheckMutation("acc1", "/Drive/Docs", "fuse", "s2", false); err != nil {
		t.Fatalf("non-recursive folder check should ignore child lease: %v", err)
	}
	// Recursive delete of the folder is blocked.
	err := m.CheckMutation("acc1", "/Drive/Docs", "fuse", "s2", true)
	var le *model.LockedError
	if !errors.As(err, &le) || le.Path != "/Drive/Docs/a.txt" {
		t.Fatalf("expected recursive lock error, got %v", err)
	}
	// Exact path mutation is blocked.
	if err := m.CheckMutation("acc1", "/Drive/Docs/a.txt", "fuse", "s2", false); err == nil {
		t.Fatal("expected exact path mutation lock")
	}
	// Sibling prefix collision should not block.
	if err := m.CheckMutation("acc1", "/Drive/Docs2", "fuse", "s2", true); err != nil {
		t.Fatalf("unrelated prefix should be allowed: %v", err)
	}
	// Normalization applies.
	if err := m.CheckMutation("acc1", "/Drive//Docs/./a.txt", "fuse", "s2", false); err == nil {
		t.Fatal("expected normalized path match")
	}
}

func TestCheckRename(t *testing.T) {
	m := NewManager()
	if _, err := m.AcquireRead("acc1", "/Drive/Docs/a.txt", "ui", "s1", "Alice", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := m.CheckRename("acc1", "/Drive/Docs", "/Drive/Archive", "fuse", "s2"); err == nil {
		t.Fatal("renaming folder containing foreign lease should fail")
	}
	if err := m.CheckRename("acc1", "/Drive/Other", "/Drive/Docs", "fuse", "s2"); err == nil {
		t.Fatal("renaming onto folder containing foreign lease should fail")
	}
	if err := m.CheckRename("acc1", "/Drive/Other", "/Drive/Archive", "fuse", "s2"); err != nil {
		t.Fatalf("unrelated rename should succeed: %v", err)
	}
	if err := m.CheckRename("acc1", "/Drive/Docs", "/Drive/Archive", "fuse", "s1"); err != nil {
		t.Fatalf("same session rename should succeed: %v", err)
	}
}

func TestTTLExpiry(t *testing.T) {
	m := NewManager()
	now := time.Unix(1_700_000_000, 0)
	m.now = func() time.Time { return now }
	m.SetTTL(time.Minute)
	l, err := m.AcquireWrite("acc1", testPath, "ui", "s1", "Alice", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if l.ExpiresAt != now.Add(time.Minute) {
		t.Fatalf("expiresAt = %v", l.ExpiresAt)
	}
	// Before expiry it blocks a foreign write.
	if _, err := m.AcquireWrite("acc1", testPath, "fuse", "s2", "Bob", ""); err == nil {
		t.Fatal("expected lease active")
	}
	now = now.Add(time.Minute)
	if _, ok := m.Get(l.ID); ok {
		t.Fatal("lease should have expired")
	}
	if _, err := m.AcquireWrite("acc1", testPath, "fuse", "s2", "Bob", ""); err != nil {
		t.Fatalf("write after expiry should succeed: %v", err)
	}
	if got := len(m.List()); got != 1 {
		t.Fatalf("stale lease should be pruned, list=%d", got)
	}

	// Renew extends an active lease.
	m.SetTTL(time.Minute)
	l2, _ := m.AcquireRead("acc1", "/Drive/b.txt", "ui", "s1", "", "")
	now = now.Add(30 * time.Second)
	if err := m.Renew(l2.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(45 * time.Second)
	if _, ok := m.Get(l2.ID); !ok {
		t.Fatal("renewed lease should still be active")
	}

	// Zero TTL disables expiry.
	m.SetTTL(0)
	l3, err := m.AcquireWrite("acc1", "/Drive/c.txt", "ui", "s1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !l3.ExpiresAt.IsZero() {
		t.Fatalf("expected zero expiry, got %v", l3.ExpiresAt)
	}
	now = now.Add(100 * 24 * time.Hour)
	if _, ok := m.Get(l3.ID); !ok {
		t.Fatal("lease with disabled TTL should not expire")
	}
}

func TestReleaseAndReleaseSession(t *testing.T) {
	m := NewManager()
	l1, _ := m.AcquireRead("acc1", "/Drive/a", "ui", "s1", "A", "")
	l2, _ := m.AcquireWrite("acc1", "/Drive/b", "ui", "s1", "A", "")
	l3, _ := m.AcquireRead("acc1", "/Drive/c", "fuse", "s2", "B", "")
	if err := m.Release(l1.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Release(l1.ID); err != nil {
		t.Fatalf("idempotent release: %v", err)
	}
	if _, ok := m.Get(l1.ID); ok {
		t.Fatal("released lease still present")
	}
	m.ReleaseSession("s1")
	if _, ok := m.Get(l2.ID); ok {
		t.Fatal("session lease should be gone")
	}
	if _, ok := m.Get(l3.ID); !ok {
		t.Fatal("other session lease should remain")
	}
	if err := m.Renew("missing"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("renew missing: %v", err)
	}
}

func TestConcurrentStress(t *testing.T) {
	m := NewManager()
	var conflicts int64
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			session := "s"
			if g%2 == 0 {
				session = "even"
			} else {
				session = "odd"
			}
			for i := 0; i < 200; i++ {
				p := "/Drive/a.txt"
				if i%7 == 0 {
					p = "/Drive/Docs/b.txt"
				}
				l, err := m.AcquireRead("acc1", p, "ui", session, "owner", "v1")
				if err == nil {
					_, _ = m.Get(l.ID)
					_ = m.List()
					_ = m.Renew(l.ID)
					if i%5 == 0 {
						_ = m.Release(l.ID)
					}
				}
				wl, err := m.AcquireWrite("acc1", p, "fuse", session, "owner", "v1")
				if err != nil {
					var le *model.LockedError
					if !errors.As(err, &le) {
						t.Errorf("unexpected error type: %T %v", err, err)
					}
					atomic.AddInt64(&conflicts, 1)
				} else {
					_ = m.CheckMutation("acc1", p, "ui", session, true)
					_ = m.CheckRename("acc1", p, "/Drive/z.txt", "ui", session)
					_ = m.Release(wl.ID)
				}
				if i%50 == 0 {
					m.ReleaseSession(session)
				}
			}
		}(g)
	}
	wg.Wait()
	if atomic.LoadInt64(&conflicts) == 0 {
		t.Fatal("expected some conflicts under concurrent writes")
	}
	// All leases should be releasable / expire eventually; ensure no deadlock and list works.
	_ = m.List()
}
