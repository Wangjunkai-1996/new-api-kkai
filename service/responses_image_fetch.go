package service

import (
	"context"
	"hash/maphash"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"
)

const responsesImagesPerRequest = 4

// Bound active reads across requests without keeping a growing map of
// user-supplied hosts. Hosts sharing a bucket share its limit, never data.
var (
	responsesImageSlots = semaphore.NewWeighted(16)
	responsesImageSeed  = maphash.MakeSeed()
	responsesHostSlots  = func() (slots [64]*semaphore.Weighted) {
		for i := range slots {
			slots[i] = semaphore.NewWeighted(8)
		}
		return
	}()
)

func fetchResponsesImage(ctx context.Context, rawURL string) (*types.CachedFileData, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	slots := responsesHostSlots[maphash.String(responsesImageSeed, host)%uint64(len(responsesHostSlots))]
	// Wait on the origin first so that one busy origin cannot fill every slot.
	if err := slots.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer slots.Release(1)
	if err := responsesImageSlots.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer responsesImageSlots.Release(1)
	return loadFromURL(ctx, rawURL, "token_counter")
}

// Only fetch bytes concurrently. Gin's cleanup list, file sources, type
// detection and counting (including duplicate occurrences) stay single-owner.
func prefetchResponsesImages(c *gin.Context, files []*types.FileMeta) error {
	type download struct {
		source *types.URLSource
		key    string
		data   *types.CachedFileData
	}
	var jobs []*download
	seen := make(map[string]bool)
	for _, file := range files {
		src, ok := file.Source.(*types.URLSource)
		if !ok || file.FileType != types.FileTypeImage || src.HasCache() {
			continue
		}
		key := getContextCacheKey(src.URL)
		if _, cached := c.Get(key); cached || seen[key] {
			continue
		}
		seen[key] = true
		jobs = append(jobs, &download{source: src, key: key})
	}
	if len(jobs) == 0 {
		return nil
	}

	parent := c.Request.Context()
	group, ctx := errgroup.WithContext(parent)
	group.SetLimit(responsesImagesPerRequest)
	for _, job := range jobs {
		if ctx.Err() != nil {
			break
		}
		group.Go(func() error {
			var err error
			job.data, err = fetchResponsesImage(ctx, job.source.URL)
			return err
		})
	}
	err := group.Wait()
	if err == nil {
		err = parent.Err()
	}
	if err != nil {
		// No results have been registered for request cleanup yet.
		for _, job := range jobs {
			if job.data != nil {
				job.data.Close()
			}
		}
		return err
	}
	for _, job := range jobs {
		c.Set(job.key, job.data)
		job.source.SetCache(job.data)
		registerSourceForCleanup(c, job.source)
	}
	return nil
}
