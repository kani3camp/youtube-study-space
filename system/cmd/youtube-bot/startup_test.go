package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/workspaceapp"
)

// failingReader は、読まれたらテストを失敗させる標準入力。人の入力なしの起動では、標準入力を一切読まないことを確かめる。
type failingReader struct{ t *testing.T }

func (r failingReader) Read([]byte) (int, error) {
	r.t.Helper()
	r.t.Error("標準入力を読んではいけない")
	return 0, io.EOF
}

// writeTestEnv は、指定したプロジェクト ID の（外部につながらない）認証情報ファイルと空の .env を置き、その場所へ移動する。
func writeTestEnv(t *testing.T, projectID string) {
	t.Helper()
	dir := t.TempDir()
	credentials, err := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     projectID,
		"private_key_id": "key-id",
		"private_key":    "not-a-real-key",
		"client_email":   "bot@" + projectID + ".iam.gserviceaccount.com",
		"token_uri":      "https://127.0.0.1:1/token",
	})
	require.NoError(t, err)
	credentialsPath := filepath.Join(dir, "credentials.json")
	require.NoError(t, os.WriteFile(credentialsPath, credentials, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), nil, 0o600))
	t.Setenv("CREDENTIAL_FILE_LOCATION", credentialsPath)
	t.Chdir(dir)
}

func TestParseLaunchOptions(t *testing.T) {
	tests := []struct {
		name           string
		args           []string
		wantExpect     string
		wantUnattended bool
		wantErrCode    int
		wantHelp       bool
	}{
		{name: "no_arguments_asks_a_person", args: nil},
		{name: "expect_project_equals", args: []string{"--expect-project=prod-project"}, wantExpect: "prod-project", wantUnattended: true},
		{name: "expect_project_separate_value", args: []string{"-expect-project", "prod-project"}, wantExpect: "prod-project", wantUnattended: true},
		{name: "expect_project_is_trimmed", args: []string{"--expect-project", " prod-project "}, wantExpect: "prod-project", wantUnattended: true},
		{name: "empty_expect_project_is_an_error", args: []string{"--expect-project="}, wantErrCode: exitCodeConfig},
		{name: "blank_expect_project_is_an_error", args: []string{"--expect-project", "  "}, wantErrCode: exitCodeConfig},
		{name: "unknown_flag_is_an_error", args: []string{"--unknown"}, wantErrCode: exitCodeConfig},
		{name: "positional_argument_is_an_error", args: []string{"prod-project"}, wantErrCode: exitCodeConfig},
		{name: "help", args: []string{"-h"}, wantHelp: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var usage bytes.Buffer

			options, err := parseLaunchOptions(tt.args, &usage)

			switch {
			case tt.wantHelp:
				require.ErrorIs(t, err, flag.ErrHelp)
			case tt.wantErrCode != 0:
				require.Error(t, err)
				assert.Equal(t, tt.wantErrCode, exitCodeOf(err))
			default:
				require.NoError(t, err)
				assert.Equal(t, tt.wantExpect, options.expectProject)
				assert.Equal(t, tt.wantUnattended, options.unattended())
			}
		})
	}
}

// 期待値が一致すれば、標準入力を読まず、確認の質問も出さずに進む。
func TestConfirmProjectUnattendedMatch(t *testing.T) {
	var out bytes.Buffer

	err := confirmProject("prod-project", launchOptions{expectProject: "prod-project"}, failingReader{t}, &out)

	require.NoError(t, err)
	assert.Equal(t, "Project ID: prod-project\n", out.String())
}

// 期待値と違えば、設定の誤りとして止まる。標準入力は読まず、確認の質問も出さない。
func TestConfirmProjectUnattendedMismatch(t *testing.T) {
	var out bytes.Buffer

	err := confirmProject("dev-project", launchOptions{expectProject: "prod-project"}, failingReader{t}, &out)

	require.Error(t, err)
	assert.Equal(t, exitCodeConfig, exitCodeOf(err))
	assert.Contains(t, err.Error(), "prod-project")
	assert.Contains(t, err.Error(), "dev-project")
	assert.NotContains(t, out.String(), "Is this the correct project ID?")
}

