package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"cloud.google.com/go/firestore/apiv1/firestorepb"
	"cloud.google.com/go/storage"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"

	"app.modules/core/repository"
	"app.modules/core/utils"
)

const (
	rawLiveChatPathMarker    = "/all_namespaces/kind_live-chat-history/"
	firestoreCountAlias      = "row_count"
	maximumLatestSnapshotAge = 72 * time.Hour
)

type objectRef struct {
	Name                string
	Generation          int64
	Size                int64
	Created             time.Time
	StorageClass        string
	RetentionExpiration time.Time
	RetainUntil         time.Time
	TemporaryHold       bool
	EventBasedHold      bool
}

type prefixInventory struct {
	Prefix          string
	Objects         []objectRef
	ObjectCount     int64
	Bytes           int64
	LatestCreatedAt time.Time
	ContainsRawChat bool
}

type bucketInventory struct {
	Prefixes            []prefixInventory
	VersioningEnabled   bool
	SoftDelete          time.Duration
	StorageClass        string
	RetentionPeriod     time.Duration
	RetentionLocked     bool
	ObjectRetentionMode string
}

type safetyCheck struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

type previewOutput struct {
	GeneratedAt                      time.Time        `json:"generated_at"`
	Target                           gcsPurgeTarget   `json:"target"`
	FirestoreRawChatRows             int64            `json:"firestore_raw_chat_rows"`
	VersioningEnabled                bool             `json:"versioning_enabled"`
	SoftDeleteRetention              string           `json:"soft_delete_retention,omitempty"`
	BucketStorageClass               string           `json:"bucket_storage_class,omitempty"`
	BucketRetentionPeriod            string           `json:"bucket_retention_period,omitempty"`
	BucketRetentionLocked            bool             `json:"bucket_retention_locked"`
	ObjectRetentionMode              string           `json:"object_retention_mode,omitempty"`
	TotalSnapshotPrefixes            int              `json:"total_snapshot_prefixes"`
	RawChatSnapshotPrefixes          int              `json:"raw_chat_snapshot_prefixes"`
	CandidateRawChatSnapshotPrefixes int              `json:"candidate_raw_chat_snapshot_prefixes"`
	CandidateObjectCount             int64            `json:"candidate_object_count"`
	CandidateBytes                   int64            `json:"candidate_bytes"`
	CandidateStorageClassObjects     map[string]int64 `json:"candidate_storage_class_objects,omitempty"`
	CandidateEarlyDeletionObjects    int64            `json:"candidate_early_deletion_objects"`
	OldestCandidatePrefix            string           `json:"oldest_candidate_prefix,omitempty"`
	NewestCandidatePrefix            string           `json:"newest_candidate_prefix,omitempty"`
	RetainedRawChatSnapshotPrefixes  int              `json:"retained_raw_chat_snapshot_prefixes"`
	HeldRawChatSnapshotPrefixes      int              `json:"held_raw_chat_snapshot_prefixes"`
	IncompleteRawChatPrefixes        int              `json:"incomplete_metadata_raw_chat_snapshot_prefixes"`
	NextRawChatDeletableAt           string           `json:"next_raw_chat_deletable_at,omitempty"`
	LastRawChatDeletableAt           string           `json:"last_raw_chat_deletable_at,omitempty"`
	OldestRawChatPrefix              string           `json:"oldest_raw_chat_prefix,omitempty"`
	NewestRawChatPrefix              string           `json:"newest_raw_chat_prefix,omitempty"`
	NewestRawChatCreatedAt           string           `json:"newest_raw_chat_created_at,omitempty"`
	LatestSnapshotPrefix             string           `json:"latest_snapshot_prefix,omitempty"`
	LatestSnapshotCreatedAt          string           `json:"latest_snapshot_created_at,omitempty"`
	SafetyChecks                     []safetyCheck    `json:"safety_checks"`
	RawChatAbsent                    bool             `json:"raw_chat_absent"`
	Notes                            []string         `json:"notes,omitempty"`
}

