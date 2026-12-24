package mystorage

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"app.modules/core/timeutil"
)

// newExportBucketServer は、GCS の一覧 API のうち prefix と delimiter の扱いだけをまねる。
// objects は GCS と同じく名前の昇順で渡す。
func newExportBucketServer(t *testing.T, objects []string) *StorageController {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix, delimiter := r.URL.Query().Get("prefix"), r.URL.Query().Get("delimiter")
		items := []map[string]string{}
		prefixes := []string{}
		seen := map[string]bool{}
		for _, name := range objects {
			rest, ok := strings.CutPrefix(name, prefix)
			if !ok {
				continue
			}
			if delimiter != "" {
				if i := strings.Index(rest, delimiter); i >= 0 {
					folder := prefix + rest[:i+len(delimiter)]
					if !seen[folder] {
						seen[folder] = true
						prefixes = append(prefixes, folder)
					}
					continue
				}
			}
			items = append(items, map[string]string{"name": name, "bucket": "synthetic-bucket"})
		}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"items": items, "prefixes": prefixes}))
	}))
	t.Cleanup(server.Close)
	client, err := storage.NewClient(t.Context(), option.WithEndpoint(server.URL+"/storage/v1/"), option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	return &StorageController{Client: client}
}

func TestGetGcsYesterdayExportFolderName(t *testing.T) {
	now := timeutil.JstNow()
	yesterday := now.AddDate(0, 0, -1).Format(time.DateOnly)
	dayBefore := now.AddDate(0, 0, -2).Format(time.DateOnly)
	object := func(folder string) string {
		return folder + "/all_namespaces/kind_user-activities/output-0"
	}

	// finished は、転送に要るメタデータまでそろったエクスポートのファイルを返す。
	finished := func(folder string) []string {
		return []string{
			folder + "/" + folder + ".overall_export_metadata",
			folder + "/all_namespaces/kind_order-history/all_namespaces_kind_order-history.export_metadata",
			folder + "/all_namespaces/kind_user-activities/all_namespaces_kind_user-activities.export_metadata",
			object(folder),
		}
	}

	for _, tc := range []struct {
		name    string
		objects []string
		want    string
		wantErr bool
	}{
		{
			name:    "定時のエクスポートだけなら、それを選ぶ",
			objects: []string{object(dayBefore + "T15:00:06_11111"), object(yesterday + "T15:00:06_83201")},
			want:    yesterday + "T15:00:06_83201",
		},
		{
			name:    "対象日の途中に始まったエクスポートは選ばない",
			objects: []string{object(yesterday + "T03:10:00_12345"), object(yesterday + "T14:59:59_12345"), object(yesterday + "T15:00:06_83201")},
			want:    yesterday + "T15:00:06_83201",
		},
		{
			name:    "対象日の終わりちょうどに始まったエクスポートを選ぶ",
			objects: []string{object(yesterday + "T03:10:00_12345"), object(yesterday + "T15:00:00_83201")},
			want:    yesterday + "T15:00:00_83201",
		},
		{
			name:    "対象日の後に複数あれば、最初に始まったものを選ぶ",
			objects: []string{object(yesterday + "T15:00:06_83201"), object(yesterday + "T20:00:00_12345")},
			want:    yesterday + "T15:00:06_83201",
		},
		{
			name:    "当日の JST 9時の直前に始まったエクスポートを選ぶ",
			objects: []string{object(yesterday + "T23:59:59_83201"), object(now.Format(time.DateOnly) + "T00:00:00_12345")},
			want:    yesterday + "T23:59:59_83201",
		},
		{
			name:    "当日の JST 9時以降に始まったエクスポートは対象にしない",
			objects: []string{object(now.Format(time.DateOnly) + "T00:00:00_12345")},
			wantErr: true,
		},
		{
			name:    "対象日の途中に始まったものしかなければ失敗にする",
			objects: []string{object(yesterday + "T03:10:00_12345")},
			wantErr: true,
		},
		{
			name:    "開始時刻を読めない名前しかなければ、名前順で最初のものを選ぶ",
			objects: []string{object(yesterday + "-second"), object(yesterday)},
			want:    yesterday + "-second",
		},
		{
			name:    "開始時刻を読めない名前より、対象日の後に始まったと分かるものを選ぶ",
			objects: []string{object(yesterday), object(yesterday + "T15:00:06_83201")},
			want:    yesterday + "T15:00:06_83201",
		},
		{
			name:    "開始時刻を読める名前があれば、対象日の途中のものしかなくても、読めない名前は使わない",
			objects: []string{object(yesterday + "-manual"), object(yesterday + "T14:00:00_12345")},
			wantErr: true,
		},
		{
			name:    "先に始まったものにファイルが足りなければ、そろったものを選ぶ",
			objects: append([]string{object(yesterday + "T15:00:01_11111")}, finished(yesterday+"T15:01:02_22222")...),
			want:    yesterday + "T15:01:02_22222",
		},
		{
			name: "転送する種類のメタデータが片方だけのものより、そろったものを選ぶ",
			objects: slices.Concat(
				slices.Delete(finished(yesterday+"T15:00:01_11111"), 1, 2),
				finished(yesterday+"T15:01:02_22222")),
			want: yesterday + "T15:01:02_22222",
		},
		{
			name:    "全体のメタデータがないものより、そろったものを選ぶ",
			objects: slices.Concat(finished(yesterday + "T15:00:01_11111")[1:], finished(yesterday+"T15:01:02_22222")),
			want:    yesterday + "T15:01:02_22222",
		},
		{
			name:    "そろったものが複数あれば、最初に始まったものを選ぶ",
			objects: slices.Concat(finished(yesterday+"T15:00:01_11111"), finished(yesterday+"T15:01:02_22222")),
			want:    yesterday + "T15:00:01_11111",
		},
		{
			name:    "対象日の途中に終わったものは、そろっていても選ばない",
			objects: append(finished(yesterday+"T03:10:00_12345"), object(yesterday+"T15:00:01_11111"), object(yesterday+"T15:01:02_22222")),
			want:    yesterday + "T15:00:01_11111",
		},
		{
			name:    "前日の日付のエクスポートがなければ失敗にする",
			objects: []string{object(dayBefore + "T15:00:06_11111")},
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := newExportBucketServer(t, tc.objects).GetGcsYesterdayExportFolderName(t.Context(), "synthetic-bucket", []string{"user-activities", "order-history"})
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGetGcsYesterdayExportFolderNameSurvivesMetadataLookupFailure(t *testing.T) {
	yesterday := exportFolderDate(timeutil.JstNow())
	first := yesterday + "T15:00:01_11111"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("delimiter") == "" {
			http.Error(w, "synthetic failure", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"prefixes": []string{first + "/", yesterday + "T15:01:02_22222/"}}))
	}))
	t.Cleanup(server.Close)
	client, err := storage.NewClient(t.Context(), option.WithEndpoint(server.URL+"/storage/v1/"), option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })

	got, err := (&StorageController{Client: client}).GetGcsYesterdayExportFolderName(t.Context(), "synthetic-bucket", []string{"user-activities"})

	require.NoError(t, err)
	assert.Equal(t, first, got)
}

func TestExportFolderCandidatesUseJSTDayBoundary(t *testing.T) {
	folders := []string{"2026-12-31T03:10:00_1", "2026-12-31T15:00:06_2"}
	for _, now := range []time.Time{
		time.Date(2026, 12, 31, 15, 0, 20, 0, time.UTC),
		time.Date(2027, 1, 1, 14, 59, 59, 0, time.UTC),
	} {
		got, err := exportFolderCandidates(folders, now)
		require.NoError(t, err)
		assert.Equal(t, []string{"2026-12-31T15:00:06_2"}, got)
	}
}
