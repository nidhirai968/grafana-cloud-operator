package grafanautil

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// folderCacheTTL bounds how long a folder UID is trusted. If someone deletes
// the folder in the Grafana UI, the operator picks up the new one after this.
const folderCacheTTL = 10 * time.Minute

// folderPageSize is the page size used when listing folders.
const folderPageSize = 1000

// maxFolderAttempts bounds the list/create loop when Grafana reports that the
// folder already exists but it cannot be found in the list.
const maxFolderAttempts = 3

type folderEntry struct {
	uid     string
	expires time.Time
}

var (
	folderMu    sync.Mutex
	folderCache = map[string]folderEntry{}
	folderLocks = map[string]*sync.Mutex{}
)

// ResolveOrCreateFolderUID returns the UID of the folder with the given title,
// creating the folder if it does not exist.
//
// A per-folder lock stops two controllers from creating the same folder at
// once. The lock is taken exactly once per call; retries happen in a loop,
// never by calling this function again while the lock is held.
func ResolveOrCreateFolderUID(ctx context.Context, cfg Config, title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", fmt.Errorf("folder name must not be empty")
	}
	key := cfg.URL + "\x00" + strings.ToLower(title)

	if uid, ok := cachedFolder(key); ok {
		return uid, nil
	}

	lock := folderLock(key)
	lock.Lock()
	defer lock.Unlock()

	if uid, ok := cachedFolder(key); ok {
		return uid, nil
	}

	var lastErr error
	for attempt := 0; attempt < maxFolderAttempts; attempt++ {
		uid, found, err := findFolder(ctx, cfg, title)
		if err != nil {
			return "", err
		}
		if found {
			storeFolder(key, uid)
			return uid, nil
		}

		var created struct {
			UID string `json:"uid"`
		}
		err = cfg.Do(ctx, "POST", "/api/folders", map[string]string{"title": title}, &created)
		if err == nil && created.UID != "" {
			storeFolder(key, created.UID)
			return created.UID, nil
		}
		if err == nil {
			return "", fmt.Errorf("grafana created folder %q but returned no UID", title)
		}
		if !IsConflict(err) {
			return "", fmt.Errorf("create folder %q: %w", title, err)
		}
		// Someone else created it between our list and our create. List again.
		lastErr = err
	}
	return "", fmt.Errorf("folder %q exists in Grafana but could not be found by listing: %w", title, lastErr)
}

// InvalidateFolder forgets a cached folder UID, e.g. after Grafana reports
// that the folder no longer exists.
func InvalidateFolder(cfg Config, title string) {
	folderMu.Lock()
	defer folderMu.Unlock()
	delete(folderCache, cfg.URL+"\x00"+strings.ToLower(strings.TrimSpace(title)))
}

func findFolder(ctx context.Context, cfg Config, title string) (string, bool, error) {
	for page := 1; ; page++ {
		var folders []struct {
			UID   string `json:"uid"`
			Title string `json:"title"`
		}
		path := fmt.Sprintf("/api/folders?limit=%d&page=%d", folderPageSize, page)
		if err := cfg.Do(ctx, "GET", path, nil, &folders); err != nil {
			return "", false, fmt.Errorf("list folders: %w", err)
		}
		for _, f := range folders {
			if strings.EqualFold(f.Title, title) && f.UID != "" {
				return f.UID, true, nil
			}
		}
		if len(folders) < folderPageSize {
			return "", false, nil
		}
	}
}

func cachedFolder(key string) (string, bool) {
	folderMu.Lock()
	defer folderMu.Unlock()
	e, ok := folderCache[key]
	if !ok || time.Now().After(e.expires) {
		return "", false
	}
	return e.uid, true
}

func storeFolder(key, uid string) {
	folderMu.Lock()
	defer folderMu.Unlock()
	folderCache[key] = folderEntry{uid: uid, expires: time.Now().Add(folderCacheTTL)}
}

func folderLock(key string) *sync.Mutex {
	folderMu.Lock()
	defer folderMu.Unlock()
	if m, ok := folderLocks[key]; ok {
		return m
	}
	m := &sync.Mutex{}
	folderLocks[key] = m
	return m
}
