package wordsreader

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/api/sheets/v4"
)

const testTimeout = 50 * time.Millisecond

func newTestService(t *testing.T, handler http.HandlerFunc) *sheets.Service {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	service, err := sheets.NewService(context.Background(),
		option.WithEndpoint(server.URL), option.WithHTTPClient(server.Client()), option.WithoutAuthentication())
	require.NoError(t, err)
	return service
}

// unresponsive は、要求が打ち切られるまで応答しない。
func unresponsive(w http.ResponseWriter, r *http.Request) {
	<-r.Context().Done()
}

func respondJSON(t *testing.T, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write([]byte(body))
		assert.NoError(t, err)
	}
}

const sheetsJSON = `{"sheets":[{"properties":{"title":"01 block"}},{"properties":{"title":"02 notify"}}]}`

func TestNewSpreadsheetReader_ReturnsFailureWhenSpreadsheetDoesNotRespond(t *testing.T) {
	service := newTestService(t, unresponsive)

	start := time.Now()
	reader, err := newSpreadsheetReader(context.Background(), service, testTimeout, "id", "01", "02")

	assert.Nil(t, reader)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 5*time.Second)
}

func TestReadRegexes_ReturnFailureWhenSpreadsheetDoesNotRespond(t *testing.T) {
	service := newTestService(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/values/") {
			unresponsive(w, r)
			return
		}
		respondJSON(t, sheetsJSON)(w, r)
	})
	reader, err := newSpreadsheetReader(context.Background(), service, testTimeout, "id", "01", "02")
	require.NoError(t, err)

	for name, read := range map[string]func(context.Context) ([]string, []string, error){
		"block":        reader.ReadBlockRegexes,
		"notification": reader.ReadNotificationRegexes,
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			_, _, err := read(context.Background())

			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Less(t, time.Since(start), 5*time.Second)
		})
	}
}

func TestReadBlockRegexes_ReadsEnabledRowsWithinTimeout(t *testing.T) {
	service := newTestService(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/values/") {
			respondJSON(t, `{"values":[["TRUE","bad","TRUE"],["FALSE","off","TRUE"],["TRUE","chat","FALSE"]]}`)(w, r)
			return
		}
		respondJSON(t, sheetsJSON)(w, r)
	})
	reader, err := newSpreadsheetReader(context.Background(), service, time.Minute, "id", "01", "02")
	require.NoError(t, err)

	chat, channel, err := reader.ReadBlockRegexes(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []string{"bad", "chat"}, chat)
	assert.Equal(t, []string{"bad"}, channel)
}
