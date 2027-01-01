// Package index reads repositories into the store.
package index

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	ignore "github.com/sabhiram/go-gitignore"
	"go.yaml.in/yaml/v3"

	"github.com/b2pacific/crossripple/internal/chunk"
	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/document"
	"github.com/b2pacific/crossripple/internal/git"
	"github.com/b2pacific/crossripple/internal/source"
	"github.com/b2pacific/crossripple/internal/store"
)

// version changes when files have to be read again although they are the same.
const version = "27"

// Large is the size from which files are left out. They are data, or made by
// other programs.
const Large = 1 << 20

// A Result says what was done.
type Result struct {
	Files, Changed, Removed int
	// Broken lists the files that could be understood only in part.
	Broken []string
	// Unread lists the documents whose text could not be read, and why.
	Unread []string
}

type file struct {
	path, hash, service string
	text                string
	changed             bool
	doc                 bool  // written for people
	converted           bool  // the text is not what the file has
	problem             error // of a document
	thread              bool  // a discussion
	signed              bool  // the headings of comments say who wrote them
	pull                *Pull
	about               Thread // if it is one
	code                *source.File
	consts              []source.Const // that other files can use
	links               []contract.Link
	chunks              []chunk.Chunk
	mentions            []document.Mention
}

// Run brings the index of one repository up to date. Only files that changed
// are read again. Others see either the old state or the new one.
func Run(ctx context.Context, s *store.Store, rules contract.Rules, name, root string) (*Result, error) {
	return Files(ctx, s, rules, name, root, nil)
}

// Files is like Run for a folder of which it is known what belongs to the
// repository. If files is nil, git is asked.
func Files(ctx context.Context, s *store.Store, rules contract.Rules, name, root string, files []string) (*Result, error) {
	return run(ctx, s, rules, name, root, files, nil)
}

// A Thread is a discussion, such as an issue, in a file of its own.
type Thread struct {
	Path string
	Page bool  // a document of its own, and not one text for each comment
	Past bool  // it tells what was, so a change of the code does not make it wrong
	Pull *Pull // or nil
	// Key is the name by which others speak of it: PAY-12, acme/orders#12,
	// confluence:123, notion:ID, drive:ID or slack:CHANNEL:TIME.
	Key, Title, Status string
	// Hidden has further names of others, such as the addresses behind links.
	Hidden string
}

// A Pull is a pull request that changed files, or will. A commit is one too, and
// its number is its time.
type Pull struct {
	Commit        bool
	Number        int
	Title, Status string
	Files         []string // from the top of the repository
}

// Threads is like Files for the discussions about the repository remote, which
// is OWNER/NAME, or "" if they belong to none.
func Threads(ctx context.Context, s *store.Store, rules contract.Rules, name, root, remote string, threads []Thread) (*Result, error) {
	remotes := []string{}
	if remote != "" {
		remotes = append(remotes, strings.ToLower(remote))
	}
	return run(ctx, s, rules, name, root, nil, &about{strings.ToLower(remote), remotes, "", threads})
}

// Commits is like Threads for the messages of commits in a clone, which belong to
// the code there.
func Commits(ctx context.Context, s *store.Store, rules contract.Rules, name, root, clone string, threads []Thread) (*Result, error) {
	remotes, prefix := origin(ctx, clone)
	home := ""
	for _, n := range []string{"origin", "upstream"} { // the numbers of a fork are the ones of the other
		if out, err := git.Run(ctx, clone, nil, "config", "--local", "--get", "remote."+n+".url"); err == nil {
			if m := remote.FindStringSubmatch(strings.TrimSpace(string(out))); m != nil {
				home = strings.ToLower(m[1])
			}
		}
	}
	return run(ctx, s, rules, name, root, nil, &about{home, remotes, prefix, threads})
}

type about struct {
	home    string   // the repository that a number such as #12 belongs to
	remotes []string // of the code
	prefix  string
	threads []Thread
}

