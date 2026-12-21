// Package model contains the plain data types shared by every SkyFiles
// component: providers, virtual filesystem, cache, daemon and UI.
package model

import "time"

const (
	// AppName is the user-facing application name.
	AppName = "SkyFiles"
	// AppVersion is the current application version.
	AppVersion = "0.1.0"
)

// Account is one configured cloud connection.
type Account struct {
	// ID is the stable generated identifier used in paths and transfer records.
	ID string `json:"id"`
	// Provider is the registered provider ID (for example "gdrive" or "s3").
	Provider string `json:"provider"`
	// Name is the user-visible account name; Alias is its sanitized, unique
	// segment under the unified VFS root.
	Name  string `json:"name"`
	Alias string `json:"alias"`
	// Config holds non-secret provider settings. Secret values live in the
	// encrypted vault and are not persisted here.
	Config    map[string]string `json:"config"`
	CreatedAt time.Time         `json:"createdAt"`
}

// RemoteFile is the normalized representation of a file or folder returned by
// every provider. Path is always relative to the provider root and begins with
// "/".
type RemoteFile struct {
	// Name and Path identify the entry; Path is always absolute within the
	// provider and starts with "/".
	Name string `json:"name"`
	Path string `json:"path"`
	// IsDir distinguishes folders from files; Size is zero for directories.
	IsDir bool  `json:"isDir"`
	Size  int64 `json:"size"`
	// ModifiedAt and CreatedAt are optional provider timestamps, normally UTC.
	ModifiedAt *time.Time `json:"modifiedAt,omitempty"`
	CreatedAt  *time.Time `json:"createdAt,omitempty"`
	// MimeType is the normalized media type for files and empty for folders.
	MimeType string `json:"mimeType,omitempty"`
	// ETag is the provider version token when exposed, and Kind is the icon or
	// preview classification (see KindFor).
	ETag string `json:"etag,omitempty"`
	Kind string `json:"kind,omitempty"`
	// AccountID, AccountName and Provider are filled in by the VFS when it
	// returns entries from a merged listing or search.
	AccountID   string `json:"accountId,omitempty"`
	AccountName string `json:"accountName,omitempty"`
	Provider    string `json:"provider,omitempty"`
	// Extra carries provider-specific metadata that does not map to a standard
	// field (for example account-root markers in the unified view).
	Extra map[string]string `json:"extra,omitempty"`
}

// Quota describes provider storage usage. Either side may be unknown (-1/0).
type Quota struct {
	// Used is the number of bytes currently stored, or -1 if unknown.
	Used int64 `json:"used"`
	// Total is the storage limit in bytes, or 0/-1 if the provider does not
	// report a limit.
	Total int64 `json:"total"`
}

// Choice is one option in a provider configuration select field.
type Choice struct {
	// Value is the submitted config value and Label is the displayed text.
	Value string `json:"value"`
	Label string `json:"label"`
}

// FieldSpec describes a provider configuration field. The UI and CLI render
// account forms dynamically from these.
type FieldSpec struct {
	// Key is the config/secret map key; Label is the human-readable prompt.
	Key   string `json:"key"`
	Label string `json:"label"`
	// Type selects the form control: text, secret, path, url, choice or info.
	Type     string `json:"type"`
	Required bool   `json:"required"`
	// Placeholder, Help and Default supply form hints and prefilled values.
	Placeholder string `json:"placeholder,omitempty"`
	Help        string `json:"help,omitempty"`
	Default     string `json:"default,omitempty"`
	// Choices supplies the options for Type "choice".
	Choices []Choice `json:"choices,omitempty"`
	// Secret marks fields stored in the encrypted credential vault rather than
	// account config.
	Secret bool `json:"secret,omitempty"`
}

// ProviderSpec describes a provider implementation for onboarding UI and CLI.
type ProviderSpec struct {
	// ID is the stable registration key; Name, Description, Color and Glyph
	// drive the onboarding UI presentation.
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Color       string `json:"color"`
	Glyph       string `json:"glyph"`
	// Fields lists the dynamic configuration form fields in display order.
	Fields []FieldSpec `json:"fields"`
	// OAuth reports that browser sign-in can supply credentials, and DocsURL
	// points users to provider setup documentation.
	OAuth   bool   `json:"oauth,omitempty"`
	DocsURL string `json:"docsUrl,omitempty"`
}

// MountRecord describes an active mount created by the mount manager.
type MountRecord struct {
	// ID identifies the mount record; Scope is "all" or an account ID and
	// ScopeName is its display label.
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	ScopeName string `json:"scopeName"`
	// Mode is "fuse" or "webdav"; Location is where the mount is exposed.
	Mode     string `json:"mode"`
	Location string `json:"location"`
	// PID and Username identify the serving process/owner, and Token
	// authenticates local clients connecting to a WebDAV mount.
	PID       int       `json:"pid,omitempty"`
	Username  string    `json:"username,omitempty"`
	Token     string    `json:"token,omitempty"`
	StartedAt time.Time `json:"startedAt"`
	Status    string    `json:"status,omitempty"`
	// ConfigID links the live mount to its saved MountConfig, when one
	// exists. Unmounting keeps the config; deleting the config is the
	// separate, explicit step the user takes afterwards.
	ConfigID string `json:"configId,omitempty"`
}

