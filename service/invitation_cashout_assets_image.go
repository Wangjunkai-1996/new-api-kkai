package service

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/url"
	"regexp"
	"strings"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/multi/qrcode"
)

const (
	cashoutImageMaxDimension = 4096
	cashoutImageMaxPixels    = 6_000_000
)

var (
	cashoutWechatQR = regexp.MustCompile(`^wxp://f2f0[A-Za-z0-9_-]{12,160}$`)
	cashoutAlipayQR = regexp.MustCompile(`^/fkx[A-Za-z0-9_-]{8,160}$`)
)

func readCashoutImage(file io.Reader) ([]byte, image.Image, string, error) {
	if file == nil {
		return nil, nil, "", ErrCashoutAssetInvalid
	}
	data, err := io.ReadAll(io.LimitReader(file, CashoutImageMaxBytes+1))
	if err != nil {
		return nil, nil, "", ErrCashoutAssetInvalid
	}
	return readCashoutImageBytes(data, CashoutImageMaxBytes)
}

func readCashoutImageBytes(data []byte, maximum int) ([]byte, image.Image, string, error) {
	if len(data) > maximum {
		return nil, nil, "", ErrCashoutAssetTooLarge
	}
	if len(data) < 8 {
		return nil, nil, "", ErrCashoutAssetInvalid
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") ||
		cfg.Width < 1 || cfg.Height < 1 || cfg.Width > cashoutImageMaxDimension || cfg.Height > cashoutImageMaxDimension ||
		cfg.Width*cfg.Height > cashoutImageMaxPixels {
		return nil, nil, "", ErrCashoutAssetInvalid
	}
	// Go's PNG decoder treats APNG animation chunks as ordinary ancillary data.
	// Reject them here and normalize orientation before determining coordinates.
	orientation := 1
	if format == "png" {
		done := false
		for chunk := data[8:]; len(chunk) >= 12; {
			n := int(binary.BigEndian.Uint32(chunk[:4]))
			if n < 0 || n > len(chunk)-12 {
				return nil, nil, "", ErrCashoutAssetInvalid
			}
			switch string(chunk[4:8]) {
			case "acTL", "fcTL", "fdAT":
				return nil, nil, "", ErrCashoutAssetInvalid
			case "eXIf":
				orientation = cashoutExifOrientation(chunk[8 : n+8])
			case "IEND":
				done = n == 0 && len(chunk) == 12
			}
			if string(chunk[4:8]) == "IEND" {
				break
			}
			chunk = chunk[n+12:]
		}
		if !done {
			return nil, nil, "", ErrCashoutAssetInvalid
		}
	} else {
		var ok bool
		orientation, ok = cashoutJPEGOrientation(data)
		if !ok {
			return nil, nil, "", ErrCashoutAssetInvalid
		}
	}
	var img image.Image
	var mimeType string
	if format == "png" {
		img, err = png.Decode(bytes.NewReader(data))
		mimeType = "image/png"
	} else {
		img, err = jpeg.Decode(bytes.NewReader(data))
		mimeType = "image/jpeg"
	}
	if err != nil {
		return nil, nil, "", ErrCashoutAssetInvalid
	}
	return data, orientCashoutImage(img, orientation), mimeType, nil
}

// jpeg.Decode stops at the first end marker. Walk marker lengths, including
// progressive scans, to reject concatenated images without treating an EXIF
// thumbnail or an escaped scan byte as a second frame.
func cashoutJPEGOrientation(data []byte) (int, bool) {
	orientation := 1
	inScan := false
	for seg := data[2:]; len(seg) >= 2; {
		if inScan {
			next := bytes.IndexByte(seg, 0xff)
			if next < 0 || next+1 >= len(seg) {
				break
			}
			seg = seg[next:]
		}
		if seg[0] != 0xff {
			break
		}
		marker := seg[1]
		if marker == 0xff {
			seg = seg[1:]
			continue
		}
		seg = seg[2:]
		if marker == 0xd9 {
			return orientation, len(seg) == 0
		}
		if inScan && (marker == 0 || marker >= 0xd0 && marker <= 0xd7) {
			continue
		}
		if len(seg) < 2 || marker == 0xd8 {
			break
		}
		n := int(binary.BigEndian.Uint16(seg[:2]))
		if n < 2 || n > len(seg) {
			break
		}
		if marker == 0xe1 && bytes.HasPrefix(seg[2:n], []byte("Exif\x00\x00")) {
			orientation = cashoutExifOrientation(seg[8:n])
		}
		inScan = marker == 0xda
		seg = seg[n:]
	}
	return 0, false
}

func cashoutExifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	offset := int(order.Uint32(tiff[4:8]))
	if order.Uint16(tiff[2:4]) != 42 || offset < 8 || offset > len(tiff)-2 {
		return 1
	}
	count := int(order.Uint16(tiff[offset : offset+2]))
	fields := tiff[offset+2:]
	if count > len(fields)/12 {
		return 1
	}
	for i := 0; i < count; i++ {
		entry := fields[i*12 : i*12+12]
		if order.Uint16(entry[:2]) != 274 || order.Uint16(entry[2:4]) != 3 || order.Uint32(entry[4:8]) != 1 {
			continue
		}
		value := int(order.Uint16(entry[8:10]))
		if value >= 1 && value <= 8 {
			return value
		}
	}
	return 1
}

