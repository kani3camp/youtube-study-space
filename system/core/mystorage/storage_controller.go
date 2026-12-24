package mystorage

import (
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

// Firestore のエクスポートは、出力先にバケットだけを指定すると、開始時刻（UTC）から
// `2017-05-25T23:54:39_76544` の形のフォルダ名を作る。
// https://firebase.google.com/docs/firestore/manage-data/export-import
var exportFolderName = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})_\d+$`)

// GetGcsYesterdayExportFolderName は、前日（JST）の1日分がそろっているエクスポートのフォルダ名を返す。
func (controller *StorageController) GetGcsYesterdayExportFolderName(ctx context.Context, bucketName string) (string,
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
	return selectExportFolder(folders, now)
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

// selectExportFolder は、対象日の終わり（JST 0時）以降に始まったエクスポートのうち、最初のものを選ぶ。
// 対象日の途中に始まったものは、その後の行が欠けているので選ばない。それしかなければ、欠けたまま転送せずに失敗にする。
//
// NOTE: 開始時刻を読めない名前は、欠けているとは言い切れない。対象日の終わり以降だと分かるものがないときに限り、
// 名前順で最初のものを選ぶ。名前の形が想定と違うだけで、毎日の転送が止まらないようにするため。
func selectExportFolder(folders []string, now time.Time) (string, error) {
	dayEnd := startOfJSTDay(now)
	var complete, unreadable []string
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
			complete = append(complete, folder)
		}
	}
	if len(complete) > 0 {
		return slices.Min(complete), nil
	}
	if len(unreadable) > 0 {
		slog.Warn("export folder start time is unreadable; using the first folder by name", "candidates", len(unreadable))
		return slices.Min(unreadable), nil
	}
	return "", fmt.Errorf("no export that started at or after %s (found %d export folders beginning with %s)",
		dayEnd.UTC().Format(time.RFC3339), len(folders), exportFolderDate(now))
}
