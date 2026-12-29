package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeGrafana is an in-memory stand-in for the parts of the Grafana API the
// operator uses. It records every call so tests can check what was sent.
type fakeGrafana struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	calls      []string
	failures   map[string]int // "METHOD /path/prefix" -> status to return
	folders    map[string]string
	nextFolder int
	alerts     map[string]map[string]any
	groups     map[string]float64 // folderUID/group -> interval
	dashboards map[string]map[string]any
	slos       map[string]map[string]any
}

func newFakeGrafana(t *testing.T) *fakeGrafana {
	t.Helper()
	g := &fakeGrafana{
		t:          t,
		failures:   map[string]int{},
		folders:    map[string]string{},
		alerts:     map[string]map[string]any{},
		groups:     map[string]float64{},
		dashboards: map[string]map[string]any{},
		slos:       map[string]map[string]any{},
	}
	g.srv = httptest.NewServer(http.HandlerFunc(g.handle))
	t.Cleanup(g.srv.Close)

	t.Setenv("GRAFANA_CLOUD_URL", g.srv.URL)
	t.Setenv("GRAFANA_CLOUD_API_KEY", "test-key")
	t.Setenv("CLUSTER_ID", testCluster)
	return g
}

// failOn makes every request whose method and path start with prefix return status.
func (g *fakeGrafana) failOn(prefix string, status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failures[prefix] = status
}

func (g *fakeGrafana) clearFailures() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failures = map[string]int{}
}

// count returns how many calls started with prefix, e.g. "POST /api/dashboards/db".
func (g *fakeGrafana) count(prefix string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (g *fakeGrafana) totalCalls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

func (g *fakeGrafana) resetCalls() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = nil
}

func (g *fakeGrafana) handle(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()

	call := r.Method + " " + r.URL.Path
	g.calls = append(g.calls, call)
	for prefix, status := range g.failures {
		if strings.HasPrefix(call, prefix) {
			http.Error(w, "injected failure", status)
			return
		}
	}
	if r.Header.Get("Authorization") != "Bearer test-key" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	path := r.URL.Path

	switch {
	// Folders
	case path == "/api/folders" && r.Method == "GET":
		list := []map[string]any{}
		for title, uid := range g.folders {
			list = append(list, map[string]any{"title": title, "uid": uid})
		}
		g.reply(w, list)
	case path == "/api/folders" && r.Method == "POST":
		title, _ := body["title"].(string)
		if _, ok := g.folders[title]; ok {
			http.Error(w, "a folder with the same name already exists", http.StatusConflict)
			return
		}
		g.nextFolder++
		uid := fmt.Sprintf("folder-%d", g.nextFolder)
		g.folders[title] = uid
		g.reply(w, map[string]any{"uid": uid, "title": title})

	// Alert rule groups
	case strings.HasPrefix(path, "/api/v1/provisioning/folder/"):
		parts := strings.Split(strings.TrimPrefix(path, "/api/v1/provisioning/folder/"), "/rule-groups/")
		key := parts[0] + "/" + parts[1]
		if r.Method == "PUT" {
			g.groups[key], _ = body["interval"].(float64)
			g.reply(w, body)
			return
		}
		for _, a := range g.alerts {
			if a["folderUID"] == parts[0] && a["ruleGroup"] == parts[1] {
				g.reply(w, map[string]any{"title": parts[1], "folderUid": parts[0], "interval": g.groups[key], "rules": []any{a}})
				return
			}
		}
		http.NotFound(w, r)

	// Alert rules
	case path == "/api/v1/provisioning/alert-rules" && r.Method == "GET":
		list := []map[string]any{}
		for _, a := range g.alerts {
			list = append(list, a)
		}
		g.reply(w, list)
	case path == "/api/v1/provisioning/alert-rules" && r.Method == "POST":
		uid, _ := body["uid"].(string)
		if _, ok := g.alerts[uid]; ok {
			http.Error(w, "conflict", http.StatusConflict)
			return
		}
		g.alerts[uid] = body
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(body)
	case strings.HasPrefix(path, "/api/v1/provisioning/alert-rules/"):
		g.item(w, r, g.alerts, strings.TrimPrefix(path, "/api/v1/provisioning/alert-rules/"), body, func(v map[string]any) any { return v })

	// Dashboards
	case path == "/api/dashboards/db" && r.Method == "POST":
		model, _ := body["dashboard"].(map[string]any)
		uid, _ := model["uid"].(string)
		version := 1.0
		if old, ok := g.dashboards[uid]; ok {
			version = old["version"].(float64) + 1
		}
		model["version"] = version
		g.dashboards[uid] = model
		g.reply(w, map[string]any{"uid": uid, "version": version, "status": "success"})
	case strings.HasPrefix(path, "/api/dashboards/uid/"):
		g.item(w, r, g.dashboards, strings.TrimPrefix(path, "/api/dashboards/uid/"), nil, func(v map[string]any) any {
			return map[string]any{"dashboard": v, "meta": map[string]any{}}
		})
	case path == "/api/search":
		tag := r.URL.Query().Get("tag")
		hits := []map[string]any{}
		for uid, d := range g.dashboards {
			tags, _ := d["tags"].([]any)
			for _, t := range tags {
				if t == tag {
					hits = append(hits, map[string]any{"uid": uid, "title": d["title"], "tags": tags})
					break
				}
			}
		}
		g.reply(w, hits)

	// SLOs
	case path == sloPath && r.Method == "GET":
		list := []map[string]any{}
		for _, s := range g.slos {
			list = append(list, s)
		}
		g.reply(w, map[string]any{"slos": list})
	case path == sloPath && r.Method == "POST":
		uid, _ := body["uuid"].(string)
		g.slos[uid] = body
		g.reply(w, map[string]any{"uuid": uid})
	case strings.HasPrefix(path, sloPath+"/"):
		g.item(w, r, g.slos, strings.TrimPrefix(path, sloPath+"/"), body, func(v map[string]any) any { return v })

	default:
		g.t.Errorf("fake Grafana: unexpected call %s", call)
		http.NotFound(w, r)
	}
}

// item serves GET, PUT and DELETE for one resource in store.
func (g *fakeGrafana) item(w http.ResponseWriter, r *http.Request, store map[string]map[string]any, uid string, body map[string]any, view func(map[string]any) any) {
	existing, ok := store[uid]
	if !ok {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case "GET":
		g.reply(w, view(existing))
	case "PUT":
		store[uid] = body
		g.reply(w, body)
	case "DELETE":
		delete(store, uid)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (g *fakeGrafana) reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
