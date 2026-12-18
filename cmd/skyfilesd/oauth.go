package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/fried0onion/SkyFiles/internal/daemon"
	"github.com/fried0onion/SkyFiles/internal/model"
)

// cmdOAuth runs the browser authorization-code + PKCE flow through the daemon
// and creates the account once the provider redirects back.
func cmdOAuth(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("oauth", stderr)
	name := fs.String("name", "", "display name (defaults to the provider name)")
	alias := fs.String("alias", "", "folder name in the unified filesystem")
	clientID := fs.String("client-id", "", "OAuth client ID / app key")
	clientSecret := fs.String("client-secret", "", "OAuth client secret / app secret (visible in process lists; prefer --client-secret-env)")
	clientSecretEnv := fs.String("client-secret-env", "", "name of an environment variable holding the OAuth client secret")
	accountType := fs.String("account-type", "common", "OneDrive account type: common, consumers or organizations")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *clientSecretEnv != "" {
		v, ok := os.LookupEnv(*clientSecretEnv)
		if !ok {
			return fmt.Errorf("--client-secret-env: environment variable %s is not set", *clientSecretEnv)
		}
		*clientSecret = v
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: skyfilesd oauth <gdrive|dropbox|onedrive> [--name NAME] [--alias ALIAS] --client-id ID [--client-secret SECRET]")
	}
	provider := fs.Arg(0)
	client, _, err := connect()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	var start struct {
		FlowID string `json:"flowId"`
		URL    string `json:"url"`
	}
	if err := client.Call(ctx, "oauth.start", map[string]any{
		"provider": provider, "name": *name, "alias": *alias,
		"clientId": *clientID, "clientSecret": *clientSecret, "accountType": *accountType,
	}, &start); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Complete sign-in in your browser:\n  %s\n", start.URL)
	if *clientID == "" {
		fmt.Fprintln(stdout, "If the browser did not open, open the URL above manually.")
	}
	fmt.Fprintln(stdout, "Waiting for authorization…")
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("sign-in timed out")
		case <-time.After(1200 * time.Millisecond):
		}
		var poll struct {
			Status  string        `json:"status"`
			Account model.Account `json:"account"`
		}
		err := client.Call(ctx, "oauth.poll", map[string]any{"flowId": start.FlowID}, &poll)
		if err != nil {
			var ae *daemon.APIError
			if asAPIError(err, &ae) && ae.Code == "not_found" {
				return fmt.Errorf("sign-in session expired; start again")
			}
			return err
		}
		if poll.Status == "complete" {
			fmt.Fprintf(stdout, "Connected %s (%s, provider %s)\n", poll.Account.Name, poll.Account.ID, poll.Account.Provider)
			return nil
		}
	}
}

// asAPIError type-asserts err to *daemon.APIError and stores it in target,
// reporting whether the assertion succeeded.
func asAPIError(err error, target **daemon.APIError) bool {
	if e, ok := err.(*daemon.APIError); ok {
		*target = e
		return true
	}
	return false
}