func run(ctx context.Context, s *store.Store, rules contract.Rules, name, root string, files []string, talk *about) (*Result, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, err
	}
	remotes, prefix, home := []string{}, "", ""
	known := map[string]Thread{}
	if talk != nil {
		files = []string{}
		home, remotes, prefix = talk.home, talk.remotes, talk.prefix
		for _, t := range talk.threads {
			files, known[t.Path] = append(files, t.Path), t
		}
	} else if files == nil {
		remotes, prefix = origin(ctx, root)
	}
	paths, plain, err := list(ctx, root, files)
	if err != nil {
		return nil, err
	}
	plain = plain || talk != nil
	now := version + " " + fingerprint(rules)
	res := &Result{}
	err = pgx.BeginFunc(ctx, s, func(tx pgx.Tx) error {
		var id int64
		var before, constsBefore string
		// The row is locked until the end, so two runs do not mix.
		if err := tx.QueryRow(ctx, `INSERT INTO repo (name, root, remotes, prefix) VALUES ($1, $2, $3, $4) ON CONFLICT (name) DO UPDATE SET root = $2, remotes = $3, prefix = $4 RETURNING id, version, consts`, name, root, remotes, prefix).Scan(&id, &before, &constsBefore); err != nil {
			return err
		}
		had := map[string]string{}
		rows, err := tx.Query(ctx, `SELECT path, hash FROM file WHERE repo_id = $1`, id)
		if err != nil {
			return err
		}
		var p, h string
		if _, err := pgx.ForEachRow(rows, []any{&p, &h}, func() error { had[p] = h; return nil }); err != nil {
			return err
		}
		services := findServices(name, paths, registered(root, paths))
		read := func(all bool) ([]*file, error) {
			return readAll(ctx, root, paths, plain, func(f *file) bool {
				f.service = services(f.path)
				// The service is a part of the hash, as it can change without the file.
				f.hash = sum(f.service + "\x00" + f.text)
				if f.converted {
					f.hash = sum("converted\x00" + f.hash)
				}
				t := known[f.path]
				f.signed, f.thread, f.pull, f.about = talk != nil, talk != nil && !t.Page, t.Pull, t
				if t.Key != "" {
					f.hash = sum(fmt.Sprintf("%s %q %q %q %q", f.hash, t.Key, t.Title, t.Status, t.Hidden))
				}
				if f.pull != nil {
					f.hash = sum(fmt.Sprintf("%s %t %d %q %q %q", f.hash, f.pull.Commit, f.pull.Number, f.pull.Title, f.pull.Status, f.pull.Files))
				}
				return all || had[f.path] != f.hash
			})
		}
		files, err := read(before != now)
		if err != nil {
			return err
		}
		consts, constsNow, err := findConsts(ctx, tx, id, rules, files)
		if err != nil {
			return err
		}
		if constsNow != constsBefore && before == now {
			// A constant changed, so files that did not can mean something else.
			if files, err = read(true); err != nil {
				return err
			}
			if consts, constsNow, err = findConsts(ctx, tx, id, rules, files); err != nil {
				return err
			}
		}
		parallel(files, func(f *file) {
			if !f.changed {
				return
			}
			if f.code != nil {
				f.links = rules.Extract(f.code, consts)
			} else {
				f.links = contract.Spec(f.path, f.text)
			}
			// Generated code has calls that count, but nobody wants to find it. In a
			// folder of documents, "do not modify" is a sentence like any other.
			made := !f.converted && !plain && generated.MatchString(f.text[:min(len(f.text), 1000)])
			switch {
			case made:
			case f.doc:
				f.chunks = chunk.Document(f.text)
				if !f.about.Past {
					f.mentions = document.Mentions(f.text)
				}
			default:
				f.chunks = chunk.File(f.path, f.text, f.code)
			}
			if !made {
				f.mentions = append(f.mentions, refs(f, home)...)
			}
		})
		var gone []string
		seen := map[string]bool{}
		for _, f := range files {
			seen[f.path] = true
			res.Files++
			if !f.changed {
				continue
			}
			res.Changed++
			gone = append(gone, f.path)
			if f.code != nil && f.code.Broken {
				res.Broken = append(res.Broken, f.path)
			}
			switch {
			case errors.Is(f.problem, document.ErrCut):
				res.Broken = append(res.Broken, f.path)
			case f.problem != nil:
				res.Unread = append(res.Unread, f.path+": "+f.problem.Error())
			}
		}
		for p := range had {
			if !seen[p] {
				gone = append(gone, p)
				res.Removed++
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM file WHERE repo_id = $1 AND path = ANY($2)`, id, gone); err != nil {
			return err
		}
		if err := write(ctx, tx, id, files, gone); err != nil {
			return err
		}
		// A route can name a function of another file. Which one that is can change
		// with any file, so these are looked up again each time.
		if _, err := tx.Exec(ctx, `UPDATE link l SET symbol_id = (
			SELECT CASE WHEN count(*) = 1 THEN min(s.id) END FROM symbol s JOIN file t ON t.id = s.file_id
			WHERE s.repo_id = l.repo_id AND t.service = f.service AND s.name = l.symbol AND s.kind <> 'class')
			FROM file f WHERE f.id = l.file_id AND l.repo_id = $1 AND l.symbol <> ''
			AND NOT EXISTS (SELECT 1 FROM symbol o WHERE o.id = l.symbol_id AND o.file_id = l.file_id)`, id); err != nil {
			return err
		}
		if err := implement(ctx, tx, id); err != nil {
			return err
		}
		if err := stream(ctx, tx, id); err != nil {
			return err
		}
		if err := registry(ctx, tx, id); err != nil {
			return err
		}
		if err := aspire(ctx, tx, id); err != nil {
			return err
		}
		if err := netSettings(ctx, tx, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE repo SET version = $2, consts = $3, indexed_at = now() WHERE id = $1`, id, now, constsNow)
		return err
	})
	if err != nil {
		return nil, err
	}
	// Keeps the plans of the database good after large changes.
	if res.Changed > 100 {
		_, err = s.Exec(ctx, `ANALYZE file, symbol, call, link, mention, pull, subject, chunk`)
	}
	return res, err
}

