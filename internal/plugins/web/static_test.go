package web

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// A static mount serves its folder's files, a link inside it too, never a link out of it (a plugin's web/ from a
// marketplace: a link climbing out would serve the machine's files, its secrets among them).
func TestAStaticMountServesNothingOutOfItsFolder(t *testing.T) {
	base := t.TempDir()
	os.WriteFile(filepath.Join(base, "secret"), []byte("token"), 0o600)
	dir := filepath.Join(base, "web")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "card.js"), []byte("card"), 0o644)
	os.Symlink("card.js", filepath.Join(dir, "alias.js"))
	os.Symlink("../secret", filepath.Join(dir, "leak"))
	h, err := staticFiles("/p/", dir)
	if err != nil {
		t.Fatal(err)
	}
	for path, served := range map[string]bool{"/p/card.js": true, "/p/alias.js": true, "/p/leak": false, "/p/../secret": false} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if (rec.Code == 200) != served || rec.Body.String() == "token" {
			t.Errorf("%s: %d %q, served %v wanted", path, rec.Code, rec.Body.String(), served)
		}
	}
}
