package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"marketplace/internal/config"
	"marketplace/internal/control"
)

// Set via ldflags at build time: -X main.Version=1.0.0 -X main.BuildTime=...
var (
	Version   = "dev"
	BuildTime = "unknown"
)

var versionText = ""

func init() {
	if Version != "dev" {
		versionText = Version + " (" + BuildTime + ")"
	} else {
		exe, _ := os.Executable()
		dir := filepath.Dir(exe)
		// #nosec G304 -- VERSION is read from the current executable directory, not from user input.
		if b, err := os.ReadFile(filepath.Join(dir, "VERSION")); err == nil {
			versionText = strings.TrimSpace(string(b))
		} else {
			versionText = "dev"
		}
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "-version" {
		fmt.Println("marketplace " + versionText)
		os.Exit(0)
	}

	cfg, err := config.LoadMarketplaceConfig()
	if err != nil {
		log.Fatalf("load marketplace config: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	server, err := control.NewMarketplaceServer(cfg)
	if err != nil {
		log.Fatalf("create marketplace: %v", err)
	}
	log.Printf("marketplace listening on %s", cfg.ListenAddr)
	if err := server.RunMarketplace(ctx, cfg.WebRoot); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("marketplace exited: %v", err)
	}
}
