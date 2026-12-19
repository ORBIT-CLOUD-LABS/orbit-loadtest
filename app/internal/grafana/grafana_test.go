package grafana

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateAndSetEnd(t *testing.T) {
	var got []map[string]any
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body)
		paths = append(paths, r.Method+" "+r.URL.Path)
		_, _ = w.Write([]byte(`{"id":17,"message":"ok"}`))
	}))
	defer srv.Close()

	c := Client{BaseURL: srv.URL + "/", Token: "tok"}
	start := time.UnixMilli(1000)
	id, err := c.Create(context.Background(), "t", []string{"loadtest"}, start, start.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, "17", id)
	require.NoError(t, c.SetEnd(context.Background(), id, time.UnixMilli(5000)))
	require.NoError(t, c.Update(context.Background(), id, "t · done", time.UnixMilli(9000)))

	assert.Equal(t, []string{"POST /api/annotations", "PATCH /api/annotations/17", "PATCH /api/annotations/17"}, paths)
	assert.Equal(t, float64(1000), got[0]["time"])
	assert.Equal(t, float64(61000), got[0]["timeEnd"])
	assert.Equal(t, float64(5000), got[1]["timeEnd"])
	assert.Equal(t, map[string]any{"text": "t · done", "timeEnd": float64(9000)}, got[2], "시작 시각·태그는 보내지 않아 그대로 둔다")
}

func TestErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "denied", http.StatusForbidden)
	}))
	defer srv.Close()
	_, err := Client{BaseURL: srv.URL, Token: "x"}.Create(context.Background(), "t", nil, time.Now(), time.Time{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "403")

	_, err = Client{}.Create(context.Background(), "t", nil, time.Now(), time.Time{})
	assert.Error(t, err)
}

func TestListAndDelete(t *testing.T) {
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.Method+" "+r.URL.RequestURI()+" len="+r.Header.Get("Content-Length"))
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`[{"id":3,"time":1000,"timeEnd":61000,"text":"a","tags":["loadtest"]}]`))
			return
		}
		_, _ = w.Write([]byte(`{"message":"Annotation deleted"}`))
	}))
	defer srv.Close()

	c := Client{BaseURL: srv.URL, Token: "tok"}
	items, err := c.List(context.Background(), "loadtest", 50)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, Item{ID: 3, Time: 1000, TimeEnd: 61000, Text: "a", Tags: []string{"loadtest"}}, items[0])
	require.NoError(t, c.Delete(context.Background(), 3))

	assert.Equal(t, []string{
		"GET /api/annotations?limit=50&tags=loadtest&type=annotation len=",
		"DELETE /api/annotations/3 len=",
	}, reqs)
}
