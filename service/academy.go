package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

const MaxAcademyFile = 20 << 20
const AcademyAssetPrefix = "academy/v1/"

func UploadAcademyAsset(ctx context.Context, db *gorm.DB, store ImageAssetStore, name string, inline bool, reader io.Reader) (*model.AcademyAsset, error) {
	if name == "" || len(name) > 190 || !utf8.ValidString(name) || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, model.ErrAcademyInvalid
	}
	ext := strings.ToLower(filepath.Ext(name))
	image := ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp"
	if inline && !image {
		return nil, model.ErrAcademyInvalid
	}
	limit := MaxAcademyFile
	if image {
		limit = 5 << 20
	}
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	if err != nil || len(data) == 0 || len(data) > limit {
		return nil, model.ErrAcademyInvalid
	}
	mimeType := "application/octet-stream"
	switch {
	case image:
		data, _, _, err = normalizeEditorialImage(ctx, data)
		if err != nil {
			return nil, model.ErrAcademyInvalid
		}
		name = strings.TrimSuffix(name, filepath.Ext(name)) + ".jpg"
		mimeType = "image/jpeg"
	case ext == ".pdf":
		if typ, err := validateInvoiceAttachment(data); err != nil || typ != "application/pdf" {
			return nil, model.ErrAcademyInvalid
		}
	case ext == ".txt" || ext == ".md" || ext == ".json" || ext == ".yaml" || ext == ".yml" || ext == ".conf" || ext == ".ini":
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) != -1 {
			return nil, model.ErrAcademyInvalid
		}
		if ext == ".json" {
			var raw common.RawMessage
			if common.Unmarshal(data, &raw) != nil {
				return nil, model.ErrAcademyInvalid
			}
		}
		if ext == ".yaml" || ext == ".yml" {
			parser := yaml.NewDecoder(bytes.NewReader(data))
			var node yaml.Node
			if parser.Decode(&node) != nil || !errors.Is(parser.Decode(&node), io.EOF) {
				return nil, model.ErrAcademyInvalid
			}
		}
	default:
		return nil, model.ErrAcademyInvalid
	}
	asset := &model.AcademyAsset{ID: uuid.NewString(), Name: name, Size: int64(len(data)), Inline: inline}
	key := AcademyAssetPrefix + asset.ID
	if err := store.Put(ctx, key, mimeType, bytes.NewReader(data), asset.Size); err != nil {
		return nil, err
	}
	if err := db.WithContext(ctx).Create(asset).Error; err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = store.Delete(cleanup, []string{key})
		return nil, err
	}
	return asset, nil
}