// refs are the issues, pull requests and pages that a file names.
func refs(f *file, home string) []document.Mention {
	out := document.Refs(f.text, home)
	for _, m := range document.Refs(f.about.Hidden, "") {
		if !slices.ContainsFunc(out, func(o document.Mention) bool { return o.Key == m.Key }) {
			m.Line = 1 // the text does not show it
			out = append(out, m)
		}
	}
	return out
}

func fingerprint(rules contract.Rules) string {
	h := sha256.New()
	for _, r := range rules {
		b, err := yaml.Marshal(r) // the values, and no addresses
		if err != nil {
			panic(err)
		}
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}

var (
	skipped = []string{
		"node_modules", "vendor", "third_party", "dist", "obj", ".git", ".gradle", ".idea", ".vscode",
		".venv", "venv", "__pycache__", ".next", "coverage", "genproto", "generated",
	}
	// These hold what a build made, but only beside the file that says how to
	// build. Else they are names like any other, such as adapter/out in Java.
	outputs = []string{"build", "target", "out", "bin"}
	noText  = []string{
		".png", ".jpg", ".jpeg", ".gif", ".ico", ".svg", ".webp", ".lock", ".map", ".snap", ".sum", ".class", ".jar", ".zip", ".gz", ".woff", ".woff2", ".ttf", ".mp4",
	}
	manifests = []string{"go.mod", "package.json", "pom.xml", "build.gradle", "build.gradle.kts", "requirements.txt", "requirements.in", "pyproject.toml", "Dockerfile", "setup.py"}
)

// list finds the files to read. Git knows best which ones belong to a
// repository, so it is asked if it can answer. It must not run anything that the
// configuration of the repository names. A plain folder is one that git does not
// know: there, HTML and CSV are documents, and not parts of a program.
func list(ctx context.Context, root string, files []string) (all []string, plain bool, err error) {
	var own *ignore.GitIgnore
	if b, err := os.ReadFile(filepath.Join(root, ".ragignore")); err == nil { // #nosec G304 -- the user names the folder
		own = ignore.CompileIgnoreLines(strings.Split(string(b), "\n")...)
	}
	built := map[string]bool{} // folders in which a build can put something
	skip := func(d string) bool {
		name, in := path.Base(d), path.Dir(d)
		if slices.Contains(skipped, name) {
			return true
		}
		if !slices.Contains(outputs, name) {
			return false
		}
		if _, ok := built[in]; !ok {
			es, err := os.ReadDir(filepath.Join(root, in))
			built[in] = in == "." || err != nil || slices.ContainsFunc(es, func(e fs.DirEntry) bool { return manifest(e.Name()) })
		}
		return built[in]
	}
	keep := func(p string) bool {
		for d := path.Dir(p); d != "." && d != "/"; d = path.Dir(d) {
			if skip(d) {
				return false
			}
		}
		base := strings.ToLower(path.Base(p))
		if !plain && path.Ext(base) == ".csv" { // data for tests
			return false
		}
		return !slices.Contains(noText, path.Ext(base)) && !strings.Contains(base, ".min.") && !strings.HasSuffix(base, "-lock.json") && !strings.HasSuffix(base, "-lock.yaml") &&
			!strings.Contains(base, "_pb2") && !strings.Contains(base, ".pb.") && !strings.HasPrefix(base, ".env") && (own == nil || !own.MatchesPath(p))
	}
	if files != nil {
		for _, p := range files {
			if keep(p) {
				all = append(all, p)
			}
		}
		slices.Sort(all)
		return slices.Compact(all), false, nil
	}
	out, err := git.Run(ctx, root, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil && cloned(root) {
		// Without git, nobody knows what it ignores, such as files with passwords.
		return nil, false, fmt.Errorf("%s is in a clone, but git cannot list its files: %w", root, err)
	}
	if err == nil {
		for p := range strings.SplitSeq(string(out), "\x00") {
			if p != "" && keep(p) {
				all = append(all, p)
			}
		}
	} else {
		plain = true
		err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if err == nil && p != root && skip(rel) {
					return filepath.SkipDir
				}
				return err
			}
			if err == nil && keep(rel) {
				all = append(all, rel)
			}
			return err
		})
		if err != nil {
			return nil, false, err
		}
	}
	slices.Sort(all)
	return slices.Compact(all), plain, nil
}

