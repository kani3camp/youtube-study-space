package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"google.golang.org/api/option"
	"google.golang.org/api/transport"

	"app.modules/core/utils"
	"app.modules/core/workspaceapp"
)

// プロセスの終了コード。0 は、停止の合図による正常な終了。
// 監督役（systemd など）は、exitCodeConfig では再起動をやめ、それ以外の 0 でない終了コードでは待ってから再起動する、という使い分けができる。
// 停止の合図まわりの終了コード（exitCodeDrainTimeout・exitCodeForcedStop）は stop.go にある。値は互いに違うものにする。
const (
	// exitCodeConfig は、設定の誤りで始められなかった。再起動しても直らない。
	// 接続先のプロジェクト ID が期待値と違う・.env や認証情報ファイルを読めない・未設定の定数がある・起動の確認に答えられなかった、など。
	exitCodeConfig = 78 // sysexits の EX_CONFIG

	// exitCodeTemporary は、初期化や起動後の準備に失敗した。通信や外部サービスの一時的な失敗であれば、再起動で直り得る。
	// 原因が設定の誤りかを区別できない失敗（NG ワードのシートを読めない、など）もここに含む。
	exitCodeTemporary = 75 // sysexits の EX_TEMPFAIL
)

// exitError は、プロセスの終了コードを伴うエラー。
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func configError(err error) error    { return &exitError{code: exitCodeConfig, err: err} }
func temporaryError(err error) error { return &exitError{code: exitCodeTemporary, err: err} }

// exitCodeOf は、エラーに対応する終了コードを返す。分類されていないエラーも、必ず 0 でない値になる。
func exitCodeOf(err error) int {
	var withCode *exitError
	if errors.As(err, &withCode) {
		return withCode.code
	}
	return exitCodeTemporary
}

// launchOptions は、起動する側が指定する値。
type launchOptions struct {
	// expectProject は、接続してよいプロジェクト ID。空でないときは、人への確認を一切せずに起動する。
	// 空のときは、従来どおり端末で人に確認する。
	expectProject string
}

func (o launchOptions) unattended() bool { return o.expectProject != "" }

// parseLaunchOptions は、コマンドライン引数を読む。
func parseLaunchOptions(args []string, usageOutput io.Writer) (launchOptions, error) {
	flags := flag.NewFlagSet("youtube-bot", flag.ContinueOnError)
	flags.SetOutput(usageOutput)
	expectProject := flags.String("expect-project", "",
		"人の入力なしで起動する。認証情報のプロジェクト ID がこの値と違えば、何も書き込まずに終了コード 78 で終わる。指定しなければ端末で確認する")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return launchOptions{}, fmt.Errorf("help requested: %w", err)
		}
		return launchOptions{}, configError(fmt.Errorf("invalid arguments: %w", err))
	}
	if flags.NArg() > 0 {
		return launchOptions{}, configError(fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " ")))
	}
	given := false
	flags.Visit(func(f *flag.Flag) { given = given || f.Name == "expect-project" })
	options := launchOptions{expectProject: strings.TrimSpace(*expectProject)}
	// 指定したのに空なら、環境変数の展開漏れなどで人の確認を省いてしまわないよう、失敗にする。
	if given && options.expectProject == "" {
		return launchOptions{}, configError(errors.New("--expect-project must not be empty"))
	}
	return options, nil
}

// confirmProject は、認証情報のプロジェクト ID で起動してよいかを確かめる。
// 期待値があれば、標準入力を読まずに照合だけをする。なければ、従来どおり in から人の答えを読む。
func confirmProject(projectID string, options launchOptions, in io.Reader, out io.Writer) error {
	writeLine(out, "Project ID: %s", projectID)

	if options.unattended() {
		if projectID != options.expectProject {
			return configError(fmt.Errorf("プロジェクト ID が一致しません。--expect-project は %q ですが、認証情報のプロジェクトは %q です", options.expectProject, projectID))
		}
		return nil
	}

	writeLine(out, "Is this the correct project ID? (yes/no)")
	var s string
	if _, err := fmt.Fscanln(in, &s); err != nil {
		return configError(fmt.Errorf("プロジェクト ID の確認の入力を読み取れませんでした（入力なしで起動するには --expect-project <プロジェクトID> を渡してください）: %w", err))
	}
	if s != "yes" {
		return configError(errors.New("プロジェクト ID の確認で yes 以外が入力されたため、起動を中止しました"))
	}
	return nil
}