// 期待値の一致は完全一致で、前方一致や大文字小文字の違いは通さない。
func TestConfirmProjectUnattendedRequiresExactMatch(t *testing.T) {
	for _, actual := range []string{"prod-project-2", "prod", "PROD-PROJECT", ""} {
		err := confirmProject(actual, launchOptions{expectProject: "prod-project"}, failingReader{t}, io.Discard)

		require.Error(t, err, "actual=%q", actual)
		assert.Equal(t, exitCodeConfig, exitCodeOf(err))
	}
}

// 期待値がなければ従来どおり人に確認する。表示は変えない。
func TestConfirmProjectInteractive(t *testing.T) {
	t.Run("yes_continues", func(t *testing.T) {
		var out bytes.Buffer

		err := confirmProject("prod-project", launchOptions{}, strings.NewReader("yes\n"), &out)

		require.NoError(t, err)
		assert.Equal(t, "Project ID: prod-project\nIs this the correct project ID? (yes/no)\n", out.String())
	})
	t.Run("no_aborts", func(t *testing.T) {
		err := confirmProject("prod-project", launchOptions{}, strings.NewReader("no\n"), io.Discard)

		require.Error(t, err)
		assert.Equal(t, exitCodeConfig, exitCodeOf(err))
		assert.Contains(t, err.Error(), "中止")
	})
	t.Run("empty_stdin_fails_with_hint_instead_of_waiting", func(t *testing.T) {
		err := confirmProject("prod-project", launchOptions{}, strings.NewReader(""), io.Discard)

		require.ErrorIs(t, err, io.EOF)
		assert.Equal(t, exitCodeConfig, exitCodeOf(err))
		assert.Contains(t, err.Error(), "--expect-project")
	})
}

// 認証情報を読んだ段階で、プロジェクト ID を照合する。標準入力なしでも、一致すれば進み、不一致なら外部へ何もつなぐ前に止まる。
func TestInitChecksProjectWithoutStdin(t *testing.T) {
	t.Run("match", func(t *testing.T) {
		writeTestEnv(t, "prod-project")

		config, err := Init(launchOptions{expectProject: "prod-project"}, failingReader{t}, io.Discard)

		require.NoError(t, err)
		assert.NotNil(t, config.clientOption)
		assert.NotNil(t, config.ctx)
		assert.Equal(t, "prod-project", config.projectID, "接続先は、照合した ID に固定する")
	})
	t.Run("emulator_host_is_refused_when_unattended", func(t *testing.T) {
		writeTestEnv(t, "prod-project")
		t.Setenv(firestoreEmulatorHostEnv, "127.0.0.1:8080")

		_, err := Init(launchOptions{expectProject: "prod-project"}, failingReader{t}, io.Discard)

		require.Error(t, err)
		assert.Equal(t, exitCodeConfig, exitCodeOf(err))
		assert.Contains(t, err.Error(), firestoreEmulatorHostEnv)
	})
	t.Run("emulator_host_is_allowed_when_a_person_confirms", func(t *testing.T) {
		writeTestEnv(t, "prod-project")
		t.Setenv(firestoreEmulatorHostEnv, "127.0.0.1:8080")

		_, err := Init(launchOptions{}, strings.NewReader("yes\n"), io.Discard)

		require.NoError(t, err)
	})
	t.Run("mismatch", func(t *testing.T) {
		writeTestEnv(t, "dev-project")

		_, err := Init(launchOptions{expectProject: "prod-project"}, failingReader{t}, io.Discard)

		require.Error(t, err)
		assert.Equal(t, exitCodeConfig, exitCodeOf(err))
	})
	t.Run("no_expectation_and_empty_stdin", func(t *testing.T) {
		writeTestEnv(t, "prod-project")

		_, err := Init(launchOptions{}, strings.NewReader(""), io.Discard)

		require.Error(t, err)
		assert.Equal(t, exitCodeConfig, exitCodeOf(err))
	})
	t.Run("missing_env_file", func(t *testing.T) {
		t.Chdir(t.TempDir())

		_, err := Init(launchOptions{expectProject: "prod-project"}, failingReader{t}, io.Discard)

		require.Error(t, err)
		assert.Equal(t, exitCodeConfig, exitCodeOf(err))
	})
	t.Run("unreadable_credentials", func(t *testing.T) {
		writeTestEnv(t, "prod-project")
		t.Setenv("CREDENTIAL_FILE_LOCATION", filepath.Join(t.TempDir(), "missing.json"))

		_, err := Init(launchOptions{expectProject: "prod-project"}, failingReader{t}, io.Discard)

		require.Error(t, err)
		assert.Equal(t, exitCodeConfig, exitCodeOf(err))
	})
}