// cloned says whether a folder is in a clone, without asking git.
func cloned(root string) bool {
	for d := root; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return true
		}
		if d == filepath.Dir(d) {
			return false
		}
	}
}

var remote = regexp.MustCompile(`[/:]([^/:\s]+/[^/:\s]+?)(?:\.git)?/?$`)

// origin says where a clone came from, as OWNER/NAME and as its folder, and which folder of it
// root is. There can be more than one, as a fork has its own.
func origin(ctx context.Context, root string) (remotes []string, prefix string) {
	git := func(args ...string) string {
		out, err := git.Run(ctx, root, nil, args...)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	remotes = []string{}
	for l := range strings.SplitSeq(git("config", "--local", "--get-regexp", `^remote\..*\.url$`), "\n") {
		if m := remote.FindStringSubmatch(l); m != nil {
			remotes = append(remotes, strings.ToLower(m[1]))
		}
	}
	// The folder of git itself joins the code with its commits, also if there is no
	// remote or if the code is in another worktree.
	if own := git("rev-parse", "--path-format=absolute", "--git-common-dir"); own != "" {
		remotes = append(remotes, own)
	}
	slices.Sort(remotes)
	return slices.Compact(remotes), git("rev-parse", "--show-prefix")
}

func manifest(name string) bool {
	return slices.Contains(manifests, name) || strings.HasSuffix(name, ".csproj")
}

// findServices names the program that a file is a part of: the nearest folder
// above it that can be built on its own. names gives the names that the programs
// say they have, for each file with one.
func findServices(repo string, paths []string, names map[string][]string) func(string) string {
	has := map[string]bool{}
	for _, p := range paths {
		if manifest(path.Base(p)) {
			has[path.Dir(p)] = true
		}
	}
	top := func(d string) string {
		for slices.Contains([]string{"src", "app", "server", "backend"}, path.Base(d)) && path.Dir(d) != "." {
			d = path.Dir(d)
		}
		return d
	}
	// The folder of each name, or "" if more have it, such as orders/api and
	// users/api. These are named by their whole path.
	at := map[string]string{}
	for d := range has {
		d = top(d)
		if o, ok := at[path.Base(d)]; ok && o != d {
			at[path.Base(d)] = ""
		} else {
			at[path.Base(d)] = d
		}
	}
	program := func(p string) string {
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			if !has[d] {
				continue
			}
			if d = top(d); at[path.Base(d)] == "" {
				return d
			}
			return path.Base(d)
		}
		return ""
	}
	// The server of Spring Cloud Config has the settings of the others, in files
	// such as orders.yml and orders-docker.yml. They belong to the program orders,
	// whose folder can have another name.
	known := map[string]string{}
	for d, f := range at {
		if f != "" {
			known[d] = d
		}
	}
	said := map[string]string{}
	for p, all := range names {
		if isTest(p) {
			continue
		}
		for _, n := range all {
			s := program(p)
			if o, ok := said[n]; ok && o != s {
				s = "" // more programs say so
			}
			said[n] = s
		}
	}
	for n, s := range said {
		if s != "" || known[n] == "" {
			known[n] = s
		}
	}
	settings := func(p string) string {
		ext := path.Ext(p)
		if !slices.Contains([]string{".yml", ".yaml", ".properties"}, ext) || !configs.MatchString(path.Dir(p)) {
			return ""
		}
		for s := strings.TrimSuffix(path.Base(p), ext); ; {
			if known[s] != "" {
				return known[s]
			}
			i := strings.LastIndexByte(s, '-')
			if i < 0 {
				return ""
			}
			s = s[:i]
		}
	}
	of := map[string]map[string]bool{}
	for _, p := range paths {
		if s := settings(p); s != "" {
			d := path.Dir(p)
			if of[d] == nil {
				of[d] = map[string]bool{}
			}
			of[d][s] = true
		}
	}
	return func(p string) string {
		if len(of[path.Dir(p)]) > 1 {
			if s := settings(p); s != "" {
				return s
			}
		}
		if s := program(p); s != "" {
			return s
		}
		return repo
	}
}

