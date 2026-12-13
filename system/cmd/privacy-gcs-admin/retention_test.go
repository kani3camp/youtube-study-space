package main

import (
	"strings"
	"testing"
	"time"
)

const (
	day                     = 24 * time.Hour
	productionRetention     = 93 * day
	testRawObjectsPerPrefix = 3
)

var retentionTestNow = time.Date(2026, time.December, 13, 3, 0, 0, 0, time.UTC)

// rawPrefixCreated builds a complete raw-chat snapshot prefix whose objects
// were all written at created.
func rawPrefixCreated(name string, created time.Time, storageClass string) prefixInventory {
	prefix := prefixInventory{
		Prefix:          name,
		LatestCreatedAt: created,
		ContainsRawChat: true,
	}
	for _, objectName := range []string{
		name + "all_namespaces/kind_users/output-0",
		name + "all_namespaces/kind_live-chat-history/output-0",
		name + name[:len(name)-1] + ".overall_export_metadata",
	} {
		prefix.Objects = append(prefix.Objects, objectRef{
			Name:         objectName,
			Size:         10,
			Created:      created,
			StorageClass: storageClass,
		})
		prefix.ObjectCount++
		prefix.Bytes += 10
	}
	return prefix
}

// retentionInventory returns raw-chat prefixes at the given ages followed by
// enough recent clean snapshots to satisfy every non-retention safety check.
func retentionInventory(retention time.Duration, rawAges ...time.Duration) bucketInventory {
	inventory := bucketInventory{RetentionPeriod: retention, StorageClass: "COLDLINE"}
	for i, age := range rawAges {
		created := retentionTestNow.Add(-age)
		inventory.Prefixes = append(inventory.Prefixes, rawPrefixCreated(
			created.Format("2006-01-02")+"T15:00:0"+string(rune('0'+i))+"/",
			created,
			"COLDLINE",
		))
	}
	for i := minimumCleanSnapshotsAfterRaw; i >= 1; i-- {
		created := retentionTestNow.Add(-time.Duration(i) * day)
		inventory.Prefixes = append(inventory.Prefixes, prefixInventory{
			Prefix:          "clean-" + created.Format("2006-01-02") + "/",
			ObjectCount:     2,
			LatestCreatedAt: created,
		})
	}
	return inventory
}

func TestBuildPreviewSelectsOnlyRetentionExpiredRawPrefixes(t *testing.T) {
	t.Parallel()

	inventory := retentionInventory(productionRetention, 120*day, 95*day, 60*day)
	got := buildPreview(retentionTestNow, testGCSTarget("backup-bucket"), inventory, 0)

	if !got.ReadyToApply {
		t.Fatalf("ReadyToApply = false, safety checks = %#v", got.SafetyChecks)
	}
	if got.RawChatSnapshotPrefixes != 3 || got.CandidateRawChatSnapshotPrefixes != 2 || got.RetainedRawChatSnapshotPrefixes != 1 {
		t.Fatalf("raw/candidate/retained = %d/%d/%d, want 3/2/1",
			got.RawChatSnapshotPrefixes, got.CandidateRawChatSnapshotPrefixes, got.RetainedRawChatSnapshotPrefixes)
	}
	if got.CandidateObjectCount != 2*testRawObjectsPerPrefix {
		t.Fatalf("CandidateObjectCount = %d, want %d", got.CandidateObjectCount, 2*testRawObjectsPerPrefix)
	}
	if got.NewestCandidatePrefix != inventory.Prefixes[1].Prefix {
		t.Fatalf("NewestCandidatePrefix = %q, want %q", got.NewestCandidatePrefix, inventory.Prefixes[1].Prefix)
	}
	wantNext := formatTime(retentionTestNow.Add(-60 * day).Add(productionRetention).Add(retentionSafetyMargin))
	if got.NextRawChatDeletableAt != wantNext || got.LastRawChatDeletableAt != wantNext {
		t.Fatalf("next/last deletable = %q/%q, want %q", got.NextRawChatDeletableAt, got.LastRawChatDeletableAt, wantNext)
	}
	if !strings.Contains(got.RequiredConfirmation, "DELETE 2 ") || !strings.Contains(got.RequiredConfirmation, "LEAVING 1 RAW SNAPSHOTS SET "+got.CandidateSetSHA256[:16]) {
		t.Fatalf("RequiredConfirmation does not bind the wave: %q", got.RequiredConfirmation)
	}
	if got.CandidateEarlyDeletionObjects != 0 {
		t.Fatalf("CandidateEarlyDeletionObjects = %d, want 0 for COLDLINE objects past retention", got.CandidateEarlyDeletionObjects)
	}
	if got.CandidateStorageClassObjects["COLDLINE"] != 2*testRawObjectsPerPrefix {
		t.Fatalf("CandidateStorageClassObjects = %#v", got.CandidateStorageClassObjects)
	}
}

