package main

import (
	"context"
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

type stringSlice []string

// String returns the collected values joined by commas for flag printing.
func (s *stringSlice) String() string { return strings.Join(*s, ",") }

// Set appends one repeatable flag value and reports success.
func (s *stringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// newFlagSet creates a flag set that writes parse errors to stderr and does
// not exit the process, so command errors can be returned to main.
func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// humanSize formats a byte count as a compact binary-unit string such as
// "1.5 MB", returning "-" for negative values.
func humanSize(n int64) string {
	if n < 0 {
		return "-"
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 4; v /= unit {
		div *= unit
		exp++
	}
	suffixes := []string{"KB", "MB", "GB", "TB", "PB"}
	val := float64(n) / float64(div)
	if val >= 100 {
		return fmt.Sprintf("%.0f %s", val, suffixes[exp])
	}
	return fmt.Sprintf("%.1f %s", val, suffixes[exp])
}

// ----------------------------------------------------------------- status

// cmdStatus queries the daemon bootstrap snapshot and prints version, daemon
// uptime, data root, configured accounts and active mounts.
func cmdStatus(_ []string, stdout, stderr io.Writer) error {
	client, info, err := connect()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	var b struct {
		Version  string              `json:"version"`
		DataRoot string              `json:"dataRoot"`
		Accounts []model.Account     `json:"accounts"`
		Mounts   []model.MountRecord `json:"mounts"`
		Daemon   struct {
			URL       string    `json:"url"`
			PID       int       `json:"pid"`
			StartedAt time.Time `json:"startedAt"`
		} `json:"daemon"`
	}
	if err := client.Call(ctx, "bootstrap", nil, &b); err != nil {
		return err
	}
	if b.Daemon.URL == "" {
		b.Daemon.URL = info.URL
	}
	if b.Daemon.PID == 0 {
		b.Daemon.PID = info.PID
	}
	if b.Daemon.StartedAt.IsZero() {
		b.Daemon.StartedAt = info.StartedAt
	}
	uptime := time.Since(b.Daemon.StartedAt).Round(time.Second)
	if uptime < 0 {
		uptime = 0
	}
	fmt.Fprintf(stdout, "SkyFiles %s\n", b.Version)
	fmt.Fprintf(stdout, "Daemon:    %s (pid %d, uptime %s)\n", b.Daemon.URL, b.Daemon.PID, uptime)
	fmt.Fprintf(stdout, "Data root: %s\n", b.DataRoot)
	fmt.Fprintf(stdout, "Accounts:  %d\n", len(b.Accounts))
	for _, a := range b.Accounts {
		fmt.Fprintf(stdout, "  %s  %s  name=%q alias=%q\n", a.ID, a.Provider, a.Name, a.Alias)
	}
	fmt.Fprintf(stdout, "Mounts:    %d\n", len(b.Mounts))
	for _, m := range b.Mounts {
		fmt.Fprintf(stdout, "  %s  %s  %s  %s  %s\n", m.ID, m.ScopeName, m.Mode, m.Location, m.Status)
	}
	return nil
}

// --------------------------------------------------------------- accounts

// printProviders lists registered providers with their configuration and
// secret field metadata so users know which --set/--secret flags to pass.
func printProviders(w io.Writer) {
	specs := providers.Specs()
	if len(specs) == 0 {
		fmt.Fprintln(w, "No providers are registered.")
		return
	}
	for _, spec := range specs {
		fmt.Fprintf(w, "%s — %s\n", spec.ID, spec.Name)
		if spec.Description != "" {
			fmt.Fprintf(w, "  %s\n", spec.Description)
		}
		for _, f := range spec.Fields {
			req := ""
			if f.Required {
				req = " (required)"
			}
			kind := f.Type
			if f.Secret {
				kind += ", secret"
			}
			flagName := "--set"
			if f.Secret {
				flagName = "--secret"
			}
			fmt.Fprintf(w, "  %s %s=<%s>%s  %s", flagName, f.Key, kind, req, f.Label)
			if f.Help != "" {
				fmt.Fprintf(w, " — %s", f.Help)
			}
			if f.Placeholder != "" {
				fmt.Fprintf(w, " [e.g. %s]", f.Placeholder)
			}
			if f.Default != "" {
				fmt.Fprintf(w, " (default: %s)", f.Default)
			}
			if len(f.Choices) > 0 {
				vals := make([]string, 0, len(f.Choices))
				for _, c := range f.Choices {
					vals = append(vals, c.Value)
				}
				fmt.Fprintf(w, " (choices: %s)", strings.Join(vals, ", "))
			}
			fmt.Fprintln(w)
		}
	}
}

// cmdAccounts dispatches the accounts subcommands (providers, list, add,
// remove), printing providers when no subcommand is given.
func cmdAccounts(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printProviders(stdout)
		return nil
	}
	switch args[0] {
	case "providers", "help", "-h", "--help":
		printProviders(stdout)
		return nil
	case "list", "ls":
		var b struct {
			Accounts []model.Account `json:"accounts"`
		}
		if err := callDaemon("bootstrap", nil, &b); err != nil {
			return err
		}
		if len(b.Accounts) == 0 {
			fmt.Fprintln(stdout, "No accounts configured.")
			return nil
		}
		tw := tabwriter.NewWriter(stdout, 0, 8, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tPROVIDER\tNAME\tALIAS")
		for _, a := range b.Accounts {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.ID, a.Provider, a.Name, a.Alias)
		}
		return tw.Flush()
	case "add":
		return cmdAccountsAdd(args[1:], stdout, stderr)
	case "remove", "rm", "delete":
		return cmdAccountsRemove(args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown accounts command %q", args[0])
	}
}

// parseKV splits a key=value flag argument, rejecting arguments without an
// equals sign or with an empty key.
func parseKV(arg string) (string, string, error) {
	key, val, ok := strings.Cut(arg, "=")
	key = strings.TrimSpace(key)
	if !ok || key == "" {
		return "", "", fmt.Errorf("expected key=value, got %q", arg)
	}
	return key, val, nil
}

// cmdAccountsAdd parses provider/name/alias and repeatable --set/--secret
// key=value flags, routes values according to the provider spec and asks the
// daemon to add and connection-test the account.
func cmdAccountsAdd(args []string, stdout, stderr io.Writer) error {
	provider := ""
	rest := args
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		provider = rest[0]
		rest = rest[1:]
	}
	fs := newFlagSet("accounts add", stderr)
	name := fs.String("name", "", "account display name")
	alias := fs.String("alias", "", "account alias used in paths")
	var sets, secrets, secretEnvs stringSlice
	fs.Var(&sets, "set", "configuration key=value (repeatable)")
	fs.Var(&secrets, "secret", "secret key=value (repeatable; visible in process lists — prefer --secret-env)")
	fs.Var(&secretEnvs, "secret-env", "secret key=ENV_VAR (repeatable; value read from environment, not argv)")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if provider == "" && fs.NArg() > 0 {
		provider = fs.Arg(0)
	}
	if provider == "" {
		printProviders(stdout)
		return nil
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args()[1:], " "))
	}
	spec, ok := providers.Spec(provider)
	if !ok {
		return fmt.Errorf("unknown provider %q (run 'skyfilesd accounts providers' for the list)", provider)
	}
	cfg := map[string]string{}
	creds := map[string]string{}
	for _, kv := range sets {
		k, v, err := parseKV(kv)
		if err != nil {
			return fmt.Errorf("--set: %w", err)
		}
		cfg[k] = v
	}
	for _, kv := range secrets {
		k, v, err := parseKV(kv)
		if err != nil {
			return fmt.Errorf("--secret: %w", err)
		}
		creds[k] = v
	}
	for _, kv := range secretEnvs {
		k, envName, err := parseKV(kv)
		if err != nil {
			return fmt.Errorf("--secret-env: %w", err)
		}
		v, ok := os.LookupEnv(envName)
		if !ok {
			return fmt.Errorf("--secret-env: environment variable %s is not set", envName)
		}
		creds[k] = v
	}
	// Route values to the right bucket based on the provider spec, so --set
	// and --secret are both forgiving if the user mixes them up.
	for _, f := range spec.Fields {
		if f.Secret {
			if v, exists := cfg[f.Key]; exists {
				creds[f.Key] = v
				delete(cfg, f.Key)
			}
		} else if v, exists := creds[f.Key]; exists {
			cfg[f.Key] = v
			delete(creds, f.Key)
		}
	}
	accountName := strings.TrimSpace(*name)
	if accountName == "" {
		if a := strings.TrimSpace(*alias); a != "" {
			accountName = a
		} else {
			accountName = spec.Name
		}
	}
	var acc model.Account
	err := callDaemon("accounts.add", map[string]any{
		"provider":    provider,
		"name":        accountName,
		"alias":       strings.TrimSpace(*alias),
		"config":      cfg,
		"credentials": creds,
	}, &acc)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Added account %s\n", acc.ID)
	fmt.Fprintf(stdout, "  Name:     %s\n", acc.Name)
	fmt.Fprintf(stdout, "  Alias:    %s\n", acc.Alias)
	fmt.Fprintf(stdout, "  Provider: %s\n", acc.Provider)
	return nil
}

