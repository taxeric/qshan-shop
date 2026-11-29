package upstream

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const catalogSnapshotTTL = time.Minute

type catalogSnapshot struct {
	products   []UpstreamProduct
	validUntil time.Time
	retryAt    time.Time
}

var catalogSnapshots = struct {
	sync.Mutex
	entries map[string]catalogSnapshot
	refresh singleflight.Group
}{entries: make(map[string]catalogSnapshot)}

type catalogRateLimitError struct {
	after time.Duration
}

func (e *catalogRateLimitError) Error() string { return "upstream catalog returned HTTP 429" }

// CatalogRetryAfter exposes the cooldown without exposing the upstream body.
func CatalogRetryAfter(err error) time.Duration {
	var limited *catalogRateLimitError
	if errors.As(err, &limited) {
		return max(limited.after, time.Second)
	}
	var failure *canbosoHTTPError
	if errors.As(err, &failure) && failure.status == http.StatusTooManyRequests {
		return max(failure.retryAfter, time.Second)
	}
	return 0
}

func loadCatalogSnapshot(ctx context.Context, key string, reuseSnapshot bool, fetch func(context.Context) ([]UpstreamProduct, error)) ([]UpstreamProduct, error) {
	now := time.Now()
	catalogSnapshots.Lock()
	entry := catalogSnapshots.entries[key]
	catalogSnapshots.Unlock()
	if retryAfter := entry.retryAt.Sub(now); retryAfter > 0 {
		return nil, &catalogRateLimitError{after: retryAfter}
	}
	if reuseSnapshot && now.Before(entry.validUntil) {
		return entry.products, nil
	}

	refresh := catalogSnapshots.refresh.DoChan(key, func() (any, error) {
		products, err := fetch(ctx)
		now := time.Now()
		catalogSnapshots.Lock()
		defer catalogSnapshots.Unlock()
		for key, entry := range catalogSnapshots.entries {
			if !now.Before(entry.validUntil) && !now.Before(entry.retryAt) {
				delete(catalogSnapshots.entries, key)
			}
		}
		if err == nil {
			catalogSnapshots.entries[key] = catalogSnapshot{products: products, validUntil: now.Add(catalogSnapshotTTL)}
		} else if retryAfter := CatalogRetryAfter(err); retryAfter > 0 {
			catalogSnapshots.entries[key] = catalogSnapshot{retryAt: now.Add(retryAfter)}
		}
		return products, err
	})
	select {
	case result := <-refresh:
		if result.Err != nil {
			return nil, result.Err
		}
		return result.Val.([]UpstreamProduct), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// paginateCatalog provides pagination for an upstream's complete catalog response.
func paginateCatalog(products []UpstreamProduct, page, pageSize int) *ProductListResult {
	total := len(products)
	start, end := total, total
	if page-1 <= total/pageSize {
		start = (page - 1) * pageSize
		end = start + min(pageSize, total-start)
	}
	return &ProductListResult{
		Total: total, Items: products[start:end], Page: page, PageSize: pageSize, FullSnapshot: true,
	}
}
