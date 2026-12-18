package debuglog

import "regexp"

var (
	authHeaderRe  = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)((?:bearer|basic)\s+)?[^\s",;]+`)
	authJSONRe    = regexp.MustCompile(`(?i)("(?:authorization)"\s*:\s*")((?:bearer|basic)\s+)?[^"]*(")`)
	jsonSecretRe  = regexp.MustCompile(`(?i)("(?:access_token|refresh_token|client_secret|accesstoken|refreshtoken|clientsecret|token|password|secret|secretkey|accesskey|apikey|api_key)"\s*:\s*")([^"]*)(")`)
	formSecretRe  = regexp.MustCompile(`(?i)\b(access_token|refresh_token|client_secret|accesstoken|refreshtoken|clientsecret|token|password|secret|secretkey|accesskey|apikey|api_key)=([^&\s"';]+)`)
	colonSecretRe = regexp.MustCompile(`(?i)\b(access_token|refresh_token|client_secret|accesstoken|refreshtoken|clientsecret|secretkey|accesskey)\s*:\s*[^\s",;]+`)
	mediaTokenRe  = regexp.MustCompile(`(?i)(/(?:media|transcode)/)[0-9a-fA-F]{16,}`)
	bearerOnlyRe  = regexp.MustCompile(`(?i)\b(bearer\s+)[^\s",;]+`)
)

// Redact strips secret-looking values from s before it is written to any log.
//
// It replaces Authorization bearer/basic credentials, JSON/form/query and
// colon-delimited values for token/secret-style keys, and long hex media
// tokens in /media/<hex> and /transcode/<hex> paths with "***". Redact is
// defense in depth: callers must still never pass credentials, request or
// response bodies, or signed URLs to the logger. Redact never panics.
func Redact(s string) string {
	if s == "" {
		return s
	}
	s = authJSONRe.ReplaceAllString(s, "${1}${2}***${3}")
	s = authHeaderRe.ReplaceAllString(s, "${1}${2}***")
	s = jsonSecretRe.ReplaceAllString(s, "${1}***${3}")
	s = formSecretRe.ReplaceAllString(s, "${1}=***")
	s = colonSecretRe.ReplaceAllString(s, "${1}: ***")
	s = mediaTokenRe.ReplaceAllString(s, "${1}***")
	s = bearerOnlyRe.ReplaceAllString(s, "${1}***")
	return s
}
