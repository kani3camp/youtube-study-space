package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

const defaultDeleteConcurrency = 16

const deleteProgressInterval = 5 * time.Second

type objectDeleteFunc func(context.Context, objectRef) error

type deletionPhaseSummary struct {
	Phase   string
	Total   int64
	Deleted int64
	Failed  int64
	Skipped int64
}

type deletionResult struct {
	err error
}

type waveSummary struct {
	DeletedPrefixes int
	DeletedObjects  int64
}

// splitPrefixObjects splits one candidate prefix so that every raw marker
// object is deleted after all non-raw objects of the same prefix. A partially
// deleted prefix therefore still contains its raw marker and is rediscovered by
// the next preview.
func splitPrefixObjects(prefix prefixInventory) (nonRawObjects, rawMarkerObjects []objectRef) {
	for _, object := range prefix.Objects {
		if strings.Contains(object.Name, rawLiveChatPathMarker) {
			rawMarkerObjects = append(rawMarkerObjects, object)
			continue
		}
		nonRawObjects = append(nonRawObjects, object)
	}
	return nonRawObjects, rawMarkerObjects
}

// deleteWave deletes the candidate prefixes one prefix at a time and stops at
// the first prefix that cannot be deleted completely. At most one prefix is
// left partially deleted, and that prefix keeps its raw marker unless only raw
// marker deletions failed.
func deleteWave(
	ctx context.Context,
	candidates []prefixInventory,
	concurrency int,
	progressInterval time.Duration,
	progressWriter io.Writer,
	deleteObject objectDeleteFunc,
) (waveSummary, error) {
	var summary waveSummary
	if progressWriter == nil {
		progressWriter = io.Discard
	}
	if progressInterval <= 0 {
		progressInterval = deleteProgressInterval
	}
	writeProgress(progressWriter, "privacy-gcs-admin: delete wave started prefixes=%d\n", len(candidates))
	lastProgress := time.Now()
	for index, prefix := range candidates {
		if err := ctx.Err(); err != nil {
			return summary, fmt.Errorf(
				"delete wave canceled after deleted_prefixes=%d/%d; rerun preview before retrying: %w",
				summary.DeletedPrefixes, len(candidates), err,
			)
		}
		nonRawObjects, rawMarkerObjects := splitPrefixObjects(prefix)
		if !prefix.ContainsRawChat || len(rawMarkerObjects) == 0 {
			return summary, fmt.Errorf(
				"delete wave refused prefix %d/%d because it has no raw-chat marker; only raw-chat prefixes may be deleted",
				index+1, len(candidates),
			)
		}
		for _, phase := range []struct {
			name    string
			objects []objectRef
		}{
			{name: "non-raw", objects: nonRawObjects},
			{name: "raw-marker", objects: rawMarkerObjects},
		} {
			phaseSummary, err := deleteObjectsBounded(
				ctx, phase.name, phase.objects, concurrency, progressInterval, io.Discard, deleteObject,
			)
			summary.DeletedObjects += phaseSummary.Deleted
			if err != nil {
				return summary, fmt.Errorf(
					"delete wave stopped at prefix %d/%d after deleted_prefixes=%d deleted_objects=%d; rerun preview before retrying: %w",
					index+1, len(candidates), summary.DeletedPrefixes, summary.DeletedObjects, err,
				)
			}
		}
		summary.DeletedPrefixes++
		if time.Since(lastProgress) >= progressInterval {
			writeProgress(
				progressWriter,
				"privacy-gcs-admin: delete wave progress prefixes=%d/%d objects=%d\n",
				summary.DeletedPrefixes, len(candidates), summary.DeletedObjects,
			)
			lastProgress = time.Now()
		}
	}
	writeProgress(
		progressWriter,
		"privacy-gcs-admin: delete wave finished prefixes=%d objects=%d\n",
		summary.DeletedPrefixes, summary.DeletedObjects,
	)
	return summary, nil
}

func deleteObjectsBounded(
	ctx context.Context,
	phase string,
	objects []objectRef,
	concurrency int,
	progressInterval time.Duration,
	progressWriter io.Writer,
	deleteObject objectDeleteFunc,
) (deletionPhaseSummary, error) {
	summary := deletionPhaseSummary{
		Phase: phase,
		Total: int64(len(objects)),
	}
	if len(objects) == 0 {
		return summary, nil
	}
	if concurrency <= 0 {
		return summary, fmt.Errorf("delete phase %q concurrency must be positive: %d", phase, concurrency)
	}
	if progressInterval <= 0 {
		progressInterval = deleteProgressInterval
	}
	if progressWriter == nil {
		progressWriter = io.Discard
	}
	if deleteObject == nil {
		return summary, fmt.Errorf("delete phase %q delete function is required", phase)
	}

	workerCount := concurrency
	if workerCount > len(objects) {
		workerCount = len(objects)
	}

	jobs := make(chan objectRef)
	results := make(chan deletionResult, workerCount)
	var workers sync.WaitGroup
	workers.Add(workerCount)

	for range workerCount {
		go func() {
			defer workers.Done()
			for object := range jobs {
				if err := ctx.Err(); err != nil {
					return
				}
				results <- deletionResult{err: deleteObject(ctx, object)}
			}
		}()
	}

	go func() {
		defer close(jobs)
		for _, object := range objects {
			select {
			case jobs <- object:
			case <-ctx.Done():
				return
			}
		}
	}()

	go func() {
		workers.Wait()
		close(results)
	}()

	writeProgress(
		progressWriter,
		"privacy-gcs-admin: delete phase=%s started total=%d concurrency=%d\n",
		phase,
		summary.Total,
		workerCount,
	)

	ticker := time.NewTicker(progressInterval)
	defer ticker.Stop()

	var firstErr error
	for {
		select {
		case result, ok := <-results:
			if !ok {
				summary.Skipped = summary.Total - summary.Deleted - summary.Failed
				writeProgress(
					progressWriter,
					"privacy-gcs-admin: delete phase=%s finished deleted=%d failed=%d skipped=%d total=%d\n",
					phase,
					summary.Deleted,
					summary.Failed,
					summary.Skipped,
					summary.Total,
				)
				if err := ctx.Err(); err != nil {
					return summary, fmt.Errorf(
						"delete phase %q canceled after deleted=%d failed=%d skipped=%d total=%d; rerun preview before retrying: %w",
						phase,
						summary.Deleted,
						summary.Failed,
						summary.Skipped,
						summary.Total,
						err,
					)
				}
				if summary.Failed > 0 {
					return summary, fmt.Errorf(
						"delete phase %q completed with failures: deleted=%d failed=%d skipped=%d total=%d; rerun preview before retrying: %w",
						phase,
						summary.Deleted,
						summary.Failed,
						summary.Skipped,
						summary.Total,
						firstErr,
					)
				}
				return summary, nil
			}
			if result.err != nil {
				summary.Failed++
				if firstErr == nil {
					firstErr = result.err
				}
				continue
			}
			summary.Deleted++
		case <-ticker.C:
			completed := summary.Deleted + summary.Failed
			writeProgress(
				progressWriter,
				"privacy-gcs-admin: delete phase=%s progress completed=%d/%d deleted=%d failed=%d\n",
				phase,
				completed,
				summary.Total,
				summary.Deleted,
				summary.Failed,
			)
		}
	}
}

func writeProgress(writer io.Writer, format string, args ...any) {
	if _, err := fmt.Fprintf(writer, format, args...); err != nil {
		return
	}
}