// cmdAccountsRemove removes a configured account by ID or name through the
// daemon and prints its identity.
func cmdAccountsRemove(args []string, stdout, stderr io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: skyfilesd accounts remove <id|name>")
	}
	var removed model.Account
	if err := callDaemon("accounts.remove", map[string]any{"id": args[0]}, &removed); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Removed account %s (%s, alias %q)\n", removed.Name, removed.ID, removed.Alias)
	return nil
}

// ------------------------------------------------------------------ files

// cmdLS lists a unified directory (default "/") and prints a size/modified/
// account table.
func cmdLS(args []string, stdout, stderr io.Writer) error {
	path := "/"
	if len(args) > 1 {
		return fmt.Errorf("usage: skyfilesd ls [path]")
	}
	if len(args) == 1 {
		path = args[0]
	}
	var files []model.RemoteFile
	if err := callDaemon("files.list", map[string]any{"path": path}, &files); err != nil {
		return err
	}
	printFileTable(stdout, files)
	return nil
}

// printFileTable writes a tab-aligned listing of remote files with directory
// suffixes and human-readable sizes.
func printFileTable(w io.Writer, files []model.RemoteFile) {
	tw := tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSIZE\tMODIFIED\tACCOUNT")
	for _, rf := range files {
		name := rf.Name
		if name == "" {
			name = model.BaseName(rf.Path)
		}
		if name == "" {
			name = rf.Path
		}
		if rf.IsDir && !strings.HasSuffix(name, "/") {
			name += "/"
		}
		size := "-"
		if !rf.IsDir {
			size = humanSize(rf.Size)
		}
		mod := "-"
		if rf.ModifiedAt != nil {
			mod = rf.ModifiedAt.Local().Format("2006-01-02 15:04")
		}
		account := rf.AccountName
		if account == "" {
			account = rf.AccountID
		}
		if account == "" {
			account = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", name, size, mod, account)
	}
	_ = tw.Flush()
}

// cmdStat prints metadata for one unified path, including type, size, times,
// MIME type, account and provider details when present.
func cmdStat(args []string, stdout, stderr io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: skyfilesd stat <path>")
	}
	var rf model.RemoteFile
	if err := callDaemon("files.stat", map[string]any{"path": args[0]}, &rf); err != nil {
		return err
	}
	kind := "file"
	if rf.IsDir {
		kind = "directory"
	}
	fmt.Fprintf(stdout, "Path:     %s\n", rf.Path)
	fmt.Fprintf(stdout, "Name:     %s\n", rf.Name)
	fmt.Fprintf(stdout, "Type:     %s\n", kind)
	if rf.IsDir {
		fmt.Fprintf(stdout, "Size:     -\n")
	} else {
		fmt.Fprintf(stdout, "Size:     %d bytes (%s)\n", rf.Size, humanSize(rf.Size))
	}
	if rf.ModifiedAt != nil {
		fmt.Fprintf(stdout, "Modified: %s\n", rf.ModifiedAt.Local().Format(time.RFC3339))
	}
	if rf.CreatedAt != nil {
		fmt.Fprintf(stdout, "Created:  %s\n", rf.CreatedAt.Local().Format(time.RFC3339))
	}
	if rf.MimeType != "" {
		fmt.Fprintf(stdout, "Mime:     %s\n", rf.MimeType)
	}
	if rf.Kind != "" {
		fmt.Fprintf(stdout, "Kind:     %s\n", rf.Kind)
	}
	if rf.AccountName != "" || rf.AccountID != "" {
		account := rf.AccountName
		if account == "" {
			account = rf.AccountID
		}
		fmt.Fprintf(stdout, "Account:  %s\n", account)
	}
	if rf.Provider != "" {
		fmt.Fprintf(stdout, "Provider: %s\n", rf.Provider)
	}
	if rf.ETag != "" {
		fmt.Fprintf(stdout, "ETag:     %s\n", rf.ETag)
	}
	return nil
}

