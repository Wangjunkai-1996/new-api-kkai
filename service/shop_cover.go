package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"regexp"

	"golang.org/x/image/draw"
)

const MaxEditorialImageBytes = 5 << 20

var (
	ErrInvalidEditorialImage  = errors.New("invalid editorial image")
	ErrEditorialImageTooLarge = errors.New("editorial image too large")
	editorialImageName        = regexp.MustCompile(`^[a-f0-9]{64}\.jpg$`)
)

type EditorialImage struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// These permanent public assets must never resolve private Studio object keys.
// Only the server chooses the collection, never a request parameter.
type EditorialCollection struct {
	path string
}

var (
	ShopCovers         = EditorialCollection{path: "shop/covers"}
	AnnouncementImages = EditorialCollection{path: "notice/images"}
)

func (collection EditorialCollection) Save(ctx context.Context, store ImageAssetStore, reader io.Reader) (*EditorialImage, error) {
	if collection.path == "" || ctx == nil || store == nil || reader == nil {
		return nil, ErrInvalidEditorialImage
	}
	content, err := io.ReadAll(io.LimitReader(reader, MaxEditorialImageBytes+1))
	if err != nil {
		return nil, ErrInvalidEditorialImage
	}
	if len(content) > MaxEditorialImageBytes {
		return nil, ErrEditorialImageTooLarge
	}
	data, width, height, err := normalizeEditorialImage(ctx, content)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(data)
	filename := fmt.Sprintf("%x.jpg", digest)
	if err := store.Put(ctx, collection.path+"/v1/"+filename, "image/jpeg", bytes.NewReader(data), int64(len(data))); err != nil {
		return nil, err
	}
	return &EditorialImage{URL: "/api/" + collection.path + "/" + filename, Width: width, Height: height}, nil
}

func (collection EditorialCollection) Read(ctx context.Context, store ImageAssetStore, filename string) (ImageAssetObject, error) {
	if !editorialImageName.MatchString(filename) {
		return ImageAssetObject{}, ErrVideoAssetObjectNotFound
	}
	if collection.path == "" || ctx == nil || store == nil {
		return ImageAssetObject{}, ErrInvalidEditorialImage
	}
	object, err := store.Get(ctx, collection.path+"/v1/"+filename)
	if err != nil {
		if isVideoAssetObjectNotFound(err) {
			return ImageAssetObject{}, ErrVideoAssetObjectNotFound
		}
		return ImageAssetObject{}, err
	}
	if object.Body == nil || object.ContentType != "image/jpeg" || object.ContentLength <= 0 || object.ContentLength > MaxEditorialImageBytes {
		if object.Body != nil {
			_ = object.Body.Close()
		}
		return ImageAssetObject{}, ErrVideoAssetObjectNotFound
	}
	return object, nil
}

func normalizeEditorialImage(ctx context.Context, content []byte) ([]byte, int, int, error) {
	mimeType := detectSupportedImageMIME(content)
	width, height, err := decodeImageDimensions(bytes.NewReader(content), mimeType)
	if err != nil || width <= 0 || height <= 0 || width > 4096 || height > 4096 || int64(width)*int64(height) > 16_000_000 {
		return nil, 0, 0, ErrInvalidEditorialImage
	}
	source, _, err := image.Decode(bytes.NewReader(content))
	if err != nil || source.Bounds().Dx() != width || source.Bounds().Dy() != height {
		return nil, 0, 0, ErrInvalidEditorialImage
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, 0, err
	}
	// Publish pixels only: remove EXIF/GPS, embedded payloads and animation,
	// and keep a bounded, immutable cover independent of the original file.
	if width > 1600 || height > 1600 {
		if width >= height {
			height, width = max(1, height*1600/width), 1600
		} else {
			width, height = max(1, width*1600/height), 1600
		}
	}
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(canvas, canvas.Bounds(), source, source.Bounds(), draw.Over, nil)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, canvas, &jpeg.Options{Quality: 88}); err != nil {
		return nil, 0, 0, ErrInvalidEditorialImage
	}
	if encoded.Len() > MaxEditorialImageBytes {
		return nil, 0, 0, ErrEditorialImageTooLarge
	}
	return encoded.Bytes(), width, height, nil
}
