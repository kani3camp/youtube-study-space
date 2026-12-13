package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSplitPrefixObjectsKeepsRawMarkersSeparate(t *testing.T) {
	t.Parallel()

	nonRaw, rawMarkers := splitPrefixObjects(prefixInventory{
		Prefix:          "raw/",
		ContainsRawChat: true,
		Objects: []objectRef{
			{Name: "raw/all_namespaces/kind_users/output-0"},
			{Name: "raw/all_namespaces/kind_live-chat-history/output-0"},
			{Name: "raw/snapshot.overall_export_metadata"},
		},
	})
	if len(nonRaw) != 2 {
		t.Fatalf("len(nonRaw) = %d, want 2", len(nonRaw))
	}
	if len(rawMarkers) != 1 {
		t.Fatalf("len(rawMarkers) = %d, want 1", len(rawMarkers))
	}
	if !strings.Contains(rawMarkers[0].Name, rawLiveChatPathMarker) {
		t.Fatalf("raw marker = %q, want live-chat marker", rawMarkers[0].Name)
	}
}

func TestDeleteWaveStopsAtFirstFailingPrefix(t *testing.T) {
	t.Parallel()

	candidates := []prefixInventory{
		rawPrefixCreated("a/", retentionTestNow, "COLDLINE"),
		rawPrefixCreated("b/", retentionTestNow, "COLDLINE"),
		rawPrefixCreated("c/", retentionTestNow, "COLDLINE"),
	}
	failing := "b/all_namespaces/kind_users/output-0"

	var mu sync.Mutex
	deleted := make(map[string]bool)
	deleteObject := func(_ context.Context, object objectRef) error {
		if object.Name == failing {
			return errors.New("retention policy prevents deletion")
		}
		mu.Lock()
		defer mu.Unlock()
		deleted[object.Name] = true
		return nil
	}

	summary, err := deleteWave(context.Background(), candidates, 4, time.Hour, nil, deleteObject)
	if err == nil {
		t.Fatal("deleteWave() error = nil, want failure")
	}
	if summary.DeletedPrefixes != 1 {
		t.Fatalf("DeletedPrefixes = %d, want 1", summary.DeletedPrefixes)
	}
	for _, object := range candidates[0].Objects {
		if !deleted[object.Name] {
			t.Fatalf("object %q of the completed prefix was not deleted", object.Name)
		}
	}
	for _, object := range candidates[1].Objects {
		if strings.Contains(object.Name, rawLiveChatPathMarker) && deleted[object.Name] {
			t.Fatalf("raw marker %q of the failing prefix was deleted", object.Name)
		}
	}
	for _, object := range candidates[2].Objects {
		if deleted[object.Name] {
			t.Fatalf("object %q of a prefix after the failure was deleted", object.Name)
		}
	}
}

func TestDeleteObjectsBoundedCapsConcurrency(t *testing.T) {
	t.Parallel()

	const concurrency = 4
	objects := make([]objectRef, 24)
	for i := range objects {
		objects[i] = objectRef{Name: "object"}
	}

	var inFlight atomic.Int64
	var maxInFlight atomic.Int64
	deleteObject := func(context.Context, objectRef) error {
		current := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			maximum := maxInFlight.Load()
			if current <= maximum || maxInFlight.CompareAndSwap(maximum, current) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		return nil
	}

	summary, err := deleteObjectsBounded(
		context.Background(),
		"test",
		objects,
		concurrency,
		time.Hour,
		&bytes.Buffer{},
		deleteObject,
	)
	if err != nil {
		t.Fatalf("deleteObjectsBounded() error = %v", err)
	}
	if summary.Deleted != int64(len(objects)) || summary.Failed != 0 || summary.Skipped != 0 {
		t.Fatalf("summary = %#v", summary)
	}
	if got := maxInFlight.Load(); got > concurrency {
		t.Fatalf("max in-flight = %d, want <= %d", got, concurrency)
	}
	if got := maxInFlight.Load(); got < 2 {
		t.Fatalf("max in-flight = %d, want concurrent deletion", got)
	}
}

