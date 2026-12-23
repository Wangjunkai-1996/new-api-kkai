package kkaimigrate

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAcademyPublication(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	ctx := t.Context()
	state, err := PlanAcademyExpansion(db)
	require.NoError(t, err)
	assert.Equal(t, "pristine", state)
	require.ErrorIs(t, ApplyAcademyExpansion(ctx, db, Options{}), ErrUnsafeMigration)
	require.NoError(t, ApplyAcademyExpansion(ctx, db, Options{Offline: true}))
	require.NoError(t, ApplyAcademyExpansion(ctx, db, Options{Offline: true}))
	state, err = PlanAcademyExpansion(db)
	require.NoError(t, err)
	assert.Equal(t, "ready", state)
	public, err := model.GetAcademyIndex(db, false)
	require.NoError(t, err)
	assert.Empty(t, public.Articles)
	settings := public.AcademySettings
	settings.Categories = []model.AcademyTopic{{ID: "tools", Name: "Tools"}}
	settings.Series = []model.AcademyTopic{{ID: "first", Name: "Basics", Audience: "Beginners", Prep: "Install the app"}}
	require.NoError(t, model.SaveAcademySettings(db, settings))
	file := model.AcademyAsset{ID: "6ae81365-af01-4b64-8393-1d64791e39e3", Name: "example.txt", Size: 8}
	require.NoError(t, db.Create(&file).Error)
	entry := model.AcademyEntry{
		AcademyContent: model.AcademyContent{
			Title: "First edition", Category: "tools", Series: "first", Kind: "guide", Summary: "Start here",
			Platforms: "macOS", Verified: "2026-12-01", Files: []model.AcademyAsset{file},
		},
		Body: "public body",
	}
	draft, err := model.SaveAcademyEntry(db, entry, false, 1)
	require.NoError(t, err)
	_, err = model.GetAcademyEntry(db, draft.ID, false)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	live, err := model.SaveAcademyEntry(db, draft, true, 1)
	require.NoError(t, err)
	_, err = model.SaveAcademyEntry(db, draft, false, 2)
	require.ErrorIs(t, err, model.ErrAcademyConflict)
	live.Title, live.Body, live.Files, live.Series = "Secret", "private body", nil, ""
	updated, err := model.SaveAcademyEntry(db, live, false, 1)
	require.NoError(t, err)
	public, err = model.GetAcademyIndex(db, false)
	require.NoError(t, err)
	require.Len(t, public.Articles, 1)
	assert.Empty(t, public.Articles[0].Body)
	assert.Equal(t, "First edition", public.Articles[0].Title)
	assert.False(t, public.Articles[0].HasDraft)
	assert.Nil(t, public.Articles[0].Published)
	assert.Equal(t, settings.Series, public.Series)
	admin, err := model.GetAcademyIndex(db, true)
	require.NoError(t, err)
	require.Len(t, admin.Articles, 1)
	assert.Equal(t, "Secret", admin.Articles[0].Title)
	require.NotNil(t, admin.Articles[0].Published)
	assert.Equal(t, "First edition", admin.Articles[0].Published.Title)
	assert.Equal(t, "first", admin.Articles[0].Published.Series)
	settings = public.AcademySettings
	settings.Picks = []int{draft.ID}
	require.NoError(t, model.SaveAcademySettings(db, settings))
	require.ErrorIs(t, model.SaveAcademySettings(db, settings), model.ErrAcademyConflict)
	_, err = model.AcademyFile(db, draft.ID, file.ID, false)
	require.NoError(t, err)
	_, err = model.AcademyFile(db, draft.ID, file.ID, true)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	change := func(action string) error {
		index, err := model.GetAcademyIndex(db, true)
		require.NoError(t, err)
		return model.ChangeAcademyStatus(db, model.AcademyChange{Revision: index.Revision, IDs: []int{draft.ID}, Action: action}, 1)
	}
	require.NoError(t, change("offline"))
	public, err = model.GetAcademyIndex(db, false)
	require.NoError(t, err)
	assert.Empty(t, public.Articles)
	assert.Empty(t, public.Picks)
	_, err = model.AcademyFile(db, draft.ID, file.ID, false)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.NoError(t, change("relist"))
	visible, err := model.GetAcademyEntry(db, draft.ID, false)
	require.NoError(t, err)
	assert.Equal(t, "public body", visible.Body)
	_, err = model.SaveAcademyEntry(db, updated, true, 1)
	require.ErrorIs(t, err, model.ErrAcademyConflict)
	updated, err = model.GetAcademyEntry(db, draft.ID, true)
	require.NoError(t, err)
	assert.Equal(t, "private body", updated.Body)
	_, err = model.SaveAcademyEntry(db, updated, true, 1)
	require.NoError(t, err)
	_, err = model.AcademyFile(db, draft.ID, file.ID, false)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.NoError(t, change("trash"))
	require.NoError(t, change("restore"))
	_, err = model.GetAcademyEntry(db, draft.ID, false)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestAcademyMixedBatchIsAtomic(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, db.AutoMigrate(&model.AcademyCatalog{}, &model.AcademyArticle{}, &model.AcademyAsset{}))
	state, err := PlanAcademyExpansion(db)
	require.NoError(t, err)
	require.Equal(t, "ready", state)
	settings := model.AcademySettings{
		Categories: []model.AcademyTopic{{ID: "news", Name: "News"}},
		Series:     []model.AcademyTopic{}, Picks: []int{},
	}
	require.NoError(t, model.SaveAcademySettings(db, settings))
	entry := model.AcademyEntry{
		AcademyContent: model.AcademyContent{Title: "Update", Category: "news", Kind: "news", Summary: "Details"},
		Body:           "Release notes",
	}
	entry.Source = "invalid"
	_, err = model.SaveAcademyEntry(db, entry, true, 1)
	require.ErrorIs(t, err, model.ErrAcademyInvalid)
	entry.Source = ""
	entry.Platforms = "macOS"
	entry.Impact, entry.ActionAdvice = "Desktop users", "Update your client"
	live, err := model.SaveAcademyEntry(db, entry, true, 1)
	require.NoError(t, err)
	entry.Source = "https://example.org/news"
	draft, err := model.SaveAcademyEntry(db, entry, false, 1)
	require.NoError(t, err)
	assert.Equal(t, entry.Source, draft.Source)
	index, err := model.GetAcademyIndex(db, true)
	require.NoError(t, err)
	removed := index.AcademySettings
	removed.Categories = []model.AcademyTopic{}
	require.ErrorIs(t, model.SaveAcademySettings(db, removed), model.ErrAcademyInUse)
	err = model.ChangeAcademyStatus(db, model.AcademyChange{
		Revision: index.Revision, Action: "offline", IDs: []int{live.ID, draft.ID},
	}, 1)
	require.ErrorIs(t, err, model.ErrAcademyInvalid)
	public, err := model.GetAcademyIndex(db, false)
	require.NoError(t, err)
	require.Len(t, public.Articles, 1)
	assert.Equal(t, live.ID, public.Articles[0].ID)
	assert.Equal(t, entry.Platforms, public.Articles[0].Platforms)
	assert.Equal(t, entry.Impact, public.Articles[0].Impact)
	assert.Equal(t, entry.ActionAdvice, public.Articles[0].ActionAdvice)
	assert.Equal(t, index.Revision, public.Revision)
}
