# YouTube Monitor

`youtube-monitor/` は、YouTubeライブ配信に表示するNext.js製のUIです。Firestoreから部屋の状態を読み取り、横型のレイアウトを描画します。

> [!IMPORTANT]
> 現在の構成では、モニターは**表示だけを担当するわけではありません**。`src/components/MainContent.tsx` は、部屋の定義と現在の利用状況から一般席・メンバー限定席の希望席数を計算し、`POST /set_desired_max_seats` を呼び出すことがあります。部屋の定義や席数を変更する前に、[`../docs/development/architecture.md`](../docs/development/architecture.md) を確認してください。

## セットアップ

実行環境のバージョンは [`package.json`](./package.json) の指定に従ってください。ほかのドキュメントにバージョン番号を重複して記載しないでください。

```sh
cd youtube-monitor
pnpm install --frozen-lockfile
```

## 実行時に必要なアセット

ライブ配信には、`public/` 配下の画像・チャイム・BGMが必要です。これらの一部は意図的にリポジトリの管理対象から外しているため、運用向けのビルドや起動を行う前に、必要なファイルをローカルに配置してください。

```sh
pnpm verify:assets
```

検証コマンドは、実行用ソースが参照する画像・チャイムが `public/` 配下に空でないファイルとして存在することと、`public/audio/` に空でない `.mp3` ファイルが1つ以上あることを確認します。次の運用向けコマンドでも、この検証が自動で実行されます。

```sh
pnpm build
pnpm start
```

`pnpm build:ci` は、実行時アセットの検証を省略します。非公開のアセットやローカルのメディアを配置していないCIなどで、ソースのコンパイルだけを確認するためのコマンドです。

## 環境変数

以下の環境変数はすべて `NEXT_PUBLIC_` で始まり、ブラウザから見えるコードに組み込まれます。**サーバー専用の認証情報や秘密情報を設定しないでください。** 環境ごとの実際の値も、Issue・ログ・ドキュメントの例には記載しないでください。

| 変数                               | 用途                                                                                                                       | ブラウザからの参照 |
| ---------------------------------- | -------------------------------------------------------------------------------------------------------------------------- | ------------------ |
| `NEXT_PUBLIC_DEBUG`                | モニターのデバッグ動作を有効にします。`true` または `false` を指定します。                                                 | 可                 |
| `NEXT_PUBLIC_ROOM_CONFIG`          | 部屋・レイアウトの設定を選択します。`PROD` または `DEV` を指定します。                                                     | 可                 |
| `NEXT_PUBLIC_API_ENDPOINT`         | `/set_desired_max_seats` など、モニターが呼び出すAPIのベースURLです。                                                      | 可                 |
| `NEXT_PUBLIC_API_KEY`              | fetcherがAPIリクエストに使用するクライアント側の設定です。ブラウザへ配布されるため、サーバーの秘密情報としては扱えません。 | 可                 |
| `NEXT_PUBLIC_FIREBASE_PROJECT_ID`  | クライアントが使用するFirebase / FirestoreのプロジェクトIDです。                                                           | 可                 |
| `NEXT_PUBLIC_FIREBASE_API_KEY`     | クライアントSDKが使用するFirebaseのWeb APIキーです。ブラウザから見える設定値であり、サーバー用の認証情報ではありません。   | 可                 |
| `NEXT_PUBLIC_FIREBASE_AUTH_DOMAIN` | 任意。FirebaseのAuthドメインです。現在のメール・パスワード認証では未設定でも利用できます。                                 | 可                 |

値の検証と利用箇所は、`src/lib/firebase-config.ts`、`src/lib/constants.ts`、`src/lib/api-config.ts`、`src/lib/fetcher.ts`、`src/lib/firestore.ts` にあります。

## 実環境へ接続しない検証

静的検査とテストに実際のFirebase / APIプロジェクトは不要です。単体・コンポーネントテストにはVitestとjsdomを使用し、実行時アセットの検証にはNode.jsによる再現可能なテストを用意しています。

