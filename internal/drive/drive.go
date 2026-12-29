// Package drive keeps the documents in a folder of Google Drive as text files, so
// they can be indexed like others. It never writes to Google Drive.
package drive

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2/google"

	"github.com/b2pacific/crossripple/internal/document"
	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/remote"
)

const (
	public = "https://www.googleapis.com/drive/v3"
	// atOnce is the number of requests at the same time.
	atOnce = 6
	folder = "application/vnd.google-apps.folder"
	own    = "application/vnd.google-apps." // the kinds that are only at Google
)

// A Client reads what is shared with one account.
type Client struct {
	api  *remote.Client
	dir  string // for the files of all sources
	log  io.Writer
	mail string // of the account, if it is known
}

// New makes a client with the settings of the environment. It tells log what a
// person should know.
func New(ctx context.Context, log io.Writer) (*Client, error) {
	dir, err := remote.Folder()
	if err != nil {
		return nil, err
	}
	who, err := google.FindDefaultCredentials(ctx, "https://www.googleapis.com/auth/drive.readonly")
	if err != nil {
		return nil, fmt.Errorf("set GOOGLE_APPLICATION_CREDENTIALS to the file with the key of a service account, and share the folder with it: %w", err)
	}
	var key struct {
		Mail string `json:"client_email"`
	}
	_ = json.Unmarshal(who.JSON, &key) // other accounts do not have it
	return client(public, dir, key.Mail, log, func() (string, error) {
		t, err := who.TokenSource.Token() // which asks for a new one when it is needed
		if err != nil {
			return "", fmt.Errorf("logging in to Google: %w", err)
		}
		return t.AccessToken, nil
	}), nil
}

func client(address, dir, mail string, log io.Writer, token func() (string, error)) *Client {
	return &Client{&remote.Client{Name: "Google Drive", URL: address, Token: token}, dir, log, mail}
}

type file struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Kind     string    `json:"mimeType"`
	Changed  time.Time `json:"modifiedTime"`
	Size     string    `json:"size"`
	Sum      string    `json:"md5Checksum"`
	Link     string    `json:"webViewLink"`
	Parents  []string  `json:"parents"`
	DriveID  string    `json:"driveId"`
	Trashed  bool      `json:"trashed"`
	Can      *can      `json:"capabilities"`
	Modifier struct {
		Name string `json:"displayName"`
	} `json:"lastModifyingUser"`
}

type can struct {
	Download bool `json:"canDownload"`
}

const about = "id,name,mimeType,modifiedTime,size,md5Checksum,webViewLink,parents,driveId,trashed,capabilities/canDownload,lastModifyingUser/displayName"

// known is a file with its text. Without one, there is a problem with it.
type known struct {
	file
	Text, Problem string
}

var (
	number = regexp.MustCompile(`^[A-Za-z0-9_-]{5,}$`)
	inLink = regexp.MustCompile(`/folders/([A-Za-z0-9_-]+)`)
)

// ID gets the number of a folder out of its address, or gives back what it got.
func ID(s string) string {
	if m := inLink.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return s
}

// Sync gets the documents in a folder and in all folders below it that changed
// since the last time, or all if full. It returns the folder with the text files,
// and what they are.
func (c *Client) Sync(ctx context.Context, id string, full bool) (root string, threads []index.Thread, err error) {
	if !number.MatchString(id) {
		return "", nil, fmt.Errorf("%q is not a folder; take the last part of its address, after /folders/", id)
	}
	var top file
	if _, err := c.api.Get(ctx, "/files/"+id+"?"+url.Values{"fields": {about}, "supportsAllDrives": {"true"}}.Encode(), &top); err != nil {
		if remote.Is(err, http.StatusNotFound) {
			err = fmt.Errorf("%w; share the folder with %s", err, cmp.Or(c.mail, "the account"))
		}
		return "", nil, err
	}
	if top.Kind != folder || top.Trashed {
		return "", nil, fmt.Errorf("%q is not a folder, or it is in the trash", top.Name)
	}
	dir := filepath.Join(c.dir, "drive", id)
	st := map[string]known{}
	if full || !remote.Load(dir, &st) || st == nil {
		st = map[string]known{}
	}
	files, folders, err := c.list(ctx, top)
	if err != nil {
		return "", nil, err
	}
	if len(files) == 0 { // what is in the index must not go away by an accident
		return "", nil, fmt.Errorf("there are no documents in %q that %s may see", top.Name, cmp.Or(c.mail, "the account"))
	}
	err = c.read(ctx, st, files)
	// After an error, the next run goes on from here.
	if bad := remote.Save(dir, st); err == nil {
		err = bad
	}
	if err != nil {
		return "", nil, err
	}
	threads, texts := write(st, folders, id)
	root = remote.Texts(dir)
	return root, threads, remote.Write(root, texts)
}

