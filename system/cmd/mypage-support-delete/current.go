package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"cloud.google.com/go/bigquery"
	"cloud.google.com/go/firestore"
	firebase "firebase.google.com/go/v4"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/option"

	"app.modules/core/mybigquery"
	"app.modules/core/mypage"
	"app.modules/core/supportdelete"
)

type (
	liveRun    func(context.Context, request, options) (supportdelete.Outcome, error)
	checkpoint struct {
		Selector   supportdelete.Selector `json:"selector"`
		OwnerRef   string                 `json:"ownerRef"`
		Generation int64                  `json:"generation"`
		Cutoff     time.Time              `json:"cutoff"`
		Cursor     int                    `json:"cursor"`
		UpdatedAt  time.Time              `json:"updatedAt"`
	}
)

// checkpointFile は checkpoint の排他ロックを起動の間ずっと保持する。
// 保存のたびに別の inode へ置き換わるため、置き換え前のロックも終了まで放さない。
type checkpointFile struct {
	*os.File
	path     string
	replaced []*os.File
}

func (f *checkpointFile) Close() error {
	err := f.File.Close()
	for _, old := range f.replaced {
		old.Close() //nolint:errcheck // Read-only leftovers that only hold the lock.
	}
	return err //nolint:wrapcheck // Callers never report this error.
}

// ロックを取ってから中身と属性を読む。置き換え済みの inode（リンク数 0）やハードリンクでは、
// 同じパスのロックを別の実行が持ち得るため受け付けない。
func lockCheckpoint(f *os.File) (os.FileInfo, error) {
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return nil, errInput
	}
	info, err := f.Stat()
	if err != nil || !privateRegular(info) {
		return nil, errInput
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Nlink != 1 {
		return nil, errInput
	}
	return info, nil
}

// Lock the private checkpoint for the whole invocation. A new file gets a distinct owner.
func openCheckpoint(path string, selector supportdelete.Selector) (*checkpointFile, string, error) {
	if path == "" || selector.Validate() != nil {
		return nil, "", errInput
	}
	opened, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, "", errInput
	}
	f := &checkpointFile{File: opened, path: path}
	fail := func() (*checkpointFile, string, error) {
		f.Close() //nolint:errcheck // Fixed private-input diagnostic only.
		return nil, "", errInput
	}
	info, err := lockCheckpoint(opened)
	if err != nil {
		return fail()
	}
	var stored checkpoint
	if info.Size() > 0 {
		d := json.NewDecoder(io.LimitReader(f, maxInputBytes+1))
		d.DisallowUnknownFields()
		if d.Decode(&stored) != nil || d.Decode(new(any)) != io.EOF || stored.Selector != selector || !supportdelete.ValidRef(stored.OwnerRef) {
			return fail()
		}
	} else {
		var owner [32]byte
		if _, err := rand.Read(owner[:]); err != nil {
			return fail()
		}
		stored.Selector, stored.OwnerRef = selector, fmt.Sprintf("%x", owner)
		if f.save(stored) != nil {
			return fail()
		}
	}
	return f, stored.OwnerRef, nil
}

// save は、書き終えた別ファイルで置き換える。途中で失敗や中断があっても、
// パスには前の内容か新しい内容のどちらかが残り、owner 識別子を失わない。
// 新しいファイルはパスに現れる前にロックし、別の実行が入る隙を作らない。
func (f *checkpointFile) save(stored checkpoint) error {
	nextPath := f.path + ".next"
	// ロック中なので、残っているのは中断した保存の書きかけだけである。
	if info, err := os.Lstat(nextPath); err == nil && (!info.Mode().IsRegular() || os.Remove(nextPath) != nil) {
		return errInput
	}
	next, err := os.OpenFile(nextPath, os.O_RDWR|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return errInput
	}
	if _, err := lockCheckpoint(next); err != nil || json.NewEncoder(next).Encode(stored) != nil || next.Sync() != nil || os.Rename(nextPath, f.path) != nil {
		next.Close()        //nolint:errcheck // The previous checkpoint is still in place.
		os.Remove(nextPath) //nolint:errcheck // A leftover is replaced by the next save.
		return errInput
	}
	f.replaced = append(f.replaced, f.File)
	f.File = next
	// 置き換え自体も、停電の後に残るようにする。
	dir, err := os.Open(filepath.Dir(f.path))
	if err != nil {
		return errInput
	}
	defer dir.Close() //nolint:errcheck // Read-only directory handle.
	if dir.Sync() != nil {
		return errInput
	}
	return nil
}

