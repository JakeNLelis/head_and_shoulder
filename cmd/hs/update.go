package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/update"
)

func resolvedVersion() string {
	v := version
	if v == "dev" {
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "(devel)" && info.Main.Version != "" {
			v = info.Main.Version
		}
	}
	return v
}

func updateCmd(args []string) {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	checkOnly := fs.Bool("check", false, "check whether a newer release exists without installing")
	force := fs.Bool("force", false, "reinstall even if already on the latest version")
	tag := fs.String("tag", "", "install a specific release tag (e.g. v0.1.2)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: hs update [--check] [--force] [--tag vX.Y.Z]")
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, "Checks GitHub Releases for a newer version of hs, verifies the SHA-256")
		fmt.Fprintln(os.Stderr, "checksum against checksums.txt, and atomically replaces the running binary.")
		fmt.Fprintln(os.Stderr)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}

	cur := resolvedVersion()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	res, err := update.Apply(ctx, update.Options{
		CurrentVersion: cur,
		TargetTag:      *tag,
		CheckOnly:      *checkOnly,
		Force:          *force,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "hs update:", err)
		os.Exit(1)
	}

	if res.UpToDate {
		fmt.Printf("hs is already up to date (%s).\n", res.LatestVersion)
		return
	}
	if *checkOnly {
		fmt.Printf("Update available: %s -> %s\n", res.CurrentVersion, res.LatestVersion)
		if res.ReleaseURL != "" {
			fmt.Println("Release notes:", res.ReleaseURL)
		}
		fmt.Println("Run 'hs update' to install.")
		return
	}
	if res.Updated {
		fmt.Printf("Updated hs: %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.ExecutablePath)
		fmt.Println("SHA-256 verified against checksums.txt.")
	}
}
