package service

import (
	"sort"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"golang.org/x/sync/singleflight"
)

const kkaiGroupCacheSnapshotTTL = time.Minute

type kkaiGroupCacheSnapshot struct {
	fetchedAt time.Time
	result    perfmetrics.KKAIGroupBucketResult
}

var kkaiGroupCacheSnapshots = struct {
	sync.Mutex
	values map[string]kkaiGroupCacheSnapshot
	flight singleflight.Group
}{values: make(map[string]kkaiGroupCacheSnapshot)}

func queryKKAIGroupCacheBuckets(now time.Time, groups []string) perfmetrics.KKAIGroupBucketResult {
	keyBytes, err := common.Marshal(groups)
	if err != nil {
		return queryKKAIGroupHistoricalBuckets(now.Add(-24*time.Hour).Unix(), now.Unix(), groups)
	}
	key := string(keyBytes)
	lookup := func() (perfmetrics.KKAIGroupBucketResult, bool) {
		kkaiGroupCacheSnapshots.Lock()
		defer kkaiGroupCacheSnapshots.Unlock()
		snapshot, ok := kkaiGroupCacheSnapshots.values[key]
		return snapshot.result, ok && now.Sub(snapshot.fetchedAt) >= 0 && now.Sub(snapshot.fetchedAt) < kkaiGroupCacheSnapshotTTL
	}
	if result, ok := lookup(); ok {
		return result
	}
	value, _, _ := kkaiGroupCacheSnapshots.flight.Do(key, func() (any, error) {
		if result, ok := lookup(); ok {
			return result, nil
		}
		result := queryKKAIGroupHistoricalBuckets(now.Add(-24*time.Hour).Unix(), now.Unix(), groups)
		if result.RedisAvailable {
			kkaiGroupCacheSnapshots.Lock()
			if len(kkaiGroupCacheSnapshots.values) >= 64 {
				clear(kkaiGroupCacheSnapshots.values)
			}
			kkaiGroupCacheSnapshots.values[key] = kkaiGroupCacheSnapshot{fetchedAt: now, result: result}
			kkaiGroupCacheSnapshots.Unlock()
		}
		return result, nil
	})
	return value.(perfmetrics.KKAIGroupBucketResult)
}