// cmdSearch searches under a path (default "/") for a query and prints up to
// 200 matching entries as a file table.
func cmdSearch(args []string, stdout, stderr io.Writer) error {
	if len(args) < 1 || len(args) > 2 {
		return fmt.Errorf("usage: skyfilesd search <query> [path]")
	}
	query := args[0]
	path := "/"
	if len(args) == 2 {
		path = args[1]
	}
	var files []model.RemoteFile
	if err := callDaemon("files.search", map[string]any{"path": path, "query": query, "limit": 200}, &files); err != nil {
		return err
	}
	printFileTable(stdout, files)
	return nil
}

// cmdCat streams a unified file to stdout in 4 MiB chunks via the compatibility
// read API, decoding base64 responses.
func cmdCat(args []string, stdout, stderr io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: skyfilesd cat <path>")
	}
	path := args[0]
	client, _, err := connect()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	const chunk = 4 << 20
	for off := int64(0); ; {
		var r struct {
			Data   string `json:"data"`
			Offset int64  `json:"offset"`
			Length int    `json:"length"`
			Size   int64  `json:"size"`
		}
		if err := client.Call(ctx, "files.read", map[string]any{
			"path":   path,
			"offset": off,
			"length": chunk,
		}, &r); err != nil {
			return err
		}
		data, err := base64.StdEncoding.DecodeString(r.Data)
		if err != nil {
			return fmt.Errorf("decode file data: %w", err)
		}
		if len(data) == 0 {
			break
		}
		if _, err := stdout.Write(data); err != nil {
			return err
		}
		off += int64(len(data))
		if r.Size > 0 && off >= r.Size {
			break
		}
	}
	return nil
}

