package session

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store is where one surface keeps its sessions. Dir is, by harness:
//
//	claude-code  its configuration directory
//	codex        CODEX_HOME
//	opencode     the directory of opencode.db
//	pi           the session directory, whether or not it has one folder per
//	             project; one without any gets new sessions directly, as
//	             --session-dir does
//	antigravity  the --gemini_dir
//	grok         GROK_HOME
//	hermes       HERMES_HOME, which differs by profile
//	cursor       the directory given to JsonlLocalAgentStore
type Store struct {
	Surface Surface `json:"surface"`
	Dir     string  `json:"dir"`
}

// Saved describes a stored session. It tells nothing about whether the session
// runs or takes messages, which Connect does.
type Saved struct {
	Identity
	// Path is the file that holds the session, alone or among others. It is empty
	// for Grok Build, which does not tell it, and when only the index of Codex
	// Desktop still has the session.
	Path string `json:"path"`
	// Title is the one the harness shows, or the first prompt on one line.
	Title string `json:"title,omitempty"`
	// CWD is the project the session works in.
	CWD       string    `json:"cwd,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
}

// ErrNotFound reports a session that the store does not hold.
var ErrNotFound = errors.New("no such saved session")

// singleSegment rejects an ID that would name another file than its own.
func singleSegment(id string) error {
	if id == "." || id == ".." || strings.ContainsAny(id, `/\*?[`) {
		return fmt.Errorf("%q is not a session ID", id)
	}
	return nil
}

// find returns the files below a directory that match a pattern.
func find(dir, pattern string) (paths []string) {
	names, _ := fs.Glob(os.DirFS(dir), pattern)
	for _, name := range names {
		paths = append(paths, filepath.Join(dir, filepath.FromSlash(name)))
	}
	return paths
}

// located returns the path of a session file, or the newest that the patterns
// find in the store.
func located(dir, path string, patterns ...string) (string, error) {
	if path != "" {
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return "", ErrNotFound
		}
		return path, nil
	}
	var newest string
	for _, pattern := range patterns {
		for _, one := range find(dir, pattern) {
			if newest == "" || changed(one).After(changed(newest)) {
				newest = one
			}
		}
	}
	if newest == "" {
		return "", ErrNotFound
	}
	return newest, nil
}

// archive reads and writes the sessions of one harness. support.tsv tells why
// one lacks a function.
type archive struct {
	list func(ctx context.Context, dir string, limit int) ([]Saved, error)
	// read takes the path of the session, or else its ID.
	read func(ctx context.Context, dir, id, path string) (*transcript, error)
	// write reports in the draft what the harness has no form for.
	write func(ctx context.Context, dir string, d *draft) (Saved, error)
}

var archives = map[string]archive{
	"claude-code": {listClaude, readClaude, writeClaude},
	"codex":       {listCodex, readCodex, nil},
	"opencode":    {listOpenCode, readOpenCode, nil},
	"pi":          {listPi, readPi, writePi},
	"antigravity": {listAntigravity, readAntigravity, writeAntigravity},
	"grok":        {listGrok, nil, nil},
	"hermes":      {listHermes, nil, nil},
	"cursor":      {listCursor, readCursor, writeCursor},
}

// Store returns where a surface keeps its sessions by default, going by the
// variables of the host.
func (h Host) Store(surface Surface) (Store, error) {
	s := Store{Surface: surface}
	switch surface.Harness() {
	case "claude-code":
		s.Dir = h.dir("CLAUDE_CONFIG_DIR", ".claude")
	case "codex":
		s.Dir = h.dir("CODEX_HOME", ".codex")
	case "opencode":
		s.Dir = filepath.Join(h.dir("XDG_DATA_HOME", ".local/share"), "opencode")
	case "pi":
		s.Dir = cmp.Or(h.env("PI_CODING_AGENT_SESSION_DIR"), filepath.Join(h.dir("PI_CODING_AGENT_DIR", ".pi/agent"), "sessions"))
	case "antigravity":
		s.Dir = cmp.Or(h.GeminiDir, h.dir("", ".gemini"))
	case "grok":
		s.Dir = h.dir("GROK_HOME", ".grok")
	case "hermes":
		s.Dir = h.dir("HERMES_HOME", ".hermes")
	case "cursor":
		return s, errors.New("the Cursor SDK has no default store; pass the directory given to JsonlLocalAgentStore")
	default:
		return s, fmt.Errorf("unknown surface %q", surface)
	}
	return s, nil
}

func (s Store) archive() (archive, error) {
	a, known := archives[s.Surface.Harness()]
	if !known {
		return a, fmt.Errorf("unknown surface %q", s.Surface)
	}
	// Sessions would otherwise go wherever this process runs.
	if !filepath.IsAbs(s.Dir) {
		return a, fmt.Errorf("store directory %q is not absolute", s.Dir)
	}
	return a, nil
}

// List returns up to limit saved sessions, the most recently changed first. A
// limit of 0 returns all. A store that does not exist yet holds none.
func (s Store) List(ctx context.Context, limit int) ([]Saved, error) {
	a, err := s.archive()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = -1
	}
	list, err := a.list(ctx, s.Dir, limit)
	for i := range list {
		list[i].Harness = s.Surface.Harness()
		list[i].Title = oneLine(list[i].Title)
	}
	return list, err
}

// newest describes the most recently changed files until limit of them hold a
// session.
func newest(ctx context.Context, paths []string, limit int, describe func(path string) (Saved, bool)) ([]Saved, error) {
	type file struct {
		path    string
		changed time.Time
	}
	var files []file
	for _, path := range paths {
		if at := changed(path); !at.IsZero() {
			files = append(files, file{path, at})
		}
	}
	slices.SortStableFunc(files, func(a, b file) int { return b.changed.Compare(a.changed) })
	var list []Saved
	for _, f := range files {
		if len(list) == limit {
			break
		}
		if err := ctx.Err(); err != nil {
			return list, err
		}
		if saved, ok := describe(f.path); ok {
			saved.Path, saved.UpdatedAt = f.path, f.changed
			list = append(list, saved)
		}
	}
	return list, nil
}

// latest sorts sessions by their last change and returns up to limit of them.
func latest(list []Saved, limit int) []Saved {
	slices.SortStableFunc(list, func(a, b Saved) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	if limit >= 0 && len(list) > limit {
		list = list[:limit]
	}
	return list
}

// changed returns when a file was last written, for a database also through
// its write-ahead log. It is zero for what is not a regular file.
func changed(path string) (at time.Time) {
	for _, name := range []string{path, path + "-wal"} {
		info, err := os.Stat(name)
		if err != nil || !info.Mode().IsRegular() {
			break
		}
		if info.ModTime().After(at) {
			at = info.ModTime()
		}
	}
	return at.UTC()
}

// oneLine shortens a prompt that stands in for a title.
func oneLine(text string) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	return string(runes[:min(len(runes), 120)])
}

// readLines returns the JSON lines of a file, whatever their length. It leaves
// out those that do not parse: bad counts them, except the last line, which is
// torn. The harness may be appending that one, or was killed meanwhile.
func readLines(path string) (lines []json.RawMessage, bad int, torn bool, err error) {
	content, err := os.ReadFile(path)
	lines, bad, torn = splitLines(content)
	return lines, bad, torn, err
}

func splitLines(content []byte) (lines []json.RawMessage, bad int, torn bool) {
	for len(content) > 0 {
		line, rest, _ := bytes.Cut(content, []byte("\n"))
		content = rest
		if line = bytes.TrimSpace(line); len(line) == 0 {
			continue
		}
		if torn {
			bad++
		}
		if torn = !json.Valid(line); !torn {
			lines = append(lines, line)
		}
	}
	return lines, bad, torn
}

// row is one row of a database by column. It encodes a binary column in base64
// and one that holds JSON as such.
type row map[string]any

func (r row) text(column string) string {
	switch v := r[column].(type) {
	case string:
		return v
	case []byte:
		return string(v)
	}
	return ""
}

func (r row) integer(column string) int64 {
	n, _ := r[column].(int64)
	return n
}

func (r row) blob(column string) []byte {
	b, _ := r[column].([]byte)
	return b
}

func (r row) MarshalJSON() ([]byte, error) {
	columns := map[string]any{}
	for name, value := range r {
		if text, ok := value.(string); ok && strings.HasPrefix(text, "{") && json.Valid([]byte(text)) {
			value = json.RawMessage(text)
		}
		columns[name] = value
	}
	return json.Marshal(columns)
}

func encode(value any) json.RawMessage {
	raw, _ := json.Marshal(value)
	return raw
}

func query(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, statement string, arguments ...any) (list []row, err error) {
	rows, err := db.QueryContext(ctx, statement, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		values, into := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			into[i] = &values[i]
		}
		if err := rows.Scan(into...); err != nil {
			return nil, err
		}
		one := row{}
		for i, name := range columns {
			one[name] = values[i]
		}
		list = append(list, one)
	}
	return list, rows.Err()
}

// openDatabase opens a database that its harness may be writing.
func openDatabase(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return sql.Open("sqlite", databaseURL(path)+"?mode=ro&_pragma=busy_timeout(5000)")
}

// databaseURL escapes what SQLite reads as the end of a path.
func databaseURL(path string) string {
	return "file:" + strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(filepath.ToSlash(path))
}

// create writes a new private file at once, or fails when the path exists.
func create(path string, write func(temporary string) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(path), ".apk-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	temporary := filepath.Join(dir, "session")
	if err := write(temporary); err != nil {
		return err
	}
	if err := os.Chmod(temporary, 0o600); err != nil {
		return err
	}
	// Unlike a rename, a link never replaces a file.
	return os.Link(temporary, path)
}

func createLines(path string, lines []any) error {
	content, err := jsonLines(lines)
	if err != nil {
		return err
	}
	return create(path, func(temporary string) error { return os.WriteFile(temporary, content, 0o600) })
}

// jsonLines encodes one value per line.
func jsonLines(values []any) ([]byte, error) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	for _, v := range values {
		if err := encoder.Encode(v); err != nil {
			return nil, err
		}
	}
	return b.Bytes(), nil
}

func millis(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
