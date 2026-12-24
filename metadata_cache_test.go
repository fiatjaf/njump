package main

import (
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/sdk"
	"fiatjaf.com/nostr/sdk/cache"
)

type ttlRecorder struct {
	cache.Cache32[sdk.ProfileMetadata]
	ttl time.Duration
}

func (r *ttlRecorder) SetWithTTL(k [32]byte, v sdk.ProfileMetadata, d time.Duration) bool {
	r.ttl = d
	return true
}

func TestMetadataCacheForgetsMissingProfilesSooner(t *testing.T) {
	rec := &ttlRecorder{}
	c := metadataCache{rec}

	c.SetWithTTL([32]byte{1}, sdk.ProfileMetadata{}, 6*time.Hour)
	if rec.ttl != missingProfileTTL {
		t.Fatalf("missing profile cached for %s, want %s", rec.ttl, missingProfileTTL)
	}

	c.SetWithTTL([32]byte{1}, sdk.ProfileMetadata{Event: &nostr.Event{}}, 6*time.Hour)
	if rec.ttl != 6*time.Hour {
		t.Fatalf("found profile cached for %s, want 6h", rec.ttl)
	}
}
