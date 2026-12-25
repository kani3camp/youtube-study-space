package main

import (
	"context"
	"log"
	"sync/atomic"

	"app.modules/core/mypage"
)

// diagnosticQueue は、固定値だけの診断を1つのワーカーから出力する。
// 送る側は満杯なら捨て、ログI/Oを待たない。終了時にも破棄できるため、完全な監査記録ではない。
func diagnosticQueue[T any](ctx context.Context, write func(T)) chan<- T {
	queue := make(chan T, 32)
	go func() {
		// 診断先のpanicもサービスへ伝播させず、値は出力しない。
		defer func() {
			if recover() != nil {
				return
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case diagnostic := <-queue:
				write(diagnostic)
			}
		}
	}()
	return queue
}

func oauthFailureDiagnostics(ctx context.Context, logger *log.Logger) chan<- mypage.OAuthFailureObservation {
	return diagnosticQueue(ctx, func(observation mypage.OAuthFailureObservation) { logOAuthFailure(logger, observation) })
}

func logOAuthFailure(logger *log.Logger, observation mypage.OAuthFailureObservation) {
	logger.Printf("mypage_oauth_failure stage=%s code=%s", observation.Stage(), observation.ErrorCode())
}

// grantReturnDiagnostics は、Googleの許可の返却が動いているかと、返せなかった件数を固定文で記録する。
// 識別子・失敗の理由・トークンは渡されない。リクエストはログI/Oを待たない。
// 重なった失敗は1行にまとめ、件数は落とさない。
func grantReturnDiagnostics(ctx context.Context, logger *log.Logger) mypage.GrantReturnObserver {
	var failures atomic.Int64
	wake := make(chan struct{}, 1)
	states := make(chan bool, 32)
	flush := func() {
		if count := failures.Swap(0); count > 0 {
			logger.Printf("mypage_oauth_grant_return_failed count=%d", count)
		}
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				flush()
				return
			case enabled := <-states:
				logger.Printf("mypage_oauth_grant_return enabled=%t", enabled)
			case <-wake:
				flush()
			}
		}
	}()
	return mypage.GrantReturnObserver{
		Enabled: func(enabled bool) {
			select {
			case states <- enabled:
			default:
			}
		},
		Failed: func() {
			failures.Add(1)
			select {
			case wake <- struct{}{}:
			default:
			}
		},
	}
}
