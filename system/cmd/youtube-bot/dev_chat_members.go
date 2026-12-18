package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"google.golang.org/api/option"

	"app.modules/core/repository"
	"app.modules/core/utils"
)

// テスト配信（DEV）のチャンネルには YouTube のメンバーがいないため、YouTube API の IsChatSponsor では、オーナー以外は誰もメンバー席に入れない。
// 環境変数で明示的にオンにしたときだけ、チャットした全員をメンバーとして扱う。
// 本番では効かないように、次の2つがどちらも DEV の GCP プロジェクト ID と一致するときだけ有効にする（許可する側を1つに限る）。
//   - 認証情報の GCP プロジェクト ID
//   - Bot が実際に接続している Firestore のプロジェクト ID（接続したクライアントから確定した値。
//     Firestore の接続先は環境変数 GOOGLE_CLOUD_PROJECT が認証情報より優先されるため、認証情報だけでは決まらない）
//
// メンバーかどうかを使う判定はすべて同じ値を見るため、メンバー席への入室・移動、1日の注文数の上限、
// メンバー向けの絵文字コマンドの置換も、メンバーと同じ扱いになる。
const (
	// DevTreatAllChatAsMembersEnv は、DEV のテスト配信で全員をメンバー扱いにする環境変数名。
	DevTreatAllChatAsMembersEnv = "DEV_TREAT_ALL_CHAT_AS_MEMBERS"
	// devTreatAllChatAsMembersEnabledValue は、有効にする唯一の値。大文字・前後の空白の違いは受け付けない。
	devTreatAllChatAsMembersEnabledValue = "true"
	// devGcpProjectID は、全員をメンバー扱いにしてよい唯一の GCP プロジェクト ID（DEV）。
	devGcpProjectID = "test-youtube-study-space"
)

// devMembersDecision は、DEV のテスト用メンバー扱いを有効にするかの判断結果。
type devMembersDecision int

const (
	// devMembersNotRequested は、環境変数が未設定（空）で、何もしない。
	devMembersNotRequested devMembersDecision = iota
	// devMembersEnabled は、環境変数が正しく、認証情報と Firestore の接続先がどちらも DEV のプロジェクト。
	devMembersEnabled
	// devMembersIgnoredInvalidValue は、環境変数が指定されたが、有効にする値ではない。
	devMembersIgnoredInvalidValue
	// devMembersIgnoredProject は、環境変数は正しいが、認証情報か Firestore の接続先のどちらかが DEV のプロジェクトと確認できない。
	devMembersIgnoredProject
)

// decideDevTreatAllChatAsMembers は、環境変数の値と、認証情報・Firestore の接続先の GCP プロジェクト ID から、
// 全員をメンバー扱いにするかを決める。どちらかが空（取得に失敗した場合を含む）または DEV 以外のときは有効にしない。
func decideDevTreatAllChatAsMembers(envValue string, credentialsProjectID string, firestoreProjectID string) devMembersDecision {
	if envValue == "" {
		return devMembersNotRequested
	}
	if envValue != devTreatAllChatAsMembersEnabledValue {
		return devMembersIgnoredInvalidValue
	}
	if credentialsProjectID != devGcpProjectID || firestoreProjectID != devGcpProjectID {
		return devMembersIgnoredProject
	}
	return devMembersEnabled
}

// projectIDGetter は GCP プロジェクト ID を返す。取得できないときは error を返す。
type projectIDGetter func(ctx context.Context) (string, error)

// configureDevTreatAllChatAsMembers は起動時に1回だけ呼び、全員をメンバー扱いにするかを決めてログに残す。
// 環境変数が指定されたのに有効にしなかったときは、値は出さずに理由だけを警告する。この判定のために起動を止めることはない。
func configureDevTreatAllChatAsMembers(ctx context.Context, envValue string, credentialsProjectID projectIDGetter, firestoreProjectID projectIDGetter) bool {
	if envValue == "" {
		return false
	}
	var credentialsID, firestoreID string
	if envValue == devTreatAllChatAsMembersEnabledValue {
		var err error
		credentialsID, err = credentialsProjectID(ctx)
		if err != nil {
			slog.WarnContext(ctx, DevTreatAllChatAsMembersEnv+" is ignored because the GCP project ID of the credentials could not be determined", "error", err)
			return false
		}
		firestoreID, err = firestoreProjectID(ctx)
		if err != nil {
			slog.WarnContext(ctx, DevTreatAllChatAsMembersEnv+" is ignored because the Firestore project ID could not be determined", "error", err)
			return false
		}
	}
	switch decideDevTreatAllChatAsMembers(envValue, credentialsID, firestoreID) {
	case devMembersEnabled:
		slog.InfoContext(ctx, "every chat author is treated as a member because "+DevTreatAllChatAsMembersEnv+" is enabled for the DEV project",
			"project_id", devGcpProjectID)
		return true
	case devMembersIgnoredInvalidValue:
		slog.WarnContext(ctx, DevTreatAllChatAsMembersEnv+" is ignored because the value is not accepted", "accepted_value", devTreatAllChatAsMembersEnabledValue)
	case devMembersIgnoredProject:
		slog.WarnContext(ctx, DevTreatAllChatAsMembersEnv+" is ignored because the credentials and the connected Firestore are not both the DEV project",
			"allowed_project_id", devGcpProjectID,
			"credentials_is_dev", credentialsID == devGcpProjectID,
			"firestore_is_dev", firestoreID == devGcpProjectID)
	case devMembersNotRequested:
	}
	return false
}

// configureDevTreatAllChatAsMembersForConnection は、Bot の起動時に呼ぶ入口。認証情報と、Bot が接続した Firestore のクライアントから、
// それぞれのプロジェクト ID を確定して configureDevTreatAllChatAsMembers に渡す。
func configureDevTreatAllChatAsMembersForConnection(ctx context.Context, envValue string, clientOption option.ClientOption, firestoreClient repository.DBClient) bool {
	return configureDevTreatAllChatAsMembers(ctx, envValue,
		func(ctx context.Context) (string, error) { return utils.GetGcpProjectID(ctx, clientOption) },
		func(context.Context) (string, error) { return connectedFirestoreProjectID(firestoreClient) })
}

// connectedFirestoreProjectID は、接続済みの Firestore クライアントが使っているプロジェクト ID を返す。
// 環境変数や認証情報を読み直さず、クライアントが作るドキュメント参照の完全なパス
// （projects/{プロジェクト ID}/databases/{データベース}/documents/...）から確定する。
func connectedFirestoreProjectID(client repository.DBClient) (string, error) {
	if client == nil {
		return "", errors.New("firestore client is not available")
	}
	ref := client.Doc("projectprobe/probe")
	if ref == nil || ref.Path == "" {
		return "", errors.New("firestore document path is not available")
	}
	parts := strings.Split(ref.Path, "/")
	if len(parts) < 4 || parts[0] != "projects" || parts[1] == "" || parts[2] != "databases" {
		return "", fmt.Errorf("unexpected firestore document path format")
	}
	return parts[1], nil
}

// chatAuthorIsMember は、ProcessMessage に渡す発言者のメンバー判定。
// オーナーは常にメンバー。treatAllChatAsMembers が有効なときは、YouTube API の値にかかわらず全員をメンバーとして扱う。
// モデレーター・オーナーの判定や NG ワードの確認には影響しない。
func chatAuthorIsMember(isMemberByYouTubeAPI bool, isOwner bool, treatAllChatAsMembers bool) bool {
	return isOwner || treatAllChatAsMembers || isMemberByYouTubeAPI
}