// cmdGet downloads a remote file to a local path through the verified,
// resumable transfer manager (partial data stays under the SkyFiles data root
// and resumes if rerun). A destination of "-" streams to stdout via the
// compatibility API because stdout cannot be resumed to disk.
func cmdGet(args []string, stdout, stderr io.Writer) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: skyfilesd get <remote> <local>")
	}
	remote, local := args[0], args[1]
	if local != "-" {
		// Resumable range download directly to the destination; partial data
		// and journals stay under the SkyFiles data root and resume if rerun.
		var res struct {
			Destination  string `json:"destination"`
			Size         int64  `json:"size"`
			SHA256       string `json:"sha256"`
			Verified     bool   `json:"verified"`
			Verification string `json:"verification"`
			Resumed      bool   `json:"resumed"`
			BytesFetched int64  `json:"bytesFetched"`
		}
		if err := callDaemon("transfers.download", map[string]any{
			"path": remote, "destination": local, "surface": "cli", "sessionId": "cli",
		}, &res); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "saved %s (%s, resumed=%v, verified=%v %s)\n", res.Destination, humanSize(res.Size), res.Resumed, res.Verified, res.Verification)
		if res.SHA256 != "" {
			fmt.Fprintf(stdout, "sha256: %s\n", res.SHA256)
		}
		return nil
	}
	// stdout streaming cannot be resumed to disk; use the compatibility API.
	var r struct {
		Path string `json:"path"`
		Name string `json:"name"`
		Size int64  `json:"size"`
		Data string `json:"data"`
	}
	if err := callDaemon("files.download", map[string]any{"path": remote}, &r); err != nil {
		return err
	}
	data, err := base64.StdEncoding.DecodeString(r.Data)
	if err != nil {
		return fmt.Errorf("decode download: %w", err)
	}
	if _, err := stdout.Write(data); err != nil {
		return err
	}
	return nil
}