func main() {
	if err := run(context.Background(), os.Args); err != nil {
		fmt.Fprintln(os.Stderr, "privacy-gcs-admin:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) < 5 {
		return usageError()
	}

	command := strings.TrimSpace(args[1])
	environment := strings.TrimSpace(args[2])
	expectedProjectID := strings.TrimSpace(args[3])
	expectedBucketName := strings.TrimSpace(args[4])
	if command != "preview" || len(args) != 5 {
		return usageError()
	}

	utils.LoadEnv(".env")
	credentialFilePath := strings.TrimSpace(os.Getenv("CREDENTIAL_FILE_LOCATION"))
	if credentialFilePath == "" {
		return errors.New("CREDENTIAL_FILE_LOCATION is required")
	}
	//nolint:staticcheck // Operator-controlled service-account JSON used only by this admin command.
	clientOption := option.WithCredentialsFile(credentialFilePath)

	repo, err := repository.NewFirestoreController(ctx, clientOption)
	if err != nil {
		return fmt.Errorf("initialize Firestore: %w", err)
	}
	defer func() {
		if err := repo.FirestoreClient().Close(); err != nil {
			fmt.Fprintln(os.Stderr, "privacy-gcs-admin: close Firestore:", err)
		}
	}()

	constants, err := repo.ReadSystemConstantsConfig(ctx, nil)
	if err != nil {
		return fmt.Errorf("read system constants: %w", err)
	}
	actualProjectID, err := utils.GetGcpProjectID(ctx, clientOption)
	if err != nil {
		return fmt.Errorf("resolve GCP project ID: %w", err)
	}
	configuredBucketName := strings.TrimSpace(constants.GcsFirestoreExportBucketName)
	target, err := buildGCSPurgeTarget(
		environment,
		expectedProjectID,
		actualProjectID,
		expectedBucketName,
		configuredBucketName,
	)
	if err != nil {
		return err
	}

	firestoreRawChatRows, err := countRawLiveChatRows(ctx, repo.FirestoreClient())
	if err != nil {
		return err
	}

	storageClient, err := storage.NewClient(ctx, clientOption)
	if err != nil {
		return fmt.Errorf("initialize GCS client: %w", err)
	}
	defer func() {
		if err := storageClient.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "privacy-gcs-admin: close GCS client:", err)
		}
	}()
	bucket := storageClient.Bucket(target.BucketName)

	now := time.Now().UTC()
	inventory, err := inspectBucket(ctx, bucket)
	if err != nil {
		return err
	}
	return writeJSON(buildPreview(now, target, inventory, firestoreRawChatRows))
}

func usageError() error {
	return errors.New(
		"usage: privacy-gcs-admin preview <development|production> <expected-project-id> <expected-bucket-name>",
	)
}

func countRawLiveChatRows(ctx context.Context, client repository.DBClient) (int64, error) {
	query := client.Collection(repository.LiveChatHistory).Query
	result, err := query.NewAggregationQuery().WithCount(firestoreCountAlias).Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("count Firestore raw live chat rows: %w", err)
	}
	rawCount, ok := result[firestoreCountAlias]
	if !ok {
		return 0, fmt.Errorf("count aggregation missing alias %q", firestoreCountAlias)
	}
	countValue, ok := rawCount.(*firestorepb.Value)
	if !ok {
		return 0, fmt.Errorf("count aggregation has unexpected type %T", rawCount)
	}
	return countValue.GetIntegerValue(), nil
}

