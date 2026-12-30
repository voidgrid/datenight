package media

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// first always picks the first, last the last.
type (
	first struct{}
	last  struct{}
)

func (first) IntN(int) int  { return 0 }
func (last) IntN(n int) int { return n - 1 }

func library(t *testing.T) *Library {
	t.Helper()
	top := t.TempDir()
	dir := filepath.Join(top, "images")
	for name, body := range map[string]string{
		"secret": "no", "images/kiss/1/a b.webp": "0123456789", "images/kiss/3/c.MP4": "video", "images/kiss/1/.hidden": "x",
		"images/kiss/old/x.webp": "x", "images/kiss/loose.webp": "x", "images/other/1/x.webp": "x",
	} {
		p := filepath.Join(top, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(top, "secret"), filepath.Join(dir, "kiss", "1", "z.webp")); err != nil {
		t.Fatal(err)
	}
	l, err := Open(dir, []string{"kiss", "hug", "../images/other"})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestPick(t *testing.T) {
	l := library(t)
	if n := l.Count(); n != 2 {
		t.Errorf("found %d files, want 2: %v", n, l.files)
	}
	if file, video, ok := l.Pick("kiss", 2, last{}); file != "images/kiss/1/a b.webp" || video || !ok {
		t.Errorf("level 2: %q %v %v", file, video, ok)
	}
	if file, video, _ := l.Pick("kiss", 3, last{}); file != "images/kiss/3/c.MP4" || !video {
		t.Errorf("level 3: %q %v", file, video)
	}
	if file, _, _ := l.Pick("kiss", 4, first{}); file != "images/kiss/1/a b.webp" {
		t.Errorf("level 1 pictures dropped out: %q", file)
	}
	if _, _, ok := l.Pick("hug", 4, first{}); ok {
		t.Error("an action without a folder has no picture")
	}
}

func TestMissingFolder(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "none"), []string{"kiss"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := l.Pick("kiss", 4, first{}); ok || l.Count() != 0 {
		t.Error("found a picture in a missing folder")
	}
}

func TestServe(t *testing.T) {
	l := library(t)
	mux := http.NewServeMux()
	mux.Handle("GET /static/images/{file...}", l)
	get := func(path, bytes string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if bytes != "" {
			r.Header.Set("Range", "bytes="+bytes)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if w := get("/static/images/kiss/1/a%20b.webp", ""); w.Code != 200 || w.Header().Get("Content-Type") != "image/webp" {
		t.Errorf("got %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if w := get("/static/images/kiss/1/a%20b.webp", "2-4"); w.Code != http.StatusPartialContent || w.Body.String() != "234" {
		t.Errorf("range: %d %q", w.Code, w.Body)
	}
	for _, path := range []string{"", "kiss", "kiss/1/", "kiss/1/none.webp", "..%2fsecret", "kiss/1/z.webp"} {
		if w := get("/static/images/"+path, ""); w.Code != 404 {
			t.Errorf("%q: got %d, want 404", path, w.Code)
		}
	}
}