func TestBuildPreviewRefusesWhenEveryRawPrefixIsRetained(t *testing.T) {
	t.Parallel()

	got := buildPreview(retentionTestNow, testGCSTarget("backup-bucket"), retentionInventory(productionRetention, 80*day, 70*day), 0)
	if got.ReadyToApply || got.RequiredConfirmation != "" {
		t.Fatalf("ReadyToApply/RequiredConfirmation = %t/%q, want false/empty", got.ReadyToApply, got.RequiredConfirmation)
	}
	if got.CandidateRawChatSnapshotPrefixes != 0 || got.RetainedRawChatSnapshotPrefixes != 2 {
		t.Fatalf("candidate/retained = %d/%d, want 0/2", got.CandidateRawChatSnapshotPrefixes, got.RetainedRawChatSnapshotPrefixes)
	}
}

func TestBuildPreviewExcludesWholePrefixWhenOneObjectIsBlocked(t *testing.T) {
	t.Parallel()

	tests := map[string]func(object *objectRef){
		"temporary hold":    func(object *objectRef) { object.TemporaryHold = true },
		"event-based hold":  func(object *objectRef) { object.EventBasedHold = true },
		"newer object":      func(object *objectRef) { object.Created = retentionTestNow.Add(-10 * day) },
		"server retention":  func(object *objectRef) { object.RetentionExpiration = retentionTestNow.Add(day) },
		"object retention":  func(object *objectRef) { object.RetainUntil = retentionTestNow.Add(day) },
		"within skew guard": func(object *objectRef) { object.RetentionExpiration = retentionTestNow.Add(-retentionSafetyMargin / 2) },
	}
	for name, block := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			inventory := retentionInventory(productionRetention, 120*day, 110*day)
			blocked := &inventory.Prefixes[1]
			blocked.Objects = append([]objectRef(nil), blocked.Objects...)
			block(&blocked.Objects[0])

			got := buildPreview(retentionTestNow, testGCSTarget("backup-bucket"), inventory, 0)
			if got.CandidateRawChatSnapshotPrefixes != 1 || got.CandidateObjectCount != testRawObjectsPerPrefix {
				t.Fatalf("candidate prefixes/objects = %d/%d, want 1/%d",
					got.CandidateRawChatSnapshotPrefixes, got.CandidateObjectCount, testRawObjectsPerPrefix)
			}
			if got.NewestCandidatePrefix != inventory.Prefixes[0].Prefix {
				t.Fatalf("NewestCandidatePrefix = %q, want %q", got.NewestCandidatePrefix, inventory.Prefixes[0].Prefix)
			}
			if got.RetainedRawChatSnapshotPrefixes+got.HeldRawChatSnapshotPrefixes != 1 {
				t.Fatalf("retained+held = %d+%d, want 1", got.RetainedRawChatSnapshotPrefixes, got.HeldRawChatSnapshotPrefixes)
			}
		})
	}
}

func TestBuildPreviewWithoutBucketRetentionReportsEarlyDeletion(t *testing.T) {
	t.Parallel()

	inventory := retentionInventory(0, 50*day)
	got := buildPreview(retentionTestNow, testGCSTarget("backup-bucket"), inventory, 0)
	if got.CandidateRawChatSnapshotPrefixes != 1 {
		t.Fatalf("CandidateRawChatSnapshotPrefixes = %d, want 1", got.CandidateRawChatSnapshotPrefixes)
	}
	if got.CandidateEarlyDeletionObjects != testRawObjectsPerPrefix {
		t.Fatalf("CandidateEarlyDeletionObjects = %d, want %d", got.CandidateEarlyDeletionObjects, testRawObjectsPerPrefix)
	}
}

func TestVerifyWaveDeleted(t *testing.T) {
	t.Parallel()

	inventory := retentionInventory(productionRetention, 120*day, 95*day, 60*day, 50*day)
	candidates := selectCandidatePrefixes(retentionTestNow, inventory)
	if len(candidates) != 2 {
		t.Fatalf("len(candidates) = %d, want 2", len(candidates))
	}
	withPrefixes := func(prefixes ...prefixInventory) bucketInventory {
		return bucketInventory{RetentionPeriod: productionRetention, Prefixes: prefixes}
	}
	retainedA, retainedB := inventory.Prefixes[2], inventory.Prefixes[3]

	if err := verifyWaveDeleted(candidates, inventory, withPrefixes(inventory.Prefixes[2:]...)); err != nil {
		t.Fatalf("verifyWaveDeleted() error = %v", err)
	}
	failures := map[string]bucketInventory{
		"wave prefix still live": withPrefixes(inventory.Prefixes[1:]...),
		"raw prefix swapped": withPrefixes(
			retainedA,
			rawPrefixCreated("late-raw/", retentionTestNow, "COLDLINE"),
		),
		"retained raw prefix disappeared": withPrefixes(retainedB),
	}
	for name, post := range failures {
		if err := verifyWaveDeleted(candidates, inventory, post); err == nil {
			t.Fatalf("%s: verifyWaveDeleted() error = nil", name)
		}
	}
}

