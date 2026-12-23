package service

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAcademyUploads(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, db.Migrator().CreateTable(&model.AcademyAsset{}))
	store := newMemoryVideoAssetStore()
	for name, content := range map[string]string{"bad.exe": "x", "bad.pdf": "invalid", "bad.jpg": "invalid", "bad.json": "[", "bad.yaml": "[", "bad.txt": "\x00", "binary.ini": "\x00", "binary.conf": "\xff", "../x.md": "x"} {
		_, err := UploadAcademyAsset(t.Context(), db, store, name, false, strings.NewReader(content))
		assert.ErrorIs(t, err, model.ErrAcademyInvalid, name)
	}
	_, err = UploadAcademyAsset(t.Context(), db, store, "a.md", true, strings.NewReader("text"))
	require.ErrorIs(t, err, model.ErrAcademyInvalid)
	for name, content := range map[string]string{
		"demo.yaml": "demo: true", "app.conf": "port = 1234", "settings.ini": "[client]\nlocale=zh",
	} {
		file, err := UploadAcademyAsset(t.Context(), db, store, name, false, strings.NewReader(content))
		require.NoError(t, err)
		assert.Equal(t, name, file.Name)
	}
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 20, 20))))
	img, err := UploadAcademyAsset(t.Context(), db, store, "shot.png", true, &data)
	require.NoError(t, err)
	assert.Equal(t, "shot.jpg", img.Name)
	obj, err := store.Get(t.Context(), AcademyAssetPrefix+img.ID)
	require.NoError(t, err)
	defer obj.Body.Close()
	assert.Equal(t, "image/jpeg", obj.ContentType)
}