// cmdPut uploads a local file via the resumable chunked session API, supporting
// --no-overwrite and "-" for stdin. Stdin is buffered inside layout.Tmp under
// the SkyFiles data root (never the OS temp directory) and removed afterwards.
func cmdPut(args []string, stdout, stderr io.Writer) error {
	noOverwrite := false
	var positional []string
	for _, arg := range args {
		switch arg {
		case "--no-overwrite", "-no-overwrite":
			noOverwrite = true
		default:
			if strings.HasPrefix(arg, "-") && arg != "-" {
				return fmt.Errorf("unknown flag %q", arg)
			}
			positional = append(positional, arg)
		}
	}
	if len(positional) != 2 {
		return fmt.Errorf("usage: skyfilesd put <local> <remote> [--no-overwrite]")
	}
	local, remote := positional[0], positional[1]
	uploadPath := local
	cleanup := ""
	if local == "-" {
		// Buffer stdin inside the SkyFiles data root (never OS temp).
		layout := currentLayout()
		if err := paths.Ensure(layout); err != nil {
			return err
		}
		tmp, err := os.CreateTemp(layout.Tmp, "cli-upload-*")
		if err != nil {
			return err
		}
		cleanup = tmp.Name()
		if _, err := io.Copy(tmp, os.Stdin); err != nil {
			_ = tmp.Close()
			_ = os.Remove(cleanup)
			return err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(cleanup)
			return err
		}
		uploadPath = cleanup
	}
	defer func() {
		if cleanup != "" {
			_ = os.Remove(cleanup)
		}
	}()
	var res struct {
		File struct {
			Size int64 `json:"size"`
		} `json:"file"`
		SHA256       string `json:"sha256"`
		Verified     bool   `json:"verified"`
		Verification string `json:"verification"`
		Resumed      bool   `json:"resumed"`
		Resumable    bool   `json:"resumable"`
	}
	if err := callDaemon("uploads.uploadLocal", map[string]any{
		"localPath": uploadPath,
		"path":      remote,
		"overwrite": !noOverwrite,
		"surface":   "cli",
		"sessionId": "cli",
	}, &res); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "uploaded %s (%s) to %s (verified=%v %s, resumed=%v, resumable=%v)\n",
		local, humanSize(res.File.Size), remote, res.Verified, res.Verification, res.Resumed, res.Resumable)
	if res.SHA256 != "" {
		fmt.Fprintf(stdout, "sha256: %s\n", res.SHA256)
	}
	return nil
}

// cmdMkdir creates a directory at a unified path.
func cmdMkdir(args []string, stdout, stderr io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: skyfilesd mkdir <path>")
	}
	if err := callDaemon("files.mkdir", map[string]any{
		"path":      args[0],
		"surface":   "cli",
		"sessionId": "cli",
	}, nil); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "created %s\n", args[0])
	return nil
}

// cmdRm deletes a file or directory tree at a unified path.
func cmdRm(args []string, stdout, stderr io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: skyfilesd rm <path>")
	}
	if err := callDaemon("files.delete", map[string]any{
		"path":      args[0],
		"surface":   "cli",
		"sessionId": "cli",
	}, nil); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "deleted %s\n", args[0])
	return nil
}

// cmdMv moves or renames an entry between unified paths.
func cmdMv(args []string, stdout, stderr io.Writer) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: skyfilesd mv <src> <dst>")
	}
	if err := callDaemon("files.move", map[string]any{
		"src":       args[0],
		"dst":       args[1],
		"surface":   "cli",
		"sessionId": "cli",
	}, nil); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "moved %s -> %s\n", args[0], args[1])
	return nil
}

