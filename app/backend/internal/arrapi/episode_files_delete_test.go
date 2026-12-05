package arrapi

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
)

func TestPhoneDeleteEpisodeFiles(t *testing.T) {
	r := newPinRig(t)
	_, items := r.show("Phone Show", "4242", true, 2, func(int) string { return pinDay(-1) })
	var root string
	if err := r.st.Read().QueryRow("SELECT path FROM library_folders WHERE id = ?", r.folder).Scan(&root); err != nil {
		t.Fatal(err)
	}
	createFile := func(e int) (int64, string) {
		t.Helper()
		rel := fmt.Sprintf("Phone Show/ep%d.mkv", e+1)
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("video"), 0600); err != nil {
			t.Fatal(err)
		}
		id := r.exec(`INSERT INTO files (created_at, created_by, updated_at, updated_by, version_id, relative_path, added_at, origin, placed_by)
			SELECT ?, '{}', ?, '{}', version_id, ?, ?, 'imported', 'move' FROM slots WHERE item_id = ?`, pinStamp, pinStamp, rel, pinStamp, items[e])
		r.exec("UPDATE slots SET state = 'in_library', file_id = ? WHERE item_id = ?", id, items[e])
		return id, path
	}
	first, firstPath := createFile(0)
	second, secondPath := createFile(1)

	if code, b := r.send("DELETE", "episodefile/"+itoa(first), ""); code != 403 {
		t.Fatalf("delete with switch off: %d %s", code, b)
	}
	r.son = Sonarr(Deps{Store: r.st, Library: &library.Service{Store: r.st}, DeleteFiles: func(_ context.Context) bool { return true }})
	r.exec("UPDATE files SET protected = 1 WHERE id = ?", second)
	bulk := fmt.Sprintf(`{"episodeFileIds":[%d,%d]}`, first, second)
	if code, b := r.send("DELETE", "episodefile/bulk", bulk); code != 409 {
		t.Fatalf("delete with a protected file: %d %s", code, b)
	}
	if _, err := os.Stat(firstPath); err != nil {
		t.Fatalf("bulk refusal already moved the first file: %v", err)
	}

	if code, b := r.send("DELETE", "episodefile/"+itoa(first), ""); code != 200 {
		t.Fatalf("delete one episode file: %d %s", code, b)
	}
	if _, err := os.Stat(firstPath); !os.IsNotExist(err) {
		t.Fatalf("the selected file stayed outside holding: %v", err)
	}
	if _, err := os.Stat(secondPath); err != nil {
		t.Fatalf("the other episode was touched: %v", err)
	}
	if code, b := r.get("episodefile/" + itoa(first)); code != 404 {
		t.Fatalf("deleted file is still listed: %d %s", code, b)
	}
	r.exec("UPDATE files SET protected = 0 WHERE id = ?", second)
	bulk = fmt.Sprintf(`{"episodeFileIds":[%d,%d]}`, second, second)
	if code, b := r.send("DELETE", "episodefile/bulk", bulk); code != 200 {
		t.Fatalf("bulk delete with a duplicate id: %d %s", code, b)
	}
	if _, err := os.Stat(secondPath); !os.IsNotExist(err) {
		t.Fatalf("the selected file stayed outside holding: %v", err)
	}
}
