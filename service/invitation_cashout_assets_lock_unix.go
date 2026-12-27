//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package service

import (
	"context"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func lockCashoutStore(ctx context.Context, f *os.File, write bool) error {
	mode := unix.LOCK_SH
	if write {
		mode = unix.LOCK_EX
	}
	timer := time.NewTicker(20 * time.Millisecond)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := unix.Flock(int(f.Fd()), mode|unix.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, unix.EINTR) && !errors.Is(err, unix.EWOULDBLOCK) {
			return ErrCashoutAssetUnavailable
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
}