// run は、設定の誤りを標準エラーに 1 行で示し、再起動しても直らない終了コードで終わる。Bot の起動（外部への接続）には進まない。
func TestRunReturnsConfigExitCodeBeforeStartingBot(t *testing.T) {
	tests := []struct {
		name string
		args []string
		in   io.Reader
		env  string
	}{
		{name: "project_mismatch", args: []string{"--expect-project=prod-project"}, in: failingReader{t}, env: "dev-project"},
		{name: "invalid_arguments", args: []string{"--no-such-flag"}, in: failingReader{t}, env: "prod-project"},
		{name: "empty_stdin_without_expectation", args: nil, in: strings.NewReader(""), env: "prod-project"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writeTestEnv(t, tt.env)
			var out, errOut bytes.Buffer

			code := run(tt.args, tt.in, &out, &errOut)

			assert.Equal(t, exitCodeConfig, code)
			assert.Contains(t, errOut.String(), "youtube-bot: ")
		})
	}
}

// .env の書き方に誤りがあっても、標準出力にも標準エラーにも、読んでいた行の内容（秘密の値）は出ない。終了コードは 78。
func TestRunDoesNotPrintEnvFileContents(t *testing.T) {
	const secret = "synthetic-secret-value-0123456789"
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("API_TOKEN=\""+secret+"\nOTHER=value\n"), 0o600))
	t.Chdir(dir)
	for name, args := range map[string][]string{"unattended": {"--expect-project=prod-project"}, "interactive": nil} {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer

			code := run(args, failingReader{t}, &out, &errOut)

			assert.Equal(t, exitCodeConfig, code)
			assert.NotContains(t, out.String(), secret)
			assert.NotContains(t, errOut.String(), secret)
			assert.Contains(t, errOut.String(), ".env を読み込めません")
		})
	}
}

func TestRunHelpExitsNormally(t *testing.T) {
	var out, errOut bytes.Buffer

	code := run([]string{"-h"}, failingReader{t}, &out, &errOut)

	assert.Zero(t, code)
	assert.Contains(t, errOut.String(), "expect-project")
}

// 終了コードは互いに違い、0 でない。
func TestExitCodesAreDistinctAndNonZero(t *testing.T) {
	codes := map[string]int{
		"config":       exitCodeConfig,
		"temporary":    exitCodeTemporary,
		"drainTimeout": exitCodeDrainTimeout,
		"forcedStop":   exitCodeForcedStop,
	}
	seen := map[int]string{}
	for name, code := range codes {
		assert.NotZero(t, code, name)
		if other, dup := seen[code]; dup {
			t.Errorf("終了コード %d が %s と %s で重複している", code, other, name)
		}
		seen[code] = name
	}
}

// 分類されていない失敗も 0 にはならず、包んだエラーからも元の終了コードを取り出せる。
func TestExitCodeOf(t *testing.T) {
	assert.Equal(t, exitCodeTemporary, exitCodeOf(errors.New("unclassified")))
	assert.Equal(t, exitCodeConfig, exitCodeOf(fmt.Errorf("wrapped: %w", configError(errors.New("x")))))
	assert.Equal(t, exitCodeTemporary, exitCodeOf(fmt.Errorf("wrapped: %w", temporaryError(errors.New("x")))))
}

