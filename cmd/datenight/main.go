// Command datenight serves the game.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/voidgrid/datenight/internal/auth"
	"github.com/voidgrid/datenight/internal/config"
	"github.com/voidgrid/datenight/internal/game"
	"github.com/voidgrid/datenight/internal/media"
	"github.com/voidgrid/datenight/internal/store"
	"github.com/voidgrid/datenight/internal/web"
)

// All of these are relative to the folder the program is started in.
const (
	configPath = "config.yaml"
	dataPath   = "data/games.db"
	imagesPath = "static/images"
)

var version = "dev"

func main() {
	run := serve
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			run = healthcheck
		case "version":
			fmt.Println(version)
			return
		default:
			fmt.Fprintln(os.Stderr, "usage: datenight [healthcheck | version]")
			os.Exit(2)
		}
	}
	if err := run(); err != nil {
		slog.Error("datenight stopped", "err", err)
		os.Exit(1)
	}
}

// dice is safe to use from several requests at once.
type dice struct{}

func (dice) IntN(n int) int { return rand.IntN(n) } //nolint:gosec // G404: only picks turns and actions

func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	c, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("%s: %w", configPath, err)
	}
	if c.AppSecretKey == "" || c.AppSecretKey == "CHANGE_ME" {
		slog.Warn("app_secret_key is not set: anyone could forge a session, or sessions end at each restart")
	}
	images, err := media.Open(imagesPath, slices.Collect(maps.Keys(c.Actions)))
	if err != nil {
		return err
	}
	games, err := store.Open(ctx, dataPath)
	if err != nil {
		return fmt.Errorf("%s: %w (is the folder writable for user %d?)", dataPath, err, os.Getuid())
	}
	defer func() { _ = games.Close() }()

	signer := auth.NewSigner(c.AppSecretKey, c.Server.SecureCookies)
	site := &web.Server{
		Store: games, Signer: signer, Images: images,
		Rules: &game.Rules{Actions: c.Actions, Progression: c.Progression, Media: images, Rand: dice{}},
	}
	if c.OIDC.Enabled {
		site.OIDC = auth.NewOIDC(c.OIDC, c.Server.PublicURL, signer)
	}
	handler, err := site.Handler()
	if err != nil {
		return err
	}

	server := &http.Server{
		Addr: net.JoinHostPort(c.Server.Host, strconv.Itoa(c.Server.Port)), Handler: handler,
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
	}
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	slog.Info("datenight started", "version", version, "address", server.Addr, "login", c.OIDC.Enabled, "media", images.Count())
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	ending, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ending); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

// healthcheck asks the running server if it is up. The image has no shell or curl to do it with.
func healthcheck() error {
	c, err := config.Load(configPath)
	if err != nil {
		return err
	}
	host := c.Server.Host
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 2 * time.Second}
	r, err := client.Get("http://" + net.JoinHostPort(host, strconv.Itoa(c.Server.Port)) + "/healthz")
	if err != nil {
		return err
	}
	defer func() { _ = r.Body.Close() }()
	if r.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", r.StatusCode)
	}
	return nil
}
