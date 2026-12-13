package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"shiphub/internal/backup"
	"shiphub/internal/config"
	"shiphub/internal/github"
	"shiphub/internal/server"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := runCommand(log, os.Args[1:]); err != nil {
		log.Error("shiphub stopped", "error", err)
		os.Exit(1)
	}
}

func runCommand(log *slog.Logger, args []string) error {
	if len(args) == 0 {
		return run(log)
	}
	switch args[0] {
	case "backup":
		if len(args) != 1 {
			return errors.New("usage: shiphub backup")
		}
		return runBackup()
	case "decrypt-backup":
		if len(args) != 3 {
			return errors.New("usage: shiphub decrypt-backup <encrypted-archive> <output.tar.gz>")
		}
		return backup.DecryptFile(args[1], args[2], os.Getenv("BACKUP_PASSPHRASE"))
	default:
		return errors.New("expected backup or decrypt-backup")
	}
}

func run(log *slog.Logger) error {
	env, err := config.LoadEnv()
	if err != nil {
		return err
	}
	if !env.Dev {
		gin.SetMode(gin.ReleaseMode)
	}
	gh, err := github.New("", env.GitHubToken)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	app, err := server.Open(ctx, env, log, gh)
	if err != nil {
		return err
	}
	defer app.Close()
	httpServer := &http.Server{Addr: env.Addr, Handler: app.Handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 25 * time.Second, IdleTimeout: 90 * time.Second}
	done := make(chan error, 1)
	go func() { done <- httpServer.ListenAndServe() }()
	log.Info("shiphub listening", "addr", env.Addr)
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := httpServer.Shutdown(shutdown)
		if err != nil {
			_ = httpServer.Close()
		}
		return err
	}
}