// fakeBotSteps は、外部に接続しない botSteps と、その呼ばれ方の記録。
type fakeBotSteps struct {
	newAppErr, ngErr, serveErr error
	calls                      []string
	reportCtxErr               error // 通知を送る時点の ctx の状態
	reportDeadline             time.Time
	reportHasDeadline          bool
}

func (f *fakeBotSteps) steps() botSteps {
	app := &workspaceapp.WorkspaceApp{} // 中身には触れない目印
	return botSteps{
		newApp: func(context.Context) (*workspaceapp.WorkspaceApp, error) {
			f.calls = append(f.calls, "newApp")
			if f.newAppErr != nil {
				return nil, f.newAppErr
			}
			return app, nil
		},
		closeApp: func(*workspaceapp.WorkspaceApp) { f.calls = append(f.calls, "closeApp") },
		prepare:  func(context.Context, *workspaceapp.WorkspaceApp) { f.calls = append(f.calls, "prepare") },
		loadNGWords: func(context.Context, *workspaceapp.WorkspaceApp) (workspaceapp.NGWordConfig, error) {
			f.calls = append(f.calls, "loadNGWords")
			return workspaceapp.NGWordConfig{}, f.ngErr
		},
		reportInitFailure: func(ctx context.Context, _ *workspaceapp.WorkspaceApp, message string, err error) {
			f.calls = append(f.calls, "report:"+message)
			f.reportCtxErr = ctx.Err()
			f.reportDeadline, f.reportHasDeadline = ctx.Deadline()
		},
		serve: func(context.Context, *workspaceapp.WorkspaceApp, workspaceapp.NGWordConfig) error {
			f.calls = append(f.calls, "serve")
			return f.serveErr
		},
	}
}

// アプリの初期化が一時的に失敗したら、通知や配信の処理に進まず、再起動で直り得る終了コードで終わる。
func TestRunBotTemporaryInitFailure(t *testing.T) {
	fake := &fakeBotSteps{newAppErr: errors.New("in NewFirestoreController(): deadline exceeded")}

	err := runBot(t.Context(), fake.steps())

	require.Error(t, err)
	assert.Equal(t, exitCodeTemporary, exitCodeOf(err))
	assert.Equal(t, []string{"newApp"}, fake.calls)
}

// 未設定の定数や確認の中止は、再起動しても直らない設定の誤りとして終わる。
func TestRunBotConfigInitFailure(t *testing.T) {
	for name, cause := range map[string]error{
		"uninitialized_constants": fmt.Errorf("%w: MaxSeats = 0", workspaceapp.ErrUninitializedConstants),
		"aborted":                 workspaceapp.ErrAborted,
		"scan_failed":             fmt.Errorf("%w: in fmt.Scanln(): %w", workspaceapp.ErrAborted, io.EOF),
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeBotSteps{newAppErr: fmt.Errorf("wrapped: %w", cause)}

			err := runBot(t.Context(), fake.steps())

			require.Error(t, err)
			assert.Equal(t, exitCodeConfig, exitCodeOf(err))
			assert.Equal(t, []string{"newApp"}, fake.calls)
		})
	}
}

// 通信エラーの EOF は、人の入力の EOF とは区別して、一時的な失敗にする。
func TestRunBotNetworkEOFIsTemporary(t *testing.T) {
	fake := &fakeBotSteps{newAppErr: fmt.Errorf("in ReadCredentialsConfig(): %w", io.EOF)}

	err := runBot(t.Context(), fake.steps())

	assert.Equal(t, exitCodeTemporary, exitCodeOf(err))
}

// NG ワードの取得に失敗したら、オーナーへ知らせ、起動の通知もチャットの処理もせず、一時的な失敗として終わる。
func TestRunBotNGWordFailure(t *testing.T) {
	fake := &fakeBotSteps{ngErr: errors.New("sheets unavailable")}

	err := runBot(t.Context(), fake.steps())

	require.Error(t, err)
	assert.Equal(t, exitCodeTemporary, exitCodeOf(err))
	assert.Equal(t, []string{"newApp", "prepare", "loadNGWords", "report:NG ワードの読み込みに失敗したため、Bot を起動できませんでした。最新のエラー", "closeApp"}, fake.calls)
}

