//go:build !skydebug

package debuglog

// buildDefaultEnabled reports whether a normal build enables debug logging by
// default. Normal builds require SKYFILES_DEBUG to be truthy.
const buildDefaultEnabled = false
