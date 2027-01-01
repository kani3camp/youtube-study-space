package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"app.modules/core/supportdelete"
)

func TestLiveCLIRefusesProductionBeforeBootstrapAndKeepsFailuresPrivate(t *testing.T) {
	for _, allow := range []bool{false, true} {
		env := testEnvironment()
		env["MYPAGE_ENVIRONMENT"] = "production"
		input := requestJSON(t, func(v map[string]any) {
			objectField(t, v, "target")["environment"] = "production"
			objectField(t, v, "confirmation")["environment"] = "production"
		})
		args := []string{"--stdin", "--execute"}
		if allow {
			args = append(args, "--allow-production")
		}
		called := false
		var out bytes.Buffer
		code := command(context.Background(), args, func(k string) string { return env[k] }, strings.NewReader(input), &out, &bytes.Buffer{}, func(context.Context, request, options) (supportdelete.Outcome, error) {
			called = true
			return supportdelete.Outcome{Mode: "live", ActualExecution: true}, errors.New(privateError)
		})
		if allow {
			require.Equal(t, 1, code)
		} else {
			require.Equal(t, 2, code)
		}
		require.Equal(t, allow, called)
		require.NotContains(t, out.String(), privateError)
		require.NotContains(t, out.String(), testChannel)
	}
}

func TestLiveCLICannotTreatManualGateOrUnknownOutcomeAsCompletion(t *testing.T) {
	for _, result := range []supportdelete.Outcome{{Code: "MANUAL_GATE_REQUIRED", Mode: "live", ActualExecution: true}, {Code: "UNRECOGNIZED", Mode: "live", ActualExecution: true}} {
		var out bytes.Buffer
		code := command(context.Background(), []string{"--stdin", "--execute"}, func(k string) string { return testEnvironment()[k] }, strings.NewReader(requestJSON(t, nil)), &out, &bytes.Buffer{}, func(context.Context, request, options) (supportdelete.Outcome, error) { return result, nil })
		require.Equal(t, 1, code)
		var report report
		require.NoError(t, json.Unmarshal(out.Bytes(), &report))
		require.Equal(t, "blocked", report.Status)
	}
}

func TestPrivateCheckpointSerializesInvocationAndKeepsDistinctStableOwner(t *testing.T) {
	r, err := readRequest(strings.NewReader(requestJSON(t, nil)))
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "checkpoint.json")
	f, owner, err := openCheckpoint(path, r)
	require.NoError(t, err)
	t.Cleanup(func() { err := f.Close(); require.True(t, err == nil || errors.Is(err, os.ErrClosed)) })
	require.True(t, supportdelete.ValidRef(owner))
	info, err := f.Stat()
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	_, _, err = openCheckpoint(path, r)
	require.Error(t, err, "same checkpoint cannot execute concurrently")
	e := supportdelete.Execution{Selector: r, OwnerRef: owner, Generation: 1, Cutoff: time.Now().UTC()}
	require.NoError(t, writeCheckpoint(f, e))
	require.NoError(t, f.Close())
	reopened, resumedOwner, err := openCheckpoint(path, r)
	require.NoError(t, err)
	t.Cleanup(func() { err := reopened.Close(); require.True(t, err == nil || errors.Is(err, os.ErrClosed)) })
	require.Equal(t, owner, resumedOwner, "retry must keep the persisted owner")
	other, otherOwner, err := openCheckpoint(filepath.Join(t.TempDir(), "other.json"), r)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, other.Close()) })
	require.NotEqual(t, owner, otherOwner, "another checkpoint must encounter the store owner fence")
	require.NoError(t, reopened.Close())
	r.Target.ChannelID = "UCother000000000000000001"
	_, _, err = openCheckpoint(path, r)
	require.Error(t, err)
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(path, link))
	_, _, err = openCheckpoint(link, e.Selector)
	require.Error(t, err)
}

const limitedCheckpointEnv = "MYPAGE_SUPPORT_DELETE_TEST_LIMITED_CHECKPOINT"

// ファイルに1バイトも書けない別プロセスで保存を失敗させる。容量不足や上限と同じ失敗になる。
func TestCheckpointSaveUnderFileSizeLimit(t *testing.T) {
	path := os.Getenv(limitedCheckpointEnv)
	if path == "" {
		t.Skip("run by TestFailedCheckpointSaveKeepsOwnerAndPreviousContent")
	}
	r, err := readRequest(strings.NewReader(requestJSON(t, nil)))
	require.NoError(t, err)
	f, owner, err := openCheckpoint(path, r)
	require.NoError(t, err)
	signal.Ignore(syscall.SIGXFSZ)
	require.NoError(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{}))
	require.Error(t, writeCheckpoint(f, supportdelete.Execution{Selector: r, OwnerRef: owner, Generation: 2, Cutoff: time.Now().UTC()}))
}

