package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	systemsettings "github.com/gsoultan/panmail/internal/system_settings"
	"github.com/gsoultan/panmail/internal/update"
)

// newUpdateChecker builds the gateway's release checker. The update mode is
// read from the settings provider at each check, so switching between manual
// and automatic on the settings page applies from the next one without a
// restart.
func newUpdateChecker(enabled bool, interval time.Duration, methodFlag string, settings *systemsettings.Provider) *update.Checker {
	method, err := update.ParseMethod(methodFlag)
	if err != nil {
		slog.Warn("ignoring --install-method", "error", err)
	}
	if method == update.MethodUnknown {
		method = update.Detect(update.HostEnvironment())
	}
	return &update.Checker{
		GitHub:      update.NewGitHub("panmail/" + Version),
		Current:     Version,
		Method:      method,
		Enabled:     enabled,
		Interval:    interval,
		RequestPath: update.DefaultRequestPath,
		StatusPath:  update.DefaultStatusPath,
		Mode: func(ctx context.Context) update.Mode {
			s, _ := settings.Get(ctx)
			if s == nil {
				return update.ModeManual
			}
			return update.ParseMode(s.UpdateMode)
		},
	}
}

// handleSelfUpdateCommand installs a newer release.
//
//	panmail self-update                     # check and print what is available
//	panmail self-update --version 2.2.7     # install that release
//	panmail self-update --latest            # install the latest release
//	panmail self-update --request <file>    # what panmail-update.service runs
//
// It needs root for a package install, which is why the console does not run
// it itself but asks panmail-update.service to.
func handleSelfUpdateCommand() {
	fs := flag.NewFlagSet("self-update", flag.ExitOnError)
	versionFlag := fs.String("version", "", "Release to install, e.g. 2.2.7")
	latestFlag := fs.Bool("latest", false, "Install the latest release")
	requestFlag := fs.String("request", "", "Read the version to install from this request file (used by panmail-update.service)")
	statusFlag := fs.String("status", "", "Write progress to this file for the console to show")
	methodFlag := fs.String("install-method", "auto", "How this copy was installed (auto, deb, rpm, binary)")
	_ = fs.Parse(os.Args[2:])

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	method, err := update.ParseMethod(*methodFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "self-update:", err)
		os.Exit(2)
	}
	if method == update.MethodUnknown {
		method = update.Detect(update.HostEnvironment())
	}
	gh := update.NewGitHub("panmail/" + Version)

	target, requestedBy := *versionFlag, "command line"
	switch {
	case *requestFlag != "":
		req, err := update.ReadRequest(*requestFlag)
		if err != nil {
			fmt.Fprintln(os.Stderr, "self-update: read the request:", err)
			_ = update.WriteStatus(*statusFlag, update.Status{State: update.StateFailed, Message: "Could not read the update request: " + err.Error()})
			os.Exit(1)
		}
		target, requestedBy = req.Version, req.RequestedBy
		if req.Automatic {
			requestedBy = "automatic update"
		}
	case *latestFlag:
		rel, err := gh.Latest(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "self-update:", err)
			os.Exit(1)
		}
		target = rel.Version.String()
	case target == "":
		rel, err := gh.Latest(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "self-update:", err)
			os.Exit(1)
		}
		cur, cerr := update.ParseVersion(Version)
		fmt.Printf("Installed: %s (%s)\nLatest:    %s  %s\n", Version, method, rel.Version, rel.URL)
		if cerr == nil && update.Newer(cur, rel.Version) {
			fmt.Printf("\nInstall it with:\n  sudo panmail self-update --version %s\n", rel.Version)
		} else {
			fmt.Println("\nThis is the latest release.")
		}
		return
	}

	exe, _ := os.Executable()
	in := &update.Installer{
		GitHub:     gh,
		Method:     method,
		Current:    Version,
		StatusPath: *statusFlag,
		BinaryPath: exe,
	}
	if err := in.Apply(ctx, target, requestedBy); err != nil {
		fmt.Fprintln(os.Stderr, "self-update:", err)
		os.Exit(1)
	}
	fmt.Printf("Updated Panmail %s -> %s\n", Version, target)
}
