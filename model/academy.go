package model

import (
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrAcademyConflict = errors.New("academy revision changed")
	ErrAcademyInvalid  = errors.New("invalid academy content")
	ErrAcademyInUse    = errors.New("academy category or collection in use")
	academyKey         = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	academyImage       = regexp.MustCompile(`!\[[^\]\n]*\]\(academy:([a-f0-9-]{36})\)`)
)

// The catalogue is the lock shared by publication, taxonomy and pin changes.
// Editing a published article never modifies the live snapshot.
type AcademyCatalog struct {
	ID       int `gorm:"primaryKey;autoIncrement:false"`
	Revision int64
	Content  string `gorm:"type:text"`
}

type AcademyArticle struct {
	ID          int `gorm:"primaryKey"`
	Revision    int64
	Status      string `gorm:"size:12;index"`
	Draft       string `gorm:"type:text"`
	DraftBody   string `gorm:"type:text"`
	Live        string `gorm:"type:text"`
	LiveBody    string `gorm:"type:text"`
	PublishedAt int64
	EditorID    int
	UpdatedAt   int64
}

type AcademyAsset struct {
	ID        string `gorm:"size:36;primaryKey" json:"id"`
	Name      string `gorm:"size:200" json:"name"`
	Size      int64  `json:"size"`
	Inline    bool   `json:"inline"`
	CreatedAt int64  `json:"-"`
}

type AcademyTopic struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Intro    string `json:"intro"`
	Prep     string `json:"prep,omitempty"`
	Audience string `json:"audience,omitempty"`
	Level    string `json:"level"`
	Cover    string `json:"cover"`
}

type AcademySettings struct {
	Revision   int64          `json:"revision"`
	Categories []AcademyTopic `json:"categories"`
	Series     []AcademyTopic `json:"series"`
	Picks      []int          `json:"picks"`
}

type AcademyContent struct {
	Title        string         `json:"title"`
	Summary      string         `json:"summary"`
	Kind         string         `json:"kind"`
	Cover        string         `json:"cover"`
	Category     string         `json:"category"`
	Series       string         `json:"series"`
	Position     int            `json:"position"`
	Platforms    string         `json:"platforms"`
	Verified     string         `json:"verified"`
	Source       string         `json:"source"`
	Vendor       string         `json:"vendor"`
	Note         string         `json:"note"`
	Impact       string         `json:"impact,omitempty"`
	ActionAdvice string         `json:"actionAdvice,omitempty"`
	Highlights   string         `json:"highlights"`
	Tags         string         `json:"tags"`
	Minutes      int            `json:"minutes"`
	Files        []AcademyAsset `json:"files"`
}

type AcademyEntry struct {
	AcademyContent
	ID       int    `json:"id"`
	Revision int64  `json:"revision,omitempty"`
	Status   string `json:"status"`
	HasDraft bool   `json:"hasDraft,omitempty"`
	// Only the admin list needs both versions when an edit is pending.
	Published *AcademyContent `json:"published,omitempty"`
	Date      int64           `json:"date"`
	Body      string          `json:"body,omitempty"`
}

type AcademyIndex struct {
	AcademySettings
	Articles []AcademyEntry `json:"articles"`
}

func (row AcademyArticle) entry(admin bool) (AcademyEntry, error) {
	entry := AcademyEntry{ID: row.ID, Status: row.Status, Date: row.PublishedAt, Body: row.LiveBody}
	content := row.Live
	if admin {
		entry.Revision, entry.Date = row.Revision, row.UpdatedAt
		if row.Draft != "" {
			entry.HasDraft, content, entry.Body = true, row.Draft, row.DraftBody
		}
	}
	err := common.UnmarshalJsonStr(content, &entry.AcademyContent)
	return entry, err
}

