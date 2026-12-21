package main

import (
	"context"
	"log/slog"
	"os"
	"time"
)

const (
	// drainTimeout は、停止の合図を受けてから、取得済みの発言の処理を待つ上限。
	// 発言1件の処理は Firestore の読み書きと返信で通常1秒前後のため、混雑時の1ページ（数十件）でも収まる長さにし、
	// OS の終了処理が強制終了に移るまでの時間（systemd の既定で90秒）よりは短くする。
	drainTimeout = 60 * time.Second

	// forcedExitLogWait は、期限で終わる理由のログの出力を待つ上限。
	forcedExitLogWait = time.Second

	exitCodeDrainTimeout = 1
	// exitCodeForcedStop は、SIGINT で終わったプロセスの慣例の終了コード（128 + 2）。
	exitCodeForcedStop = 130
)

// watchStopSignals は、最初の合図（OS の合図か、失敗による停止の依頼）で requestStop を呼び、
// OS の合図が2回そろうか drainTimeout が経過すると forceExit を呼ぶ。
// 失敗による停止の依頼は、期限の開始と停止の依頼にだけ使い、「2回目の合図」には数えない。
// done が閉じると、何もせずに戻る。
//
// NOTE: 端末で文字を選択している間や Ctrl+S のあとは、ログの出力が戻らないことがある。
// そのときも停止・2回目の合図・期限が効くように、ログの出力を待ってから進む処理を書かない。
func watchStopSignals(done <-chan struct{}, signals <-chan os.Signal, requestStop func(), forceExit func(code int)) {
	var sig os.Signal
	select {
	case <-done:
		return
	case sig = <-signals:
	}

	timer := time.NewTimer(drainTimeout)
	defer timer.Stop()
	requestStop()
	osSignals := 0
	if isOSSignal(sig) {
		osSignals = 1
		go slog.Info("停止の合図を受けました。取得済みの発言を処理してから終了します。すぐに終了するには、もう一度 Ctrl+C を押してください。",
			"signal", sig.String(), "timeout", drainTimeout)
	} else {
		go slog.Info(sig.String()+"のため、取得済みの発言を処理してから終了します。すぐに終了するには、Ctrl+C を2回押してください。",
			"timeout", drainTimeout)
	}

	for {
		select {
		case <-done:
			return
		case sig := <-signals:
			if !isOSSignal(sig) {
				continue
			}
			if osSignals++; osSignals >= 2 {
				forceExit(exitCodeForcedStop)
				return
			}
		case <-timer.C:
			logDrainTimeout()
			forceExit(exitCodeDrainTimeout)
			return
		}
	}
}

// logDrainTimeout は、期限で終わる理由をログに残す。出力が詰まっていれば forcedExitLogWait で諦める。
func logDrainTimeout() {
	logged := make(chan struct{})
	go func() {
		defer close(logged)
		slog.Error("時間内に終了できなかったため、残りの処理を待たずに強制終了します。", "timeout", drainTimeout)
	}()
	select {
	case <-logged:
	case <-time.After(forcedExitLogWait):
	}
}

// failureStop は、プロセス内の失敗による停止の依頼。OS の停止の合図と同じ経路（watchStopSignals）に通すことで、
// 取得済みの発言を処理して止まる動きと、drainTimeout の期限が、失敗による停止にも同じように効く。
type failureStop struct{ reason string }

func (failureStop) Signal()          {}
func (f failureStop) String() string { return f.reason }

func isOSSignal(sig os.Signal) bool {
	_, internal := sig.(failureStop)
	return !internal
}

// requestStopByFailure は、失敗による停止を signals に依頼する。受け取りが満杯でも待たない（すでに停止の合図が溜まっているため）。
func requestStopByFailure(signals chan<- os.Signal, reason string) {
	select {
	case signals <- failureStop{reason: reason}:
	default:
	}
}

// waitOrStop は d だけ待つ。stopCtx がキャンセルされたら、残りを待たずに戻る。
// チャットの処理のループでは、待つ間に AI の答えも受け取る chatLoop.waitOrStop を使う。
func waitOrStop(stopCtx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-stopCtx.Done():
	case <-timer.C:
	}
}

// waitOrStop は、関数の waitOrStop と同じく d だけ待つか、stopCtx のキャンセルで戻る。
// 待つ間に AI の答えが届いた入室は、その場で済ませる。そのために待ちを短くも長くもせず、最初に決めた時刻まで待つ。
func (l *chatLoop) waitOrStop(ctx, stopCtx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case <-stopCtx.Done():
			return
		case <-timer.C:
			return
		case result := <-l.app.EntryTimeResults():
			if stopCtx.Err() != nil {
				// 停止の合図と同時に届いた答え（select はどちらを選ぶか決まっていない）。止めるときは、取得元の位置を
				// 戻してから入室を済ませるので、ここでは入室させず、run の最後に回す。
				l.deferredResults = append(l.deferredResults, result)
				return
			}
			l.app.EnterWithTimeResult(ctx, result)
		}
	}
}