func inspectBucket(ctx context.Context, bucket *storage.BucketHandle) (bucketInventory, error) {
	attrs, err := bucket.Attrs(ctx)
	if err != nil {
		return bucketInventory{}, fmt.Errorf("read bucket attributes: %w", err)
	}

	byPrefix := make(map[string]*prefixInventory)
	it := bucket.Objects(ctx, nil)
	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return bucketInventory{}, fmt.Errorf("list GCS objects: %w", err)
		}
		prefix := topLevelPrefix(attrs.Name)
		entry, ok := byPrefix[prefix]
		if !ok {
			entry = &prefixInventory{Prefix: prefix}
			byPrefix[prefix] = entry
		}
		object := objectRef{
			Name:                attrs.Name,
			Generation:          attrs.Generation,
			Size:                attrs.Size,
			Created:             attrs.Created,
			StorageClass:        attrs.StorageClass,
			RetentionExpiration: attrs.RetentionExpirationTime,
			TemporaryHold:       attrs.TemporaryHold,
			EventBasedHold:      attrs.EventBasedHold,
		}
		if attrs.Retention != nil {
			if attrs.Retention.RetainUntil.IsZero() {
				return bucketInventory{}, fmt.Errorf("GCS object %q has object retention without retain-until time; refusing to evaluate", attrs.Name)
			}
			object.RetainUntil = attrs.Retention.RetainUntil
		}
		entry.Objects = append(entry.Objects, object)
		entry.ObjectCount++
		entry.Bytes += attrs.Size
		if attrs.Created.After(entry.LatestCreatedAt) {
			entry.LatestCreatedAt = attrs.Created
		}
		if strings.Contains(attrs.Name, rawLiveChatPathMarker) {
			entry.ContainsRawChat = true
		}
	}

	prefixes := make([]prefixInventory, 0, len(byPrefix))
	for _, entry := range byPrefix {
		prefixes = append(prefixes, *entry)
	}
	sort.Slice(prefixes, func(i, j int) bool {
		if prefixes[i].LatestCreatedAt.Equal(prefixes[j].LatestCreatedAt) {
			return prefixes[i].Prefix < prefixes[j].Prefix
		}
		return prefixes[i].LatestCreatedAt.Before(prefixes[j].LatestCreatedAt)
	})

	var softDelete time.Duration
	if attrs.SoftDeletePolicy != nil {
		softDelete = attrs.SoftDeletePolicy.RetentionDuration
	}

	inventory := bucketInventory{
		Prefixes:            prefixes,
		VersioningEnabled:   attrs.VersioningEnabled,
		SoftDelete:          softDelete,
		StorageClass:        attrs.StorageClass,
		ObjectRetentionMode: attrs.ObjectRetentionMode,
	}
	if attrs.RetentionPolicy != nil {
		inventory.RetentionPeriod = attrs.RetentionPolicy.RetentionPeriod
		inventory.RetentionLocked = attrs.RetentionPolicy.IsLocked
	}
	return inventory, nil
}

// selectCandidatePrefixes returns the raw-chat snapshot prefixes that can be
// deleted as complete prefixes at now. Prefixes that are held or still under
// retention are left for a later wave.
func selectCandidatePrefixes(now time.Time, inventory bucketInventory) []prefixInventory {
	var candidates []prefixInventory
	for _, prefix := range inventory.Prefixes {
		if !prefix.ContainsRawChat {
			continue
		}
		if evaluatePrefix(prefix, inventory.RetentionPeriod).eligibleAt(now) {
			candidates = append(candidates, prefix)
		}
	}
	return candidates
}

