// Command skyfilesd is the SkyFiles background daemon and its command-line
// client. All daemon access goes through the local authenticated HTTP API.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/daemon"
	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/mount"
	"github.com/fried0onion/SkyFiles/internal/ops"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

const commandTimeout = 5 * time.Minute

// main runs the CLI entrypoint, printing errors to stderr and exiting non-zero
// on failure while treating flag.ErrHelp as a clean exit.
func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "skyfilesd:", err)
		os.Exit(1)
	}
}

// run dispatches a CLI command line to its handler, writing human-readable
// output to stdout and diagnostics/usage errors to stderr.
func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stdout)
		return nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "help", "-h", "--help":
		printUsage(stdout)
		return nil
	case "version", "-v", "--version":
		fmt.Fprintf(stdout, "skyfilesd %s\n", model.AppVersion)
		return nil
	case "serve":
		return runServe(rest, stdout, stderr)
	case "start":
		return cmdStart(rest, stdout, stderr)
	case "stop":
		return cmdStop(rest, stdout, stderr)
	case "status":
		return cmdStatus(rest, stdout, stderr)
	case "accounts":
		return cmdAccounts(rest, stdout, stderr)
	case "oauth":
		return cmdOAuth(rest, stdout, stderr)
	case "ls":
		return cmdLS(rest, stdout, stderr)
	case "stat":
		return cmdStat(rest, stdout, stderr)
	case "search":
		return cmdSearch(rest, stdout, stderr)
	case "cat":
		return cmdCat(rest, stdout, stderr)
	case "get":
		return cmdGet(rest, stdout, stderr)
	case "put":
		return cmdPut(rest, stdout, stderr)
	case "mkdir":
		return cmdMkdir(rest, stdout, stderr)
	case "rm":
		return cmdRm(rest, stdout, stderr)
	case "mv":
		return cmdMv(rest, stdout, stderr)
	case "cp":
		return cmdCp(rest, stdout, stderr)
	case "thumb":
		return cmdThumb(rest, stdout, stderr)
	case "mount":
		return cmdMount(rest, stdout, stderr)
	case "mount-all":
		return cmdMountAll(rest, stdout, stderr)
	case "mounts":
		return cmdMounts(rest, stdout, stderr)
	case "unmount":
		return cmdUnmount(rest, stdout, stderr)
	case "transfers":
		return cmdTransfers(rest, stdout, stderr)
	case "uninstall":
		return cmdUninstall(rest, stdout, stderr)
	default:
		return fmt.Errorf("unknown command %q (run 'skyfilesd help')", cmd)
	}
}

// printUsage writes the command reference for skyfilesd to w.
func printUsage(w io.Writer) {
	fmt.Fprintf(w, `SkyFiles daemon and CLI (%s)

Usage: skyfilesd <command> [arguments]

Daemon lifecycle:
  serve                       Run the daemon in the foreground
  start                       Start the daemon in the background (if needed)
  stop                        Stop the running daemon
  status                      Show daemon version, uptime, accounts and mounts

Accounts:
  accounts providers          List providers and their configuration fields
  accounts list               List configured accounts
  accounts add <provider> [--name NAME] [--alias ALIAS]
              [--set key=value ...] [--secret key=value ...] [--secret-env key=ENV ...]
  accounts remove <id|name>   Remove an account
  oauth <provider> --client-id ID [--client-secret SECRET | --client-secret-env ENV] [--name NAME]
                              Sign in with Google Drive, Dropbox or OneDrive

Files:
  ls [path]                   List a directory (default "/")
  stat <path>                 Show metadata for a remote entry
  search <query> [path]       Search files under path
  cat <path>                  Write file contents to stdout
  get <remote> <local>        Download a file ("-" for stdout)
  put <local> <remote> [--no-overwrite]
                              Upload a local file ("-" for stdin)
  mkdir <path>                Create a directory
  rm <path>                   Delete a file or directory
  mv <src> <dst>              Move or rename an entry
  cp <src> <dst>              Copy an entry
  thumb <remote> <local>      Download a thumbnail ("-" for stdout)

Mounts:
  mount [scope] [--scope scope] [--mode auto|fuse|webdav] [--target path]
  mount-all [--mode ...] [--target path]
  mounts                      List active mounts
  unmount <id|location|scope> Unmount a drive or WebDAV server

Transfers:
  transfers [list|summary|clear-history]
                              Show active/historical transfers and bandwidth

Data lifecycle:
  uninstall [--mode everything|keep-settings|keep-data] [--force] [--yes]
                              Show or perform cleanup of local data and OS integration
`, model.AppVersion)
}