// 起動の失敗の通知は、元の ctx が期限切れ・取り消し済みでも送れ、Discord が応答しなくても止まらないよう、通知専用の期限つきの ctx で送る。
func TestRunBotReportsInitFailureWithItsOwnShortDeadline(t *testing.T) {
	fake := &fakeBotSteps{ngErr: context.DeadlineExceeded}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.Error(t, runBot(ctx, fake.steps()))

	assert.NoError(t, fake.reportCtxErr, "元の ctx が終わっていても、通知の ctx は生きている")
	require.True(t, fake.reportHasDeadline)
	assert.LessOrEqual(t, time.Until(fake.reportDeadline), startupNoticeTimeout)
}

// 起動後の失敗（居座り防止の初期化の失敗など）で serve が返したエラーは、終了コードを変えずに返し、終了時にアプリを閉じる。
func TestRunBotPropagatesServeFailure(t *testing.T) {
	fake := &fakeBotSteps{serveErr: temporaryError(errors.New("sitting init failed"))}

	err := runBot(t.Context(), fake.steps())

	assert.Equal(t, exitCodeTemporary, exitCodeOf(err))
	assert.Equal(t, []string{"newApp", "prepare", "loadNGWords", "serve", "closeApp"}, fake.calls)
}

func TestRunBotSuccess(t *testing.T) {
	fake := &fakeBotSteps{}

	err := runBot(t.Context(), fake.steps())

	require.NoError(t, err)
	assert.Equal(t, []string{"newApp", "prepare", "loadNGWords", "serve", "closeApp"}, fake.calls)
}

func noWait(int) time.Duration { return 0 }

func TestRetryInit(t *testing.T) {
	t.Run("succeeds_after_transient_failures", func(t *testing.T) {
		attempts := 0

		got, err := retryInit(t.Context(), 3, noWait, func() (string, error) {
			attempts++
			if attempts < 3 {
				return "", errors.New("transient")
			}
			return "ok", nil
		})

		require.NoError(t, err)
		assert.Equal(t, "ok", got)
		assert.Equal(t, 3, attempts)
	})
	t.Run("gives_up_after_the_limit_with_the_last_error", func(t *testing.T) {
		attempts := 0

		_, err := retryInit(t.Context(), 3, noWait, func() (string, error) {
			attempts++
			return "", fmt.Errorf("failure %d", attempts)
		})

		require.EqualError(t, err, "failure 3")
		assert.Equal(t, 3, attempts)
	})
	t.Run("waits_between_attempts_only", func(t *testing.T) {
		var waits []int

		_, err := retryInit(t.Context(), 3, func(failures int) time.Duration {
			waits = append(waits, failures)
			return 0
		}, func() (string, error) { return "", errors.New("x") })

		require.Error(t, err)
		assert.Equal(t, []int{1, 2}, waits)
	})
	t.Run("stops_when_cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		attempts := 0

		_, err := retryInit(ctx, 3, noWait, func() (string, error) {
			attempts++
			cancel()
			return "", errors.New("transient")
		})

		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, attempts)
	})
}

// fakeSittingApp は、外部に接続しない sittingApp。
type fakeSittingApp struct {
	closed, started int
	owner           []string
}

func (a *fakeSittingApp) CloseFirestoreClient() { a.closed++ }
func (a *fakeSittingApp) MessageToOwner(_ context.Context, message string) {
	a.owner = append(a.owner, message)
}
func (a *fakeSittingApp) GoroutineCheckLongTimeSitting(context.Context) { a.started++ }

// fakeOwner は、オーナーへの通知を記録する。
type fakeOwner struct{ messages, errors []string }

