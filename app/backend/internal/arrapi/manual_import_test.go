package arrapi

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPhoneManualImport(t *testing.T) {
	r := newPhoneRig(t)
	show, items := r.show("Lab Show", "4242", true, 1, func(int) string { return pinDay(-1) })
	slot := r.slotOf(items[0])
	root := t.TempDir()
	path := filepath.Join(root, "Lab.Show.S01E01.mkv")
	if err := os.WriteFile(path, []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	client := r.exec(`INSERT INTO downloaders (created_at, created_by, updated_at, updated_by, name, adapter, protocol, url)
		VALUES (?, '{}', ?, '{}', 'qb', 'qbittorrent', 'torrent', 'http://x')`, pinStamp, pinStamp)
	r.exec(`INSERT INTO downloads (created_at, created_by, updated_at, updated_by, downloader_id, slot_ids, external_id, progress, state, started_by, save_path, files_seen)
		VALUES (?, '{}', ?, '{}', ?, ?, 'test-id', 1, 'finished', '{}', ?, ?)`,
		pinStamp, pinStamp, client, fmt.Sprintf("[%d]", slot), root, `[{"name":"Lab.Show.S01E01.mkv","size":5}]`)
	st, data := r.call("sonarr", "GET", "manualimport?downloadId=test-id", "")
	var candidates []struct {
		Path       string
		DownloadID string
		Episodes   []struct{ ID int64 }
	}
	if err := json.Unmarshal(data, &candidates); st != 200 || err != nil || len(candidates) != 1 ||
		candidates[0].Path != path || candidates[0].DownloadID != "test-id" ||
		len(candidates[0].Episodes) != 1 || candidates[0].Episodes[0].ID != items[0] {
		t.Fatalf("candidates: %d %s (%v)", st, data, err)
	}

	body := func(path string, id int64) string {
		return fmt.Sprintf(`{"name":"ManualImport","files":[{"path":%q,"downloadId":"test-id","seriesId":%d,"episodeIds":[%d]}]}`, path, show, id)
	}
	if st, out := r.call("sonarr", "POST", "command", body(path, items[0]+1)); st != 400 {
		t.Fatalf("wrong episode: %d %s", st, out)
	}
	if st, out := r.call("sonarr", "POST", "command", body(path+".other", items[0])); st != 409 {
		t.Fatalf("wrong file: %d %s", st, out)
	}
	if st, out := r.call("sonarr", "POST", "command", body(path, items[0])); st != 201 || !strings.Contains(string(out), `"status":"completed"`) {
		t.Fatalf("manual import: %d %s", st, out)
	}
}
