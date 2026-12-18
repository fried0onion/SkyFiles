package cloud

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/fried0onion/SkyFiles/internal/oauth"
)

// OAuthDef returns the OAuth 2.0 endpoints for one of the browser sign-in
// providers. clientID/clientSecret come from the account form, tenant is only
// used by OneDrive ("common", "consumers", "organizations").
func OAuthDef(provider, clientID, clientSecret, tenant string) (oauth.Config, error) {
	switch provider {
	case "gdrive":
		return oauth.Config{
			AuthURL:      "https://accounts.google.com/o/oauth2/v2/auth",
			TokenURL:     googleTokenURL,
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Scopes:       []string{"https://www.googleapis.com/auth/drive"},
			ExtraAuth:    map[string]string{"access_type": "offline", "prompt": "consent", "include_granted_scopes": "true"},
			ListenAddr:   "127.0.0.1:0",
		}, nil
	case "dropbox":
		return oauth.Config{
			AuthURL:      "https://www.dropbox.com/oauth2/authorize",
			TokenURL:     dropboxTokenURL,
			ClientID:     clientID,
			ClientSecret: clientSecret,
			ExtraAuth:    map[string]string{"token_access_type": "offline"},
			ListenAddr:   "127.0.0.1:0",
		}, nil
	case "onedrive":
		if tenant == "" {
			tenant = "common"
		}
		return oauth.Config{
			AuthURL:      fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/authorize", url.PathEscape(tenant)),
			TokenURL:     fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/token", url.PathEscape(tenant)),
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Scopes:       []string{"Files.ReadWrite.All", "offline_access", "User.Read"},
			ListenAddr:   "127.0.0.1:0",
		}, nil
	default:
		return oauth.Config{}, fmt.Errorf("provider %q does not use browser sign-in", strings.TrimSpace(provider))
	}
}