// registered reads the names that Spring programs say they have.
func registered(root string, paths []string) map[string][]string {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil
	}
	defer dir.Close() //nolint:errcheck // only read
	out := map[string][]string{}
	for _, p := range paths {
		if !contract.Settings(p) {
			continue
		}
		if info, err := dir.Lstat(p); err != nil || !info.Mode().IsRegular() || info.Size() > Large {
			continue
		}
		if b, err := dir.ReadFile(p); err == nil {
			if n := contract.Names(p, strings.ToValidUTF8(string(source.Decode(b)), "")); len(n) > 0 {
				out[p] = n
			}
		}
	}
	return out
}

var configs = regexp.MustCompile(`(?i)(^|/)(resources(/|$)|[^/]*config)`)

var errLarge = fmt.Errorf("it is larger than %d MB", document.Large>>20)

func readAll(ctx context.Context, root string, paths []string, plain bool, changed func(*file) bool) ([]*file, error) {
	// The folder can have links that lead out of it. Root does not follow them.
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close() //nolint:errcheck // only read
	files := make([]*file, len(paths))
	for i, p := range paths {
		files[i] = &file{path: p}
	}
	parallel(files, func(f *file) {
		if ctx.Err() != nil {
			return
		}
		info, err := dir.Lstat(f.path)
		if err != nil || !info.Mode().IsRegular() {
			return
		}
		f.converted = document.Is(f.path) || plain && document.IsPage(f.path)
		f.doc = f.converted || chunk.Prose(f.path) || plain && strings.EqualFold(path.Ext(f.path), ".csv")
		if f.converted && info.Size() > document.Large {
			f.text = fmt.Sprint(info.Size(), info.ModTime()) // for the hash
			f.changed, f.problem, f.text = changed(f), errLarge, ""
			return
		}
		if info.Size() > Large && !f.converted {
			return
		}
		b, err := dir.ReadFile(f.path)
		if err == nil && f.converted {
			f.text = string(b)
			if f.changed = changed(f); f.changed {
				f.text, f.problem = document.Text(f.path, b)
			} else {
				f.text = ""
			}
			return
		}
		b = source.Decode(b)
		if err != nil || bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
			return
		}
		// Git on Windows ends lines with \r\n, which the patterns for code do not expect.
		f.text = strings.NewReplacer("\r\n", "\n", "\x00", "").Replace(strings.ToValidUTF8(string(b), ""))
		if f.changed = changed(f); !f.changed {
			f.text = ""
			return
		}
		f.code = source.Parse(f.path, []byte(f.text))
	})
	return slices.DeleteFunc(files, func(f *file) bool { return f.hash == "" }), ctx.Err()
}

func parallel(files []*file, do func(*file)) {
	var wg sync.WaitGroup
	next := make(chan *file)
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for f := range next {
				do(f)
			}
		})
	}
	for _, f := range files {
		next <- f
	}
	close(next)
	wg.Wait()
}

