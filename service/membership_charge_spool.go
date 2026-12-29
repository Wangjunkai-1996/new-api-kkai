package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// The backend runs in the shared, persistent /data working directory. Only
// confirmed charges that could not reach either SQL write are stored here.
const membershipChargeDir = ".kkai-membership-charges"

func (r *membershipChargeRetry) enqueue(ctx context.Context) error {
	id := r.Charge.Quote.RequestID
	return EnqueueKKAIOutboxEvent(ctx, model.DB, membershipPostpaidTopic+":"+id, membershipPostpaidTopic, id, time.Time{}, r)
}

// A total storage outage must not turn a known WS charge into an unbilled
// request. Keep only the existing retry payload, never the request context.
// Hand off to the ordinary idempotent recovery path as soon as either store
// returns. A hard process loss while both stores are down is unrecoverable.
func (r *membershipChargeRetry) awaitReceipt(done func()) {
	for delay := time.Second; ; delay = min(delay*2, 30*time.Second) {
		time.Sleep(delay)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := r.enqueue(ctx)
		cancel()
		if err == nil || r.persist() == nil {
			common.SysLog("membership charge recovery receipt saved: request=" + r.Charge.Quote.RequestID)
			done()
			return
		}
	}
}

func chargeDirectory() (*os.File, error) {
	stat, err := os.Lstat(membershipChargeDir)
	if err != nil {
		return nil, err
	}
	if !stat.IsDir() || stat.Mode().Perm()&0077 != 0 {
		return nil, errors.New("membership charge directory must be private")
	}
	return os.Open(membershipChargeDir)
}

func (r *membershipChargeRetry) persist() error {
	body, err := common.Marshal(r)
	if err != nil {
		return err
	}
	if err = os.Mkdir(membershipChargeDir, 0700); err == nil {
		parent, openErr := os.Open(".")
		if openErr != nil {
			return openErr
		}
		err = parent.Sync()
		parent.Close()
		if err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return err
	}
	dir, err := chargeDirectory()
	if err != nil {
		return err
	}
	defer dir.Close()
	tmp, err := os.CreateTemp(membershipChargeDir, ".writing-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(body); err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	name := fmt.Sprintf("%x.json", sha256.Sum256(body))
	if err = os.Rename(tmp.Name(), filepath.Join(membershipChargeDir, name)); err != nil {
		return err
	}
	return dir.Sync()
}

// The existing leader's outbox cycle hands these back to SQL in small batches.
// A crash after enqueue and before unlink is safe: both the event key and the
// settled ledger are unique per request.
func restoreMembershipCharges(parent context.Context) error {
	dir, err := chargeDirectory()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	var failures []error
	for restored := 0; restored < defaultKKAIOutboxBatchLimit; {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		entries, err := dir.ReadDir(defaultKKAIOutboxBatchLimit)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			path := filepath.Join(membershipChargeDir, entry.Name())
			data, err := os.ReadFile(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			var r membershipChargeRetry
			if entry.Name() != fmt.Sprintf("%x.json", sha256.Sum256(data)) || common.Unmarshal(data, &r) != nil || r.RequestHash == "" || r.Charge.Quote.RequestID == "" {
				failures = append(failures, errors.New("invalid membership charge file retained"))
				continue
			}
			if err := r.enqueue(ctx); err != nil {
				return errors.Join(append(failures, err)...)
			}
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			restored++
			if restored >= defaultKKAIOutboxBatchLimit {
				break
			}
		}
	}
	return errors.Join(failures...)
}