// MountConfig is a saved mount setup for a scope ("all" or an account ID):
// how to mount it again later. Configs persist locally and are independent
// of whether the mount is currently live; deleting one never touches the
// cloud files it pointed at.
type MountConfig struct {
	ID        string    `json:"id"`
	Scope     string    `json:"scope"`
	ScopeName string    `json:"scopeName"`
	// Mode is the resolved mode ("fuse" or "webdav"); Target is the FUSE
	// mountpoint (empty for WebDAV, which always gets a fresh loopback port).
	Mode      string    `json:"mode"`
	Target    string    `json:"target,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// LeaseInfo is the public view of a file lease held by the daemon.
type LeaseInfo struct {
	// ID identifies the lease; AccountID and Path locate the leased file.
	ID        string `json:"id"`
	AccountID string `json:"accountId"`
	Path      string `json:"path"`
	// Mode is "read" or "write". Surface and SessionID identify the client/UI
	// surface and session holding the lease, while Owner is an optional display
	// name for the holder.
	Mode      string `json:"mode"`
	Surface   string `json:"surface"`
	SessionID string `json:"sessionId"`
	Owner     string `json:"owner,omitempty"`
	// AcquiredAt and ExpiresAt bound the lease lifetime; expired leases are
	// reclaimable and must not block new opens.
	AcquiredAt time.Time `json:"acquiredAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// CacheStats summarizes local disk usage of the data root.
type CacheStats struct {
	// Root is the data root and CacheLimitBytes/ThumbnailLimitBytes are the
	// configured cache budgets.
	Root                string `json:"root"`
	CacheLimitBytes     int64  `json:"cacheLimitBytes"`
	ThumbnailLimitBytes int64  `json:"thumbnailLimitBytes"`
	// ContentBytes, HotBytes, PinnedBytes, StreamBytes, ThumbnailBytes and
	// StagingBytes break down usage into content-cache tiers, generated
	// thumbnails and pending staging files.
	ContentBytes   int64 `json:"contentBytes"`
	HotBytes       int64 `json:"hotBytes"`
	PinnedBytes    int64 `json:"pinnedBytes"`
	StreamBytes    int64 `json:"streamBytes"`
	ThumbnailBytes int64 `json:"thumbnailBytes"`
	StagingBytes   int64 `json:"stagingBytes"`
	// TotalBytes and FreeBytes report disk usage and available space for the
	// volume containing Root.
	TotalBytes int64 `json:"totalBytes"`
	FreeBytes  int64 `json:"freeBytes"`
	// ThumbnailCount, ContentEntryCount and PinnedCount count cached artifacts
	// and pinned content entries.
	ThumbnailCount    int `json:"thumbnailCount"`
	ContentEntryCount int `json:"contentEntryCount"`
	PinnedCount       int `json:"pinnedCount"`
}

// RecentEntry records a recently opened item.
type RecentEntry struct {
	// Path is the unified VFS path and AccountID is the owning account.
	Path      string `json:"path"`
	AccountID string `json:"accountId"`
	// Name is the cached display name and Action records how the item was
	// opened (for example preview or edit).
	Name   string    `json:"name"`
	Action string    `json:"action"`
	At     time.Time `json:"at"`
}

// OSIntegrationEntry records one external side effect created by SkyFiles
// (registry key, shortcut, login item, ...) so the uninstaller can remove it.
type OSIntegrationEntry struct {
	// Kind identifies the entry type: registry, shortcut, login-item,
	// desktop-entry or credential.
	Kind string `json:"kind"`
	// Location is the filesystem path, registry path or credential target;
	// Detail holds any extra value name or identifier needed for removal.
	Location string `json:"location"`
	Detail   string `json:"detail,omitempty"`
}

// DaemonInfo is written to runtime/daemon.json so clients can find the daemon.
type DaemonInfo struct {
	// URL is the local daemon base URL and Token is the per-run bearer token
	// clients must present.
	URL   string `json:"url"`
	Token string `json:"token"`
	// PID, StartedAt and Version identify the running daemon process and build.
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"startedAt"`
	Version   string    `json:"version"`
}

// StagingInfo describes a pending (dirty) edit left in the staging area.
type StagingInfo struct {
	// ID identifies the staging entry; AccountID and Path locate the remote file
	// it will replace.
	ID        string `json:"id"`
	AccountID string `json:"accountId"`
	Path      string `json:"path"`
	// Size and ModifiedAt describe the staged file contents, and LeaseID
	// records the edit lease that produced the staged copy when known.
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
	LeaseID    string    `json:"leaseId,omitempty"`
}

// RecoveryFile is a dirty staging entry discovered on daemon startup.
type RecoveryFile struct {
	// Path is the unified VFS path, Size and ModifiedAt describe the staged
	// file, and StagingID links back to the staging journal.
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
	StagingID  string    `json:"stagingId"`
}

// TransferRecord is one upload/download shown in the activity bar, right
// sidebar transfer list and persisted transfer history.
type TransferRecord struct {
	// ID identifies the transfer; Kind is "upload" or "download".
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// AccountID and AccountName identify the owning account, while RemotePath
	// is the unified VFS path and Name is the display name. LocalPath is the
	// destination for downloads or the staging source for uploads.
	AccountID   string `json:"accountId,omitempty"`
	AccountName string `json:"accountName,omitempty"`
	RemotePath  string `json:"remotePath,omitempty"`
	Name        string `json:"name"`
	LocalPath   string `json:"localPath,omitempty"`
	// TotalBytes, TransferredBytes and BytesPerSecond track progress and the
	// rolling speed reported by the activity tracker.
	TotalBytes       int64   `json:"totalBytes"`
	TransferredBytes int64   `json:"transferredBytes"`
	BytesPerSecond   float64 `json:"bytesPerSecond"`
	// Protocol records the transfer engine used (multipart, resumable,
	// chunked, single or range).
	Protocol string `json:"protocol,omitempty"`
	// Status is one of queued, running, verifying, paused, completed, failed
	// or canceled; Error holds the failure reason when present.
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	// Resumed reports that a previous session/checkpoint was reused, and
	// Verified reports that integrity checks passed.
	Resumed  bool `json:"resumed,omitempty"`
	Verified bool `json:"verified,omitempty"`
	// Resumable (set by the daemon when listing) reports that partial data
	// for this failed/canceled transfer can be resumed instead of restarted.
	Resumable bool `json:"resumable,omitempty"`
	// SHA256 is the local lowercase hex SHA-256 of the transferred content and
	// Verification names the checks that matched (for example "size+md5").
	SHA256       string `json:"sha256,omitempty"`
	Verification string `json:"verification,omitempty"`
	// StartedAt, UpdatedAt and optional FinishedAt are UTC timestamps used for
	// ordering and history retention.
	StartedAt  time.Time  `json:"startedAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// TransferSummary is the aggregate shown in the bottom activity bar.
type TransferSummary struct {
	// ActiveCount counts in-flight transfers, split into uploads and downloads.
	ActiveCount     int `json:"activeCount"`
	ActiveUploads   int `json:"activeUploads"`
	ActiveDownloads int `json:"activeDownloads"`
	// UploadBytesPerSec, DownloadBytesPerSec and TotalBytesPerSec are summed
	// rolling speeds for active transfers.
	UploadBytesPerSec   float64 `json:"uploadBytesPerSecond"`
	DownloadBytesPerSec float64 `json:"downloadBytesPerSecond"`
	TotalBytesPerSec    float64 `json:"totalBytesPerSecond"`
	// PendingBytes is the remaining byte count across active transfers whose
	// total size is known.
	PendingBytes int64 `json:"pendingBytes"`
	// HistoryCount, CompletedCount and FailedCount summarize persisted history.
	HistoryCount   int `json:"historyCount"`
	CompletedCount int `json:"completedCount"`
	FailedCount    int `json:"failedCount"`
}

// PlaybackInfo describes a media file for choosing the in-app player path.
type PlaybackInfo struct {
	// Path is the unified VFS media path and Container/VideoCodec/AudioCodec
	// describe the inspected streams.
	Path       string `json:"path"`
	Container  string `json:"container,omitempty"`
	VideoCodec string `json:"videoCodec,omitempty"`
	AudioCodec string `json:"audioCodec,omitempty"`
	// Width, Height, DurationSec and Bitrate summarize video dimensions and
	// timing; SubtitleStreams and AudioStreams count available tracks.
	Width           int     `json:"width,omitempty"`
	Height          int     `json:"height,omitempty"`
	DurationSec     float64 `json:"durationSec,omitempty"`
	Bitrate         int64   `json:"bitrate,omitempty"`
	SubtitleStreams int     `json:"subtitleStreams,omitempty"`
	AudioStreams    int     `json:"audioStreams,omitempty"`
	// WebViewCompatible reports whether the OS webview can play the file
	// directly; RecommendedEngine is "webview", "transcode" or "mpv" with an
	// optional Reason and the container formats the player can handle.
	WebViewCompatible bool     `json:"webViewCompatible"`
	RecommendedEngine string   `json:"recommendedEngine"`
	Reason            string   `json:"reason,omitempty"`
	ContainerFormats  []string `json:"containerFormats,omitempty"`
}

// PlatformInfo tells the frontend which visual skin and window material to use.
type PlatformInfo struct {
	// OS is macOS, windows or linux; Skin selects the visual style and Material
	// selects liquid-glass, translucent, mica, fluent or solid.
	OS       string `json:"os"`
	Skin     string `json:"skin"`
	Material string `json:"material"`
	// OSVersion is informational; ReducedMotion and ReduceTransparency reflect
	// accessibility preferences, and AccentColor is the optional system accent.
	OSVersion      string `json:"osVersion,omitempty"`
	ReducedMotion  bool   `json:"reducedMotion,omitempty"`
	ReduceTranspar bool   `json:"reduceTransparency,omitempty"`
	AccentColor    string `json:"accentColor,omitempty"`
}
