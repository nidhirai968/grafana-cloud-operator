package grafanautil

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

var (
	folderCache sync.Map // map[string]folderUID
	folderLocks = make(map[string]*sync.Mutex)
	lockGuard   sync.Mutex
)

// ResolveOrCreateFolderUID ensures the folder exists and returns its UID and ID.
// Uses shared folder cache and per-folder locks to prevent duplicate creation.
func ResolveOrCreateFolderUID(ctx context.Context, grafanaURL, apiKey, folderName string) (int, string, error) {
	baseURL := strings.TrimSuffix(grafanaURL, "/")
	client := http.DefaultClient

	// Check cache
	if uid, ok := folderCache.Load(folderName); ok {
		return 0, uid.(string), nil
	}

	// Lock for this folder name to avoid race between controllers
	lock := getFolderLock(folderName)
	lock.Lock()
	defer lock.Unlock()

	// Recheck cache inside lock
	if uid, ok := folderCache.Load(folderName); ok {
		return 0, uid.(string), nil
	}

	// Step 1: List folders
	getReq, err := http.NewRequestWithContext(
		ctx,
		"GET",
		fmt.Sprintf("%s/api/folders", baseURL),
		nil,
	)
	if err != nil {
		return 0, "", fmt.Errorf("failed to create GET request: %w", err)
	}
	getReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := client.Do(getReq)
	if err != nil {
		return 0, "", fmt.Errorf("failed to list folders: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return 0, "", fmt.Errorf("failed to list folders: %s - %s", resp.Status, string(body))
	}

	var folders []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&folders); err != nil {
		return 0, "", fmt.Errorf("failed to decode folders: %w", err)
	}

	for _, f := range folders {
		if title, ok := f["title"].(string); ok && strings.EqualFold(title, folderName) {
			id := int(f["id"].(float64))
			uid := f["uid"].(string)
			folderCache.Store(folderName, uid)
			return id, uid, nil
		}
	}

	// Step 2: Create folder if not found
	bodyData := map[string]string{"title": folderName}
	reqBody, _ := json.Marshal(bodyData)

	postReq, err := http.NewRequest("POST", fmt.Sprintf("%s/api/folders", baseURL), bytes.NewReader(reqBody))
	if err != nil {
		return 0, "", fmt.Errorf("failed to create POST request: %w", err)
	}
	postReq.Header.Set("Authorization", "Bearer "+apiKey)
	postReq.Header.Set("Content-Type", "application/json")

	resp, err = client.Do(postReq)
	if err != nil {
		return 0, "", fmt.Errorf("failed to create folder: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 412 || resp.StatusCode == 409 {
		// Retry list in case another controller created it
		return ResolveOrCreateFolderUID(ctx, grafanaURL, apiKey, folderName)
	}

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return 0, "", fmt.Errorf("failed to create folder: %s - %s", resp.Status, string(body))
	}

	var created map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		return 0, "", fmt.Errorf("failed to decode folder response: %w", err)
	}

	id := int(created["id"].(float64))
	uid := created["uid"].(string)
	folderCache.Store(folderName, uid)

	return id, uid, nil
}

// getFolderLock returns a mutex for the given folder name.
func getFolderLock(folderName string) *sync.Mutex {
	lockGuard.Lock()
	defer lockGuard.Unlock()

	if m, ok := folderLocks[folderName]; ok {
		return m
	}
	m := &sync.Mutex{}
	folderLocks[folderName] = m
	return m
}
