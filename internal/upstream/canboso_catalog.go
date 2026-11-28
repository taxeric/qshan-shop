package upstream

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const canbosoCatalogTTL = time.Minute

type canbosoCatalogEntry struct {
	products   []UpstreamProduct
	validUntil time.Time
	retryAt    time.Time
}

var canbosoCatalogs = struct {
	sync.Mutex
	entries map[string]canbosoCatalogEntry
	refresh singleflight.Group
}{entries: make(map[string]canbosoCatalogEntry)}

// CanbosoCatalogRetryAfter exposes the cooldown without exposing the upstream body.
func CanbosoCatalogRetryAfter(err error) time.Duration {
	var failure *canbosoHTTPError
	if errors.As(err, &failure) && failure.status == http.StatusTooManyRequests {
		return max(failure.retryAfter, time.Second)
	}
	return 0
}

func (a *CanbosoAdapter) loadProducts(ctx context.Context, reuseSnapshot bool) ([]UpstreamProduct, error) {
	key := a.PurchaseIdentity()
	now := time.Now()
	canbosoCatalogs.Lock()
	entry := canbosoCatalogs.entries[key]
	canbosoCatalogs.Unlock()
	if retryAfter := entry.retryAt.Sub(now); retryAfter > 0 {
		return nil, &canbosoHTTPError{status: http.StatusTooManyRequests, retryAfter: retryAfter}
	}
	if reuseSnapshot && now.Before(entry.validUntil) {
		return entry.products, nil
	}

	refresh := canbosoCatalogs.refresh.DoChan(key, func() (any, error) {
		products, err := a.fetchProducts(ctx)
		now := time.Now()
		canbosoCatalogs.Lock()
		defer canbosoCatalogs.Unlock()
		for key, entry := range canbosoCatalogs.entries {
			if !now.Before(entry.validUntil) && !now.Before(entry.retryAt) {
				delete(canbosoCatalogs.entries, key)
			}
		}
		if err == nil {
			canbosoCatalogs.entries[key] = canbosoCatalogEntry{products: products, validUntil: now.Add(canbosoCatalogTTL)}
		} else if retryAfter := CanbosoCatalogRetryAfter(err); retryAfter > 0 {
			canbosoCatalogs.entries[key] = canbosoCatalogEntry{retryAt: now.Add(retryAfter)}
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