func buildPreview(
	now time.Time,
	target gcsPurgeTarget,
	inventory bucketInventory,
	firestoreRawChatRows int64,
) previewOutput {
	out := previewOutput{
		GeneratedAt:           now,
		Target:                target,
		FirestoreRawChatRows:  firestoreRawChatRows,
		VersioningEnabled:     inventory.VersioningEnabled,
		BucketStorageClass:    inventory.StorageClass,
		BucketRetentionLocked: inventory.RetentionLocked,
		ObjectRetentionMode:   inventory.ObjectRetentionMode,
		TotalSnapshotPrefixes: len(inventory.Prefixes),
	}
	if inventory.SoftDelete > 0 {
		out.SoftDeleteRetention = inventory.SoftDelete.String()
	}
	if inventory.RetentionPeriod > 0 {
		out.BucketRetentionPeriod = inventory.RetentionPeriod.String()
	}

	var newestRaw time.Time
	var latestSnapshot time.Time
	var nextDeletable, lastDeletable time.Time
	for _, prefix := range inventory.Prefixes {
		if prefix.LatestCreatedAt.After(latestSnapshot) {
			latestSnapshot = prefix.LatestCreatedAt
			out.LatestSnapshotPrefix = prefix.Prefix
			out.LatestSnapshotCreatedAt = formatTime(prefix.LatestCreatedAt)
		}
		if !prefix.ContainsRawChat {
			continue
		}
		out.RawChatSnapshotPrefixes++
		if out.OldestRawChatPrefix == "" {
			out.OldestRawChatPrefix = prefix.Prefix
		}
		if prefix.LatestCreatedAt.After(newestRaw) {
			newestRaw = prefix.LatestCreatedAt
			out.NewestRawChatPrefix = prefix.Prefix
			out.NewestRawChatCreatedAt = formatTime(prefix.LatestCreatedAt)
		}

		eligibility := evaluatePrefix(prefix, inventory.RetentionPeriod)
		switch {
		case eligibility.Incomplete:
			out.IncompleteRawChatPrefixes++
		case eligibility.Held:
			out.HeldRawChatSnapshotPrefixes++
		case !eligibility.eligibleAt(now):
			out.RetainedRawChatSnapshotPrefixes++
			if nextDeletable.IsZero() || eligibility.DeletableAt.Before(nextDeletable) {
				nextDeletable = eligibility.DeletableAt
			}
			lastDeletable = latest(lastDeletable, eligibility.DeletableAt)
		}
	}
	if !nextDeletable.IsZero() {
		out.NextRawChatDeletableAt = formatDeadline(nextDeletable.Add(retentionSafetyMargin))
		out.LastRawChatDeletableAt = formatDeadline(lastDeletable.Add(retentionSafetyMargin))
	}

	for _, prefix := range selectCandidatePrefixes(now, inventory) {
		out.CandidateRawChatSnapshotPrefixes++
		out.CandidateObjectCount += prefix.ObjectCount
		out.CandidateBytes += prefix.Bytes
		out.CandidateEarlyDeletionObjects += earlyDeletionObjects(prefix, now)
		for _, object := range prefix.Objects {
			if out.CandidateStorageClassObjects == nil {
				out.CandidateStorageClassObjects = make(map[string]int64)
			}
			out.CandidateStorageClassObjects[strings.ToUpper(object.StorageClass)]++
		}
		if out.OldestCandidatePrefix == "" {
			out.OldestCandidatePrefix = prefix.Prefix
		}
		out.NewestCandidatePrefix = prefix.Prefix
	}

	latestRecent := !latestSnapshot.IsZero() && now.Sub(latestSnapshot) <= maximumLatestSnapshotAge
	checks := []safetyCheck{
		{
			Name:   "firestore_raw_chat_drained",
			Passed: firestoreRawChatRows == 0,
			Detail: fmt.Sprintf("firestore_raw_chat_rows=%d", firestoreRawChatRows),
		},
		{
			Name:   "object_versioning_disabled",
			Passed: !inventory.VersioningEnabled,
			Detail: fmt.Sprintf("versioning_enabled=%t", inventory.VersioningEnabled),
		},
		{
			Name:   "raw_chat_snapshots_absent",
			Passed: out.RawChatSnapshotPrefixes == 0,
			Detail: fmt.Sprintf(
				"raw=%d deletable=%d retained=%d held=%d",
				out.RawChatSnapshotPrefixes,
				out.CandidateRawChatSnapshotPrefixes,
				out.RetainedRawChatSnapshotPrefixes,
				out.HeldRawChatSnapshotPrefixes,
			),
		},
		{
			Name:   "raw_chat_metadata_complete",
			Passed: out.IncompleteRawChatPrefixes == 0,
			Detail: fmt.Sprintf("incomplete_metadata_raw_prefixes=%d", out.IncompleteRawChatPrefixes),
		},
		{
			Name:   "latest_snapshot_is_recent",
			Passed: latestRecent,
			Detail: fmt.Sprintf("latest=%s max_age=%s", out.LatestSnapshotCreatedAt, maximumLatestSnapshotAge),
		},
	}
	out.SafetyChecks = checks
	out.RawChatAbsent = true
	for _, check := range checks {
		if !check.Passed {
			out.RawChatAbsent = false
		}
	}
	out.Notes = []string{
		"preview is read-only; this repository has no command that deletes GCS export snapshots",
		"a raw-chat prefix counts as deletable only when no object in it is held and every object is outside bucket, server-reported and object retention",
		"raw-chat snapshots that reappear must be handled under a newly approved procedure; holds and retention policies are never changed by this tool",
	}
	if out.CandidateEarlyDeletionObjects > 0 {
		out.Notes = append(out.Notes, "candidate_early_deletion_objects are younger than their storage class minimum storage duration and incur an early deletion fee")
	}
	if inventory.SoftDelete > 0 {
		out.Notes = append(out.Notes, "deleted objects remain recoverable in GCS soft delete until the configured retention expires")
	}
	return out
}

func topLevelPrefix(objectName string) string {
	index := strings.IndexByte(objectName, '/')
	if index < 0 {
		return "(root)"
	}
	return objectName[:index+1]
}

func formatTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func writeJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("encode JSON: %w", err)
	}
	return nil
}
