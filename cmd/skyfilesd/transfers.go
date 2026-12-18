package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
)

// cmdTransfers dispatches the transfers subcommands: list (default), summary
// and clear-history.
func cmdTransfers(args []string, stdout, stderr io.Writer) error {
	sub := "list"
	rest := args
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		sub, rest = rest[0], rest[1:]
	}
	switch sub {
	case "list", "ls":
		fs := newFlagSet("transfers list", stderr)
		limit := fs.Int("limit", 50, "maximum entries")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		var list []model.TransferRecord
		if err := callDaemon("transfers.list", map[string]any{"limit": *limit}, &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(stdout, "No transfers recorded.")
			return nil
		}
		fmt.Fprintf(stdout, "%-4s %-8s %-22s %-10s %-11s %-9s %s\n", "KIND", "ID", "NAME", "PROGRESS", "SPEED", "STATUS", "INFO")
		for _, t := range list {
			prog := humanSize(t.TransferredBytes)
			if t.TotalBytes > 0 {
				prog += "/" + humanSize(t.TotalBytes)
			}
			info := t.Protocol
			if t.Verified {
				info = "verified"
				if t.Verification != "" {
					info += " (" + t.Verification + ")"
				}
			}
			if t.Error != "" {
				info = t.Error
			}
			fmt.Fprintf(stdout, "%-4s %-8s %-22s %-10s %-11s %-9s %s\n",
				t.Kind, shortID(t.ID), truncate(t.Name, 22), prog, humanRate(t.BytesPerSecond), t.Status, info)
		}
	case "summary":
		var s model.TransferSummary
		if err := callDaemon("transfers.summary", nil, &s); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Active: %d (%d uploads, %d downloads)\n", s.ActiveCount, s.ActiveUploads, s.ActiveDownloads)
		fmt.Fprintf(stdout, "Bandwidth: ↑ %s  ↓ %s\n", humanRate(s.UploadBytesPerSec), humanRate(s.DownloadBytesPerSec))
		fmt.Fprintf(stdout, "History: %d completed, %d failed\n", s.CompletedCount, s.FailedCount)
	case "clear-history":
		if err := callDaemon("transfers.clearHistory", nil, nil); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Transfer history cleared.")
	default:
		return fmt.Errorf("usage: skyfilesd transfers [list|summary|clear-history]")
	}
	return nil
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[len(id)-8:]
	}
	return id
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "…"
}

func humanRate(bps float64) string {
	if bps <= 0 {
		return "-"
	}
	return humanSize(int64(bps)) + "/s"
}

var _ = time.Now
