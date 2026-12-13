package main

import (
	"fmt"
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

func cleanPrefix(name string, created time.Time) prefixInventory {
	return prefixInventory{
		Prefix:          name,
		Objects:         []objectRef{{Name: name + "all_namespaces/kind_users/output-0", Size: 10, Created: created}},
		ObjectCount:     1,
		Bytes:           10,
		LatestCreatedAt: created,
	}
}

func TestBuildPreviewReportsRawChatAbsentForCleanRecentBucket(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 13, 3, 0, 0, 0, time.UTC)
	inventory := bucketInventory{Prefixes: []prefixInventory{
		cleanPrefix("clean-1/", now.Add(-48*time.Hour)),
		cleanPrefix("clean-2/", now.Add(-24*time.Hour)),
	}}
	got := buildPreview(now, testGCSTarget("backup-bucket"), inventory, 0)
	if !got.RawChatAbsent {
		t.Fatalf("RawChatAbsent = false, checks = %#v", got.SafetyChecks)
	}
	if got.RawChatSnapshotPrefixes != 0 || got.CandidateRawChatSnapshotPrefixes != 0 {
		t.Fatalf("raw/deletable = %d/%d, want 0/0", got.RawChatSnapshotPrefixes, got.CandidateRawChatSnapshotPrefixes)
	}
}

func TestBuildPreviewReportsRawChatPresence(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 13, 3, 0, 0, 0, time.UTC)
	recentClean := cleanPrefix("clean/", now.Add(-24*time.Hour))
	tests := map[string]struct {
		inventory    bucketInventory
		firestoreRaw int64
	}{
		"raw snapshot reappeared": {
			inventory: bucketInventory{Prefixes: []prefixInventory{
				rawPrefixWithObjects("raw/", now.Add(-48*time.Hour), 3),
				recentClean,
			}},
		},
		"firestore raw rows reappeared": {
			inventory:    bucketInventory{Prefixes: []prefixInventory{recentClean}},
			firestoreRaw: 1,
		},
		"versioning enabled": {
			inventory: bucketInventory{Prefixes: []prefixInventory{recentClean}, VersioningEnabled: true},
		},
		"export stopped": {
			inventory: bucketInventory{Prefixes: []prefixInventory{cleanPrefix("old/", now.Add(-96*time.Hour))}},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := buildPreview(now, testGCSTarget("backup-bucket"), tc.inventory, tc.firestoreRaw)
			if got.RawChatAbsent {
				t.Fatalf("RawChatAbsent = true, checks = %#v", got.SafetyChecks)
			}
		})
	}
}

func TestTopLevelPrefix(t *testing.T) {
	t.Parallel()

	if got := topLevelPrefix("2026-08-13T15:00:06_83201/all_namespaces/kind_users/output-0"); got != "2026-08-13T15:00:06_83201/" {
		t.Fatalf("topLevelPrefix() = %q", got)
	}
}
