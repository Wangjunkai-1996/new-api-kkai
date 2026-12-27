//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly)

package service

import (
	"context"
	"os"
)

func lockCashoutStore(context.Context, *os.File, bool) error {
	return ErrCashoutAssetUnavailable
}
