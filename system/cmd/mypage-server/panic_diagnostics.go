package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"path"
	"runtime"
	"strings"
)

// panicDiagnosticWriter は http.Server のErrorLogの出力先で、処理中のpanicだけを固定の形で記録する。
// 元の文には接続元のIPアドレスとpanicの値が入るため、受け取った文は出さずに捨てる。
// net/httpは記録を終えてから接続を閉じるため、位置だけをキューへ渡し、ログI/Oを待たない。
type panicDiagnosticWriter struct{ locations chan<- string }

func newPanicDiagnosticWriter(ctx context.Context, logger *log.Logger) panicDiagnosticWriter {
	return panicDiagnosticWriter{locations: diagnosticQueue(ctx, func(location string) { logger.Printf("mypage_http_panic at=%s", location) })}
}

func (w panicDiagnosticWriter) Write(message []byte) (int, error) {
	if bytes.HasPrefix(message, []byte("http: panic serving ")) {
		select {
		case w.locations <- panicLocation():
		default:
		}
	}
	return len(message), nil
}

// panicLocation は、panicした自前のコードの関数名・ファイル名・行番号を返す。
// panicの処理中に別のpanicが起きたときは、最後のpanicの位置を返す。
// 標準ライブラリの奥などで、上から64段に自前のコードがなければunknownを返す。
// net/httpはpanicから回復する途中の同じgoroutineで記録するため、呼び出し元にpanicの発生箇所が残っている。
// 文字列のスタックは、panicの値に似た行が混ざりうるので読まない。
func panicLocation() string {
	callers := make([]uintptr, 64)
	frames := runtime.CallersFrames(callers[:runtime.Callers(1, callers)])
	panicked := false
	for {
		frame, more := frames.Next()
		if frame.Function == "runtime.gopanic" {
			panicked = true
		} else if panicked && strings.HasPrefix(frame.Function, "app.modules/") {
			return fmt.Sprintf("%s(%s:%d)", frame.Function, path.Base(frame.File), frame.Line)
		}
		if !more {
			return "unknown"
		}
	}
}