func (o *fakeOwner) MessageToOwner(_ context.Context, message string) {
	o.messages = append(o.messages, message)
}

func (o *fakeOwner) MessageToOwnerWithError(_ context.Context, message string, err error) {
	o.errors = append(o.errors, message+": "+err.Error())
}

func unattendedSitting() sittingOptions {
	return sittingOptions{keepRetrying: false, owner: &fakeOwner{}, retryWait: noWait}
}

// 居座り防止の初期化が一時的に失敗しても、再試行で直れば、そのまま居座りチェックを始める。
func TestCheckLongTimeSittingRetriesTransientInitFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // 失敗のログは待たずに出すため、テストの外へ漏らさない
		app := &fakeSittingApp{}
		attempts := 0

		err := CheckLongTimeSitting(t.Context(), func(context.Context) (sittingApp, error) {
			attempts++
			if attempts < sittingInitAttempts {
				return nil, errors.New("transient")
			}
			return app, nil
		}, unattendedSitting())

		require.NoError(t, err)
		assert.Equal(t, sittingInitAttempts, attempts)
		assert.Equal(t, 1, app.started)
		assert.Equal(t, []string{"居座り防止プログラムが起動しました。"}, app.owner)
		assert.Equal(t, 1, app.closed)
	})
}

// 入力なしの起動では、居座り防止の初期化が上限まで失敗したら、黙って終わらず、一時的な失敗として返す。
func TestCheckLongTimeSittingFailsAfterAttemptLimitWhenUnattended(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // 失敗のログは待たずに出すため、テストの外へ漏らさない
		attempts := 0

		err := CheckLongTimeSitting(t.Context(), func(context.Context) (sittingApp, error) {
			attempts++
			return nil, errors.New("firestore unavailable")
		}, unattendedSitting())

		require.Error(t, err)
		assert.Equal(t, exitCodeTemporary, exitCodeOf(err))
		assert.Equal(t, sittingInitAttempts, attempts)
	})
}

// ログの出力が戻らなくても、初期化の失敗を返し、呼び出し側が停止を依頼できる。
func TestCheckLongTimeSittingReturnsFailureWhenLogOutputBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		blockLogOutput(t)
		result := make(chan error, 1)

		go func() {
			result <- CheckLongTimeSitting(t.Context(), func(context.Context) (sittingApp, error) {
				return nil, errors.New("firestore unavailable")
			}, unattendedSitting())
		}()
		synctest.Wait()

		select {
		case err := <-result:
			assert.Equal(t, exitCodeTemporary, exitCodeOf(err))
		default:
			assert.Fail(t, "ログの出力を待って止まっている")
		}
	})
}

// 停止の合図で中断したときは、初期化の失敗として扱わない。
func TestCheckLongTimeSittingStoppedDuringInitIsNotFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // 失敗のログは待たずに出すため、テストの外へ漏らさない
		for _, keepRetrying := range []bool{false, true} {
			stopCtx, requestStop := context.WithCancel(t.Context())
			options := unattendedSitting()
			options.keepRetrying = keepRetrying

			err := CheckLongTimeSitting(stopCtx, func(context.Context) (sittingApp, error) {
				requestStop()
				return nil, errors.New("transient")
			}, options)

			require.NoError(t, err, "keepRetrying=%v", keepRetrying)
		}
	})
}

// 初期化が成功したときにはすでに停止を頼まれていたら、起動も復旧も知らせず、居座りチェックを始めない。
func TestCheckLongTimeSittingStoppedBeforeInitSucceedsNotifiesNothing(t *testing.T) {
	for name, failuresBeforeSuccess := range map[string]int{"最初の試行で成功": 0, "失敗が続いたあとに成功": sittingInitAttempts + 2} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { // 失敗のログは待たずに出すため、テストの外へ漏らさない
				stopCtx, requestStop := context.WithCancel(t.Context())
				app := &fakeSittingApp{}
				owner := &fakeOwner{}
				attempts := 0

				err := CheckLongTimeSitting(stopCtx, func(context.Context) (sittingApp, error) {
					attempts++
					if attempts <= failuresBeforeSuccess {
						return nil, errors.New("firestore unavailable")
					}
					requestStop() // 成功を返す直前に、停止を頼まれる
					return app, nil
				}, sittingOptions{keepRetrying: true, owner: owner, retryWait: noWait})

				require.NoError(t, err)
				assert.Empty(t, owner.messages, "復旧の通知は送らない")
				assert.Empty(t, app.owner, "起動の通知は送らない")
				assert.Zero(t, app.started)
				assert.Equal(t, 1, app.closed, "作った接続は閉じる")
			})
		})
	}
}