func TestDeleteObjectsBoundedReportsPartialFailures(t *testing.T) {
	t.Parallel()

	objects := []objectRef{{Name: "ok-1"}, {Name: "fail"}, {Name: "ok-2"}}
	deleteObject := func(_ context.Context, object objectRef) error {
		if object.Name == "fail" {
			return errors.New("boom")
		}
		return nil
	}

	summary, err := deleteObjectsBounded(
		context.Background(),
		"non-raw",
		objects,
		2,
		time.Hour,
		&bytes.Buffer{},
		deleteObject,
	)
	if err == nil {
		t.Fatal("deleteObjectsBounded() error = nil, want failure")
	}
	if summary.Deleted != 2 || summary.Failed != 1 || summary.Skipped != 0 {
		t.Fatalf("summary = %#v, want deleted=2 failed=1 skipped=0", summary)
	}
	if !strings.Contains(err.Error(), "rerun preview before retrying") {
		t.Fatalf("error = %q, want rerun-preview guidance", err)
	}
}

func TestDeleteObjectsBoundedRespectsContextCancellation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	objects := []objectRef{{Name: "one"}, {Name: "two"}}
	var calls atomic.Int64
	deleteObject := func(context.Context, objectRef) error {
		calls.Add(1)
		return nil
	}

	summary, err := deleteObjectsBounded(
		ctx,
		"test",
		objects,
		2,
		time.Hour,
		&bytes.Buffer{},
		deleteObject,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("delete calls = %d, want 0", calls.Load())
	}
	if summary.Skipped != int64(len(objects)) {
		t.Fatalf("summary = %#v, want all objects skipped", summary)
	}
}

func TestDeleteObjectsBoundedWritesProgress(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	objects := []objectRef{{Name: "one"}, {Name: "two"}}
	summary, err := deleteObjectsBounded(
		context.Background(),
		"raw-marker",
		objects,
		1,
		time.Hour,
		&output,
		func(context.Context, objectRef) error { return nil },
	)
	if err != nil {
		t.Fatalf("deleteObjectsBounded() error = %v", err)
	}
	if summary.Deleted != 2 {
		t.Fatalf("summary = %#v", summary)
	}
	got := output.String()
	if !strings.Contains(got, "phase=raw-marker started") || !strings.Contains(got, "phase=raw-marker finished") {
		t.Fatalf("progress output = %q", got)
	}
}

func TestDeleteWaveRefusesPrefixWithoutRawMarker(t *testing.T) {
	t.Parallel()

	clean := prefixInventory{
		Prefix:  "clean/",
		Objects: []objectRef{{Name: "clean/all_namespaces/kind_users/output-0"}},
	}
	var deleted atomic.Int64
	deleteObject := func(context.Context, objectRef) error {
		deleted.Add(1)
		return nil
	}
	if _, err := deleteWave(context.Background(), []prefixInventory{clean}, 4, time.Hour, nil, deleteObject); err == nil {
		t.Fatal("deleteWave() error = nil for a prefix without a raw-chat marker")
	}
	if deleted.Load() != 0 {
		t.Fatalf("deleted %d objects of a clean prefix, want 0", deleted.Load())
	}
}

func TestDeleteWaveDeletesRawMarkersAfterNonRawObjectsOfEachPrefix(t *testing.T) {
	t.Parallel()

	candidates := []prefixInventory{
		rawPrefixCreated("a/", retentionTestNow, "COLDLINE"),
		rawPrefixCreated("b/", retentionTestNow, "COLDLINE"),
	}
	var mu sync.Mutex
	var order []string
	deleteObject := func(_ context.Context, object objectRef) error {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, object.Name)
		return nil
	}

	summary, err := deleteWave(context.Background(), candidates, 4, time.Hour, nil, deleteObject)
	if err != nil {
		t.Fatalf("deleteWave() error = %v", err)
	}
	if summary.DeletedPrefixes != 2 || summary.DeletedObjects != int64(2*testRawObjectsPerPrefix) {
		t.Fatalf("summary = %+v, want 2 prefixes and %d objects", summary, 2*testRawObjectsPerPrefix)
	}
	position := make(map[string]int, len(order))
	for i, name := range order {
		position[name] = i
	}
	for _, prefix := range candidates {
		nonRaw, rawMarkers := splitPrefixObjects(prefix)
		for _, raw := range rawMarkers {
			for _, other := range nonRaw {
				if position[raw.Name] < position[other.Name] {
					t.Fatalf("raw marker %q deleted before %q", raw.Name, other.Name)
				}
			}
		}
	}
	lastOfA := position[candidates[0].Objects[0].Name]
	for _, object := range candidates[0].Objects {
		lastOfA = max(lastOfA, position[object.Name])
	}
	for _, object := range candidates[1].Objects {
		if position[object.Name] < lastOfA {
			t.Fatalf("object %q of the second prefix deleted before the first prefix finished", object.Name)
		}
	}
}
