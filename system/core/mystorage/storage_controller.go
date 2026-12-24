package mystorage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"cloud.google.com/go/storage"

	"app.modules/core/timeutil"

	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

type StorageController struct {
	Client        *storage.Client
	WorkingRegion string
}

func NewStorageClient(ctx context.Context, clientOption option.ClientOption,
	workingRegion string,
) (*StorageController, error) {
	client, err := storage.NewClient(ctx, clientOption)
	if err != nil {
		return nil, fmt.Errorf("in storage.NewClient: %w", err)
	}
	return &StorageController{
		Client:        client,
		WorkingRegion: workingRegion,
	}, nil
}

func (controller *StorageController) CloseClient() {
	if err := controller.Client.Close(); err != nil {
		slog.Error("failed to close cloud storage client.")
	} else {
		slog.Info("successfully closed cloud storage client.")
	}
}

// Firestore のエクスポートは、出力先にバケットだけを指定すると、開始時刻からフォルダ名を作る。
// 公式の文書の例は `2017-05-25T23:54:39_76544`。同じ形式を使う Datastore の文書の例では、操作の開始時刻（UTC）の
// 秒より下を切り捨てた値と一致する。どちらも例であり、仕様として保証されたものではないので、想定として扱う。
// https://firebase.google.com/docs/firestore/manage-data/export-import
// https://cloud.google.com/datastore/docs/export-import-entities
var exportFolderName = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})_\d+$`)

// GetGcsYesterdayExportFolderName は、前日（JST）の終わり以降に始まったエクスポートのうち、
// collections の転送に使うフォルダ名を返す。
//
// NOTE: 探すのは、名前が前日の日付で始まるフォルダだけ。UTC の日付なので、当日の JST 0時から9時の前までに
// 始まったエクスポートが対象になり、9時以降に始めたものは見つからない。
func (controller *StorageController) GetGcsYesterdayExportFolderName(ctx context.Context, bucketName string, collections []string) (string,
	error,
) {
	now := timeutil.JstNow()
	query := &storage.Query{
		Prefix:    exportFolderDate(now),
		Delimiter: "/", // フォルダの中のファイルを1つずつ読まず、フォルダ名だけを受け取る
	}
	it := controller.Client.Bucket(bucketName).Objects(ctx, query)
	var folders []string
	for {
		obj, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("in it.Next: %w", err)
		}
		if obj.Prefix != "" {
			folders = append(folders, strings.TrimSuffix(obj.Prefix, "/"))
		}
	}
	candidates, err := exportFolderCandidates(folders, now)
	if err != nil {
		return "", err
	}
	return controller.preferFinishedExport(ctx, bucketName, candidates, collections), nil
}

// preferFinishedExport は、候補が2つ以上あるとき、転送に要るメタデータがそろった最初のものを選ぶ。
// 書き出しの途中や中断されたエクスポートも、ファイルが1つあればフォルダとして見えるため。
//
// NOTE: エクスポートの完了は、本来は操作の状態で分かる。メタデータのファイルが最後に書かれることは
// 公式の文書で保証されていないので、ここでは候補の優先順位にだけ使う。そろったものがなければ最初の候補を返し、
// 転送する種類のファイルが足りないときは BigQuery の読み込みを失敗させる。優先順位を決めるための確認に失敗したときも、
// それだけで転送を止めず、最初の候補を返す。
func (controller *StorageController) preferFinishedExport(ctx context.Context, bucketName string, candidates, collections []string) string {
	if len(candidates) == 1 {
		return candidates[0]
	}
	for _, folder := range candidates {
		finished, err := controller.hasExportMetadata(ctx, bucketName, folder, collections)
		if err != nil {
			slog.WarnContext(ctx, "failed to look up export metadata; using the first candidate", "err", err, "candidates", len(candidates))
			return candidates[0]
		}
		if finished {
			return folder
		}
	}
	slog.WarnContext(ctx, "no export folder has all metadata files; using the first candidate", "candidates", len(candidates))
	return candidates[0]
}

// hasExportMetadata は、エクスポート全体と、collections それぞれのメタデータのファイルがあるかを返す。
func (controller *StorageController) hasExportMetadata(ctx context.Context, bucketName, folder string, collections []string) (bool, error) {
	paths := []string{folder + "/" + folder + ".overall_export_metadata"}
	for _, collection := range collections {
		paths = append(paths, folder+"/all_namespaces/kind_"+collection+"/all_namespaces_kind_"+collection+".export_metadata")
	}
	for _, path := range paths {
		// 一覧の権限だけで確かめる。名前順の一覧なので、同じ名前のファイルがあれば必ず最初に返る。
		obj, err := controller.Client.Bucket(bucketName).Objects(ctx, &storage.Query{Prefix: path}).Next()
		if errors.Is(err, iterator.Done) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("look up export metadata: %w", err)
		}
		if obj.Name != path {
			return false, nil
		}
	}
	return true, nil
}

// startOfJSTDay は、転送の対象日（now の前日）の終わりでもある、now の日の JST 0時を返す。
func startOfJSTDay(now time.Time) time.Time {
	jst := now.In(timeutil.JapanLocation())
	return time.Date(jst.Year(), jst.Month(), jst.Day(), 0, 0, 0, 0, jst.Location())
}

// exportFolderDate は、対象日の終わりに始まるエクスポートのフォルダ名の日付（UTC）を返す。
// JST 0時は UTC では前日の15時なので、対象日の日付と同じになる。
func exportFolderDate(now time.Time) string {
	return startOfJSTDay(now).UTC().Format(time.DateOnly)
}

// exportFolderCandidates は、対象日の終わり（JST 0時）以降に始まったエクスポートを、名前順（開始の早い順）に返す。
// 対象日の途中に始まったものは、その後の行が欠けているので選ばない。それしかなければ失敗にする。
//
// NOTE: 開始時刻を読める名前が1つもないときに限り、名前順で最初のものだけを候補にする。名前の形の想定が外れただけで、
// 毎日の転送が止まらないようにするため。このときは対象日の途中に始まったものを見分けられず、行が欠けたまま
// 転送が成功し得る。読める名前があれば想定は合っているので、読めない名前は使わない。いつ始まったか分からないものを
// 使って行を欠けさせるより、失敗にして気づけるほうを選ぶ。
func exportFolderCandidates(folders []string, now time.Time) ([]string, error) {
	dayEnd := startOfJSTDay(now)
	var candidates, unreadable []string
	for _, folder := range folders {
		match := exportFolderName.FindStringSubmatch(folder)
		if match == nil {
			unreadable = append(unreadable, folder)
			continue
		}
		startedAt, err := time.Parse("2006-01-02T15:04:05", match[1])
		if err != nil {
			unreadable = append(unreadable, folder)
			continue
		}
		if !startedAt.Before(dayEnd) {
			candidates = append(candidates, folder)
		}
	}
	if len(candidates) > 0 {
		slices.Sort(candidates)
		return candidates, nil
	}
	if len(unreadable) > 0 && len(unreadable) == len(folders) {
		slog.Warn("export folder start time is unreadable; using the first folder by name", "candidates", len(unreadable))
		// 「2026-12-24」と「2026-12-24-manual」のような名前でも、GCS がファイルを並べる順と同じになるよう、末尾の / を付けて比べる。
		return []string{slices.MinFunc(unreadable, func(a, b string) int { return cmp.Compare(a+"/", b+"/") })}, nil
	}
	return nil, fmt.Errorf("no export that started at or after %s (found %d folders beginning with %s, %d with an unreadable start time)",
		dayEnd.UTC().Format(time.RFC3339), len(folders), exportFolderDate(now), len(unreadable))
}
