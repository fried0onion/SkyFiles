// Package model contains the plain data types shared by every SkyFiles
// component: providers, virtual filesystem, cache, daemon and UI.
package model

import "time"

const (
	AppName    = "SkyFiles"
	AppVersion = "0.1.0"
)

// Account is one configured cloud connection.
type Account struct {
	ID        string            `json:"id"`
	Provider  string            `json:"provider"`
	Name      string            `json:"name"`
	Alias     string            `json:"alias"`
	Config    map[string]string `json:"config"`
	CreatedAt time.Time         `json:"createdAt"`
}

// RemoteFile is the normalized representation of a file or folder returned by
// every provider. Path is always relative to the provider root and begins with
// "/".
type RemoteFile struct {
	Name        string            `json:"name"`
	Path        string            `json:"path"`
	IsDir       bool              `json:"isDir"`
	Size        int64             `json:"size"`
	ModifiedAt  *time.Time        `json:"modifiedAt,omitempty"`
	CreatedAt   *time.Time        `json:"createdAt,omitempty"`
	MimeType    string            `json:"mimeType,omitempty"`
	ETag        string            `json:"etag,omitempty"`
	Kind        string            `json:"kind,omitempty"`
	AccountID   string            `json:"accountId,omitempty"`
	AccountName string            `json:"accountName,omitempty"`
	Provider    string            `json:"provider,omitempty"`
	Extra       map[string]string `json:"extra,omitempty"`
}

// Quota describes provider storage usage. Either side may be unknown (-1/0).
type Quota struct {
	Used  int64 `json:"used"`
	Total int64 `json:"total"`
}

// Choice is one option in a provider configuration select field.
type Choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// FieldSpec describes a provider configuration field. The UI and CLI render
// account forms dynamically from these.
type FieldSpec struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Type        string   `json:"type"` // text | secret | path | url | choice | info
	Required    bool     `json:"required"`
	Placeholder string   `json:"placeholder,omitempty"`
	Help        string   `json:"help,omitempty"`
	Default     string   `json:"default,omitempty"`
	Choices     []Choice `json:"choices,omitempty"`
	Secret      bool     `json:"secret,omitempty"`
}

// ProviderSpec describes a provider implementation for onboarding UI and CLI.
type ProviderSpec struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Color       string      `json:"color"`
	Glyph       string      `json:"glyph"`
	Fields      []FieldSpec `json:"fields"`
	OAuth       bool        `json:"oauth,omitempty"`
	DocsURL     string      `json:"docsUrl,omitempty"`
}

// MountRecord describes an active mount created by the mount manager.
type MountRecord struct {
	ID        string    `json:"id"`
	Scope     string    `json:"scope"` // "all" or account id
	ScopeName string    `json:"scopeName"`
	Mode      string    `json:"mode"` // "fuse" | "webdav"
	Location  string    `json:"location"`
	PID       int       `json:"pid,omitempty"`
	Username  string    `json:"username,omitempty"`
	Token     string    `json:"token,omitempty"`
	StartedAt time.Time `json:"startedAt"`
	Status    string    `json:"status,omitempty"`
}

// LeaseInfo is the public view of a file lease held by the daemon.
type LeaseInfo struct {
	ID         string    `json:"id"`
	AccountID  string    `json:"accountId"`
	Path       string    `json:"path"`
	Mode       string    `json:"mode"` // "read" | "write"
	Surface    string    `json:"surface"`
	SessionID  string    `json:"sessionId"`
	Owner      string    `json:"owner,omitempty"`
	AcquiredAt time.Time `json:"acquiredAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// CacheStats summarizes local disk usage of the data root.
type CacheStats struct {
	Root                string `json:"root"`
	CacheLimitBytes     int64  `json:"cacheLimitBytes"`
	ThumbnailLimitBytes int64  `json:"thumbnailLimitBytes"`
	ContentBytes        int64  `json:"contentBytes"`
	HotBytes            int64  `json:"hotBytes"`
	PinnedBytes         int64  `json:"pinnedBytes"`
	StreamBytes         int64  `json:"streamBytes"`
	ThumbnailBytes      int64  `json:"thumbnailBytes"`
	StagingBytes        int64  `json:"stagingBytes"`
	TotalBytes          int64  `json:"totalBytes"`
	FreeBytes           int64  `json:"freeBytes"`
	ThumbnailCount      int    `json:"thumbnailCount"`
	ContentEntryCount   int    `json:"contentEntryCount"`
	PinnedCount         int    `json:"pinnedCount"`
}

// RecentEntry records a recently opened item.
type RecentEntry struct {
	Path      string    `json:"path"` // unified VFS path
	AccountID string    `json:"accountId"`
	Name      string    `json:"name"`
	Action    string    `json:"action"`
	At        time.Time `json:"at"`
}

// OSIntegrationEntry records one external side effect created by SkyFiles
// (registry key, shortcut, login item, ...) so the uninstaller can remove it.
type OSIntegrationEntry struct {
	Kind     string `json:"kind"` // registry | shortcut | login-item | desktop-entry | credential
	Location string `json:"location"`
	Detail   string `json:"detail,omitempty"`
}

// DaemonInfo is written to runtime/daemon.json so clients can find the daemon.
type DaemonInfo struct {
	URL       string    `json:"url"`
	Token     string    `json:"token"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"startedAt"`
	Version   string    `json:"version"`
}

// StagingInfo describes a pending (dirty) edit left in the staging area.
type StagingInfo struct {
	ID         string    `json:"id"`
	AccountID  string    `json:"accountId"`
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
	LeaseID    string    `json:"leaseId,omitempty"`
}

// RecoveryFile is a dirty staging entry discovered on daemon startup.
type RecoveryFile struct {
	Path       string    `json:"path"` // unified path
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
	StagingID  string    `json:"stagingId"`
}

// PlatformInfo tells the frontend which visual skin and window material to use.
type PlatformInfo struct {
	OS             string `json:"os"`       // macOS | windows | linux
	Skin           string `json:"skin"`     // macos | windows | linux
	Material       string `json:"material"` // liquid-glass | translucent | mica | fluent | solid
	OSVersion      string `json:"osVersion,omitempty"`
	ReducedMotion  bool   `json:"reducedMotion,omitempty"`
	ReduceTranspar bool   `json:"reduceTransparency,omitempty"`
	AccentColor    string `json:"accentColor,omitempty"`
}