// 引数なし（手で起動）の運用では、居座り防止を起動できなくても失敗にしない。
// オーナーへは諦めたときと直ったときに1回ずつ知らせ、直ったら居座りチェックを始める。
func TestCheckLongTimeSittingKeepsRetryingWhenAttended(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // 失敗のログは待たずに出すため、テストの外へ漏らさない
		app := &fakeSittingApp{}
		owner := &fakeOwner{}
		const failures = 8
		attempts := 0
		var waits []int

		err := CheckLongTimeSitting(t.Context(), func(context.Context) (sittingApp, error) {
			attempts++
			if attempts <= failures {
				return nil, errors.New("firestore unavailable")
			}
			return app, nil
		}, sittingOptions{keepRetrying: true, owner: owner, retryWait: func(n int) time.Duration {
			waits = append(waits, n)
			return 0
		}})

		require.NoError(t, err)
		assert.Equal(t, failures+1, attempts)
		require.Len(t, owner.errors, 1, "諦めたことは1回だけ知らせる")
		assert.Equal(t, "居座り防止の起動に3回続けて失敗しました。チャットの処理は続けます。最長10分の間隔で自動で試し続け、起動できたら1回お知らせします。最新のエラー: firestore unavailable", owner.errors[0])
		assert.Equal(t, []string{"居座り防止が起動しました。起動に失敗していた時間は1分未満です（8回）。"}, owner.messages, "直ったことを1回知らせる")
		assert.Equal(t, 1, app.started)
		assert.Empty(t, app.owner, "復旧のときは、通常の起動の通知を重ねない")
		assert.Equal(t, 1, app.closed)
		assert.Equal(t, []int{1, 2, 3, 4, 5, 6, 7, 8}, waits, "待ち時間は、最初の試行の続きとして延びていく")
	})
}

// 起動できない間も、停止の合図で止まる。直らない間に通知を繰り返さない。
func TestCheckLongTimeSittingKeepsRetryingUntilStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // 失敗のログは待たずに出すため、テストの外へ漏らさない
		stopCtx, requestStop := context.WithCancel(t.Context())
		owner := &fakeOwner{}
		attempts := 0

		err := CheckLongTimeSitting(stopCtx, func(context.Context) (sittingApp, error) {
			attempts++
			if attempts == 20 {
				requestStop()
			}
			return nil, errors.New("firestore unavailable")
		}, sittingOptions{keepRetrying: true, owner: owner, retryWait: noWait})

		require.NoError(t, err)
		assert.Len(t, owner.errors, 1)
		assert.Empty(t, owner.messages)
	})
}

// 再試行の間隔は延びていき、10分を超えない。
func TestSittingInitRetryWait(t *testing.T) {
	assert.Equal(t, 2*time.Second, sittingInitRetryWait(1))
	assert.Equal(t, 4*time.Second, sittingInitRetryWait(2))
	assert.Equal(t, 512*time.Second, sittingInitRetryWait(9))
	assert.Equal(t, 10*time.Minute, sittingInitRetryWait(10))
	assert.Equal(t, 10*time.Minute, sittingInitRetryWait(1000))
}

func TestRetryInitWithoutLimitStopsOnlyWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	attempts := 0

	_, err := retryInit(ctx, 0, noWait, func() (string, error) {
		attempts++
		if attempts == 50 {
			cancel()
		}
		return "", errors.New("transient")
	})

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 50, attempts)
}
