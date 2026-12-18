package cloud

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
)

func testAccount(provider string, cfg map[string]string) model.Account {
	return model.Account{ID: "acc_test", Provider: provider, Name: provider, Alias: provider, Config: cfg}
}

// newGoogleTestProvider creates a GoogleDrive provider wired to a fake server.
func newGoogleTestProvider(t *testing.T, handler http.Handler) *GoogleDrive {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	oldAPI, oldUpload, oldTok := googleAPIBase, googleUploadBase, googleTokenURL
	googleAPIBase = srv.URL + "/drive/v3"
	googleUploadBase = srv.URL + "/upload/drive/v3"
	googleTokenURL = srv.URL + "/token"
	t.Cleanup(func() { googleAPIBase, googleUploadBase, googleTokenURL = oldAPI, oldUpload, oldTok })
	p, err := newGoogleDrive(testAccount("gdrive", map[string]string{"client_id": "cid"}), map[string]string{"client_secret": "sec", "refresh_token": "ref"})
	if err != nil {
		t.Fatal(err)
	}
	gd := p.(*GoogleDrive)
	gd.ts.accessToken = "tok"
	gd.ts.expiry = time.Now().Add(time.Hour)
	return gd
}

func TestGoogleDriveListStatReadUpload(t *testing.T) {
	var uploadedBody, uploadedID, createdName string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		addJSON := func(h http.Header) { h.Set("Content-Type", "application/json") }
		folder := map[string]any{"id": "dir1", "name": "Docs", "mimeType": googleFolderMime, "parents": []string{"root"}}
		file := map[string]any{"id": "file1", "name": "a.txt", "mimeType": "text/plain", "size": "11", "modifiedTime": "2026-01-02T03:04:05Z", "md5Checksum": "hash-file1", "parents": []string{"root"}}
		switch {
		case r.URL.Path == "/drive/v3/files" && r.Method == http.MethodGet:
			addJSON(w.Header())
			q := r.URL.Query().Get("q")
			files := []map[string]any{}
			switch {
			case strings.Contains(q, "name contains"):
				files = append(files, file)
			case strings.Contains(q, "name = 'a.txt'"):
				files = append(files, file)
			case strings.Contains(q, "name = 'Docs'"):
				files = append(files, folder)
			case strings.Contains(q, "name = 'new.txt'"), strings.Contains(q, "name = 'NewFolder'"):
			default:
				files = append(files, folder, file)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
		case r.URL.Path == "/drive/v3/files/file1" && r.Method == http.MethodGet && r.URL.Query().Get("alt") == "":
			addJSON(w.Header())
			_ = json.NewEncoder(w).Encode(file)
		case r.URL.Path == "/drive/v3/files/file1" && r.URL.Query().Get("alt") == "media":
			if r.Header.Get("Range") != "bytes=1-2" {
				http.Error(w, "bad range", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Range", "bytes 1-2/11")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("el"))
		case r.URL.Path == "/drive/v3/files" && r.Method == http.MethodPost:
			addJSON(w.Header())
			var meta map[string]any
			_ = json.NewDecoder(r.Body).Decode(&meta)
			createdName, _ = meta["name"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "new1"})
		case r.URL.Path == "/drive/v3/files/new1" && r.Method == http.MethodGet:
			addJSON(w.Header())
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "new1", "name": "new.txt", "mimeType": "text/plain", "size": "5",
				"md5Checksum": "76010858c8362d7302ef5f9436aa6639", "parents": []string{"root"},
			})
		case r.URL.Path == "/upload/drive/v3/files" && r.Method == http.MethodPost:
			addJSON(w.Header())
			var meta map[string]any
			_ = json.NewDecoder(r.Body).Decode(&meta)
			createdName, _ = meta["name"].(string)
			w.Header().Set("Location", "/upload/session/new1")
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case r.URL.Path == "/upload/session/new1" && r.Method == http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			uploadedBody = string(b)
			uploadedID = "new1"
			addJSON(w.Header())
			_ = json.NewEncoder(w).Encode(map[string]any{"id": uploadedID})
		case r.URL.Path == "/drive/v3/about":
			addJSON(w.Header())
			_ = json.NewEncoder(w).Encode(map[string]any{"storageQuota": map[string]any{"limit": "1000", "usage": "250"}})
		default:
			http.NotFound(w, r)
		}
	})
	gd := newGoogleTestProvider(t, handler)
	ctx := context.Background()

	list, err := gd.List(ctx, "/")
	if err != nil || len(list) != 2 || list[0].Name != "Docs" || !list[0].IsDir || list[1].Kind != "text" {
		t.Fatalf("List = %+v, %v", list, err)
	}
	st, err := gd.Stat(ctx, "/a.txt")
	if err != nil || st.IsDir || st.Size != 11 || st.Path != "/a.txt" || st.ETag != "hash-file1" {
		t.Fatalf("Stat = %+v, %v", st, err)
	}
	// Subfolder listing uses cached folder id.
	sub, err := gd.List(ctx, "/Docs")
	if err != nil {
		// Our fake returns [] for unknown q; accept empty without error.
		t.Fatalf("List /Docs: %v", err)
	}
	_ = sub
	data, err := gd.ReadRange(ctx, "/a.txt", 1, 2)
	if err != nil || string(data) != "el" {
		t.Fatalf("ReadRange = %q, %v", data, err)
	}
	if err := gd.Upload(ctx, "/new.txt", strings.NewReader("fresh"), 5, false); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if uploadedID != "new1" || uploadedBody != "fresh" || createdName != "new.txt" {
		t.Fatalf("upload id=%q body=%q created=%q", uploadedID, uploadedBody, createdName)
	}
	if err := gd.Mkdir(ctx, "/NewFolder"); err != nil || createdName != "NewFolder" {
		t.Fatalf("Mkdir: created=%q err=%v", createdName, err)
	}
	q, err := gd.Quota(ctx)
	if err != nil || q.Used != 250 || q.Total != 1000 {
		t.Fatalf("Quota = %+v, %v", q, err)
	}
	results, err := gd.Search(ctx, "/", "a", 10)
	if err != nil || len(results) != 1 || results[0].Path != "/a.txt" {
		t.Fatalf("Search = %+v, %v", results, err)
	}
}