// list finds the documents in top, level by level.
func (c *Client) list(ctx context.Context, top file) (files, folders map[string]file, err error) {
	files, folders = map[string]file{}, map[string]file{top.ID: top}
	q := url.Values{
		"pageSize": {"1000"}, "fields": {"nextPageToken,incompleteSearch,files(" + about + ")"},
		"supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}, "corpora": {"user"},
	}
	if top.DriveID != "" { // of a shared drive
		q.Set("corpora", "drive")
		q.Set("driveId", top.DriveID)
	}
	var mu sync.Mutex
	for level := []string{top.ID}; len(level) > 0; {
		var below []string
		err := remote.Each(ctx, atOnce, slices.Collect(slices.Chunk(level, 40)), func(ctx context.Context, ids []string) error {
			q := maps.Clone(q)
			q.Set("q", "trashed = false and ('"+strings.Join(ids, "' in parents or '")+"' in parents)")
			for {
				var a struct {
					Next  string `json:"nextPageToken"`
					Part  bool   `json:"incompleteSearch"`
					Files []file `json:"files"`
				}
				if _, err := c.api.Get(ctx, "/files?"+q.Encode(), &a); err != nil {
					return err
				}
				if a.Part { // what is missing would be taken for deleted
					return errors.New("Google Drive did not look everywhere; try again later") //nolint:staticcheck // it is a name
				}
				mu.Lock()
				for _, f := range a.Files {
					_, seen := folders[f.ID]
					switch {
					case !number.MatchString(f.ID) || seen:
					case f.Kind == folder:
						folders[f.ID] = f
						below = append(below, f.ID)
					case f.as() != "":
						files[f.ID] = f
					}
				}
				mu.Unlock()
				if a.Next == "" {
					return nil
				}
				q.Set("pageToken", a.Next)
			}
		})
		if err != nil {
			return nil, nil, err
		}
		level = below
	}
	return files, folders, nil
}

