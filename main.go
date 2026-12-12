package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/Coop25/eve-threat-server/internal/app"
	"github.com/Coop25/eve-threat-server/internal/config"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, cfg, version, app.Options{}); err != nil {
		log.Fatalf("run: %v", err)
	}
}