```sh
pnpm check
pnpm test
```

ローカル開発中に、変更を監視してテストを実行する場合は次のコマンドを使用します。

```sh
pnpm test:watch
```

ソースのみで本番用のコンパイルを確認する場合は、CIと同じダミー設定を使用してください。以下の値に秘密情報は含まれていません。

```sh
NEXT_PUBLIC_DEBUG=false \
NEXT_PUBLIC_ROOM_CONFIG=DEV \
NEXT_PUBLIC_API_ENDPOINT=http://localhost:3000 \
NEXT_PUBLIC_API_KEY=ci-dummy-api-key \
NEXT_PUBLIC_FIREBASE_PROJECT_ID=ci-dummy-project \
NEXT_PUBLIC_FIREBASE_API_KEY=ci-dummy-firebase-api-key \
NEXT_PUBLIC_FIREBASE_AUTH_DOMAIN=ci-dummy-project.firebaseapp.com \
pnpm build:ci
```

これらは**ビルド確認専用の仮の値**です。配備済み環境への接続や動作を保証するものではありません。また、`build:ci` では実行時メディアの配置状況も検証しません。

### 配信画面の見た目を確認する

Storybookの「配信画面」で、Firestore・API・音声に接続せずに1920×1080の全画面を表示できます。時間帯ごとの見た目、休憩中、混雑時、長い文字、作業トレンドが空のときの見本があり、ツールバーで言語を切り替えられます。

```sh
pnpm storybook
```

部屋と背景の画像は `public/images/` から読み込みます。Git管理外のため、配置していない環境では画像の部分だけが表示されません。

見た目を変えるときの決まりは次のとおりです。

- 色は `src/lib/monitor-palette.ts` の名前を `monitorColor()` で参照します。面の色は画面の一番外側で30秒かけてまとめて変わるため、個々の部品に色の `transition` を付けないでください。文字の色はすぐに切り替わります。
- 文字と背景のコントラスト比は4.5以上、時間帯の切り替え途中は3以上を保ちます。文字を新しい面に載せるときは、組み合わせを `src/lib/monitor-palette.test.ts` に加えてください。
- 席のカードは席の枠いっぱいの長方形にします。はみ出すと、部屋画像の仕切り線に重なります。
- 下部バー（高さ80px）の `TrendBoard` の幅 `trendMetrics.width`（`src/lib/trend-fit.ts`）は、`RoomStatus` が最も広くなる場合（3桁の人数、28部屋、メンバー限定、全言語）でも `ROOM_STATUS_TREND_GAP_PX` の間隔を残せる大きさです。`RoomStatus` を広げるときは、この幅を見直してください。作業例は幅に入る分だけを数えて表示し、曲名は2行まで折り返します。
- チャットのコマンド（`!in 作業名`、`!order 1` など）を案内するときは、コマンドと引数を別の要素にして `commandWithArgument` で空けます。ふつうの空白では「!in作業名」と続けて読まれやすく、空白のないコマンドは無効になります。
- 文言は `ja` / `en` / `ko` / `zh-Hant` のすべてに用意し、4言語とも画面に収まることを確認します。

### Runtime Roomの実寸プレビュー

Runtime Room画像は、最終配信フレーム（1920 × 1080）の左上1520 × 1000へ表示します。右400pxはSidebar、左1520pxの下80pxは `RoomStatus` と `TrendBoard` で構成する `BottomBar`（1520 × 80）です。新規Runtime RoomのClean Imageは当面1520 × 1000を正とし、16:9画像を暗黙に引き伸ばしません。

Storybookの `Development/Runtime Room Preview` では、本番と同じ `SeatsPage` / `SeatBox` / CSS / 左上原点の座標変換を使い、全体フレーム上で実寸相当の配置を確認できます。Firestoreや実環境APIへは接続しません。

```sh
pnpm storybook
```

