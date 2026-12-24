package main

import (
	"time"

	"fiatjaf.com/nostr/sdk"
	"fiatjaf.com/nostr/sdk/cache"
)

const missingProfileTTL = time.Minute

// metadataCache forgets about profiles that were not found much sooner than the
// ones that were. The sdk caches both for hours, so a single failed fetch would
// leave a page without name and picture for all that time.
type metadataCache struct {
	cache.Cache32[sdk.ProfileMetadata]
}

func (c metadataCache) SetWithTTL(k [32]byte, v sdk.ProfileMetadata, d time.Duration) bool {
	if v.Event == nil {
		d = min(d, missingProfileTTL)
	}
	return c.Cache32.SetWithTTL(k, v, d)
}