// findConsts joins the constants of files that were read now with the ones that
// are known from before.
func findConsts(ctx context.Context, tx pgx.Tx, repo int64, rules contract.Rules, files []*file) (contract.Consts, string, error) {
	var all []source.Const
	var same []string
	for _, f := range files {
		if !f.changed {
			same = append(same, f.path)
		} else if f.code != nil && !isTest(f.path) {
			f.consts = append(f.code.Consts(), rules.Shared(f.code)...)
			all = append(all, f.consts...)
		}
	}
	rows, err := tx.Query(ctx, `SELECT c.owner, c.name, c.value FROM const c JOIN file f ON f.id = c.file_id WHERE f.repo_id = $1 AND f.path = ANY($2)`, repo, same)
	if err != nil {
		return nil, "", err
	}
	old, err := pgx.CollectRows(rows, pgx.RowToStructByPos[source.Const])
	if err != nil {
		return nil, "", err
	}
	all = append(all, old...)
	slices.SortFunc(all, func(a, b source.Const) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Owner, b.Owner), strings.Compare(a.Value, b.Value))
	})
	out := contract.Consts{}
	h := sha256.New()
	for _, c := range all {
		out[c.Name] = append(out[c.Name], c)
		fmt.Fprintf(h, "%q %q %q\n", c.Owner, c.Name, c.Value)
	}
	return out, hex.EncodeToString(h.Sum(nil)[:16]), nil
}

var generated = regexp.MustCompile(`(?i)code generated by|@generated|auto-?generated|do not (?:edit|modify)`)

func isTest(p string) bool {
	low := strings.ToLower(p)
	base := path.Base(low)
	for _, d := range []string{"test", "tests", "__tests__", "testdata", "spec", "e2e", "cypress", "ui-tests"} {
		if strings.HasPrefix(low, d+"/") || strings.Contains(low, "/"+d+"/") {
			return true
		}
	}
	name := strings.TrimSuffix(base, path.Ext(base))
	return strings.HasPrefix(base, "test_") || strings.HasSuffix(name, "_test") || strings.HasSuffix(name, ".test") || strings.HasSuffix(name, ".spec") ||
		strings.HasSuffix(path.Base(p), "Test.java") || strings.HasSuffix(path.Base(p), "Tests.java") || strings.HasSuffix(path.Base(p), "Tests.cs")
}