// currentLayout resolves the paths.Layout for this process from the
// environment (defaulting to the platform data root).
func currentLayout() paths.Layout {
	return paths.New("")
}

// connect discovers the running daemon or starts one in the background, using
// a bounded startup timeout.
func connect() (*daemon.Client, model.DaemonInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, info, err := daemon.EnsureRunning(ctx, currentLayout(), "")
	if err != nil {
		return nil, model.DaemonInfo{}, err
	}
	return client, info, nil
}

// callDaemon ensures a daemon is running and invokes one method with the
// standard CLI command timeout, decoding the result into out when non-nil.
func callDaemon(method string, args any, out any) error {
	client, _, err := connect()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	return client.Call(ctx, method, args, out)
}

// runServe runs the daemon in the foreground, initializes the config store,
// engine, mount manager and HTTP server, and waits for SIGINT/SIGTERM before
// performing a bounded graceful shutdown.
func runServe(_ []string, stdout, stderr io.Writer) error {
	layout := currentLayout()
	if err := paths.Ensure(layout); err != nil {
		return fmt.Errorf("prepare data directory: %w", err)
	}
	// Best-effort debug logging: Init failures fall back to stderr and must
	// never abort startup. Server.Stop also closes the log on shutdown.
	_ = debuglog.Init(layout)
	defer func() { _ = debuglog.Close() }()
	debuglog.Infof("app", "skyfilesd serve starting dataRoot=%s debug=%t", layout.Root, debuglog.Enabled())
	if _, info, err := daemon.Discover(layout); err == nil {
		fmt.Fprintf(stdout, "skyfilesd already running at %s\n", info.URL)
		return nil
	}
	store, err := config.Open(layout)
	if err != nil {
		return fmt.Errorf("open config: %w", err)
	}
	engine, err := ops.New(store)
	if err != nil {
		return fmt.Errorf("init engine: %w", err)
	}
	mm := mount.NewManager(engine)
	srv := daemon.NewServer(engine, mm, layout)
	info, err := srv.Start()
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = mm.Shutdown(ctx)
		cancel()
		_ = engine.Close()
		return fmt.Errorf("start daemon: %w", err)
	}
	fmt.Fprintf(stdout, "skyfilesd listening on %s (pid %d)\n", info.URL, info.PID)

	// Mounted by default: restore saved mount configurations (or create
	// the unified "All clouds" mount on a fresh install) without making
	// the user mount anything by hand. Runs after listening so a slow
	// FUSE start never delays the daemon socket.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		mm.EnsureDefaultMounts(ctx)
	}()

	sigc := make(chan os.Signal, 2)
	signal.Notify(sigc, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigc)
	select {
	case sig := <-sigc:
		fmt.Fprintf(stderr, "skyfilesd: received %s, shutting down\n", sig)
	case <-srv.Done():
		// Shutdown was requested over the API (daemon.shutdown): the
		// server has already stopped itself, so exit the process too
		// instead of lingering as a stopped daemon holding its log.
		fmt.Fprintf(stderr, "skyfilesd: stopped via daemon.shutdown, exiting\n")
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := srv.Stop(ctx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

// cmdStart ensures the background daemon is running and reports its address
// and PID (starting it via EnsureRunning when necessary).
func cmdStart(_ []string, stdout, stderr io.Writer) error {
	_, info, err := connect()
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "skyfilesd running at %s (pid %d)\n", info.URL, info.PID)
	return nil
}

// cmdStop asks a running daemon to shut down and waits for it to stop,
// printing a friendly message when no daemon is running.
func cmdStop(_ []string, stdout, stderr io.Writer) error {
	layout := currentLayout()
	if _, _, err := daemon.Discover(layout); err != nil {
		fmt.Fprintln(stdout, "skyfilesd is not running")
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := daemon.Stop(ctx, layout); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "skyfilesd stopped")
	return nil
}
