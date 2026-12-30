// Package media finds the pictures and videos for each action, and serves them.
package media

import (
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/voidgrid/datenight/internal/game"
)

// prefix is where saved games say the pictures are, relative to /static/.
const prefix = "images"

func init() {
	// The image has no system list of types, and Go's own does not have these.
	for ext, kind := range map[string]string{".mp4": "video/mp4", ".webm": "video/webm", ".mp3": "audio/mpeg"} {
		if err := mime.AddExtensionType(ext, kind); err != nil {
			panic(err)
		}
	}
}

// Library is the folder <action>/<level>/<file>. It never reads outside that folder.
type Library struct {
	root  *os.Root
	files map[string]map[int][]string
}

// Open scans dir for the given actions. A missing folder is an empty library, not an error.
func Open(dir string, actions []string) (*Library, error) {
	l := &Library{files: map[string]map[int][]string{}}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	l.root = root
	for _, action := range actions {
		l.files[action] = l.scan(action)
	}
	return l, nil
}

// Count is how many files were found.
func (l *Library) Count() int {
	n := 0
	for _, levels := range l.files {
		for _, files := range levels {
			n += len(files)
		}
	}
	return n
}

func (l *Library) scan(action string) map[int][]string {
	levels := map[int][]string{}
	if !filepath.IsLocal(action) {
		return levels
	}
	entries, err := fs.ReadDir(l.root.FS(), action)
	if err != nil {
		return levels
	}
	for _, entry := range entries {
		level, err := strconv.Atoi(entry.Name())
		if err != nil || strconv.Itoa(level) != entry.Name() {
			continue
		}
		dir := path.Join(action, entry.Name())
		files, err := fs.ReadDir(l.root.FS(), dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			info, err := l.root.Stat(path.Join(dir, f.Name()))
			if err == nil && info.Mode().IsRegular() && !strings.HasPrefix(f.Name(), ".") {
				levels[level] = append(levels[level], f.Name())
			}
		}
	}
	return levels
}

// Pick chooses from every level up to the current one, so pictures already unlocked stay in play.
func (l *Library) Pick(action string, level int, r game.Rand) (file string, video, ok bool) {
	var pool []string
	for i := 1; i <= level; i++ {
		for _, name := range l.files[action][i] {
			pool = append(pool, path.Join(prefix, action, strconv.Itoa(i), name))
		}
	}
	if len(pool) == 0 {
		return "", false, false
	}
	file = pool[r.IntN(len(pool))]
	ext := strings.ToLower(path.Ext(file))
	return file, ext == ".webm" || ext == ".mp4", true
}

// ServeHTTP sends the file named by the {file...} part of the route. Folders are not listed.
func (l *Library) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if l.root == nil || !filepath.IsLocal(name) {
		http.NotFound(w, r)
		return
	}
	f, err := l.root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}
