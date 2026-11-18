package app

import (
	"errors"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

const maxLogFileBytes = 10 << 20

// configureLogging installs file-backed slog and standard-library logging so
// diagnostics never write over Bubble Tea's alternate-screen interface.
func configureLogging() (func() error, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return configureLoggingAt(filepath.Join(home, ".coder", "logs", "coder.log"))
}

func configureLoggingAt(path string) (func() error, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}

	if info, err := os.Stat(path); err == nil && info.Size() >= maxLogFileBytes {
		backup := path + ".1"
		_ = os.Remove(backup)
		if err := os.Rename(path, backup); err != nil {
			return nil, err
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, err
	}

	previousSlog := slog.Default()
	previousWriter := log.Writer()
	previousFlags := log.Flags()
	previousPrefix := log.Prefix()

	slog.SetDefault(slog.New(slog.NewTextHandler(file, &slog.HandlerOptions{Level: slog.LevelInfo})))
	log.SetOutput(file)
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	var once sync.Once
	var closeErr error
	restore := func() error {
		once.Do(func() {
			slog.SetDefault(previousSlog)
			log.SetOutput(previousWriter)
			log.SetFlags(previousFlags)
			log.SetPrefix(previousPrefix)
			if err := file.Sync(); err != nil {
				closeErr = err
			}
			if err := file.Close(); err != nil && closeErr == nil {
				closeErr = err
			}
		})
		return closeErr
	}
	return restore, nil
}
