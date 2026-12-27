package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const (
	CashoutCollectionQR      = "collection_qr"
	CashoutPayoutProof       = "payout_proof"
	CashoutPayoutRedacted    = "payout_proof_redacted"
	CashoutImageMaxBytes     = 5_000_000
	cashoutRenderedMaxBytes  = 28 << 20
	cashoutEncryptedMaxBytes = 40 << 20
	cashoutProfileLifetime   = 15 * time.Minute
)

var (
	ErrCashoutAssetInvalid     = errors.New("invalid cashout image or profile")
	ErrCashoutAssetConflict    = errors.New("cashout asset conflicts with the current operation")
	ErrCashoutAssetUnavailable = errors.New("cashout evidence storage is unavailable")
	ErrCashoutAssetNotFound    = errors.New("cashout evidence was not found")
	ErrCashoutAssetTooLarge    = errors.New("cashout image exceeds the size limit")

	cashoutAssetID   = regexp.MustCompile(`^ca_[0-9a-f]{64}$`)
	cashoutAssetKey  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,48}$`)
	cashoutAssetPart = regexp.MustCompile(`^[a-zA-Z0-9_:.~-]{1,256}$`)
)

// CashoutAsset is internal data. Callers must explicitly construct the fields
// permitted in each response. There is no JSON projection of this type.
type CashoutAsset struct {
	ID             string    `json:"-"`
	Digest         string    `json:"-"`
	MIME           string    `json:"-"`
	Name           string    `json:"-"`
	MaskedName     string    `json:"-"`
	Channel        string    `json:"-"`
	NoticeVersion  string    `json:"-"`
	ProofID        string    `json:"-"`
	ReceiptVersion int64     `json:"-"`
	ExpiresAt      time.Time `json:"-"`
	Bytes          []byte    `json:"-"`
}

type CashoutRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type cashoutAssetRecord struct {
	ID             string
	Purpose        string
	ActorID        int
	CashoutID      string
	AttemptID      string
	QuoteID        string
	QuoteVersion   int64
	Channel        string
	Name           string
	NoticeVersion  string
	ProofID        string
	ProofDigest    string
	ReceiptVersion int64
	Rects          []CashoutRect
	Digest         string
	RequestDigest  string
	MIME           string
	Bytes          []byte
	CreatedAt      time.Time
	ExpiresAt      time.Time
	Pinned         bool
	PinOperation   string
}

// CashoutAssets keeps immutable encrypted evidence and staged collection
// profiles. The directory must be dedicated to this service and shared by all
// serving instances on a filesystem with working advisory locks and fsync.
type CashoutAssets struct {
	directory string
	keyID     string
	keys      map[string][]byte
	now       func() time.Time
}

func NewCashoutAssets() (*CashoutAssets, error) {
	dir := strings.TrimSpace(os.Getenv("KKAI_CASHOUT_ASSET_DIR"))
	id := strings.TrimSpace(os.Getenv("KKAI_CASHOUT_ASSET_KEY_ID"))
	raw, err := readMountedSecret("KKAI_CASHOUT_ASSET_KEYS")
	if err != nil || dir == "" || !cashoutAssetKey.MatchString(id) {
		return nil, ErrCashoutAssetUnavailable
	}
	encoded := map[string]string{}
	if strings.HasPrefix(strings.TrimSpace(raw), "{") {
		if common.UnmarshalJsonStr(raw, &encoded) != nil {
			return nil, ErrCashoutAssetUnavailable
		}
	} else {
		for part := range strings.SplitSeq(raw, ",") {
			keyID, value, ok := strings.Cut(strings.TrimSpace(part), ":")
			if !ok || encoded[keyID] != "" {
				return nil, ErrCashoutAssetUnavailable
			}
			encoded[keyID] = value
		}
	}
	keys := make(map[string][]byte, len(encoded))
	for keyID, value := range encoded {
		key, err := base64.StdEncoding.DecodeString(value)
		if err != nil || len(key) != 32 || !cashoutAssetKey.MatchString(keyID) {
			return nil, ErrCashoutAssetUnavailable
		}
		keys[keyID] = key
	}
	if len(keys[id]) != 32 {
		return nil, ErrCashoutAssetUnavailable
	}
	s := &CashoutAssets{directory: dir, keyID: id, keys: keys, now: time.Now}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.withRoot(ctx, false, func(*os.Root) error { return nil }); err != nil {
		return nil, ErrCashoutAssetUnavailable
	}
	return s, nil
}

// Assumes the caller has checked the quote, eligibility, and consent before
// uploading. Replays of the same request return its original profile.
func (s *CashoutAssets) SaveProfile(ctx context.Context, actorID int, key, quoteID string, quoteVersion int64, channel, name, noticeVersion string, file io.Reader) (CashoutAsset, error) {
	name = strings.TrimSpace(name)
	if actorID <= 0 || !cashoutAssetPart.MatchString(key) || !cashoutAssetPart.MatchString(quoteID) || quoteVersion <= 0 ||
		(channel != "wechat" && channel != "alipay") || len(noticeVersion) > 64 || strings.TrimSpace(noticeVersion) == "" ||
		!utf8.ValidString(noticeVersion) || strings.IndexFunc(noticeVersion, unicode.IsControl) >= 0 ||
		!utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 {
		return CashoutAsset{}, ErrCashoutAssetInvalid
	}
	letters := 0
	for _, r := range name {
		switch {
		case unicode.IsLetter(r):
			letters++
		case unicode.IsMark(r), r == ' ', r == '·', r == '・', r == '-', r == '\'':
			if letters == 0 {
				return CashoutAsset{}, ErrCashoutAssetInvalid
			}
		default:
			return CashoutAsset{}, ErrCashoutAssetInvalid
		}
	}
	if letters < 2 {
		return CashoutAsset{}, ErrCashoutAssetInvalid
	}
	data, img, _, err := readCashoutImage(file)
	if err != nil {
		return CashoutAsset{}, err
	}
	canvas := cashoutOpaqueCanvas(img)
	if !validCashoutQR(canvas, channel) {
		return CashoutAsset{}, ErrCashoutAssetInvalid
	}
	safe, err := encodeCashoutPNG(canvas)
	if err != nil {
		return CashoutAsset{}, err
	}
	return s.save(ctx, key, cashoutAssetRecord{
		Purpose: CashoutCollectionQR, ActorID: actorID, QuoteID: quoteID, QuoteVersion: quoteVersion, Channel: channel,
		Name: name, NoticeVersion: noticeVersion, Bytes: safe, MIME: "image/png", RequestDigest: cashoutSHA256(data),
		ExpiresAt: s.now().UTC().Add(cashoutProfileLifetime),
	})
}

// PinProfile protects a verified profile before handing its reference to the
// cashout ledger. A caller must keep the pin on unknown application outcomes.
func (s *CashoutAssets) PinProfile(ctx context.Context, actorID int, profileID, quoteID string, quoteVersion int64, channel string, operationKey string) (CashoutAsset, error) {
	if !cashoutAssetPart.MatchString(operationKey) {
		return CashoutAsset{}, ErrCashoutAssetInvalid
	}
	pin := cashoutSHA256([]byte(operationKey))
	var asset CashoutAsset
	err := s.withRoot(ctx, true, func(root *os.Root) error {
		r, err := s.readRecord(root, profileID)
		if err != nil {
			return err
		}
		if r.Purpose != CashoutCollectionQR || r.ActorID != actorID || r.QuoteID != quoteID || r.QuoteVersion != quoteVersion || r.Channel != channel {
			return ErrCashoutAssetNotFound
		}
		if r.Pinned && r.PinOperation != pin {
			return ErrCashoutAssetConflict
		}
		if !r.Pinned {
			if !s.now().Before(r.ExpiresAt) {
				return ErrCashoutAssetNotFound
			}
			r.Pinned, r.PinOperation = true, pin
			if err := s.writeRecord(root, r); err != nil {
				return err
			}
			// A crash can leave a stale draft beside the durable pin. Cleanup
			// only removes the draft and never the pinned object.
			if err := root.Remove(r.ID + ".draft"); err != nil && !errors.Is(err, os.ErrNotExist) {
				return ErrCashoutAssetUnavailable
			}
		}
		asset = r.reference()
		return nil
	})
	return asset, err
}

// SaveProof requires that the caller verified the current qualified operator,
// reported-success stage, cashout ID and payment attempt.
func (s *CashoutAssets) SaveProof(ctx context.Context, actorID int, key, cashoutID, attemptID string, file io.Reader) (CashoutAsset, error) {
	if actorID <= 0 || !cashoutAssetPart.MatchString(key) || !cashoutAssetPart.MatchString(cashoutID) || !cashoutAssetPart.MatchString(attemptID) {
		return CashoutAsset{}, ErrCashoutAssetInvalid
	}
	data, _, mimeType, err := readCashoutImage(file)
	if err != nil {
		return CashoutAsset{}, err
	}
	return s.save(ctx, key, cashoutAssetRecord{
		Purpose: CashoutPayoutProof, ActorID: actorID, CashoutID: cashoutID, AttemptID: attemptID,
		MIME: mimeType, Bytes: data, RequestDigest: cashoutSHA256(data), Pinned: true,
	})
}

func (s *CashoutAssets) Redact(ctx context.Context, actorID int, key, cashoutID, attemptID, proofID string, receiptVersion int64, rects []CashoutRect) (CashoutAsset, error) {
	if actorID <= 0 || !cashoutAssetPart.MatchString(key) || !cashoutAssetPart.MatchString(cashoutID) || !cashoutAssetPart.MatchString(attemptID) ||
		!cashoutAssetID.MatchString(proofID) || receiptVersion <= 0 || len(rects) == 0 || len(rects) > 20 {
		return CashoutAsset{}, ErrCashoutAssetInvalid
	}
	proof, err := s.ReadOriginalProof(ctx, proofID, cashoutID, attemptID)
	if err != nil {
		return CashoutAsset{}, err
	}
	_, img, _, err := readCashoutImageBytes(proof.Bytes, CashoutImageMaxBytes)
	if err != nil {
		return CashoutAsset{}, ErrCashoutAssetUnavailable
	}
	masked, err := redactCashoutPixels(img, rects)
	if err != nil {
		return CashoutAsset{}, err
	}
	parameters, err := common.Marshal(rects)
	if err != nil {
		return CashoutAsset{}, ErrCashoutAssetInvalid
	}
	return s.save(ctx, key, cashoutAssetRecord{
		Purpose: CashoutPayoutRedacted, ActorID: actorID, CashoutID: cashoutID, AttemptID: attemptID,
		ProofID: proofID, ProofDigest: proof.Digest, Rects: rects, ReceiptVersion: receiptVersion,
		MIME: "image/png", Bytes: masked, RequestDigest: cashoutSHA256(parameters), Pinned: true,
	})
}

// Read is a storage boundary. The caller must first verify its present access
// grant and resolve the current evidence ID from Invitations. Proof images use
// normalized pixels so preview and redaction have the same coordinate space.
func (s *CashoutAssets) Read(ctx context.Context, id, purpose, cashoutID, attemptID string, userID int) (CashoutAsset, error) {
	return s.read(ctx, id, purpose, cashoutID, attemptID, userID, false)
}

// ReadOriginalProof is for the separately authorized forensic attachment route.
func (s *CashoutAssets) ReadOriginalProof(ctx context.Context, id, cashoutID, attemptID string) (CashoutAsset, error) {
	return s.read(ctx, id, CashoutPayoutProof, cashoutID, attemptID, 0, true)
}

func (s *CashoutAssets) read(ctx context.Context, id, purpose, cashoutID, attemptID string, userID int, original bool) (CashoutAsset, error) {
	var asset CashoutAsset
	err := s.withRoot(ctx, false, func(root *os.Root) error {
		r, err := s.readRecord(root, id)
		if err != nil {
			return err
		}
		if !r.Pinned || r.Purpose != purpose {
			return ErrCashoutAssetNotFound
		}
		switch purpose {
		case CashoutCollectionQR:
			if userID <= 0 || r.ActorID != userID || cashoutID != "" || attemptID != "" {
				return ErrCashoutAssetNotFound
			}
		case CashoutPayoutProof, CashoutPayoutRedacted:
			if cashoutID == "" || attemptID == "" || r.CashoutID != cashoutID || r.AttemptID != attemptID || userID != 0 {
				return ErrCashoutAssetNotFound
			}
		default:
			return ErrCashoutAssetNotFound
		}
		asset = r.reference()
		asset.Name = r.Name
		asset.Bytes = r.Bytes
		return nil
	})
	if err != nil {
		return CashoutAsset{}, err
	}
	if purpose == CashoutPayoutProof && !original {
		_, img, _, err := readCashoutImageBytes(asset.Bytes, CashoutImageMaxBytes)
		if err != nil {
			return CashoutAsset{}, ErrCashoutAssetUnavailable
		}
		asset.Bytes, err = encodeCashoutPixels(img)
		if err != nil {
			return CashoutAsset{}, err
		}
		asset.MIME = "image/png"
	}
	return asset, nil
}

// CleanupExpired deletes only unpinned collection drafts and abandoned atomic
// writes. Referenced or outcome-unknown evidence requires an explicit retention
// decision coordinated with the authoritative Invitations ledger.
func (s *CashoutAssets) CleanupExpired(ctx context.Context, limit int) (int, error) {
	if limit < 1 || limit > 100 {
		return 0, ErrCashoutAssetInvalid
	}
	var removed int
	err := s.withRoot(ctx, true, func(root *os.Root) error {
		dir, err := root.Open(".")
		if err != nil {
			return ErrCashoutAssetUnavailable
		}
		defer dir.Close()
		now := s.now()
		for removed < limit {
			entries, err := dir.ReadDir(128)
			if err != nil && !errors.Is(err, io.EOF) {
				return ErrCashoutAssetUnavailable
			}
			for _, entry := range entries {
				if err := ctx.Err(); err != nil {
					return err
				}
				name := entry.Name()
				if strings.HasPrefix(name, ".cashout-write-") {
					info, err := entry.Info()
					if err != nil || !cashoutPrivateFile(info) {
						return ErrCashoutAssetUnavailable
					}
					if now.Sub(info.ModTime()) < time.Hour {
						continue
					}
				} else {
					id, ok := strings.CutSuffix(name, ".draft")
					if !ok || !cashoutAssetID.MatchString(id) {
						continue
					}
					r, err := s.readRecord(root, id)
					if err != nil {
						return err
					}
					if !r.Pinned {
						if r.Purpose != CashoutCollectionQR || now.Before(r.ExpiresAt) {
							continue
						}
						if err := s.retireProfile(root, r.ID); err != nil {
							return err
						}
					}
				}
				if err := root.Remove(name); err != nil {
					return ErrCashoutAssetUnavailable
				}
				removed++
				if removed == limit {
					break
				}
			}
			if errors.Is(err, io.EOF) {
				break
			}
		}
		if removed > 0 && dir.Sync() != nil {
			return ErrCashoutAssetUnavailable
		}
		return nil
	})
	return removed, err
}

func (r cashoutAssetRecord) reference() CashoutAsset {
	a := CashoutAsset{
		ID: r.ID, Digest: r.Digest, MIME: r.MIME, Channel: r.Channel, NoticeVersion: r.NoticeVersion, ProofID: r.ProofID,
		ReceiptVersion: r.ReceiptVersion, ExpiresAt: r.ExpiresAt,
	}
	if r.Name != "" {
		first, _ := utf8.DecodeRuneInString(r.Name)
		a.MaskedName = string(first) + "*"
	}
	return a
}

func (s *CashoutAssets) save(ctx context.Context, key string, r cashoutAssetRecord) (CashoutAsset, error) {
	// Shape the immutable name with the same identity on every retry, including
	// after a key rotation. The idempotency key is expected to be random.
	scope, err := common.Marshal([]any{r.ActorID, r.Purpose, r.CashoutID, key})
	if err != nil {
		return CashoutAsset{}, ErrCashoutAssetUnavailable
	}
	r.ID = "ca_" + cashoutSHA256(scope)
	r.Digest = cashoutSHA256(r.Bytes)
	canonical := r
	canonical.CreatedAt, canonical.ExpiresAt, canonical.Bytes = time.Time{}, time.Time{}, nil
	encoded, err := common.Marshal(canonical)
	if err != nil {
		return CashoutAsset{}, ErrCashoutAssetInvalid
	}
	r.RequestDigest = cashoutSHA256(encoded)
	r.CreatedAt = s.now().UTC()
	var asset CashoutAsset
	err = s.withRoot(ctx, true, func(root *os.Root) error {
		old, err := s.readRecord(root, r.ID)
		if err == nil {
			if old.Purpose == "expired" {
				return ErrCashoutAssetNotFound
			}
			if old.RequestDigest != r.RequestDigest {
				return ErrCashoutAssetConflict
			}
			if !old.Pinned && !s.now().Before(old.ExpiresAt) {
				return ErrCashoutAssetNotFound
			}
			asset = old.reference()
			return nil
		}
		if !errors.Is(err, ErrCashoutAssetNotFound) {
			return err
		}
		if err := s.writeRecord(root, r); err != nil {
			return err
		}
		asset = r.reference()
		return nil
	})
	return asset, err
}

func (s *CashoutAssets) withRoot(ctx context.Context, write bool, action func(*os.Root) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || !filepath.IsAbs(s.directory) || filepath.Clean(s.directory) != s.directory {
		return ErrCashoutAssetUnavailable
	}
	local := localInvoiceAssetStore{directory: s.directory}
	root, err := local.openRoot()
	if err != nil {
		return ErrCashoutAssetUnavailable
	}
	defer root.Close()
	lock, err := root.OpenFile(".cashout-lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return ErrCashoutAssetUnavailable
	}
	defer lock.Close()
	info, err := lock.Stat()
	entry, entryErr := root.Lstat(".cashout-lock")
	if err != nil || entryErr != nil || !cashoutPrivateFile(info) || !os.SameFile(info, entry) {
		return ErrCashoutAssetUnavailable
	}
	if err := lockCashoutStore(ctx, lock, write); err != nil {
		return err
	}
	return action(root)
}

func (s *CashoutAssets) readRecord(root *os.Root, id string) (cashoutAssetRecord, error) {
	if !cashoutAssetID.MatchString(id) {
		return cashoutAssetRecord{}, ErrCashoutAssetNotFound
	}
	name := id + ".asset"
	entry, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		name = id + ".draft"
		entry, err = root.Lstat(name)
	}
	if errors.Is(err, os.ErrNotExist) {
		return cashoutAssetRecord{}, ErrCashoutAssetNotFound
	}
	if err != nil || !cashoutPrivateFile(entry) || entry.Size() < 1 || entry.Size() > cashoutEncryptedMaxBytes {
		return cashoutAssetRecord{}, ErrCashoutAssetUnavailable
	}
	file, err := root.Open(name)
	if err != nil {
		return cashoutAssetRecord{}, ErrCashoutAssetUnavailable
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !os.SameFile(stat, entry) {
		return cashoutAssetRecord{}, ErrCashoutAssetUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(file, cashoutEncryptedMaxBytes+1))
	if err != nil || len(raw) > cashoutEncryptedMaxBytes {
		return cashoutAssetRecord{}, ErrCashoutAssetUnavailable
	}
	header, _, ok := strings.Cut(string(raw[:min(64, len(raw))]), "\n")
	if !ok || !strings.HasPrefix(header, "v1.") {
		return cashoutAssetRecord{}, ErrCashoutAssetUnavailable
	}
	payload := raw[len(header)+1:]
	gcm, err := cashoutAEAD(s.keys[strings.TrimPrefix(header, "v1.")])
	if err != nil || len(payload) < gcm.NonceSize() {
		return cashoutAssetRecord{}, ErrCashoutAssetUnavailable
	}
	plain, err := gcm.Open(nil, payload[:gcm.NonceSize()], payload[gcm.NonceSize():], []byte("kkai-cashout:"+header+":"+id))
	var r cashoutAssetRecord
	if err != nil || common.Unmarshal(plain, &r) != nil || r.ID != id || cashoutSHA256(r.Bytes) != r.Digest {
		return cashoutAssetRecord{}, ErrCashoutAssetUnavailable
	}
	return r, nil
}

func (s *CashoutAssets) writeRecord(root *os.Root, r cashoutAssetRecord) error {
	gcm, err := cashoutAEAD(s.keys[s.keyID])
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return ErrCashoutAssetUnavailable
	}
	plain, err := common.Marshal(r)
	if err != nil || len(plain)+128 > cashoutEncryptedMaxBytes {
		return ErrCashoutAssetUnavailable
	}
	header := "v1." + s.keyID
	payload := gcm.Seal(nonce, nonce, plain, []byte("kkai-cashout:"+header+":"+r.ID))
	var tmp [16]byte
	if _, err := rand.Read(tmp[:]); err != nil {
		return ErrCashoutAssetUnavailable
	}
	name := ".cashout-write-" + hex.EncodeToString(tmp[:])
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ErrCashoutAssetUnavailable
	}
	defer root.Remove(name)
	defer f.Close()
	if _, err := io.WriteString(f, header+"\n"); err != nil {
		return ErrCashoutAssetUnavailable
	}
	if _, err := f.Write(payload); err != nil {
		return ErrCashoutAssetUnavailable
	}
	final := r.ID + ".asset"
	if !r.Pinned {
		final = r.ID + ".draft"
	}
	if f.Sync() != nil || f.Close() != nil || root.Rename(name, final) != nil {
		return ErrCashoutAssetUnavailable
	}
	dir, err := root.Open(".")
	if err != nil {
		return ErrCashoutAssetUnavailable
	}
	defer dir.Close()
	if dir.Sync() != nil {
		return ErrCashoutAssetUnavailable
	}
	return nil
}

func cashoutAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, ErrCashoutAssetUnavailable
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrCashoutAssetUnavailable
	}
	return cipher.NewGCM(block)
}

func cashoutPrivateFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm() == 0600
}

func cashoutSHA256(data []byte) string {
	d := sha256.Sum256(data)
	return hex.EncodeToString(d[:])
}