// cmdCp copies an entry between unified paths.
func cmdCp(args []string, stdout, stderr io.Writer) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: skyfilesd cp <src> <dst>")
	}
	if err := callDaemon("files.copy", map[string]any{
		"src":       args[0],
		"dst":       args[1],
		"surface":   "cli",
		"sessionId": "cli",
	}, nil); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "copied %s -> %s\n", args[0], args[1])
	return nil
}

// cmdThumb fetches a cached/generated thumbnail and writes it to a local file
// or stdout when the destination is "-".
func cmdThumb(args []string, stdout, stderr io.Writer) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: skyfilesd thumb <remote> <local>")
	}
	remote, local := args[0], args[1]
	var r struct {
		Data     string `json:"data"`
		MimeType string `json:"mimeType"`
	}
	if err := callDaemon("files.thumbnail", map[string]any{"path": remote}, &r); err != nil {
		return err
	}
	data, err := base64.StdEncoding.DecodeString(r.Data)
	if err != nil {
		return fmt.Errorf("decode thumbnail: %w", err)
	}
	if local == "-" {
		_, err := stdout.Write(data)
		return err
	}
	if err := os.WriteFile(local, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", local, err)
	}
	fmt.Fprintf(stdout, "saved %s (%s, %s)\n", local, humanSize(int64(len(data))), r.MimeType)
	return nil
}

// ----------------------------------------------------------------- mounts

// cmdMount creates a FUSE or WebDAV mount for a scope via the daemon and
// prints its ID, location and connection details.
func cmdMount(args []string, stdout, stderr io.Writer) error {
	scope, mode, target, err := parseMountArgs(args)
	if err != nil {
		return err
	}
	var rec model.MountRecord
	if err := callDaemon("mounts.mount", map[string]any{
		"scope":  scope,
		"mode":   mode,
		"target": target,
	}, &rec); err != nil {
		return err
	}
	printMountRecord(stdout, rec)
	return nil
}

// cmdMountAll mounts the combined "all" scope using the same flags as cmdMount.
func cmdMountAll(args []string, stdout, stderr io.Writer) error {
	return cmdMount(append([]string{"all"}, args...), stdout, stderr)
}

// parseMountArgs parses mount flags (--scope, --mode, --target) and an optional
// positional scope, rejecting duplicate/conflicting scopes and invalid modes.
func parseMountArgs(args []string) (scope, mode, target string, err error) {
	scopeFlag := ""
	positional := ""
	mode = "auto"
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--mode" || arg == "-mode":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--mode requires a value")
			}
			i++
			mode = args[i]
		case strings.HasPrefix(arg, "--mode="):
			mode = strings.TrimPrefix(arg, "--mode=")
		case strings.HasPrefix(arg, "-mode="):
			mode = strings.TrimPrefix(arg, "-mode=")
		case arg == "--target" || arg == "-target":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--target requires a value")
			}
			i++
			target = args[i]
		case strings.HasPrefix(arg, "--target="):
			target = strings.TrimPrefix(arg, "--target=")
		case strings.HasPrefix(arg, "-target="):
			target = strings.TrimPrefix(arg, "-target=")
		case arg == "--scope" || arg == "-scope":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--scope requires a value")
			}
			i++
			scopeFlag = args[i]
		case strings.HasPrefix(arg, "--scope="):
			scopeFlag = strings.TrimPrefix(arg, "--scope=")
		case strings.HasPrefix(arg, "-scope="):
			scopeFlag = strings.TrimPrefix(arg, "-scope=")
		case strings.HasPrefix(arg, "-"):
			return "", "", "", fmt.Errorf("unknown flag %q", arg)
		default:
			if positional != "" {
				return "", "", "", fmt.Errorf("unexpected argument %q", arg)
			}
			positional = arg
		}
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "auto"
	}
	switch mode {
	case "auto", "fuse", "webdav":
	default:
		return "", "", "", fmt.Errorf("invalid mode %q (expected auto, fuse or webdav)", mode)
	}
	if scopeFlag != "" && positional != "" && !strings.EqualFold(scopeFlag, positional) {
		return "", "", "", fmt.Errorf("scope specified twice (%q and %q)", positional, scopeFlag)
	}
	scope = scopeFlag
	if scope == "" {
		scope = positional
	}
	if scope == "" {
		scope = "all"
	}
	return scope, mode, target, nil
}

