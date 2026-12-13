package main

import (
	"context"
	"encoding/json"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"shiphub/internal/backup"
	"shiphub/internal/config"
	"shiphub/internal/db"
	"shiphub/internal/storage"
)

func runBackup() error {
	env, err := config.LoadEnv()
	if err != nil {
		return err
	}
	settings, err := config.Open(env.ConfigPath, env.LocalCacheMaxMB, nil, nil)
	if err != nil {
		return err
	}
	stores, err := storage.NewManager(env.DataDir)
	if err != nil {
		return err
	}
	parent, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	service := &backup.Service{
		Directory: filepath.Join(env.DataDir, "backups"), Passphrase: env.BackupPassphrase, Remote: env.BackupProvider,
		Config: settings.Get, YAML: func() (string, string) {
			if err := settings.Reload(); err != nil {
				return "", err.Error()
			}
			return settings.YAML()
		}, Storage: stores,
		Snapshot: func(ctx context.Context, output string) error {
			return db.SnapshotFile(ctx, filepath.Join(env.DataDir, "shiphub.db"), output)
		},
	}
	result, err := service.Create(ctx)
	if result.Filename != "" {
		_ = json.NewEncoder(os.Stdout).Encode(result)
	}
	return err
}