func writeCheckpoint(f *checkpointFile, e supportdelete.Execution) error {
	return f.save(checkpoint{Selector: e.Selector, OwnerRef: e.OwnerRef, Generation: e.Generation, Cutoff: e.Cutoff, Cursor: e.Cursor, UpdatedAt: e.UpdatedAt})
}

func readGates(path string) (mypage.OwnerDeletionGates, error) {
	var gates mypage.OwnerDeletionGates
	if path == "" {
		return gates, mypage.ErrDeletionGate
	}
	input, closeInput, err := inputFrom(options{manifest: path}, nil)
	if err != nil {
		return gates, err
	}
	defer closeInput()
	decoder := json.NewDecoder(io.LimitReader(input, maxInputBytes+1))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&gates) != nil || decoder.Decode(new(any)) != io.EOF {
		return gates, errInput
	}
	return gates, nil
}

func executeCurrent(ctx context.Context, r request, o options) (supportdelete.Outcome, error) {
	out := supportdelete.Outcome{Mode: "live", Code: "DELETION_INCOMPLETE", Stage: "blocked"}
	expected := map[string]string{"development": "test-youtube-study-space", "production": "youtube-study-space"}
	if ctx == nil || r.Validate() != nil || expected[r.Target.Environment] != r.Target.ProjectID || o.checkpoint == "" || (r.Target.Environment == "production" && !o.allowProduction) {
		return out, errInput
	}
	checkpointLock, owner, err := openCheckpoint(o.checkpoint, r)
	if err != nil {
		return out, errInput
	}
	defer checkpointLock.Close() //nolint:errcheck // Closing releases the exclusive invocation lock.
	credentials, err := google.FindDefaultCredentials(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil || (credentials.ProjectID != "" && credentials.ProjectID != r.Target.ProjectID) {
		return out, errInput
	}
	database, err := firestore.NewClient(ctx, r.Target.ProjectID, option.WithCredentials(credentials))
	if err != nil {
		return out, errInput
	}
	defer database.Close() //nolint:errcheck // Never expose SDK diagnostics.
	app, err := firebase.NewApp(ctx, &firebase.Config{ProjectID: r.Target.ProjectID}, option.WithCredentials(credentials))
	if err != nil {
		return out, errInput
	}
	authClient, err := app.Auth(ctx)
	if err != nil {
		return out, errInput
	}
	bq, err := bigquery.NewClient(ctx, r.Target.ProjectID, option.WithCredentials(credentials))
	if err != nil {
		return out, errInput
	}
	defer bq.Close() //nolint:errcheck // Never expose SDK diagnostics.
	store := &mypage.FirestoreDeletionStore{Client: database}
	manifest := supportdelete.Manifest{Ref: fmt.Sprintf("%x", sha256.Sum256([]byte("current-stores-v1:channel-uid:firestore:firestore_export:owner-gates"))), Mode: "live"}
	out.ActualExecution = true
	e, err := store.Acquire(ctx, supportdelete.Start{Selector: r, Manifest: manifest, OwnerRef: owner, Now: time.Now()})
	if errors.Is(err, supportdelete.ErrCompleted) {
		out.Code, out.Stage = "COMPLETED", "completed"
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("current deletion run: %w", err)
	}
	if writeCheckpoint(checkpointLock, e) != nil {
		return out, errInput
	}
	gates, err := readGates(o.gates)
	if err != nil {
		out.Code = "MANUAL_GATE_REQUIRED"
		return out, mypage.ErrDeletionGate
	}
	effects := &mypage.CurrentDeletionEffects{Store: store, Auth: authClient, BigQuery: &mybigquery.BigqueryController{Client: bq}, Gates: gates, Clock: time.Now}
	runner := supportdelete.Engine{Store: store, Effects: effects, Manifest: manifest, Clock: time.Now}
	result, err := runner.Run(ctx, r, owner)
	// Never extend interruption handling indefinitely; Firestore is the authoritative checkpoint.
	reportCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if next, loadErr := store.Acquire(reportCtx, supportdelete.Start{Selector: r, Manifest: manifest, OwnerRef: owner, Now: time.Now()}); loadErr == nil {
		if writeCheckpoint(checkpointLock, next) != nil {
			return out, errInput
		}
	}
	if errors.Is(err, mypage.ErrDeletionGate) {
		out.Code = "MANUAL_GATE_REQUIRED"
		return out, fmt.Errorf("current deletion run: %w", err)
	}
	if err != nil {
		return result, fmt.Errorf("current deletion checkpoint: %w", err)
	}
	return result, nil
}