func GetAcademyEntry(db *gorm.DB, id int, admin bool) (AcademyEntry, error) {
	if id <= 0 {
		return AcademyEntry{}, gorm.ErrRecordNotFound
	}
	if !admin {
		db = db.Select("id", "status", "live", "live_body", "published_at").Where("status = ?", "live")
	}
	var row AcademyArticle
	if err := db.First(&row, id).Error; err != nil {
		return AcademyEntry{}, err
	}
	return row.entry(admin)
}

func (row AcademyCatalog) settings() (AcademySettings, error) {
	s := AcademySettings{Categories: []AcademyTopic{}, Series: []AcademyTopic{}, Picks: []int{}}
	if row.Content != "" {
		if err := common.UnmarshalJsonStr(row.Content, &s); err != nil {
			return s, err
		}
	}
	s.Revision = row.Revision
	return s, nil
}

func GetAcademyIndex(db *gorm.DB, admin bool) (AcademyIndex, error) {
	var catalog AcademyCatalog
	if err := db.Where("id = 1").Find(&catalog).Error; err != nil {
		return AcademyIndex{}, err
	}
	settings, err := catalog.settings()
	if err != nil {
		return AcademyIndex{}, err
	}
	index := AcademyIndex{AcademySettings: settings, Articles: []AcademyEntry{}}
	var rows []AcademyArticle
	query := db.Model(&AcademyArticle{}).Omit("draft_body", "live_body").Order("id DESC")
	if !admin {
		query = query.Select("id", "status", "live", "published_at").Where("status = ?", "live")
	}
	if err = query.Find(&rows).Error; err != nil {
		return index, err
	}
	cats, series := map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		entry, err := row.entry(admin)
		if err != nil {
			return index, err
		}
		if admin && entry.HasDraft && row.Live != "" {
			published, err := row.entry(false)
			if err != nil {
				return index, err
			}
			entry.Published = &published.AcademyContent
		}
		index.Articles = append(index.Articles, entry)
		cats[entry.Category], series[entry.Series] = true, true
	}
	if !admin {
		index.Categories = slices.DeleteFunc(index.Categories, func(t AcademyTopic) bool { return !cats[t.ID] })
		index.Series = slices.DeleteFunc(index.Series, func(t AcademyTopic) bool { return !series[t.ID] })
	}
	return index, nil
}

func academyWrite(db *gorm.DB, change func(*gorm.DB, *AcademySettings) error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&AcademyCatalog{ID: 1}).Error; err != nil {
			return err
		}
		var row AcademyCatalog
		if err := lockForUpdate(tx).First(&row, 1).Error; err != nil {
			return err
		}
		settings, err := row.settings()
		if err != nil {
			return err
		}
		if err = change(tx, &settings); err != nil {
			return err
		}
		settings.Revision++
		content, err := common.Marshal(settings)
		if err != nil {
			return err
		}
		if len(content) > 60000 {
			return ErrAcademyInvalid
		}
		return tx.Model(&row).Updates(map[string]any{"revision": settings.Revision, "content": string(content)}).Error
	})
}

func (s AcademySettings) referencesValid(c AcademyContent) bool {
	return (c.Category == "" || slices.ContainsFunc(s.Categories, func(t AcademyTopic) bool { return t.ID == c.Category })) &&
		(c.Series == "" || slices.ContainsFunc(s.Series, func(t AcademyTopic) bool { return t.ID == c.Series }))
}