func TestDropboxOperations(t *testing.T) {
	var uploadedBody, uploadedArg, createdFolder, movedTo string
	var uploadedDone bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		apiPath := strings.TrimPrefix(r.URL.Path, "/2")
		contentPath := strings.TrimPrefix(r.URL.Path, "/content/2")
		switch {
		case r.URL.Path == "/2/files/list_folder":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"entries": []map[string]any{
					{".tag": "folder", "name": "Docs", "path_display": "/Docs", "id": "id:dir"},
					{".tag": "file", "name": "a.txt", "path_display": "/a.txt", "id": "id:file", "size": 11, "content_hash": "chash", "server_modified": "2026-01-02T03:04:05Z"},
				},
				"cursor": "c1", "has_more": false,
			})
		case r.URL.Path == "/2/files/get_metadata":
			var a struct {
				Path string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&a)
			switch {
			case a.Path == "/a.txt":
				_ = json.NewEncoder(w).Encode(map[string]any{".tag": "file", "name": "a.txt", "path_display": "/a.txt", "id": "id:file", "size": 11, "content_hash": "chash", "server_modified": "2026-01-02T03:04:05Z"})
			case a.Path == "/new.txt" && uploadedDone:
				_ = json.NewEncoder(w).Encode(map[string]any{".tag": "file", "name": "new.txt", "path_display": "/new.txt", "id": "id:new", "size": 5, "content_hash": dbxTestContentHash([]byte("fresh")), "server_modified": "2026-01-02T03:04:05Z"})
			default:
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"error_summary": "path/not_found/..."})
			}
		case r.URL.Path == "/2/files/list_folder/continue":
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []any{}, "cursor": "c1", "has_more": false})
		case r.URL.Path == "/2/users/get_current_account":
			_ = json.NewEncoder(w).Encode(map[string]any{"email": "user@example.com"})
		case r.URL.Path == "/content/2/files/upload_session/start":
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"session_id": "sess1"})
		case r.URL.Path == "/content/2/files/upload_session/finish":
			arg := r.Header.Get("Dropbox-API-Arg")
			b, _ := io.ReadAll(r.Body)
			uploadedArg, uploadedBody = arg, string(b)
			uploadedDone = true
			_ = json.NewEncoder(w).Encode(map[string]any{".tag": "file", "name": "new.txt", "path_display": "/new.txt", "id": "id:new", "size": 5, "content_hash": dbxTestContentHash([]byte("fresh"))})
		case r.URL.Path == "/2/files/create_folder_v2":
			var a map[string]any
			_ = json.NewDecoder(r.Body).Decode(&a)
			createdFolder, _ = a["path"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"name": "NewFolder"}})
		case r.URL.Path == "/2/files/delete_v2":
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"name": "Docs"}})
		case r.URL.Path == "/2/files/move_v2":
			var a map[string]any
			_ = json.NewDecoder(r.Body).Decode(&a)
			movedTo, _ = a["to_path"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"name": "moved.txt"}})
		case r.URL.Path == "/2/files/copy_v2":
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"name": "copy.txt"}})
		case r.URL.Path == "/2/users/get_space_usage":
			_ = json.NewEncoder(w).Encode(map[string]any{"used": 10, "allocation": map[string]any{".tag": "individual", "allocated": 100, "individual": map[string]any{"allocated": 50}}})
		case r.URL.Path == "/content/2/files/download" && contentPath == "/files/download":
			if r.Header.Get("Range") != "bytes=1-2" {
				http.Error(w, "missing range", 400)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("el"))
		default:
			http.NotFound(w, r)
		}
		_ = apiPath
	}))
	defer srv.Close()
	oldAPI, oldContent, oldTok := dropboxAPIBase, dropboxContentBase, dropboxTokenURL
	dropboxAPIBase = srv.URL + "/2"
	dropboxContentBase = srv.URL + "/content/2"
	dropboxTokenURL = srv.URL + "/token"
	t.Cleanup(func() { dropboxAPIBase, dropboxContentBase, dropboxTokenURL = oldAPI, oldContent, oldTok })
	p, err := newDropbox(testAccount("dropbox", map[string]string{"client_id": "cid"}), map[string]string{"refresh_token": "ref"})
	if err != nil {
		t.Fatal(err)
	}
	dbx := p.(*Dropbox)
	dbx.ts.accessToken = "tok"
	dbx.ts.expiry = time.Now().Add(time.Hour)
	ctx := context.Background()

	label, err := dbx.Test(ctx)
	if err != nil || label != "user@example.com" {
		t.Fatalf("Test = %q, %v", label, err)
	}
	list, err := dbx.List(ctx, "/")
	if err != nil || len(list) != 2 || !list[0].IsDir || list[1].Size != 11 || list[1].Kind != "text" {
		t.Fatalf("List = %+v, %v", list, err)
	}
	st, err := dbx.Stat(ctx, "/a.txt")
	if err != nil || st.IsDir || st.ETag != "chash" || st.Name != "a.txt" {
		t.Fatalf("Stat = %+v, %v", st, err)
	}
	data, err := dbx.ReadRange(ctx, "/a.txt", 1, 2)
	if err != nil || string(data) != "el" {
		t.Fatalf("ReadRange = %q, %v", data, err)
	}
	if err := dbx.Upload(ctx, "/new.txt", strings.NewReader("fresh"), 5, false); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if uploadedBody != "fresh" || !strings.Contains(uploadedArg, `"path":"/new.txt"`) || !strings.Contains(uploadedArg, `"mode":"add"`) {
		t.Fatalf("upload body=%q arg=%s", uploadedBody, uploadedArg)
	}
	if err := dbx.Mkdir(ctx, "/NewFolder"); err != nil || createdFolder != "/NewFolder" {
		t.Fatalf("Mkdir: %q, %v", createdFolder, err)
	}
	if err := dbx.Move(ctx, "/a.txt", "/moved.txt"); err != nil || movedTo != "/moved.txt" {
		t.Fatalf("Move: %q, %v", movedTo, err)
	}
	if err := dbx.Copy(ctx, "/a.txt", "/copy.txt"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if err := dbx.Delete(ctx, "/Docs"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	q, err := dbx.Quota(ctx)
	if err != nil || q.Used != 10 || q.Total != 50 {
		t.Fatalf("Quota = %+v, %v", q, err)
	}
}

func TestOneDriveOperations(t *testing.T) {
	var uploadedBody string
	var mkdirName string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/upload/new" && r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			uploadedBody = string(b)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "f3", "name": "new.txt", "size": len(b),
				"lastModifiedDateTime": "2026-01-02T03:04:05Z", "eTag": "etag-f3",
				"file": map[string]any{
					"mimeType": "text/plain",
					"hashes":   map[string]any{"sha1Hash": strings.ToUpper(odTestSHA1(b))},
				},
			})
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/v1.0")
		item := func(name, id string, dir bool) map[string]any {
			m := map[string]any{"id": id, "name": name, "size": 11, "lastModifiedDateTime": "2026-01-02T03:04:05Z", "eTag": "etag-" + id}
			if dir {
				m["folder"] = map[string]any{"childCount": 1}
				m["size"] = 0
			} else {
				m["file"] = map[string]any{"mimeType": "text/plain"}
			}
			return m
		}
		switch {
		case p == "/me" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"userPrincipalName": "user@example.com"})
		case p == "/me/drive/root/children" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []any{item("Docs", "dir1", true), item("a.txt", "f1", false)}})
		case p == "/me/drive/root:/a.txt" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(item("a.txt", "f1", false))
		case p == "/me/drive/root:/Docs" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(item("Docs", "dir1", true))
		case p == "/me/drive/root:/Docs:/children" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []any{item("b.txt", "f2", false)}})
		case p == "/me/drive/root:/a.txt:/content" && r.Method == http.MethodGet:
			if r.Header.Get("Range") != "bytes=1-2" {
				http.Error(w, "range", 400)
				return
			}
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("el"))
		case p == "/me/drive/root:/a.txt:/thumbnails/0/large/content" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte("JPGDATA"))
		case p == "/me/drive/root:/new.txt" && r.Method == http.MethodGet:
			http.NotFound(w, r)
		case p == "/me/drive/root:/NewFolder" && r.Method == http.MethodGet:
			http.NotFound(w, r)
		case p == "/me/drive/root:/new.txt:/createUploadSession" && r.Method == http.MethodPost:
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"uploadUrl":          srv.URL + "/upload/new",
				"expirationDateTime": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				"nextExpectedRanges": []string{"0-"},
			})
		case p == "/me/drive/root/children" && r.Method == http.MethodPost:
			var a map[string]any
			_ = json.NewDecoder(r.Body).Decode(&a)
			mkdirName, _ = a["name"].(string)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(item("NewFolder", "dir2", true))
		case p == "/me/drive/root:/a.txt" && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case p == "/me/drive" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"quota": map[string]any{"used": 30, "total": 100}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	oldGraph := graphBase
	graphBase = srv.URL + "/v1.0"
	t.Cleanup(func() { graphBase = oldGraph })
	p, err := newOneDrive(testAccount("onedrive", map[string]string{"client_id": "cid"}), map[string]string{"refresh_token": "ref"})
	if err != nil {
		t.Fatal(err)
	}
	od := p.(*OneDrive)
	od.ts.accessToken = "tok"
	od.ts.expiry = time.Now().Add(time.Hour)
	ctx := context.Background()

	label, err := od.Test(ctx)
	if err != nil || label != "user@example.com" {
		t.Fatalf("Test = %q, %v", label, err)
	}
	list, err := od.List(ctx, "/")
	if err != nil || len(list) != 2 || !list[0].IsDir || list[1].Kind != "text" {
		t.Fatalf("List = %+v, %v", list, err)
	}
	sub, err := od.List(ctx, "/Docs")
	if err != nil || len(sub) != 1 || sub[0].Name != "b.txt" || sub[0].Path != "/Docs/b.txt" {
		t.Fatalf("List /Docs = %+v, %v", sub, err)
	}
	st, err := od.Stat(ctx, "/a.txt")
	if err != nil || st.IsDir || st.ETag != "etag-f1" {
		t.Fatalf("Stat = %+v, %v", st, err)
	}
	data, err := od.ReadRange(ctx, "/a.txt", 1, 2)
	if err != nil || string(data) != "el" {
		t.Fatalf("ReadRange = %q, %v", data, err)
	}
	if err := od.Upload(ctx, "/new.txt", strings.NewReader("fresh"), 5, false); err != nil || uploadedBody != "fresh" {
		t.Fatalf("Upload body=%q err=%v", uploadedBody, err)
	}
	if err := od.Mkdir(ctx, "/NewFolder"); err != nil || mkdirName != "NewFolder" {
		t.Fatalf("Mkdir name=%q err=%v", mkdirName, err)
	}
	if err := od.Delete(ctx, "/a.txt"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	q, err := od.Quota(ctx)
	if err != nil || q.Used != 30 || q.Total != 100 {
		t.Fatalf("Quota = %+v, %v", q, err)
	}
	thumb, mt, err := od.Thumbnail(ctx, "/a.txt")
	if err != nil || string(thumb) != "JPGDATA" || mt != "image/jpeg" {
		t.Fatalf("Thumbnail = %q %q %v", thumb, mt, err)
	}
}
