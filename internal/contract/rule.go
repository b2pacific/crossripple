package contract

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/b2pacific/crossripple/internal/source"
)

//go:embed rules/*.yaml
var builtin embed.FS

// A Rule describes how one library declares or calls something. See
// docs/rules.md.
type Rule struct {
	ID        string   `yaml:"id"`
	Languages []string `yaml:"languages"`
	// Needs lists texts of which one has to be in the file.
	Needs []string `yaml:"needs"`
	// Without lists texts that must not be in the file.
	Without []string `yaml:"without"`
	Kind    string   `yaml:"kind"`
	Role    Role     `yaml:"role"`

	// One of these says what to look for. The names can have a * in them.
	Annotation []string `yaml:"annotation"`
	Call       []string `yaml:"call"`
	// Literal are types of Go whose values say something, such as kafka.Message.
	Literal []string `yaml:"literal"`
	// Receiver is an expression for what stands before the name.
	Receiver string `yaml:"receiver"`

	// Path and Method say where to find these. Each entry is the number or the
	// name of an argument, or number.field for an object. The first that has a
	// value counts. Method can also be: name, receiver, path or =GET.
	Path   []string `yaml:"path"`
	Method []string `yaml:"method"`
	// Default is the path if there is none.
	Default *string `yaml:"default"`

	// Class is the annotation of a class that has the first part of the path.
	Class []string `yaml:"class"`
	// Inside and Outside are annotations that the nearest class must have, or must
	// not have.
	Inside  []string `yaml:"inside"`
	Outside []string `yaml:"outside"`
	// Service is the annotation of a class that names the service it calls.
	Service []string `yaml:"service"`
	// Group are the calls that make a router with a first part of the path, and
	// GroupPath the arguments that have it.
	Group     []string `yaml:"group"`
	GroupPath []string `yaml:"group_path"`
	// Base are the arguments that a client is made with and that have the address
	// for all of its calls.
	Base []string `yaml:"base"`
	// Beside are annotations of the same function that can have the path.
	Beside []string `yaml:"beside"`
	// Unless are annotations of the same function for which the rule is not used.
	Unless []string `yaml:"unless"`
	// Rooted says that a path that begins with / or ~/ does not get the one of
	// the class in front.
	Rooted bool `yaml:"rooted"`

	// Handler says that the last argument names the function that handles it.
	Handler bool `yaml:"handler"`

	receiver *regexp.Regexp
}

// Rules is a set of rules.
type Rules []*Rule

// Load reads the rules that come with the program, and those in a directory if
// it is not "".
func Load(dir string) (Rules, error) {
	sub, err := fs.Sub(builtin, "rules")
	if err != nil {
		return nil, err
	}
	out, err := read(sub)
	if err != nil || dir == "" {
		return out, err
	}
	more, err := read(os.DirFS(dir))
	if err != nil {
		return nil, err
	}
	for _, r := range more { // a rule with the same name replaces ours
		out = slices.DeleteFunc(out, func(x *Rule) bool { return x.ID == r.ID })
	}
	return append(out, more...), nil
}

func read(dir fs.FS) (Rules, error) {
	names, err := fs.Glob(dir, "*.yaml")
	if err != nil {
		return nil, err
	}
	var out Rules
	seen := map[string]bool{}
	for _, name := range names {
		b, err := fs.ReadFile(dir, name)
		if err != nil {
			return nil, err
		}
		d := yaml.NewDecoder(bytes.NewReader(b))
		d.KnownFields(true)
		for {
			var r Rule
			if err := d.Decode(&r); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			if err := r.check(); err != nil {
				return nil, fmt.Errorf("%s: rule %q: %w", name, r.ID, err)
			}
			if seen[r.ID] {
				return nil, fmt.Errorf("%s: there are two rules %q", name, r.ID)
			}
			seen[r.ID] = true
			out = append(out, &r)
		}
	}
	return out, nil
}

func (r *Rule) check() (err error) {
	switch {
	case r.ID == "":
		return errors.New("it needs an id")
	case r.Kind != HTTP && r.Kind != Topic:
		return errors.New("kind must be http or topic")
	case r.Role != Provides && r.Role != Uses:
		return errors.New("role must be provides or uses")
	case min(1, len(r.Annotation))+min(1, len(r.Call))+min(1, len(r.Literal)) != 1:
		return errors.New("it needs one of annotation, call and literal")
	case len(r.Path) == 0:
		return errors.New("it needs a path")
	}
	for _, l := range r.Languages {
		if !slices.Contains(source.Languages(), l) {
			return fmt.Errorf("there is no language %q", l)
		}
	}
	for _, p := range slices.Concat(r.Annotation, r.Call, r.Literal, r.Class, r.Group, r.Beside, r.Unless, r.Inside, r.Outside) {
		if _, err := path.Match(p, ""); err != nil {
			return fmt.Errorf("%q: %w", p, err)
		}
	}
	r.receiver, err = regexp.Compile(r.Receiver)
	return err
}

func matches(names []string, name string) bool {
	return slices.ContainsFunc(names, func(p string) bool {
		ok, _ := path.Match(p, name)
		return ok
	})
}

// pick finds the first argument that has a value. One whose value is known is
// better than a name that nothing is known about, such as the ctx in
// client.Get(ctx, "/orders").
func pick(a source.Args, where []string, resolve func(source.Value) source.Value) (source.Value, bool) {
	var name source.Value
	found := false
	for _, w := range where {
		first, field, nested := strings.Cut(w, ".")
		var v source.Value
		ok := false
		if i, err := strconv.Atoi(first); err == nil {
			if ok = i < len(a.List); ok {
				v = a.List[i]
			}
		} else {
			v, ok = a.Named[first]
		}
		if !ok {
			continue
		}
		if nested {
			if v.Field == nil {
				v = resolve(v)
			}
			if v, ok = v.Field[field]; !ok {
				continue
			}
		}
		if v = resolve(v); v.Known || v.List != nil || strings.Trim(v.Text, "{}") != "" {
			return v, true
		}
		if v.Ident != "" && !found {
			name, found = v, true
		}
	}
	return name, found
}