func TestBuildPreviewFailsClosedOnIncompleteMetadata(t *testing.T) {
	t.Parallel()

	inventory := retentionInventory(productionRetention, 120*day, 110*day)
	inventory.Prefixes[1].Objects = append([]objectRef(nil), inventory.Prefixes[1].Objects...)
	inventory.Prefixes[1].Objects[0].Created = time.Time{}

	got := buildPreview(retentionTestNow, testGCSTarget("backup-bucket"), inventory, 0)
	if got.CandidateRawChatSnapshotPrefixes != 1 || got.IncompleteRawChatPrefixes != 1 {
		t.Fatalf("candidate/incomplete = %d/%d, want 1/1", got.CandidateRawChatSnapshotPrefixes, got.IncompleteRawChatPrefixes)
	}
	if got.ReadyToApply || got.RequiredConfirmation != "" {
		t.Fatalf("ReadyToApply/RequiredConfirmation = %t/%q, want false/empty with incomplete metadata", got.ReadyToApply, got.RequiredConfirmation)
	}

	empty := retentionInventory(productionRetention, 120*day)
	empty.Prefixes[0].Objects = nil
	if candidates := selectCandidatePrefixes(retentionTestNow, empty); len(candidates) != 0 {
		t.Fatalf("selectCandidatePrefixes() = %d prefixes for a prefix without listed objects, want 0", len(candidates))
	}
}

func TestConfirmationTokenBindsCandidateObjectSet(t *testing.T) {
	t.Parallel()

	inventory := retentionInventory(productionRetention, 120*day, 110*day)
	before := buildPreview(retentionTestNow, testGCSTarget("backup-bucket"), inventory, 0)

	inventory.Prefixes[0].Objects = append([]objectRef(nil), inventory.Prefixes[0].Objects...)
	inventory.Prefixes[0].Objects[0].Generation++
	after := buildPreview(retentionTestNow, testGCSTarget("backup-bucket"), inventory, 0)

	if before.CandidateObjectCount != after.CandidateObjectCount || before.CandidateRawChatSnapshotPrefixes != after.CandidateRawChatSnapshotPrefixes {
		t.Fatal("test setup must keep candidate counts unchanged")
	}
	if before.RequiredConfirmation == "" || before.RequiredConfirmation == after.RequiredConfirmation {
		t.Fatalf("RequiredConfirmation did not change when a candidate generation changed: %q", after.RequiredConfirmation)
	}
}

func TestBuildPreviewOmitsDeadlinesWhenNothingIsRetained(t *testing.T) {
	t.Parallel()

	got := buildPreview(retentionTestNow, testGCSTarget("backup-bucket"), retentionInventory(productionRetention, 120*day, 110*day), 0)
	if got.CandidateRawChatSnapshotPrefixes != 2 {
		t.Fatalf("CandidateRawChatSnapshotPrefixes = %d, want 2", got.CandidateRawChatSnapshotPrefixes)
	}
	if got.NextRawChatDeletableAt != "" || got.LastRawChatDeletableAt != "" {
		t.Fatalf("next/last deletable = %q/%q, want empty", got.NextRawChatDeletableAt, got.LastRawChatDeletableAt)
	}
}

func TestEligibleAtBoundary(t *testing.T) {
	t.Parallel()

	boundary := retentionTestNow.Add(-retentionSafetyMargin)
	if !(prefixEligibility{DeletableAt: boundary}).eligibleAt(retentionTestNow) {
		t.Fatal("eligibleAt() = false exactly at the safety margin")
	}
	if (prefixEligibility{DeletableAt: boundary.Add(time.Nanosecond)}).eligibleAt(retentionTestNow) {
		t.Fatal("eligibleAt() = true inside the safety margin")
	}
}

func TestFormatDeadlineRoundsUp(t *testing.T) {
	t.Parallel()

	base := time.Date(2027, time.January, 6, 15, 0, 7, 0, time.UTC)
	if got := formatDeadline(base); got != "2027-01-06T15:00:07Z" {
		t.Fatalf("formatDeadline(whole second) = %q", got)
	}
	if got := formatDeadline(base.Add(time.Millisecond)); got != "2027-01-06T15:00:08Z" {
		t.Fatalf("formatDeadline(sub-second) = %q", got)
	}
}