// writeLine は、1 行を書く。端末への出力に失敗しても起動の判断には影響させず、ログにだけ残す。
func writeLine(w io.Writer, format string, args ...any) {
	if _, err := fmt.Fprintf(w, format+"\n", args...); err != nil {
		slog.Warn("failed to write to terminal", "error", err)
	}
}

// bootConfig は、Init が読み込んだ接続の設定。
type bootConfig struct {
	clientOption option.ClientOption
	ctx          context.Context
	// projectID は、認証情報から読み込んだプロジェクト ID。入力なしの起動では、照合済みのこの ID に Firestore の接続先を固定する。
	projectID string
}

// firestoreEmulatorHostEnv は、設定されていると Firestore の接続先をエミュレーターへ変える環境変数。
const firestoreEmulatorHostEnv = "FIRESTORE_EMULATOR_HOST"

// Init は、環境変数と認証情報を読み、接続先のプロジェクトを確かめる。外部への書き込みや通知はしない。
func Init(options launchOptions, in io.Reader, out io.Writer) (bootConfig, error) {
	if err := utils.TryLoadEnv(".env"); err != nil {
		return bootConfig{}, configError(err)
	}
	// 照合したプロジェクトと実際の接続先が食い違わないよう、入力なしの起動ではエミュレーターへの切り替えを認めない。
	if options.unattended() && os.Getenv(firestoreEmulatorHostEnv) != "" {
		return bootConfig{}, configError(fmt.Errorf("%s is set, but --expect-project requires the real project %q", firestoreEmulatorHostEnv, options.expectProject))
	}
	credentialFilePath := os.Getenv("CREDENTIAL_FILE_LOCATION")

	ctx := context.Background()
	//nolint:staticcheck // Credential file path is repo/operator-controlled and restricted to the service account JSON used for this app.
	clientOption := option.WithCredentialsFile(credentialFilePath)

	creds, err := transport.Creds(ctx, clientOption)
	if err != nil {
		return bootConfig{}, configError(fmt.Errorf("load Google credentials: %w", err))
	}
	if err := confirmProject(creds.ProjectID, options, in, out); err != nil {
		return bootConfig{}, err
	}

	return bootConfig{clientOption: clientOption, ctx: ctx, projectID: creds.ProjectID}, nil
}

// classifyInitError は、アプリの初期化のエラーに終了コードを付ける。
// 人への確認が必要な状態（未設定の定数・確認の中止）は設定の誤り、それ以外は一時的な失敗として扱う。
func classifyInitError(err error) error {
	if errors.Is(err, workspaceapp.ErrUninitializedConstants) || errors.Is(err, workspaceapp.ErrAborted) {
		return configError(err)
	}
	return temporaryError(err)
}

// retryInit は、init が成功するまで最大 attempts 回試す。attempts が 0 以下なら、stopCtx がキャンセルされるまで試し続ける。試行の間は wait(失敗した回数) だけ待つ。
// stopCtx がキャンセルされたら、残りを試さずに stopCtx のエラーを返す。
func retryInit[T any](stopCtx context.Context, attempts int, wait func(failures int) time.Duration, init func() (T, error)) (T, error) {
	var zero T
	var err error
	for failures := 0; attempts <= 0 || failures < attempts; {
		if stopCtx.Err() != nil {
			return zero, fmt.Errorf("initialization interrupted: %w", context.Cause(stopCtx))
		}
		var result T
		result, err = init()
		if err == nil {
			return result, nil
		}
		failures++
		if attempts <= 0 || failures < attempts {
			waitOrStop(stopCtx, wait(failures))
		}
	}
	return zero, err
}

// startupNoticeTimeout は、起動・起動の失敗に関するオーナーへの通知 1 回あたりの期限。
// Discord の応答が止まっても、終了コードを返す前や起動の途中で止まり続けないようにする。
const startupNoticeTimeout = 10 * time.Second

// startupNoticeContext は、起動に関する通知用の、期限つきの ctx を返す。
// 読み取りなどで期限切れになった ctx でも通知を送れるよう、元の ctx のキャンセルや期限は引き継がない。
func startupNoticeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), startupNoticeTimeout)
}
