package repository

import (
	"errors"
	"strings"
)

// DevGCPProjectID は、開発環境（DEV）の GCP プロジェクト ID。
const DevGCPProjectID = "test-youtube-study-space"

// ConnectedProjectID は、接続済みの Firestore クライアントが使っているプロジェクト ID を返す。
// 環境変数や認証情報を読み直さず、クライアントが作るドキュメント参照の完全なパス
// （projects/{プロジェクト ID}/databases/{データベース}/documents/...）から確定する。通信はしない。
func ConnectedProjectID(client DBClient) (string, error) {
	if client == nil {
		return "", errors.New("firestore client is not available")
	}
	ref := client.Doc("projectprobe/probe")
	if ref == nil || ref.Path == "" {
		return "", errors.New("firestore document path is not available")
	}
	parts := strings.Split(ref.Path, "/")
	if len(parts) < 4 || parts[0] != "projects" || parts[1] == "" || parts[2] != "databases" {
		return "", errors.New("unexpected firestore document path format")
	}
	return parts[1], nil
}
