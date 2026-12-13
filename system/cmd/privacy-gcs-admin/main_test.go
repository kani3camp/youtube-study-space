package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func testGCSTarget(bucketName string) gcsPurgeTarget {
	return gcsPurgeTarget{
		Environment: developmentEnvironment,
		ProjectID:   "youtube-study-space-dev",
		BucketName:  bucketName,
	}
}

// rawPrefixWithObjects builds a raw-chat prefix with count objects of 10 bytes
// each, all created at created.
func rawPrefixWithObjects(name string, created time.Time, count int) prefixInventory {
	prefix := prefixInventory{Prefix: name, LatestCreatedAt: created, ContainsRawChat: true}
	for i := range count {
		objectName := fmt.Sprintf("%sall_namespaces/kind_users/output-%d", name, i)
		if i == 0 {
			objectName = name + "all_namespaces/kind_live-chat-history/output-0"
		}
		prefix.Objects = append(prefix.Objects, objectRef{Name: objectName, Size: 10, Created: created})
		prefix.ObjectCount++
		prefix.Bytes += 10
	}
	return prefix
}

func readyPrefixInventory() (time.Time, []prefixInventory) {
	now := time.Date(2026, time.August, 14, 14, 15, 0, 0, time.UTC)
	oldRaw := time.Date(2026, time.August, 5, 15, 0, 0, 0, time.UTC)
	prefixes := []prefixInventory{
		rawPrefixWithObjects("raw-2026-08-05/", oldRaw, 12),
	}
	for day := 1; day <= minimumCleanSnapshotsAfterRaw; day++ {
		prefixes = append(prefixes, prefixInventory{
			Prefix:          "clean-" + time.Date(2026, time.August, day+6, 15, 0, 0, 0, time.UTC).Format("2006-01-02") + "/",
			ObjectCount:     9,
			Bytes:           90,
			LatestCreatedAt: time.Date(2026, time.August, day+6, 15, 0, 0, 0, time.UTC),
		})
	}
	return now, prefixes
}

func TestBuildPreviewReadyWhenFirestoreDrainedAndCleanSnapshotsFollow(t *testing.T) {
	t.Parallel()

	now, prefixes := readyPrefixInventory()
	got := buildPreview(now, testGCSTarget("backup-bucket"), bucketInventory{Prefixes: prefixes}, 0)

	if !got.ReadyToApply {
		t.Fatalf("ReadyToApply = false, safety checks = %#v", got.SafetyChecks)
	}
	if got.RawChatSnapshotPrefixes != 1 || got.CandidateRawChatSnapshotPrefixes != 1 {
		t.Fatalf("raw/candidate prefix counts = %d/%d, want 1/1", got.RawChatSnapshotPrefixes, got.CandidateRawChatSnapshotPrefixes)
	}
	if got.CandidateObjectCount != 12 || got.CandidateBytes != 120 {
		t.Fatalf("candidate objects/bytes = %d/%d, want 12/120", got.CandidateObjectCount, got.CandidateBytes)
	}
	if got.CleanSnapshotsAfterNewestRaw != minimumCleanSnapshotsAfterRaw {
		t.Fatalf("CleanSnapshotsAfterNewestRaw = %d, want %d", got.CleanSnapshotsAfterNewestRaw, minimumCleanSnapshotsAfterRaw)
	}
	if got.RequiredConfirmation == "" {
		t.Fatal("RequiredConfirmation is empty")
	}
	if !strings.Contains(got.RequiredConfirmation, "DEVELOPMENT PROJECT youtube-study-space-dev BUCKET backup-bucket") {
		t.Fatalf("RequiredConfirmation does not bind target: %q", got.RequiredConfirmation)
	}
}

func TestBuildPreviewRefusesUntilFirestoreRawChatDrains(t *testing.T) {
	t.Parallel()

	now, prefixes := readyPrefixInventory()
	got := buildPreview(now, testGCSTarget("backup-bucket"), bucketInventory{Prefixes: prefixes}, 1)
	if got.ReadyToApply {
		t.Fatal("ReadyToApply = true while Firestore raw chat rows remain")
	}
	if got.RequiredConfirmation != "" {
		t.Fatalf("RequiredConfirmation = %q, want empty", got.RequiredConfirmation)
	}
}

func TestBuildPreviewRefusesWhenNotEnoughCleanSnapshotsFollowRaw(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.August, 14, 14, 15, 0, 0, time.UTC)
	inventory := bucketInventory{Prefixes: []prefixInventory{
		rawPrefixWithObjects("raw/", now.Add(-48*time.Hour), 9),
		{
			Prefix:          "clean/",
			LatestCreatedAt: now.Add(-24 * time.Hour),
		},
	}}

	got := buildPreview(now, testGCSTarget("backup-bucket"), inventory, 0)
	if got.ReadyToApply {
		t.Fatalf("ReadyToApply = true, want false")
	}
	if got.CandidateRawChatSnapshotPrefixes != 1 {
		t.Fatalf("CandidateRawChatSnapshotPrefixes = %d, want 1", got.CandidateRawChatSnapshotPrefixes)
	}
	if got.RequiredConfirmation != "" {
		t.Fatalf("RequiredConfirmation = %q, want empty", got.RequiredConfirmation)
	}
}

func TestBuildPreviewRefusesWhenVersioningEnabled(t *testing.T) {
	t.Parallel()

	now, prefixes := readyPrefixInventory()
	got := buildPreview(now, testGCSTarget("backup-bucket"), bucketInventory{
		Prefixes:          prefixes,
		VersioningEnabled: true,
	}, 0)
	if got.ReadyToApply {
		t.Fatal("ReadyToApply = true with versioning enabled")
	}
}

func TestCheckApplyRequestRefusesMismatchedRequests(t *testing.T) {
	t.Parallel()

	now, prefixes := readyPrefixInventory()
	preview := buildPreview(now, testGCSTarget("backup-bucket"), bucketInventory{Prefixes: prefixes}, 0)
	valid := applyOptions{
		ExpectedPrefixes: preview.CandidateRawChatSnapshotPrefixes,
		ExpectedObjects:  preview.CandidateObjectCount,
		Confirm:          preview.RequiredConfirmation,
	}
	if err := checkApplyRequest(preview, valid); err != nil {
		t.Fatalf("checkApplyRequest(valid) error = %v", err)
	}

	notReady := preview
	notReady.ReadyToApply = false
	cases := map[string]struct {
		preview previewOutput
		mutate  func(*applyOptions)
	}{
		"prefix count":       {preview, func(o *applyOptions) { o.ExpectedPrefixes++ }},
		"object count":       {preview, func(o *applyOptions) { o.ExpectedObjects++ }},
		"token":              {preview, func(o *applyOptions) { o.Confirm += "X" }},
		"production flag":    {preview, func(o *applyOptions) { o.AllowProduction = true }},
		"safety checks fail": {notReady, func(*applyOptions) {}},
	}
	for name, tc := range cases {
		options := valid
		tc.mutate(&options)
		if err := checkApplyRequest(tc.preview, options); err == nil {
			t.Fatalf("%s: checkApplyRequest() error = nil", name)
		}
	}
}

func TestTopLevelPrefix(t *testing.T) {
	t.Parallel()

	if got := topLevelPrefix("2026-08-13T15:00:06_83201/all_namespaces/kind_users/output-0"); got != "2026-08-13T15:00:06_83201/" {
		t.Fatalf("topLevelPrefix() = %q", got)
	}
}
