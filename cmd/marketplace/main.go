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

var versionText = ""

func init() {
	exe, _ := os.Executable()
	dir := filepath.Dir(exe)
	if b, err := os.ReadFile(filepath.Join(dir, "VERSION")); err == nil {
		versionText = strings.TrimSpace(string(b))
	} else {
		versionText = "dev"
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