func orientCashoutImage(src image.Image, orientation int) image.Image {
	if orientation == 1 {
		return src
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	dw, dh := w, h
	if orientation >= 5 {
		dw, dh = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := x, y
			switch orientation {
			case 2:
				dx = w - 1 - x
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dy = h - 1 - y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, src.At(bounds.Min.X+x, bounds.Min.Y+y))
		}
	}
	return dst
}

func validCashoutQR(src image.Image, channel string) bool {
	bitmap, err := gozxing.NewBinaryBitmapFromImage(src)
	if err != nil {
		return false
	}
	results, err := qrcode.NewQRCodeMultiReader().DecodeMultiple(bitmap, map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true})
	if err != nil || len(results) != 1 {
		return false
	}
	payload := results[0].GetText()
	if channel == "wechat" {
		return cashoutWechatQR.MatchString(payload)
	}
	// Permit only proven wallet-specific collection forms. This never opens the
	// payload. A valid parse does not verify the payee or channel eligibility.
	u, err := url.Parse(payload)
	return channel == "alipay" && err == nil && u.Scheme == "https" && strings.EqualFold(u.Host, "qr.alipay.com") &&
		u.User == nil && u.Opaque == "" && u.RawPath == "" && u.RawQuery == "" && !u.ForceQuery &&
		u.Fragment == "" && !strings.Contains(payload, "#") && cashoutAlipayQR.MatchString(u.Path)
}

func redactCashoutPixels(src image.Image, rects []CashoutRect) ([]byte, error) {
	canvas := cashoutOpaqueCanvas(src)
	w, h := float64(canvas.Bounds().Dx()), float64(canvas.Bounds().Dy())
	for _, r := range rects {
		if math.IsNaN(r.X) || math.IsNaN(r.Y) || math.IsNaN(r.Width) || math.IsNaN(r.Height) ||
			r.X < 0 || r.Y < 0 || r.Width <= 0 || r.Height <= 0 || r.X+r.Width > 1 || r.Y+r.Height > 1 {
			return nil, ErrCashoutAssetInvalid
		}
		area := image.Rect(
			int(math.Floor(r.X*w)), int(math.Floor(r.Y*h)),
			int(math.Ceil((r.X+r.Width)*w)), int(math.Ceil((r.Y+r.Height)*h)),
		)
		if area.Empty() || !area.In(canvas.Bounds()) {
			return nil, ErrCashoutAssetInvalid
		}
		draw.Draw(canvas, area, image.NewUniform(color.Black), image.Point{}, draw.Src)
	}
	return encodeCashoutPNG(canvas)
}

func encodeCashoutPixels(src image.Image) ([]byte, error) {
	return encodeCashoutPNG(cashoutOpaqueCanvas(src))
}

func cashoutOpaqueCanvas(src image.Image) *image.RGBA {
	canvas := image.NewRGBA(image.Rect(0, 0, src.Bounds().Dx(), src.Bounds().Dy()))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(canvas, canvas.Bounds(), src, src.Bounds().Min, draw.Over)
	return canvas
}

func encodeCashoutPNG(src image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		if errors.Is(err, io.ErrShortWrite) {
			return nil, ErrCashoutAssetUnavailable
		}
		return nil, ErrCashoutAssetInvalid
	}
	if buf.Len() > cashoutRenderedMaxBytes {
		return nil, ErrCashoutAssetTooLarge
	}
	return buf.Bytes(), nil
}
