package main

import (
	"strings"
	"time"
)

// retentionSafetyMargin absorbs clock skew between this host and GCS. A prefix
// becomes a candidate only after every object has been deletable for at least
// this long, so a slightly fast local clock cannot start deleting a prefix whose
// raw marker objects GCS still refuses to delete.
const retentionSafetyMargin = time.Hour

// minimumStorageDurations are the GCS minimum storage durations per storage
// class. Deleting an object earlier is billed as if it were stored for the full
// duration (early deletion fee).
var minimumStorageDurations = map[string]time.Duration{
	"NEARLINE": 30 * 24 * time.Hour,
	"COLDLINE": 90 * 24 * time.Hour,
	"ARCHIVE":  365 * 24 * time.Hour,
}

// prefixEligibility is the deletion eligibility of one complete snapshot
// prefix. A prefix is deletable only as a whole: if any object is held or still
// under retention, the entire prefix is excluded from the current wave.
type prefixEligibility struct {
	Held bool
	// DeletableAt is the earliest time at which every object in the prefix is
	// outside bucket retention, server-reported retention and object retention.
	DeletableAt time.Time
}

func (e prefixEligibility) eligibleAt(now time.Time) bool {
	return !e.Held && !e.DeletableAt.After(now.Add(-retentionSafetyMargin))
}

// objectDeletableAt returns the earliest time GCS allows deleting the object
// with respect to retention. The bucket retention period is applied in addition
// to the server-reported RetentionExpirationTime so that a missing or stale
// listing field cannot make an object look deletable earlier than the current
// bucket policy allows.
func objectDeletableAt(object objectRef, bucketRetention time.Duration) time.Time {
	deletableAt := object.Created
	if bucketRetention > 0 {
		deletableAt = latest(deletableAt, object.Created.Add(bucketRetention))
	}
	deletableAt = latest(deletableAt, object.RetentionExpiration)
	deletableAt = latest(deletableAt, object.RetainUntil)
	return deletableAt
}

func evaluatePrefix(prefix prefixInventory, bucketRetention time.Duration) prefixEligibility {
	var eligibility prefixEligibility
	for _, object := range prefix.Objects {
		if object.TemporaryHold || object.EventBasedHold {
			eligibility.Held = true
		}
		eligibility.DeletableAt = latest(eligibility.DeletableAt, objectDeletableAt(object, bucketRetention))
	}
	return eligibility
}

// earlyDeletionObjects counts objects that would incur an early deletion fee if
// deleted at now. It uses the object creation time, which matches the start of
// the minimum storage duration for objects that were never rewritten into a
// different storage class.
func earlyDeletionObjects(prefix prefixInventory, now time.Time) int64 {
	var count int64
	for _, object := range prefix.Objects {
		minimum, ok := minimumStorageDurations[strings.ToUpper(object.StorageClass)]
		if ok && now.Sub(object.Created) < minimum {
			count++
		}
	}
	return count
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