func write(ctx context.Context, tx pgx.Tx, repo int64, files []*file, changed []string) error {
	new := map[string]bool{}
	for _, p := range changed {
		new[p] = true
	}
	files = slices.DeleteFunc(slices.Clone(files), func(f *file) bool { return !new[f.path] })
	var symbols int64
	for _, f := range files {
		if f.code != nil {
			symbols += int64(len(f.code.Symbols))
		}
	}
	// Numbers are taken in advance, so everything can be copied at once. Another
	// run must not take some in between. The lock is not kept until the end of the
	// transaction, as two of these could then wait for each other.
	next := func(table string, n int64) (first int64, err error) {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_lock(hashtext('crossripple numbers'))`); err != nil {
			return 0, err
		}
		defer func() {
			if _, bad := tx.Exec(ctx, `SELECT pg_advisory_unlock(hashtext('crossripple numbers'))`); err == nil {
				err = bad
			}
		}()
		err = tx.QueryRow(ctx, `SELECT setval(pg_get_serial_sequence($1, 'id'), nextval(pg_get_serial_sequence($1, 'id')) + $2) - $2`, table, n).Scan(&first)
		return first, err
	}
	fileID, err := next("file", int64(len(files)))
	if err != nil {
		return err
	}
	symbolID, err := next("symbol", symbols)
	if err != nil {
		return err
	}
	var fileRows, constRows, symbolRows, callRows, linkRows, mentionRows, pullRows, subjectRows, chunkRows [][]any
	for i, f := range files {
		id := fileID + int64(i)
		lang := ""
		first := symbolID
		byName := map[string]int64{}
		if f.code != nil {
			lang = f.code.Lang
			for _, c := range f.consts {
				constRows = append(constRows, []any{id, c.Owner, c.Name, c.Value})
			}
			for j, y := range f.code.Symbols {
				symbolRows = append(symbolRows, []any{symbolID + int64(j), id, repo, y.Kind, y.Name, y.Full, y.Signature, y.Start, y.End})
				if _, ok := byName[y.Full]; !ok {
					byName[y.Full] = symbolID + int64(j)
				}
			}
			symbolID += int64(len(f.code.Symbols))
			seen := map[string]bool{}
			for _, c := range f.code.Calls {
				key := fmt.Sprintf("%d %s %s", c.Symbol, c.Name, c.Receiver)
				if c.Symbol >= 0 && c.Name != "" && len(c.Name) < 200 && !seen[key] {
					seen[key] = true
					callRows = append(callRows, []any{id, first + int64(c.Symbol), c.Name, c.Receiver, c.Line})
				}
			}
		} else {
			lang = strings.TrimPrefix(strings.ToLower(path.Ext(f.path)), ".")
		}
		fileRows = append(fileRows, []any{id, repo, f.path, f.hash, lang, f.service, isTest(f.path) && !f.converted, f.doc, f.thread})
		if p := f.pull; p != nil {
			pullRows = append(pullRows, []any{id, repo, p.Commit, p.Number, p.Title, p.Status, append([]string{}, p.Files...)})
		}
		if t := f.about; t.Key != "" {
			subjectRows = append(subjectRows, []any{id, t.Key, t.Title, t.Status})
		}
		for _, l := range f.links {
			var sym *int64
			if v, ok := byName[l.Symbol]; ok {
				sym = &v
			}
			linkRows = append(linkRows, []any{id, repo, sym, l.Symbol, l.Kind, string(l.Role), l.Key, l.Method, l.Path, l.Host, l.Open, l.To, l.Line, l.Rule})
		}
		for _, m := range f.mentions {
			title := ""
			for _, c := range f.chunks {
				if c.Start <= m.Line && m.Line <= c.End {
					title = c.Title
					break
				}
			}
			mentionRows = append(mentionRows, []any{id, repo, m.Kind, m.Key, m.Method, m.Path, m.Line, title})
		}
		for _, c := range f.chunks {
			var sym *int64
			if c.Symbol >= 0 {
				v := first + int64(c.Symbol)
				sym = &v
			}
			seen := Seen(f.path, c.Title, c.Text)
			heading := c.Title
			if f.signed { // who wrote a comment is not what it is about
				heading = author.ReplaceAllString(heading, "")
			}
			chunkRows = append(chunkRows, []any{id, repo, sym, c.Title, c.Start, c.End, c.Text, sum(seen), !chunk.Noise(c.Text), f.doc, strings.Join(chunk.Words(f.path+" "+heading), " "), strings.Join(chunk.Words(c.Text), " ")})
		}
	}
	for _, t := range []struct {
		table   string
		columns []string
		rows    [][]any
	}{
		{"file", []string{"id", "repo_id", "path", "hash", "lang", "service", "test", "doc", "thread"}, fileRows},
		{"const", []string{"file_id", "owner", "name", "value"}, constRows},
		{"symbol", []string{"id", "file_id", "repo_id", "kind", "name", "full_name", "signature", "start_line", "end_line"}, symbolRows},
		{"call", []string{"file_id", "symbol_id", "name", "receiver", "line"}, callRows},
		{"link", []string{"file_id", "repo_id", "symbol_id", "symbol", "kind", "role", "key", "method", "path", "host", "open", "target", "line", "rule"}, linkRows},
		{"mention", []string{"file_id", "repo_id", "kind", "key", "method", "path", "line", "title"}, mentionRows},
		{"pull", []string{"file_id", "repo_id", "commit", "number", "title", "status", "paths"}, pullRows},
		{"subject", []string{"file_id", "key", "title", "status"}, subjectRows},
	} {
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{t.table}, t.columns, pgx.CopyFromRows(t.rows)); err != nil {
			return fmt.Errorf("%s: %w", t.table, err)
		}
	}
	// The names count more than the text.
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE new_chunk (file_id bigint, repo_id bigint, symbol_id bigint, title text, start_line int, end_line int, text text, hash text, embed boolean, doc boolean, names text, words text) ON COMMIT DROP`); err != nil {
		return err
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"new_chunk"}, []string{"file_id", "repo_id", "symbol_id", "title", "start_line", "end_line", "text", "hash", "embed", "doc", "names", "words"}, pgx.CopyFromRows(chunkRows)); err != nil {
		return fmt.Errorf("chunk: %w", err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO chunk (file_id, repo_id, symbol_id, title, start_line, end_line, text, hash, embed, doc, words)
		SELECT file_id, repo_id, symbol_id, title, start_line, end_line, text, hash, embed, doc, setweight(to_tsvector('english', names), 'A') || setweight(to_tsvector('english', words), 'C') FROM new_chunk`)
	if err == nil {
		_, err = tx.Exec(ctx, `DROP TABLE new_chunk`) // another run can be in the same transaction
	}
	return err
}

var author = regexp.MustCompile(` > [^>]*, \d{4}-\d\d-\d\d`)

// Seen is the text that a model gets for a piece of a file.
func Seen(path, title, text string) string {
	return path + "\n" + title + "\n" + text
}
