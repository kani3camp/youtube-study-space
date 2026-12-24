package mybigquery

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
)

// archiveRow は、転送の判定に使う列だけを持つ行。path が空のものは、キーが NULL の行を表す。
type archiveRow struct {
	path string
	at   time.Time
}

// fakeArchive は、表の行をメモリに持つ BigQuery の代わり。受け取った SQL の期間と、書かれていれば
// NOT EXISTS の照合を行に当てはめる。読めない SQL は 400 にするので、対応していない書き方は成功しない。
type fakeArchive struct {
	mu      sync.Mutex
	exports map[string][]archiveRow // コレクション名ごとの、エクスポートの中身
	tables  map[string][]archiveRow // 表の名前ごとの中身。キーがない表は、まだ作られていない
	loaded  string                  // 一時テーブルへ最後に読み込んだコレクション

	failAppendTo string // この表への追記を1回だけ失敗させる
	loseResponse bool   // 失敗させるとき、行は書き込み、応答だけを失敗にする
	pendingFail  bool
}

var (
	loadedKind   = regexp.MustCompile(`/kind_([a-z-]+)/`)
	appendFormat = regexp.MustCompile("^SELECT .+ FROM `demo-project\\.firestore_export\\.tmp`(?: AS src)?" +
		` WHERE (taken_at|ordered_at) >= TIMESTAMP\('([^']+)'\) AND (taken_at|ordered_at) < TIMESTAMP\('([^']+)'\)` +
		"(?: AND NOT EXISTS \\(SELECT 1 FROM `demo-project\\.firestore_export\\.([a-z-]+)` AS dst" +
		" WHERE dst\\.`__key__`\\.path = src\\.`__key__`\\.path\\))?$")
)

type fakeJob struct {
	JobReference  map[string]string `json:"jobReference"`
	Configuration struct {
		Load *struct {
			SourceURIs []string `json:"sourceUris"`
		} `json:"load,omitempty"`
		Query *struct {
			Query            string `json:"query"`
			WriteDisposition string `json:"writeDisposition"`
			DestinationTable struct {
				TableID string `json:"tableId"`
			} `json:"destinationTable"`
		} `json:"query,omitempty"`
	} `json:"configuration"`
	Status map[string]string `json:"status"`
}

// runAppend は、追記のジョブを1つ実行し、HTTP の状態を返す。
func (f *fakeArchive) runAppend(sql, writeDisposition, dst string) int {
	m := appendFormat.FindStringSubmatch(sql)
	if m == nil || m[1] != m[3] || writeDisposition != "WRITE_APPEND" {
		return http.StatusBadRequest
	}
	const layout = "2006-01-02 15:04:05-07:00"
	from, fromErr := time.Parse(layout, m[2])
	to, toErr := time.Parse(layout, m[4])
	if fromErr != nil || toErr != nil {
		return http.StatusBadRequest
	}
	existing := map[string]bool{}
	if m[5] != "" {
		rows, ok := f.tables[m[5]]
		if !ok {
			return http.StatusNotFound
		}
		for _, row := range rows {
			existing[row.path] = row.path != "" // NULL は、どの値とも等しくならない
		}
	}
	fail := f.failAppendTo == dst
	if fail {
		f.failAppendTo, f.pendingFail = "", true
	}
	if !fail || f.loseResponse {
		for _, row := range f.tables[TemporaryTableName] {
			if !row.at.Before(from) && row.at.Before(to) && !existing[row.path] {
				f.tables[dst] = append(f.tables[dst], row)
			}
		}
	}
	return http.StatusOK
}

func (f *fakeArchive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	status, body := f.respond(r)
	if status != http.StatusOK {
		body = map[string]any{"error": map[string]any{"code": status, "message": http.StatusText(status)}}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		panic(err) // 接続を切り、クライアントの呼び出しを失敗させる
	}
}

func (f *fakeArchive) respond(r *http.Request) (int, any) {
	_, resource, _ := strings.Cut(r.URL.Path, "/projects/demo-project/")
	timeColumn, kindColumn := "taken_at", "activity_type"
	if f.loaded == repository.OrderHistory {
		timeColumn, kindColumn = "ordered_at", "menu_code"
	}
	switch {
	case r.Method == http.MethodPost && resource == "jobs":
		var job fakeJob
		if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
			return http.StatusBadRequest, nil
		}
		job.Status = map[string]string{"state": "DONE"}
		if load := job.Configuration.Load; load != nil {
			f.loaded = loadedKind.FindStringSubmatch(load.SourceURIs[0])[1]
			f.tables[TemporaryTableName] = f.exports[f.loaded]
			return http.StatusOK, job
		}
		query := job.Configuration.Query
		return f.runAppend(query.Query, query.WriteDisposition, query.DestinationTable.TableID), job
	case r.Method == http.MethodPost && resource == "queries": // 一時テーブルが空かどうかの確認
		rows := []any{}
		for range f.tables[TemporaryTableName] {
			rows = append(rows, map[string]any{"f": []any{map[string]any{"v": "1"}}})
		}
		return http.StatusOK, map[string]any{
			"jobComplete": true, "rows": rows,
			"schema": map[string]any{"fields": []any{map[string]any{"name": "seat_id", "type": "INTEGER"}}},
		}
	case strings.HasPrefix(resource, "queries/"): // 追記の完了待ち
		if f.pendingFail {
			f.pendingFail = false
			return http.StatusBadRequest, nil
		}
		return http.StatusOK, map[string]any{"jobComplete": true}
	case strings.HasPrefix(resource, "jobs/"):
		return http.StatusOK, map[string]any{
			"status": map[string]any{"state": "DONE"}, "configuration": map[string]any{"query": map[string]any{}},
		}
	case strings.HasPrefix(resource, "datasets/firestore_export/tables/"):
		if _, ok := f.tables[strings.TrimPrefix(resource, "datasets/firestore_export/tables/")]; !ok {
			return http.StatusNotFound, nil
		}
		fields := []any{}
		for _, name := range []string{"seat_id", timeColumn, "user_id", kindColumn, "is_member_seat", "__key__", "__error__", "__has_error__"} {
			fields = append(fields, map[string]any{"name": name, "type": "STRING"})
		}
		return http.StatusOK, map[string]any{"schema": map[string]any{"fields": fields}}
	default:
		return http.StatusNotImplemented, nil
	}
}