プレビュー上部のボタンで `general`（140 × 100）と `member`（230 × 150）を切り替えます。同じ画像・同じSeat Anchorを維持したまま、メンバー席でのstress testができます。チェックボックスでSeat Zone、Protected Visual Zone、main circulation、Seat Anchor、回転後外接矩形、validation結果を個別に表示できます。赤い外接矩形と `FAIL` は、SeatBox同士の正の面積を持つ重なり、Room外へのはみ出し、保護領域・主動線への侵入、指定Seat Zone外のいずれかを表します。境界へ接しているだけの場合は衝突にしません。

fixtureは [`src/dev/runtime-room-preview/fixtures.ts`](./src/dev/runtime-room-preview/fixtures.ts) に追加します。`RuntimeRoomOverlayMap` は `RoomLayout`そのものへ開発専用metadataを隣接させた型です。`room_shape`、`seat_shape`、`seats[].x/y/rotate` を一度だけ定義し、その同じオブジェクトをDOMプレビュー、validator、最終 `RoomLayout` として使ってください。Clean Imageを `public/images/` 以下へ置き、`floor_image`へ絶対パスを設定します。座標は0〜1へ正規化せず、Room左上を原点とする1520 × 1000論理座標で記述します。

Runtime Room追加時は、次を両profileで確認します。

- 全席の椅子・作業面とSeatBoxの対応が読める
- 一般席で合格し、同じ画像を共用する場合はメンバー席でも合格する
- 空席、利用中、長い作業名、休憩、メンバー、プロフィール画像ありの表示が背景と競合しない
- 回転後外接矩形が相互に重ならず、1520 × 1000内に収まる
- Protected Visual Zoneとmain circulationを覆わず、各席が指定Seat Zone内に収まる
- 失敗時はSeatBoxを縮小せず、Seat Plan、カメラ、家具間隔、動線の順で再構図する

`Calo current相当 — 既知UI互換性問題` は成功例ではなく、10席の短いベイでの衝突、港景、横動線との競合をvalidatorが検出し続けるための回帰fixtureです。

## モニター運用者の認証

モニターは、Firebase Authでローカルセッションが復元された後、`config/constants` をサーバーから読み込み、Firestore Security Rulesでアクセスが許可されていることを確認してから通常の購読を開始します。Rulesでは、ログインしたUIDの `_monitor-readers/{uid}` 文書に `enabled: true` が設定されていることが必要です。Firebaseへのログインだけではモニターの閲覧権限は付与されません。カスタムクレームの付与・更新は不要です。

各環境で、信頼できる管理操作（FirebaseコンソールやAdmin SDKなど）を使って次の準備を行ってください。

