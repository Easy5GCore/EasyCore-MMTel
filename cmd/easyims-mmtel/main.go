// Command easyims-mmtel serves MMTel supplementary services: Ut (XCAP)
// for phones, and the per-call decisions kamailio-tas asks for.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Easy5GCore/EasyCore-MMTel/daemon"
)

// version and commit are set at build time:
// -ldflags "-X main.version=<tag> -X main.commit=<commit>".
var (
	version = "dev"
	commit  = "unknown"
)

// versionLine is what -version prints: the tag, the commit and the
// configuration schema this build reads.
func versionLine() string {
	return fmt.Sprintf("easyims-mmtel %s %s schema %d", version, commit, daemon.Schema)
}

func main() {
	cfgPath := flag.String("config", daemon.DefaultPath, "configuration file")
	check := flag.Bool("check", false, "validate the configuration and exit")
	showVersion := flag.Bool("version", false, "print the version, the commit and the configuration schema, and exit")
	flag.BoolVar(showVersion, "v", false, "the same as -version")
	hook := flag.String("vm-hook", "", "run a voicemail hook for the voicemail Asterisk with this hook configuration (easyims-hook.conf): notify, pin-check, pin-valid or pin-set and their arguments")
	flag.Parse()
	if *hook != "" {
		os.Exit(daemon.Hook(*hook, flag.Args(), os.Stdout))
	}
	if *showVersion {
		fmt.Println(versionLine())
		return
	}
	daemon.Version, daemon.Commit = version, commit
	cfg, err := daemon.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "easyims-mmtel:", err)
		os.Exit(2)
	}
	if *check {
		fmt.Println("configuration OK")
		return
	}
	level := slog.LevelInfo
	if cfg.Log.Level == "debug" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log.Info("starting", "version", version, "commit", commit, "schema", daemon.Schema, "ut", cfg.Ut.Enabled, "control", cfg.Control)
	if err := daemon.Run(ctx, cfg, log); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1)
	}
}