// printMountRecord prints a newly created mount, including WebDAV Basic-auth
// credentials or a FUSE mountpoint hint.
func printMountRecord(w io.Writer, rec model.MountRecord) {
	fmt.Fprintf(w, "Mounted %s (%s) using %s\n", rec.ScopeName, rec.Scope, rec.Mode)
	fmt.Fprintf(w, "Mount ID: %s\n", rec.ID)
	fmt.Fprintf(w, "Location: %s\n", rec.Location)
	if rec.Mode == "webdav" {
		fmt.Fprintf(w, "URL:      %s\n", rec.Location)
		fmt.Fprintf(w, "Username: %s\n", rec.Username)
		// Never print the full mount token to a terminal/log: show the same
		// masked form as the app UI. The full token is available in the
		// SkyFiles app (Mounts page) for connecting a WebDAV client.
		masked := rec.Token
		if len(masked) > 12 {
			masked = masked[:4] + "…" + masked[len(masked)-4:]
		} else if masked != "" {
			masked = "••••••••"
		}
		fmt.Fprintf(w, "Password: %s (full token shown in the SkyFiles app)\n", masked)
		fmt.Fprintf(w, "Hint:     point any WebDAV client at %s with Basic auth (%s / the token from the app)\n", rec.Location, rec.Username)
	} else {
		fmt.Fprintf(w, "Hint:     open %s in your file manager\n", rec.Location)
	}
}

// cmdMounts lists active mounts in a tab-aligned table.
func cmdMounts(args []string, stdout, stderr io.Writer) error {
	var mounts []model.MountRecord
	if err := callDaemon("mounts.list", nil, &mounts); err != nil {
		return err
	}
	if len(mounts) == 0 {
		fmt.Fprintln(stdout, "No active mounts.")
		return nil
	}
	tw := tabwriter.NewWriter(stdout, 0, 8, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSCOPE\tMODE\tLOCATION\tSTATUS\tPID")
	for _, m := range mounts {
		scope := m.ScopeName
		if scope == "" {
			scope = m.Scope
		}
		status := m.Status
		if status == "" {
			status = "mounted"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\n", m.ID, scope, m.Mode, m.Location, status, m.PID)
	}
	return tw.Flush()
}

// cmdUnmount stops mounts matching an ID, location or scope name/ID; location
// matching ignores trailing slashes and scope matching is case-insensitive.
func cmdUnmount(args []string, stdout, stderr io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: skyfilesd unmount <id|location|scope>")
	}
	key := strings.TrimSpace(args[0])
	if key == "" {
		return fmt.Errorf("mount id, location or scope is required")
	}
	var list []model.MountRecord
	if err := callDaemon("mounts.list", nil, &list); err != nil {
		return err
	}
	trimLoc := func(s string) string { return strings.TrimRight(s, "/") }
	var matches []model.MountRecord
	for _, m := range list {
		if m.ID == key || m.Location == key || trimLoc(m.Location) == trimLoc(key) {
			matches = []model.MountRecord{m}
			break
		}
	}
	if len(matches) == 0 {
		for _, m := range list {
			if strings.EqualFold(m.ScopeName, key) || strings.EqualFold(m.Scope, key) {
				matches = append(matches, m)
			}
		}
	}
	if len(matches) == 0 {
		return fmt.Errorf("%w: no active mount matches %q", model.ErrNotFound, key)
	}
	for _, m := range matches {
		if err := callDaemon("mounts.unmount", map[string]any{"id": m.ID}, nil); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "unmounted %s (%s, %s)\n", m.ScopeName, m.Mode, m.Location)
	}
	return nil
}