1. [Terraformの認証用モジュール](../infra/gcp/modules/monitor-auth/README.md)でメール・パスワード認証を有効にし、FirebaseコンソールまたはAdmin SDKでモニター運用者専用のアカウントを作成します。モニターにユーザー登録機能は追加しません。Firebase公開APIでの登録・パスワード追加は許可されますが、モニターの閲覧には次の許可リストが必要です。
2. Firebaseコンソールまたは信頼できるサーバー / Admin SDKから、`_monitor-readers/{uid}` を `{ "enabled": true }` で作成します。文書IDにはUIDを使用します。Security Rulesにより、このコレクションに対するブラウザからの読み書きはすべて拒否されます。
3. OBSでモニターを開き、サーバーログを確認します。未ログインを検知すると、`[monitor] 未ログインです。ログインURL: http://localhost:18080/monitor-login` と出力します。起動だけでは出力せず、認証確認中・認証済み・認証状態の取得エラーでも出力しません。同じ認証不足の状態が続く間はブラウザからの通知を1回にとどめ、サーバー側でもプロセスごと・状態ごとに1分間は重複出力を抑制します。権限不足の場合は、Firestoreの読み取り拒否と許可リストなどの確認箇所をログに出力します。通知APIが利用できない場合でも、未認証時は購読を停止したままにします。ログに出力されるURLのポートは実際の起動ポートに対応します。別のPCのOBSから接続する場合は、`localhost` を通常のモニターURLのホスト名に置き換えてください。リバースプロキシ経由で接続する場合も、通常のモニターと同じオリジンの `/monitor-login` を使用します。
4. 別シーンへ切り替えるなどして認証画面が配信へ映らない状態にし、対象ブラウザソースの「プロパティ」でURLを `/monitor-login` に変更します。そのソースの**「対話」**を開き、運用者アカウントで一度ログインします。通常のブラウザでのログインではなく、OBS内で行ってください。このページは `browserLocalPersistence` でセッションを永続化します。入力されたパスワードをアプリケーションが独自に保存することはありません。
5. 閲覧許可の確認に成功すると「ログインしました。」と表示され、ページは自動遷移しません。ブラウザソースの設定URLを元のモニターURLへ戻し、必要なコレクションをすべて読み取れることを確認してから配信画面へ戻します。セッション・許可リストが利用できない場合や、Firestoreの設定不整合・権限拒否が返った場合は、モニターはデータを利用するコンポーネントをアンマウントしてアクセスを停止した状態でエラー表示に切り替えます。一時的な読み取り障害の場合は、全購読を停止して指数バックオフで再購読し、5系統すべてでサーバーからの正常な応答を確認すると自動で配信画面へ復帰します。キャッシュだけでは復帰しません。

   `config/constants` の席数制御に使う5項目（`max-seats`・`member-max-seats`・`min-vacancy-rate`・`youtube-membership-enabled`・`fixed-max-seats-enabled`）のどれかが欠けている、または型が合わない場合は、全購読を停止し、席数APIも呼び出しません。この状態からは自動で復帰せず、Firestoreの値を直しただけでは配信画面に戻りません。問題のある項目名はブラウザのconsoleに `max_seats` のようなアンダースコア区切りで出力します。サーバーログでは一般的な接続エラーに分類され、「Firestoreへの接続を確認できませんでした。」と出力するだけで、項目名は出ません。次の順で復旧してください。
   1. Firestoreの `config/constants` で該当項目を直す。
   2. OBSのブラウザソースを再読み込みする。

配信向けの認証・読み取りエラー画面では、ライブチャットまたは緊急連絡フォームへの連絡を案内します。OBSの操作手順や許可リストなどの技術的な説明は表示しません。運用者用のログイン画面では、ログイン成功とモニター閲覧権限の有無を分けて扱います。認証状態と閲覧設定の確認中は待機表示にし、閲覧許可を確認できた場合だけ成功メッセージと「ログアウト」ボタンを表示します。拒否された場合は診断メッセージと「別のアカウントでログイン」ボタンを表示します。

`/monitor-login` を配信用ブラウザソースのURLに設定したままにせず、認証情報の入力画面を配信へ映さないでください。許可リスト文書を削除するか `enabled` を `false` に変更すると、Rulesによる以降の読み取り許可を失効させられます。既存のカスタムクレームの値は参照しないため、設定変更時にクレームの削除やIDトークンの更新を行う必要はありません。

### ログイン成功後もモニターを表示できない場合

`NEXT_PUBLIC_FIREBASE_PROJECT_ID` または `NEXT_PUBLIC_FIREBASE_API_KEY` が未設定・空の場合はFirebaseの初期化を止め、ログイン画面とサーバーログに接続設定不足を表示します。認証失敗のポップアップは出しません。`NEXT_PUBLIC_FIREBASE_AUTH_DOMAIN` は任意で、未設定でもリロード時に警告は出ません。設定変更後は、開発サーバーを再起動するか、運用向けに再ビルドして再起動してください。

ログイン済みの状態でも、`/monitor-login` の「ログアウト」ボタンからセッションを解除できます。完了後は入力欄を空にしてログインフォームへ戻り、ページの自動遷移は行いません。

誤ったアカウントでログインして閲覧を拒否された場合は、「別のアカウントでログイン」を押してください。Firebaseのセッション解除が完了するとメールアドレス・パスワードの入力欄を空にしてフォームへ戻ります。ログアウトに失敗した場合は拒否画面に案内が表示され、同じ操作を再試行できます。