func GetKKAIGroupStatuses(request KKAIGroupStatusRequest) (KKAIGroupStatusResult, error) {
	now := kkaiGroupStatusNow()
	window := normalizeKKAIGroupStatusWindow(request)
	groups := sortedKKAIGroupNames(request.UsableGroups)
	if len(groups) == 0 {
		return KKAIGroupStatusResult{
			GeneratedAt:   now.Unix(),
			Window:        window.name,
			WindowMinutes: window.minutes,
			WindowHours:   window.compatHours,
			DataSource:    perfmetrics.KKAIGroupDataSourceNone,
			Groups:        []KKAIGroupStatusEntry{},
		}, nil
	}

	startTs := now.Add(-time.Duration(window.minutes) * time.Minute).Unix()
	endTs := now.Unix()
	signals := queryKKAIGroupRecentSignals(groups, kkaiGroupRecentEventLimit)
	metrics := make(map[string]kkaiGroupMetrics, len(groups))
	dataSource := perfmetrics.KKAIGroupDataSourceNone
	redisAvailable := signals.RedisAvailable
	cacheRedisAvailable := false
	var historical perfmetrics.KKAIGroupBucketResult
	if window.minutes <= 60 {
		buckets := queryKKAIGroupMinuteBuckets(startTs, endTs, groups)
		mergeKKAIPerfBuckets(metrics, buckets.Buckets)
		dataSource = buckets.Source
		redisAvailable = buckets.RedisAvailable && signals.RedisAvailable
		cacheRedisAvailable = buckets.RedisAvailable
	} else {
		databaseBuckets, err := loadKKAIPerfMetricBuckets(startTs, endTs, groups)
		if err != nil {
			return KKAIGroupStatusResult{}, err
		}
		historical = queryKKAIGroupHistoricalBuckets(startTs, endTs, groups)
		metrics = mergeKKAIDatabaseAndLiveBuckets(databaseBuckets, historical.Buckets)
		dataSource = combinedKKAIGroupDataSource(len(databaseBuckets) > 0, historical.Source)
		redisAvailable = historical.RedisAvailable && signals.RedisAvailable
		cacheRedisAvailable = historical.RedisAvailable
	}
	cacheStartTs := now.Add(-24 * time.Hour).Unix()
	if window.minutes != 24*60 {
		if cacheRedisAvailable {
			historical = queryKKAIGroupCacheBuckets(now, groups)
		}
	}
	cacheBuckets := make([]perfmetrics.KKAIGroupBucket, 0, len(historical.Buckets))
	for _, bucket := range historical.Buckets {
		// Exclude the partial oldest bucket so no samples older than 24 hours
		// enter the cache rate.
		if bucket.BucketTs >= cacheStartTs && bucket.BucketTs <= endTs {
			cacheBuckets = append(cacheBuckets, bucket)
		}
	}
	cacheMetrics := make(map[string]kkaiGroupMetrics, len(groups))
	mergeKKAIPerfBuckets(cacheMetrics, cacheBuckets)

	profiles := request.AutoGroupProfiles
	if len(profiles) == 0 && len(request.AutoGroups) > 0 {
		profiles = map[string][]string{"auto": request.AutoGroups}
	}
	for profile, candidates := range profiles {
		applyKKAIAutoGroupMetricsForProfile(metrics, request.UsableGroups, profile, candidates)
		applyKKAIAutoGroupMetricsForProfile(cacheMetrics, request.UsableGroups, profile, candidates)
	}
	eventsByGroup := kkaiGroupRecentEventsByGroup(signals.Events, kkaiGroupRecentEventLimit)
	for profile, candidates := range profiles {
		applyKKAIAutoGroupEventsForProfile(eventsByGroup, request.UsableGroups, profile, candidates, kkaiGroupRecentEventLimit)
	}
	entries := make([]KKAIGroupStatusEntry, 0, len(groups))
	candyChecks := groupCandyChecks(now, groups)
	var quality map[string]*GroupQuality
	if request.IncludeQuality {
		quality = qualityGroupStatuses(now, groups, candyChecks)
	}
	for _, group := range groups {
		recentEvents := eventsByGroup[group]
		if recentEvents == nil {
			recentEvents = []KKAIGroupRecentEvent{}
		}
		entry := buildKKAIGroupStatusEntry(
			group,
			request.UsableGroups[group],
			metrics[group],
			now,
			window,
			dataSource,
			recentEvents,
		)
		if _, auto := profiles[group]; !auto && !IsAutoGroup(group) {
			ratio := GetUserGroupRatio(request.UserGroup, group)
			entry.Ratio = &ratio
			entry.CandyCheck = candyChecks[group]
			entry.Quality = quality[group]
		}
		entry.CacheStats = buildKKAIGroupCacheStats(cacheMetrics[group], historical.RedisAvailable)
		entries = append(entries, entry)
	}
	return KKAIGroupStatusResult{
		GeneratedAt:    now.Unix(),
		Window:         window.name,
		WindowMinutes:  window.minutes,
		WindowHours:    window.compatHours,
		DataSource:     dataSource,
		RedisAvailable: redisAvailable,
		Groups:         entries,
	}, nil
}

func normalizeKKAIGroupStatusWindow(request KKAIGroupStatusRequest) kkaiGroupStatusWindow {
	switch request.Window {
	case "now", "realtime", "live":
		return kkaiGroupStatusWindow{name: "now", minutes: 5, compatHours: 1, live: true, staleAfter: 2 * time.Minute}
	case "15m":
		return kkaiGroupStatusWindow{name: "15m", minutes: 15, compatHours: 1, staleAfter: 5 * time.Minute}
	case "1h":
		return kkaiGroupStatusWindow{name: "1h", minutes: 60, compatHours: 1, staleAfter: 15 * time.Minute}
	case "6h":
		return kkaiGroupStatusWindow{name: "6h", minutes: 360, compatHours: 6, staleAfter: 2 * time.Hour}
	case "24h":
		return kkaiGroupStatusWindow{name: "24h", minutes: 1440, compatHours: 24, staleAfter: 6 * time.Hour}
	}
	switch request.Hours {
	case 1:
		return kkaiGroupStatusWindow{name: "1h", minutes: 60, compatHours: 1, staleAfter: 15 * time.Minute}
	case 6:
		return kkaiGroupStatusWindow{name: "6h", minutes: 360, compatHours: 6, staleAfter: 2 * time.Hour}
	case 24:
		return kkaiGroupStatusWindow{name: "24h", minutes: 1440, compatHours: 24, staleAfter: 6 * time.Hour}
	default:
		return kkaiGroupStatusWindow{name: "now", minutes: 5, compatHours: 1, live: true, staleAfter: 2 * time.Minute}
	}
}

func sortedKKAIGroupNames(groups map[string]string) []string {
	names := make([]string, 0, len(groups))
	for group := range groups {
		names = append(names, group)
	}
	sort.Strings(names)
	return names
}