// 転送は、どこで失敗しても、追記まで終わった後でも、同じ日にやり直せる。やり直しても各行は1回だけ入り、
// 前からある行は減らない。
func TestReadCollectionsFromGcsRetryKeepsEachRowOnce(t *testing.T) {
	t.Parallel()
	now := timeutil.JstNow()
	yesterday := time.Date(now.Year(), now.Month(), now.Day()-1, 0, 0, 0, 0, now.Location())
	row := func(path string, at time.Time) archiveRow { return archiveRow{path: path, at: at} }

	older := row(`"user-activities", "older"`, yesterday.Add(-time.Second))
	activities := []archiveRow{row(`"user-activities", "a"`, yesterday), row(`"user-activities", "b"`, yesterday.Add(23*time.Hour))}
	orders := []archiveRow{row(`"order-history", "a"`, yesterday), row(`"order-history", "b"`, yesterday.Add(23*time.Hour))}
	today := yesterday.AddDate(0, 0, 1)

	for name, tc := range map[string]struct {
		failAppendTo string
		loseResponse bool
		noTables     bool
	}{
		"両方の表へ追記した後":          {},
		"最初の表への追記に失敗":         {failAppendTo: UserActivityHistoryMainTableName},
		"最初の表へ追記した後、応答を失う":    {failAppendTo: UserActivityHistoryMainTableName, loseResponse: true},
		"片方の表だけ追記して失敗":        {failAppendTo: OrderHistoryMainTableName},
		"2つ目の表へ追記した後、応答を失う":   {failAppendTo: OrderHistoryMainTableName, loseResponse: true},
		"追記先の表がまだなく、片方だけ追記した": {failAppendTo: OrderHistoryMainTableName, noTables: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeArchive{
				exports: map[string][]archiveRow{
					repository.UserActivities: append([]archiveRow{older, row(`"user-activities", "today"`, today)}, activities...),
					repository.OrderHistory:   append([]archiveRow{row(`"order-history", "today"`, today)}, orders...),
				},
				tables:       map[string][]archiveRow{},
				failAppendTo: tc.failAppendTo,
				loseResponse: tc.loseResponse,
			}
			wantActivities, wantOrders := activities, orders
			if !tc.noTables {
				// 前からある行は、同じ行が2つあっても、そのまま残す。
				fake.tables[UserActivityHistoryMainTableName] = []archiveRow{older, older}
				fake.tables[OrderHistoryMainTableName] = []archiveRow{}
				wantActivities = append([]archiveRow{older, older}, activities...)
			}
			c := newFakeArchiveController(t, fake)

			err := c.ReadCollectionsFromGcs(t.Context(), "folder", "bucket", []string{repository.UserActivities, repository.OrderHistory})
			if tc.failAppendTo == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.NoError(t, c.ReadCollectionsFromGcs(t.Context(), "folder", "bucket", []string{repository.UserActivities, repository.OrderHistory}))

			require.ElementsMatch(t, paths(wantActivities), paths(fake.tables[UserActivityHistoryMainTableName]))
			require.ElementsMatch(t, paths(wantOrders), paths(fake.tables[OrderHistoryMainTableName]))
		})
	}
}

// キーが NULL の行は照合できない。重複することはあっても、黙って落とさない。
func TestReadCollectionsFromGcsKeepsRowsWithoutKey(t *testing.T) {
	t.Parallel()
	now := timeutil.JstNow()
	withoutKey := archiveRow{at: time.Date(now.Year(), now.Month(), now.Day()-1, 12, 0, 0, 0, now.Location())}
	fake := &fakeArchive{
		exports: map[string][]archiveRow{repository.UserActivities: {withoutKey}},
		tables:  map[string][]archiveRow{UserActivityHistoryMainTableName: {{at: withoutKey.at.AddDate(0, 0, -1)}}},
	}
	c := newFakeArchiveController(t, fake)

	require.NoError(t, c.ReadCollectionsFromGcs(t.Context(), "folder", "bucket", []string{repository.UserActivities}))
	require.Contains(t, fake.tables[UserActivityHistoryMainTableName], withoutKey)
}

func paths(rows []archiveRow) []string {
	paths := make([]string, 0, len(rows))
	for _, row := range rows {
		paths = append(paths, row.path)
	}
	return paths
}

func newFakeArchiveController(t *testing.T, fake *fakeArchive) *BigqueryController {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := bigquery.NewClient(t.Context(), "demo-project", option.WithEndpoint(server.URL), option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	return &BigqueryController{Client: client}
}