func SaveAcademySettings(db *gorm.DB, next AcademySettings) error {
	if next.Categories == nil || next.Series == nil || next.Picks == nil || len(next.Picks) > 12 {
		return ErrAcademyInvalid
	}
	for _, topics := range [][]AcademyTopic{next.Categories, next.Series} {
		seen := map[string]bool{}
		for i := range topics {
			t := &topics[i]
			t.Name = strings.TrimSpace(t.Name)
			if !academyKey.MatchString(t.ID) || seen[t.ID] || t.Name == "" || seen["."+strings.ToLower(t.Name)] ||
				len(t.Name) > 180 || len(t.Intro) > 1200 || len(t.Level) > 75 || !validAcademyCover(t.Cover) ||
				len(t.Prep) > 1200 || len(t.Audience) > 1200 {
				return ErrAcademyInvalid
			}
			seen[t.ID], seen["."+strings.ToLower(t.Name)] = true, true
		}
	}
	return academyWrite(db, func(tx *gorm.DB, s *AcademySettings) error {
		if next.Revision != s.Revision {
			return ErrAcademyConflict
		}
		var rows []AcademyArticle
		if err := tx.Select("id", "status", "draft", "live").Find(&rows).Error; err != nil {
			return err
		}
		live := map[int]bool{}
		for _, row := range rows {
			live[row.ID] = row.Status == "live"
			for _, raw := range []string{row.Draft, row.Live} {
				if raw == "" {
					continue
				}
				var c AcademyContent
				if err := common.UnmarshalJsonStr(raw, &c); err != nil {
					return err
				}
				if !next.referencesValid(c) {
					return ErrAcademyInUse
				}
			}
		}
		for _, id := range next.Picks {
			if !live[id] {
				return ErrAcademyInvalid
			}
			delete(live, id)
		}
		*s = next
		return nil
	})
}

func validAcademyCover(key string) bool {
	switch key {
	case "", "clash", "account", "client", "troubleshoot", "prompt", "news":
		return true
	}
	return false
}

func (entry *AcademyEntry) validate(tx *gorm.DB, s *AcademySettings, publish bool) error {
	c := &entry.AcademyContent
	c.Title = strings.TrimSpace(c.Title)
	c.Summary = strings.TrimSpace(c.Summary)
	c.Source = strings.TrimSpace(c.Source)
	if c.Kind == "guide" {
		c.Impact, c.ActionAdvice, c.Source, c.Vendor = "", "", "", ""
	} else {
		c.Series = ""
	}
	c.Impact, c.ActionAdvice = strings.TrimSpace(c.Impact), strings.TrimSpace(c.ActionAdvice)
	if len(c.Impact) > 1200 || len(c.ActionAdvice) > 1200 {
		return ErrAcademyInvalid
	}
	if (c.Kind != "guide" && c.Kind != "news") || !validAcademyCover(c.Cover) || !s.referencesValid(*c) || len(c.Files) > 5 ||
		len(entry.Body) > 60000 || len(c.Title) > 600 || len(c.Summary) > 2400 || c.Position < 0 || c.Position > 100000 {
		return ErrAcademyInvalid
	}
	if c.Source != "" {
		u, err := url.Parse(c.Source)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return ErrAcademyInvalid
		}
	}
	if c.Verified != "" {
		if _, err := time.Parse(time.DateOnly, c.Verified); err != nil {
			return ErrAcademyInvalid
		}
	}
	if publish && (c.Title == "" || c.Summary == "" || c.Category == "" || strings.TrimSpace(entry.Body) == "" ||
		(c.Kind == "guide" && (c.Verified == "" || strings.TrimSpace(c.Platforms) == ""))) {
		return ErrAcademyInvalid
	}
	ids := map[string]bool{}
	for _, file := range c.Files {
		if _, ok := ids[file.ID]; ok {
			return ErrAcademyInvalid
		}
		ids[file.ID] = false
	}
	for _, m := range academyImage.FindAllStringSubmatch(entry.Body, -1) {
		ids[m[1]] = true
	}
	if len(ids) > 35 {
		return ErrAcademyInvalid
	}
	if len(ids) > 0 {
		keys := make([]string, 0, len(ids))
		for id := range ids {
			keys = append(keys, id)
		}
		var assets []AcademyAsset
		if err := tx.Where("id IN ?", keys).Find(&assets).Error; err != nil {
			return err
		}
		if len(assets) != len(ids) {
			return ErrAcademyInvalid
		}
		stored := map[string]AcademyAsset{}
		for _, a := range assets {
			if inline, ok := ids[a.ID]; !ok || inline != a.Inline {
				return ErrAcademyInvalid
			}
			stored[a.ID] = a
		}
		for i, f := range c.Files {
			if stored[f.ID].Inline {
				return ErrAcademyInvalid
			}
			c.Files[i] = stored[f.ID]
		}
	}
	if c.Files == nil {
		c.Files = []AcademyAsset{}
	}
	c.Minutes = max(1, (len([]rune(entry.Body))+399)/400)
	return nil
}