// exports are the forms in which we get the documents that are only at Google.
var exports = map[string][2]string{
	own + "document":     {".md", "text/markdown"},
	own + "spreadsheet":  {".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
	own + "presentation": {".pptx", "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
}

var (
	endings = []string{".pdf", ".docx", ".pptx", ".xlsx", ".eml", ".html", ".htm", ".md", ".txt", ".csv"}
	kinds   = map[string]string{
		"application/pdf": ".pdf", "message/rfc822": ".eml", "text/html": ".html", "text/markdown": ".md", "text/plain": ".txt", "text/csv": ".csv",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   ".docx",
		"application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         ".xlsx",
	}
)

// as says how to read a file: as one with this ending, or not at all.
func (f file) as() string {
	if strings.HasPrefix(f.Kind, own) {
		return exports[f.Kind][0]
	}
	if e := strings.ToLower(filepath.Ext(f.Name)); slices.Contains(endings, e) {
		return e
	}
	if filepath.Ext(f.Name) != "" && strings.HasPrefix(f.Kind, "text/") {
		return "" // code, and data for programs
	}
	return kinds[f.Kind]
}

func (c *Client) read(ctx context.Context, st map[string]known, files map[string]file) error {
	maps.DeleteFunc(st, func(id string, _ known) bool { _, ok := files[id]; return !ok })
	var ask []file
	for id, f := range files {
		old, ok := st[id]
		// A change of the comments or of who may see it does not count.
		if !ok || !old.Changed.Equal(f.Changed) || old.Sum != f.Sum || old.Kind != f.Kind || old.as() != f.as() {
			ask = append(ask, f)
			continue
		}
		old.file = f // it can have another name or place
		st[id] = old
	}
	slices.SortFunc(ask, func(a, b file) int { return cmp.Compare(a.ID, b.ID) })
	var mu sync.Mutex
	return remote.Each(ctx, atOnce, ask, func(ctx context.Context, f file) error {
		text, err := c.text(ctx, f)
		mu.Lock()
		defer mu.Unlock()
		k := known{file: f, Text: text}
		var problem unread
		switch {
		case errors.Is(err, document.ErrCut):
			_, _ = fmt.Fprintf(c.log, "%s: %v\n", f.Name, err)
		case errors.As(err, &problem):
			k.Problem = problem.Error()
			_, _ = fmt.Fprintf(c.log, "not read: %s: %v\n", f.Name, problem)
		case remote.Is(err, http.StatusNotFound):
			delete(st, f.ID) // it is gone since the list was made
			return nil
		case err != nil:
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		st[f.ID] = k
		return nil
	})
}

// unread is a reason that stays until the file changes.
type unread string

func (u unread) Error() string { return string(u) }

func (c *Client) text(ctx context.Context, f file) (string, error) {
	if f.Can != nil && !f.Can.Download {
		return "", unread("the owner does not allow to download it")
	}
	if n, _ := strconv.ParseInt(f.Size, 10, 64); n > document.Large && !strings.HasPrefix(f.Kind, own) {
		return "", unread(fmt.Sprintf("it is larger than %d MB", document.Large>>20))
	}
	address := "/files/" + f.ID
	if e, ok := exports[f.Kind]; ok {
		address += "/export?" + url.Values{"mimeType": {e[1]}}.Encode()
	} else {
		address += "?" + url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}}.Encode()
	}
	var b []byte
	if _, err := c.api.Get(ctx, address, &b); err != nil {
		var e *remote.Error
		if errors.As(err, &e) && e.Code == http.StatusForbidden && !e.Limit { // such as one that is too large to export
			return "", unread(e.Error())
		}
		return "", err
	}
	switch as := f.as(); as {
	case ".md", ".txt", ".csv":
		s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(strings.ToValidUTF8(string(b), ""), "\x00", ""), "\r\n", "\n"))
		if f.Kind == own+"document" {
			s = markdown(s)
		}
		if s == "" {
			return "", unread("it has no text")
		}
		if len(s) > document.Most {
			return strings.ToValidUTF8(s[:document.Most], ""), document.ErrCut
		}
		return s, nil
	default:
		s, err := document.Text("x"+as, b)
		if err != nil && !errors.Is(err, document.ErrCut) {
			return "", unread(err.Error())
		}
		return s, err
	}
}

var (
	picture = regexp.MustCompile(`(?m)^\[image\d+\]:.*$|!\[[^\]]*\]\[image\d+\]`)
	anchor  = regexp.MustCompile(`(?m)^(#{1,6} .*?)[ \t]*\{#[^{}]*\}[ \t]*$`)
	bold    = regexp.MustCompile(`(?m)^(#{1,6} )\*\*([^*\n]+)\*\*[ \t]*$`)
	escaped = regexp.MustCompile("\\\\([-\\\\!.#+=_*\\[\\]{}<>~|()&$`])")
)

// markdown takes out of a document what Google writes for programs: pictures as
// text, the names of headings, and a backslash before most signs.
func markdown(s string) string {
	s = anchor.ReplaceAllString(picture.ReplaceAllString(s, ""), "$1")
	s = bold.ReplaceAllString(s, "$1$2")
	lines := strings.Split(s, "\n")
	fence := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
		} else if !fence {
			lines[i] = strings.TrimRight(escaped.ReplaceAllString(l, "$1"), " ")
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func write(st map[string]known, folders map[string]file, top string) (threads []index.Thread, texts map[string]string) {
	texts = map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(st)) {
		f := st[id]
		if f.Problem != "" {
			continue
		}
		var in []string
		for up, seen := f.file, map[string]bool{}; len(up.Parents) > 0; {
			p, ok := folders[up.Parents[0]]
			if !ok || seen[p.ID] {
				break
			}
			seen[p.ID] = true
			in = append(in, remote.Line(p.Name))
			if up = p; p.ID == top {
				break
			}
		}
		slices.Reverse(in)
		title := cmp.Or(remote.Line(f.Name), "Untitled")
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n%s\nDocument in %s. Changed", title, f.Link, strings.Join(in, " / "))
		if n := remote.Line(f.Modifier.Name); n != "" {
			b.WriteString(" by " + n + ",")
		}
		fmt.Fprintf(&b, " %s.\n\n%s\n", remote.Day(f.Changed), remote.Below(f.Text))
		t := index.Thread{Path: "files/" + id + ".md", Page: true, Key: "drive:" + id, Title: title}
		threads = append(threads, t)
		texts[t.Path] = b.String()
	}
	return threads, texts
}
