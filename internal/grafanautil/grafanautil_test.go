package grafanautil

import (
	"context"
	"crypto/sha1" //nolint:gosec
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func testConfig(url string) Config {
	return Config{URL: url, APIKey: "k", ClusterID: "c1"}
}

// TestUIDsMatchV1 guards against changing the UID formulas: resources that
// v1.0.0 created in Grafana are found again only through these exact UIDs.
func TestUIDsMatchV1(t *testing.T) {
	oldStable := fmt.Sprintf("%x", sha1.Sum([]byte("payments-overview")))[:40] //nolint:gosec
	if got := GenerateStableUID("payments", "overview"); got != oldStable {
		t.Errorf("GenerateStableUID changed: %s != %s", got, oldStable)
	}
	h := sha256.Sum256([]byte("payments/availability"))
	oldSLO := hex.EncodeToString(h[:12])[:20]
	if got := GenerateSLOUID("payments", "availability"); got != oldSLO {
		t.Errorf("GenerateSLOUID changed: %s != %s", got, oldSLO)
	}
}

func TestOwnership(t *testing.T) {
	cases := []struct {
		createdBy, cluster string
		want               Ownership
	}{
		{"operator", "c1", Owned},
		{"operator", "c2", OtherCluster},
		{"operator", "", OtherCluster},
		{"", "c1", NotOperator},
		{"someone", "c1", NotOperator},
	}
	for _, c := range cases {
		if got := CheckOwnership(c.createdBy, c.cluster, "c1"); got != c.want {
			t.Errorf("CheckOwnership(%q, %q) = %v, want %v", c.createdBy, c.cluster, got, c.want)
		}
	}

	if OwnershipFromTags([]any{"createdby:operator", "cluster:c1"}, "c1") != Owned {
		t.Error("tags not recognised as owned")
	}
	if OwnershipFromTags([]any{"createdby:operator"}, "c1") != OtherCluster {
		t.Error("dashboard with no cluster tag treated as owned")
	}
}

func TestOwnerLabelsCannotBeOverridden(t *testing.T) {
	got := WithOwnerLabels(map[string]string{"cluster": "evil", "createdby": "me", "team": "x"}, "c1")
	if got["cluster"] != "c1" || got["createdby"] != "operator" || got["team"] != "x" {
		t.Errorf("WithOwnerLabels = %v", got)
	}
	tags := WithOwnerTags([]any{"team", "cluster:evil", "createdby:operator"}, "c1")
	want := []any{"team", "createdby:operator", "cluster:c1"}
	if fmt.Sprint(tags) != fmt.Sprint(want) {
		t.Errorf("WithOwnerTags = %v, want %v", tags, want)
	}
}

func TestIsRetryable(t *testing.T) {
	cases := map[string]struct {
		err  error
		want bool
	}{
		"network":      {errors.New("connection refused"), true},
		"429":          {&APIError{StatusCode: 429}, true},
		"503":          {&APIError{StatusCode: 503}, true},
		"400":          {&APIError{StatusCode: 400}, false},
		"404":          {&APIError{StatusCode: 404}, false},
		"permanent":    {Permanent(errors.New("bad spec")), false},
		"wrapped 500":  {fmt.Errorf("ctx: %w", &APIError{StatusCode: 500}), true},
		"wrapped perm": {fmt.Errorf("ctx: %w", Permanent(errors.New("x"))), false},
	}
	for name, c := range cases {
		if got := IsRetryable(c.err); got != c.want {
			t.Errorf("%s: IsRetryable = %v, want %v", name, got, c.want)
		}
	}
}

func TestLoadConfigRequiresClusterID(t *testing.T) {
	t.Setenv("GRAFANA_CLOUD_URL", "https://x.grafana.net/")
	t.Setenv("GRAFANA_CLOUD_API_KEY", "k")
	t.Setenv("CLUSTER_ID", "")
	if _, err := LoadConfig(); !errors.Is(err, ErrMissingConfig) || IsRetryable(err) {
		t.Errorf("missing CLUSTER_ID: err=%v", err)
	}
	t.Setenv("CLUSTER_ID", "c1")
	cfg, err := LoadConfig()
	if err != nil || cfg.URL != "https://x.grafana.net" {
		t.Errorf("cfg=%+v err=%v", cfg, err)
	}
}

func TestDoTimesOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := testConfig(srv.URL).Do(ctx, "GET", "/slow", nil, nil)
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("request to a hung server did not give up: err=%v after %v", err, time.Since(start))
	}
	if !IsRetryable(err) {
		t.Error("a timeout should be retryable")
	}
}

// TestFolderConflictDoesNotDeadlock is the regression test for the v1.0.0
// bug where a 409 made the function call itself while holding its own lock.
func TestFolderConflictDoesNotDeadlock(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			http.Error(w, "exists", http.StatusConflict)
			return
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()

	done := make(chan error, 1)
	go func() {
		_, err := ResolveOrCreateFolderUID(context.Background(), testConfig(srv.URL), "stuck")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected an error when the folder can never be found")
		}
		if posts.Load() != maxFolderAttempts {
			t.Errorf("POST attempts = %d, want %d", posts.Load(), maxFolderAttempts)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ResolveOrCreateFolderUID deadlocked")
	}
}

func TestFolderCreatedByAnotherClusterIsFoundOnRetry(t *testing.T) {
	var lists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			http.Error(w, "exists", http.StatusConflict)
			return
		}
		if lists.Add(1) == 1 {
			_, _ = w.Write([]byte("[]"))
			return
		}
		_, _ = w.Write([]byte(`[{"uid":"abc","title":"Race"}]`))
	}))
	defer srv.Close()

	uid, err := ResolveOrCreateFolderUID(context.Background(), testConfig(srv.URL), "race")
	if err != nil || uid != "abc" {
		t.Fatalf("uid=%q err=%v", uid, err)
	}
}

func TestFolderFoundOnSecondPageAndCached(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		var list []map[string]string
		if page == 1 {
			for i := 0; i < folderPageSize; i++ {
				list = append(list, map[string]string{"uid": fmt.Sprint(i), "title": fmt.Sprint("f", i)})
			}
		} else {
			list = []map[string]string{{"uid": "target-uid", "title": "Target"}}
		}
		_ = json.NewEncoder(w).Encode(list)
	}))
	defer srv.Close()

	cfg := testConfig(srv.URL)
	for i := 0; i < 3; i++ {
		uid, err := ResolveOrCreateFolderUID(context.Background(), cfg, "target")
		if err != nil || uid != "target-uid" {
			t.Fatalf("uid=%q err=%v", uid, err)
		}
	}
	if calls.Load() != 2 {
		t.Errorf("expected 2 list calls (then cache hits), got %d", calls.Load())
	}

	InvalidateFolder(cfg, "target")
	_, _ = ResolveOrCreateFolderUID(context.Background(), cfg, "target")
	if calls.Load() != 4 {
		t.Errorf("InvalidateFolder did not force a fresh lookup (calls=%d)", calls.Load())
	}
}

func TestEmptyFolderNameRejected(t *testing.T) {
	if _, err := ResolveOrCreateFolderUID(context.Background(), testConfig("http://unused"), "  "); err == nil {
		t.Error("empty folder name accepted")
	}
}
