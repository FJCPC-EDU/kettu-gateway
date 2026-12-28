// Command kettugw is the thin Kettu Gateway entry point: it redirects
// Magpie's data directory into Kettu's plugin data folder, starts the
// vendored Magpie gateway.Server, mounts gui.Handler in process for the
// bridge's http.request, and speaks line-delimited JSON-RPC 2.0 on
// stdin/stdout (bridge contract v1, see internal/kettubridge).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/yetone/magpie/gateway/internal/kettubridge"
	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/gui"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"

	// Register Magpie's built-in plugins with the plugin runtime (groups,
	// redact, routing, tools, usage, ...) as the magpie binary does.
	_ "github.com/yetone/magpie/plugins/all"
)

// Version is set at build time via -ldflags="-X main.Version=...".
var Version = "dev"

func main() {
	os.Exit(run())
}

func run() int {
	defaultData := os.Getenv("KETTU_GATEWAY_DATA")
	if defaultData == "" {
		defaultData = "."
	}
	dataFlag := flag.String("data", defaultData, "Kettu Gateway data directory (default $KETTU_GATEWAY_DATA or .)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(Version)
		return 0
	}

	dataDir, err := filepath.Abs(*dataFlag)
	if err != nil {
		log.Printf("[kettugw] resolve data dir: %v", err)
		return 1
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		log.Printf("[kettugw] create data dir: %v", err)
		return 1
	}
	// Redirect Magpie's own folders into the Kettu data directory using the
	// upstream environment hooks (internal/appdir): Config() becomes
	// <data>/magpie, Cache() <data>/cache, and state follows XDG_STATE_HOME.
	// This must happen before anything reads appdir/settings.
	if err := redirectMagpieDirs(dataDir); err != nil {
		log.Printf("[kettugw] redirect Magpie data dir: %v", err)
		return 1
	}

	// Kettu Gateway defaults: port 18425 when unset, and the local lookup
	// model off by default. Explicit user choices (an existing port, a local
	// model the user turned on or off) are kept.
	applyKettuDefaults()

	gateway.Version = Version
	gateway.Serves = "serve"
	gateway.Window = true
	gui.Version = Version

	gw := gateway.New()
	win := kettubridge.Windows{}
	handler := gui.Handler(win, gw)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runner := newGatewayRunner(ctx, win, gw)
	handler = gatewayRestartHandler(handler, runner)

	bridge, err := kettubridge.New(kettubridge.Options{
		DataDir:      dataDir,
		Handler:      handler,
		ListenerAddr: runner.Addr,
		Version:      Version,
	})
	if err != nil {
		log.Printf("[kettugw] bridge init failed: %v", err)
		runner.Stop(15 * time.Second)
		return 1
	}

	// Keep Magpie's model catalog and usage reads warm in the background, as
	// the desktop app does at start-up (without the desktop window).
	go func() {
		catalog.Seed()
		if catalog.Source() == "" {
			syncCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if err := catalog.Sync(syncCtx); err != nil {
				log.Printf("[kettugw] catalog sync: %v", err)
			}
			cancel()
		}
		go catalog.KeepFresh()
		provider.FetchNewAtStart(20 * time.Second)
	}()
	go usage.ReadAhead()

	serveErr := bridge.Serve(ctx, os.Stdin, os.Stdout)
	stop()
	if !runner.Stop(15 * time.Second) {
		log.Printf("[kettugw] gateway shutdown timed out")
	}
	if serveErr != nil && !errors.Is(serveErr, context.Canceled) {
		log.Printf("[kettugw] rpc serve: %v", serveErr)
		return 1
	}
	return 0
}

// applyKettuDefaults seeds Kettu Gateway's own defaults into Magpie's
// settings. It runs once after redirectMagpieDirs, before anything reads
// settings:
//
//   - Default port stays 18425: seed it only when no port has been chosen
//     yet (and MAGPIE_ADDR does not set the address); an explicit port is kept.
//   - The local masking model lookup ("Find with a local model") is off by
//     default. Magpie ships it implicitly on (RedactModel false, Off false,
//     Auto false and no model name), and in that state the toggle looks on
//     while nothing is downloaded until a request hits masking. Writing
//     RedactModelOff makes old configs without the field off, while an
//     explicit on (RedactModel true) or off (RedactModelOff true) stays.
func applyKettuDefaults() {
	s, err := settings.LoadChecked()
	if err != nil {
		log.Printf("[kettugw] Magpie settings unreadable, leaving defaults alone: %v", err)
		return
	}
	changed := false
	if os.Getenv("MAGPIE_ADDR") == "" && s.Port == 0 {
		s.Port = kettubridge.DefaultPort
		changed = true
	}
	if !s.RedactModel && !s.RedactModelOff {
		// RedactModel stays false; RedactModelOff records the new default
		// (including configs that still carry only RedactModelAuto).
		s.RedactModelOff = true
		changed = true
	}
	if !changed {
		return
	}
	if err := settings.Save(s); err != nil {
		log.Printf("[kettugw] seed Kettu Gateway defaults: %v", err)
	}
}

// redirectMagpieDirs points Magpie's appdir (internal/appdir) at dataDir via
// the environment variables it reads; no upstream file is changed.
func redirectMagpieDirs(dataDir string) error {
	for _, kv := range [][2]string{
		{"XDG_CONFIG_HOME", dataDir}, // appdir.Config() -> <dataDir>/magpie
		{"XDG_CACHE_HOME", dataDir},  // appdir.Cache()  -> <dataDir>/cache
		{"XDG_STATE_HOME", dataDir},  // appdir.Logs()/state on Unix
	} {
		if err := os.Setenv(kv[0], kv[1]); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(settings.Dir(), 0o700); err != nil {
		return err
	}
	return nil
}