メール・パスワードでのログイン成功だけではモニター閲覧権限は付与されません。Firebaseコンソールでユーザーを作成した後、同じUIDの `_monitor-readers/{uid}` に `{ "enabled": true }` を設定してください。許可リストが未設定または無効の場合は、Firestoreのサーバー読み取りが拒否され、通常購読の開始前に停止します。

認証が復元されると `config/constants` を `getDocFromServer` で一度読み込み、キャッシュではなくサーバー側での読み取り許可を確認します。同じUIDのトークン更新時も読み取り許可を再確認しますが、確認中にモニターを不要に再マウントしません。文書の内容は診断に使わず、許可リスト自体の参照権限も追加しません。診断では席数制御APIを呼び出しません。

- 読み取り拒否：`_monitor-readers/{UID}` の `enabled: true`、接続先プロジェクト、Security RulesとApp Checkの確認を案内します。拒否エラーだけでは、許可リストの欠落・無効やRulesの問題のいずれが原因かを特定できません。
- 設定文書の欠落：読み取りは許可されたものの `config/constants` が存在しないことを案内します。
- 接続失敗：権限不足と断定せず、ネットワークとFirebase設定の確認を案内します。

これらの診断結果やモニターの購読エラーについては、固定の分類だけを通知APIへ送り、同じ案内をサーバーログにも記録します。パスワード・IDトークン・UID・文書の内容・生のエラー本文は送信しません。Firestoreの設定・接続エラーではログインURLを出力せず、未ログインの場合だけ出力します。

### 段階的な導入とロールバック

カスタムクレームを使用する旧モニターから切り替える場合は、まず対象UIDの許可リストを準備し、許可リスト対応のFirestore Rulesを配備してから対応モニターへ更新します。旧Rulesが残っているとクレームのないアカウントは読み取りを拒否されるため、モニターの更新だけで移行完了とは判断しないでください。

匿名読み取りを許可する旧構成から新規導入する場合は、まず運用者アカウント・許可リストを準備します。認証対応のモニターを配備し、従来のRulesが有効な状態で認証済みの購読を確認してください。その後、読み取りを制限するRulesを配備し、読み取りと席数制御を再確認します。どちらの移行でも、DEVでの検証結果を記録してから本番へ進めてください。

ロールバックとして、匿名読み取りを許可するFirestore Rulesに戻さないでください。制限後にモニターが動かなくなった場合はRulesの制限を維持したまま、ブラウザソースを配信画面から外して、認証に対応したモニターの修正版を配備します。Rulesとモニターの配備は、それぞれ対象環境への操作として承認が必要です。ソースのテストだけでは、OBS / CEFでのセッション永続化、ネットワーク切断時の通知、実際のApp Checkの動作、実環境へのアクセスは確認できません。

## 実環境での検証

実際の環境の値を使用するのは、実環境での動作確認が明示的に依頼され、承認されている場合だけです。モニターはFirestoreを購読し、希望席数のリクエストを送ることがあるため、開く前に接続先の環境を確認してください。

部屋・座席レイアウトの動作を変更する場合は、少なくとも次の項目を確認してください。

- 変更したロジックを共有する各レイアウト・ルーム構成の表示
- 基本ルームの席数とページの境界
- 固定席数モードと可変席数モードの動作
- 可変席数モードでの臨時ルームによる席の表示範囲
- 一般席・メンバー限定席の両方で、モニターが送る希望席数が想定どおりであること

## 席数制御の関連コード

- 部屋の定義と基本・臨時ルームの構成：`src/rooms/rooms-config.ts`
- 希望席数の計算とAPIリクエスト：`src/components/MainContent.tsx`
- APIパス：`src/lib/api-config.ts`
- バックエンドのエンドポイント：`../system/cmd/lambda/set_desired_max_seats/main.go`
- バックエンドでの席数調整：`../system/core/workspaceapp/max_seats_adjustment.go`

現在の動作と、将来的に目指す責務の分担は [`../docs/development/architecture.md`](../docs/development/architecture.md) に記載しています。