func TestFailedCheckpointSaveKeepsOwnerAndPreviousContent(t *testing.T) {
	r, err := readRequest(strings.NewReader(requestJSON(t, nil)))
	require.NoError(t, err)
	dir := t.TempDir()
	path := filepath.Join(dir, "checkpoint.json")
	f, owner, err := openCheckpoint(path, r)
	require.NoError(t, err)
	require.NoError(t, writeCheckpoint(f, supportdelete.Execution{Selector: r, OwnerRef: owner, Generation: 1, Cutoff: time.Now().UTC()}))
	require.NoError(t, f.Close())
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	limited := exec.Command(os.Args[0], "-test.v", "-test.run=^TestCheckpointSaveUnderFileSizeLimit$")
	limited.Env = append(os.Environ(), limitedCheckpointEnv+"="+path)
	output, err := limited.CombinedOutput()
	require.NoError(t, err, string(output))
	require.Contains(t, string(output), "--- PASS: TestCheckpointSaveUnderFileSizeLimit")

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "a failed save leaves no private copy behind")
	reopened, resumed, err := openCheckpoint(path, r)
	require.NoError(t, err)
	require.NoError(t, reopened.Close())
	require.Equal(t, owner, resumed)
}

func TestCheckpointSaveKeepsExclusiveLockAcrossReplacement(t *testing.T) {
	r, err := readRequest(strings.NewReader(requestJSON(t, nil)))
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "checkpoint.json")
	f, owner, err := openCheckpoint(path, r)
	require.NoError(t, err)
	t.Cleanup(func() { err := f.Close(); require.True(t, err == nil || errors.Is(err, os.ErrClosed)) })
	// 保存の前にファイルを開いた別の実行。ロックを試すのは、置き換えの後と、先の実行の終了後。
	early, err := os.OpenFile(path, os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, early.Close()) })

	for generation := int64(1); generation <= 2; generation++ {
		require.NoError(t, writeCheckpoint(f, supportdelete.Execution{Selector: r, OwnerRef: owner, Generation: generation, Cutoff: time.Now().UTC()}))
		_, _, err = openCheckpoint(path, r)
		require.Error(t, err, "the replacement must already be locked")
		require.Error(t, syscall.Flock(int(early.Fd()), syscall.LOCK_EX|syscall.LOCK_NB), "the replaced file stays locked until exit")
	}
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	var stored checkpoint
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &stored))
	require.Equal(t, int64(2), stored.Generation)
	require.Equal(t, owner, stored.OwnerRef)

	require.NoError(t, f.Close())
	_, err = lockCheckpoint(early)
	require.Error(t, err, "a replaced file cannot start another execution")
	linked := path + ".linked"
	require.NoError(t, os.Link(path, linked))
	_, _, err = openCheckpoint(linked, r)
	require.Error(t, err, "a hard link would escape the lock after the next save")
}

// 同じフォルダにある別の依頼の checkpoint などは、名前が似ていても保存で変えない。
func TestCheckpointSaveLeavesNeighborsUntouched(t *testing.T) {
	r, err := readRequest(strings.NewReader(requestJSON(t, nil)))
	require.NoError(t, err)
	for _, kind := range []string{"finished", "locked", "hard-link", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "checkpoint.json")
			neighbor := path + ".next"
			outside := filepath.Join(t.TempDir(), "outside.json")
			require.NoError(t, os.WriteFile(outside, []byte("private"), 0o600))
			switch kind {
			case "hard-link":
				require.NoError(t, os.Link(outside, neighbor))
			case "symlink":
				require.NoError(t, os.Symlink(outside, neighbor))
			default:
				other := r
				other.Target.ChannelID = "UCsynthetic0000000000002"
				f, _, err := openCheckpoint(neighbor, other)
				require.NoError(t, err)
				if kind == "finished" {
					require.NoError(t, f.Close())
				} else {
					t.Cleanup(func() { require.NoError(t, f.Close()) })
				}
			}
			info, err := os.Lstat(neighbor)
			require.NoError(t, err)
			content, err := os.ReadFile(neighbor)
			require.NoError(t, err)

			f, owner, err := openCheckpoint(path, r)
			require.NoError(t, err)
			require.NoError(t, writeCheckpoint(f, supportdelete.Execution{Selector: r, OwnerRef: owner, Generation: 1, Cutoff: time.Now().UTC()}))
			require.NoError(t, f.Close())
			after, err := os.Lstat(neighbor)
			require.NoError(t, err)
			require.True(t, os.SameFile(info, after))
			kept, err := os.ReadFile(neighbor)
			require.NoError(t, err)
			require.Equal(t, string(content), string(kept))
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Len(t, entries, 2, "a finished save leaves no temporary file")
		})
	}
}

func TestLiveBootstrapRejectsUnboundEnvironmentWithoutCredentials(t *testing.T) {
	r, err := readRequest(strings.NewReader(requestJSON(t, nil)))
	require.NoError(t, err)
	_, err = executeCurrent(context.Background(), r, options{checkpoint: "private.json"})
	require.Error(t, err)
}