func SaveAcademyEntry(db *gorm.DB, entry AcademyEntry, publish bool, editor int) (AcademyEntry, error) {
	var row AcademyArticle
	err := academyWrite(db, func(tx *gorm.DB, s *AcademySettings) error {
		if entry.ID != 0 {
			if entry.ID < 0 {
				return ErrAcademyInvalid
			}
			if err := lockForUpdate(tx).First(&row, entry.ID).Error; err != nil {
				return err
			}
		} else {
			row.Status = "draft"
		}
		if row.Status == "trash" || entry.Revision != row.Revision {
			return ErrAcademyConflict
		}
		if err := entry.validate(tx, s, publish); err != nil {
			return err
		}
		raw, err := common.Marshal(entry.AcademyContent)
		if err != nil {
			return err
		}
		if len(raw) > 12000 {
			return ErrAcademyInvalid
		}
		row.Revision++
		row.EditorID = editor
		if publish {
			row.Live, row.LiveBody, row.Status, row.PublishedAt = string(raw), entry.Body, "live", time.Now().Unix()
			row.Draft, row.DraftBody = "", ""
		} else {
			row.Draft, row.DraftBody = string(raw), entry.Body
		}
		return tx.Save(&row).Error
	})
	if err != nil {
		return AcademyEntry{}, err
	}
	return row.entry(true)
}

type AcademyChange struct {
	Action   string `json:"action"`
	IDs      []int  `json:"ids"`
	Revision int64  `json:"revision"`
}

func ChangeAcademyStatus(db *gorm.DB, change AcademyChange, editor int) error {
	if len(change.IDs) == 0 || len(change.IDs) > 100 {
		return ErrAcademyInvalid
	}
	return academyWrite(db, func(tx *gorm.DB, s *AcademySettings) error {
		if s.Revision != change.Revision {
			return ErrAcademyConflict
		}
		var rows []AcademyArticle
		if err := lockForUpdate(tx).Select("id", "status", "live").Where("id IN ?", change.IDs).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != len(change.IDs) {
			return ErrAcademyConflict
		}
		for _, row := range rows {
			var status string
			switch {
			case change.Action == "offline" && row.Status == "live":
				status = "offline"
			case change.Action == "relist" && row.Status == "offline" && row.Live != "":
				status = "live"
			case change.Action == "trash" && row.Status != "trash":
				status = "trash"
			case change.Action == "restore" && row.Status == "trash":
				status = "draft"
				if row.Live != "" {
					status = "offline"
				}
			default:
				return ErrAcademyInvalid
			}
			s.Picks = slices.DeleteFunc(s.Picks, func(id int) bool { return id == row.ID })
			if err := tx.Model(&row).Updates(map[string]any{"status": status, "editor_id": editor, "revision": gorm.Expr("revision + 1")}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func AcademyFile(db *gorm.DB, id int, key string, inline bool) (AcademyAsset, error) {
	entry, err := GetAcademyEntry(db, id, false)
	if err != nil {
		return AcademyAsset{}, err
	}
	if inline {
		for _, match := range academyImage.FindAllStringSubmatch(entry.Body, -1) {
			if match[1] == key {
				return AcademyAsset{ID: key, Inline: true}, nil
			}
		}
	} else {
		for _, file := range entry.Files {
			if file.ID == key {
				return file, nil
			}
		}
	}
	return AcademyAsset{}, gorm.ErrRecordNotFound
}
