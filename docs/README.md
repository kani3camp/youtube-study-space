# 開発・運用ドキュメント

利用者向けのコマンド案内は [docs-site](../docs-site/README.md)、各パッケージの起動・検証方法は各 README を参照してください。

| 目的 | 参照先 |
| --- | --- |
| システム構成・座席数制御・認可境界・CI | [アーキテクチャ](development/architecture.md) |
| CI / Terraform / Deploy / Operation workflow の構成と移行 | [workflow設計](development/ci-cd-workflows.md) |
| 座席外観 V2 の互換移行 | [導入手順](development/seat-appearance-v2-rollout.md) |
| 退室の返事の文を半分の人で比べる試し | [分け方・集計・終わらせる条件](development/exit-reply-comparison.md) |
| 初めての発言への案内の件数の記録 | [数えるもの・読み方・消す条件](development/first-chat-welcome-counts.md) |
| 広報・SNS・サムネイル制作 | [デザイン指針](design/DESIGN.md) |
| MyPage の API・集計・認証の仕様 | [MyPage](mypage/README.md) |
| MyPage の配備・公開条件・復旧 | [配備手順](mypage/release/README.md) |
| MyPage の個人データ削除 | [削除手順](mypage/support-delete.md)・[対象と確認事項](mypage/support-delete-inventory.md) |
| 元チャット保存の廃止 | [現行仕様と再出現時の確認手順](privacy/raw-live-chat-archive-retirement-runbook.md) |
| 案内が必要な発言の判定（OpenAI へ本文を送る・件数だけ数える試験） | [現行仕様と有効にする条件](privacy/chat-hint-judge-count-mode.md) |
| 入室のコマンドに書かれた時間の読み取り（OpenAI へ作業名を送る） | [現行仕様と有効にする条件](privacy/entry-time-ai.md) |

ここには継続して使う仕様・手順・検証入力を置きます。作業途中のメモ、依頼文案、日付ごとの試験・配備報告、生成できる試算表は追加せず、対応する Issue / PR / Actions に記録します。配備状態は対象リリースの証跡で確認し、仕様や合成テストから推測しません。
