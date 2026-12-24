package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/driver"
)

const harnessUsage = `  gh-hyperion harness setup <name> [--dry-run] [--remove] [--from checkout]
      Makes the skills of a Hyperion checkout usable in every project on this machine in
      one harness: a link per skill in ~/.agents/skills (or AGENT_SKILLS_HOME), and what the
      harness's driver declares on top. Says which of hooks and agent definitions the harness
      gets. It never replaces a file or link it did not make: it refuses before changing
      anything. --dry-run lists what it would do; --remove undoes it, and keeps the shared
      links while another harness points at them. --from names the checkout, by default the
      one hyp runs from, else the one the working directory is in.`

const hypModule = "module github.com/tidefox/gh-hyperion"

func harnessCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "setup" {
		fmt.Fprintln(stderr, "usage:\n"+harnessUsage)
		return 2
	}
	fl := flag.NewFlagSet("harness setup", flag.ContinueOnError)
	fl.SetOutput(stderr)
	dry := fl.Bool("dry-run", false, "list what would be done")
	remove := fl.Bool("remove", false, "undo the setup")
	from := fl.String("from", "", "the Hyperion checkout that holds the skills")
	// The name may stand before the flags.
	var names []string
	for rest := args[1:]; ; rest = fl.Args()[1:] {
		if err := fl.Parse(rest); err != nil {
			return 2
		}
		if fl.NArg() == 0 {
			break
		}
		names = append(names, fl.Arg(0))
	}
	if len(names) != 1 {
		fmt.Fprintf(stderr, "name one harness: %s\n", strings.Join(driver.Names(), ", "))
		return 2
	}
	d, err := driver.Get(names[0])
	if err != nil {
		fmt.Fprintf(stderr, "%v; the harnesses are %s\n", err, strings.Join(driver.Names(), ", "))
		return 2
	}
	if err := harnessSetup(d, *from, *dry, *remove, stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	return 0
}

// skillLink is one link a setup makes.
type skillLink struct{ path, target string }

// ours reports whether the link is there as a setup makes it.
func (l skillLink) ours() bool {
	to, err := os.Readlink(l.path)
	return err == nil && to == l.target
}

// harnessStep is one change to make; say is its line of output, without the verb.
type harnessStep struct {
	verb, say string
	do        func() error // nil when there is nothing to change
}

func harnessSetup(d driver.Driver, from string, dry, remove bool, out io.Writer) error {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if !filepath.IsAbs(userHome) {
		return fmt.Errorf("HOME is not an absolute path: %q", userHome)
	}
	host := driver.SetupHost{Home: userHome, Getenv: os.Getenv}
	src, names, err := skillSource(from)
	if err != nil {
		return err
	}
	shared := host.SharedSkills()
	setup := d.Setup(host)
	sharedLink := func(n string) skillLink {
		return skillLink{filepath.Join(shared, n), filepath.Join(src, n)}
	}
	ownLink := func(dir, n string) skillLink {
		return skillLink{filepath.Join(dir, n), filepath.Join(shared, n)}
	}
	var own []skillLink
	if setup.SkillsDir != "" {
		for _, n := range names {
			own = append(own, ownLink(setup.SkillsDir, n))
		}
	}

	var steps []harnessStep
	var refused []error
	if !remove {
		links := []skillLink{}
		for _, n := range names {
			links = append(links, sharedLink(n))
		}
		for _, l := range append(links, own...) {
			s, err := linkStep(l)
			steps, refused = append(steps, s), append(refused, err)
		}
		if setup.SkillsList != "" {
			s, err := listStep(setup.SkillsList, shared, userHome, false)
			steps, refused = append(steps, s), append(refused, err)
		}
	} else {
		for _, l := range own {
			steps = append(steps, unlinkStep(l))
		}
		if setup.SkillsList != "" {
			s, err := listStep(setup.SkillsList, shared, userHome, true)
			steps, refused = append(steps, s), append(refused, err)
		}
		// The shared links stay while another harness visibly points at them. One that
		// reads the folder itself leaves no trace to see.
		var users []string
		for _, name := range driver.Names() {
			if name == d.Name() {
				continue
			}
			other, err := driver.Get(name)
			if err != nil {
				return err
			}
			o := other.Setup(host)
			used := o.SkillsDir != "" && slices.ContainsFunc(names, func(n string) bool { return ownLink(o.SkillsDir, n).ours() })
			if o.SkillsList != "" {
				listed, err := listed(o.SkillsList, shared, userHome)
				// A list that cannot be read may name the folder, so the links stay.
				used = used || listed || err != nil
			}
			if used {
				users = append(users, name)
			}
		}
		for _, n := range names {
			l := sharedLink(n)
			if len(users) > 0 && l.ours() {
				steps = append(steps, harnessStep{verb: "kept", say: l.path + " (used by " + strings.Join(users, ", ") + ")"})
				continue
			}
			steps = append(steps, unlinkStep(l))
		}
	}
	if err := errors.Join(refused...); err != nil {
		return err
	}

	would := map[string]string{"linked": "would link", "added": "would add", "removed": "would remove"}
	for _, s := range steps {
		verb := s.verb
		if s.do != nil {
			if dry {
				verb = would[verb]
			} else if err := s.do(); err != nil {
				return err
			}
		}
		fmt.Fprintf(out, "%-7s %s\n", verb, s.say)
	}
	fmt.Fprintf(out, "hooks:  %s\nagents: %s\n", setup.Hooks, setup.Agents)
	return nil
}

// skillSource is the skills folder of the checkout the links point into, and its skills.
func skillSource(from string) (string, []string, error) {
	if from == "" {
		var starts []string
		if exe, err := os.Executable(); err == nil {
			if real, err := filepath.EvalSymlinks(exe); err == nil {
				starts = append(starts, filepath.Dir(real))
			}
		}
		if wd, err := os.Getwd(); err == nil {
			starts = append(starts, wd)
		}
		for _, dir := range starts {
			if from = hypCheckout(dir); from != "" {
				break
			}
		}
		if from == "" {
			return "", nil, errors.New("no Hyperion checkout found: name one with --from")
		}
	}
	src, err := filepath.Abs(filepath.Join(from, ".agents", "skills"))
	if err != nil {
		return "", nil, err
	}
	if src, err = filepath.EvalSymlinks(src); err != nil {
		return "", nil, fmt.Errorf("no skills in %s: %w", from, err)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return "", nil, err
	}
	var names []string
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(src, e.Name(), "SKILL.md")); err == nil {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return "", nil, fmt.Errorf("no skills in %s", src)
	}
	return src, names, nil
}

// hypCheckout is the Hyperion checkout dir is in, or "". Another project's skills are never
// taken without --from.
func hypCheckout(dir string) string {
	for {
		b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if line, _, _ := strings.Cut(string(b), "\n"); err == nil && strings.TrimSpace(line) == hypModule {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func linkStep(l skillLink) (harnessStep, error) {
	say := l.path + " -> " + l.target
	fi, err := os.Lstat(l.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return harnessStep{"linked", say, func() error {
			if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
				return err
			}
			return os.Symlink(l.target, l.path)
		}}, nil
	case err != nil:
		return harnessStep{}, err
	case fi.Mode()&fs.ModeSymlink == 0:
		return harnessStep{}, fmt.Errorf("refuse  %s exists and is not a link; move it first", l.path)
	case !l.ours():
		to, _ := os.Readlink(l.path)
		return harnessStep{}, fmt.Errorf("refuse  %s links to %s, not %s; move it first", l.path, to, l.target)
	}
	return harnessStep{verb: "ok", say: say}, nil
}

// unlinkStep removes the link only when it is as a setup makes it.
func unlinkStep(l skillLink) harnessStep {
	if l.ours() {
		return harnessStep{"removed", l.path, func() error { return os.Remove(l.path) }}
	}
	if _, err := os.Lstat(l.path); err == nil {
		return harnessStep{verb: "kept", say: l.path + " (not a link this setup made)"}
	}
	return harnessStep{verb: "ok", say: l.path + " is not there"}
}

// readSkillsList reads a skills list; a file that is not there is an empty one.
func readSkillsList(path string) (doc map[string]any, entries []any, err error) {
	doc = map[string]any{}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		// A dangling link is someone's file, not an absent one.
		if _, lerr := os.Lstat(path); lerr != nil {
			return doc, nil, nil
		}
	}
	if err != nil {
		return nil, nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil || doc == nil || dec.Decode(new(any)) != io.EOF {
		return nil, nil, fmt.Errorf("refuse  %s is not one JSON object; fix it first", path)
	}
	if v, ok := doc["entries"]; ok {
		if entries, ok = v.([]any); !ok {
			return nil, nil, fmt.Errorf("refuse  %s: \"entries\" is not a list; fix it first", path)
		}
	}
	return doc, entries, nil
}

// entryNames reports whether a skills-list entry is for dir.
func entryNames(entry any, dir, userHome string) bool {
	m, _ := entry.(map[string]any)
	p, _ := m["path"].(string)
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		p = filepath.Join(userHome, rest)
	}
	return p == dir
}

func listed(path, dir, userHome string) (bool, error) {
	_, entries, err := readSkillsList(path)
	return slices.ContainsFunc(entries, func(e any) bool { return entryNames(e, dir, userHome) }), err
}

// listStep adds dir to the skills list, or takes out the entry a setup writes: one that holds
// the folder's path and nothing else. An entry written any other way is someone's own.
func listStep(path, dir, userHome string, remove bool) (harnessStep, error) {
	doc, entries, err := readSkillsList(path)
	if err != nil {
		return harnessStep{}, err
	}
	has := slices.ContainsFunc(entries, func(e any) bool { return entryNames(e, dir, userHome) })
	var verb, say string
	if remove {
		made := func(e any) bool {
			m, _ := e.(map[string]any)
			return len(m) == 1 && m["path"] == dir
		}
		if !slices.ContainsFunc(entries, made) {
			if has {
				return harnessStep{verb: "kept", say: path + " (its entry for " + dir + " is not one this setup made)"}, nil
			}
			return harnessStep{verb: "ok", say: path + " does not list " + dir}, nil
		}
		entries = slices.DeleteFunc(entries, made)
		verb, say = "removed", dir+" from "+path
	} else {
		if has {
			return harnessStep{verb: "ok", say: path + " lists " + dir}, nil
		}
		entries = append(entries, map[string]any{"path": dir})
		verb, say = "added", dir+" to "+path
	}
	if entries == nil {
		entries = []any{}
	}
	doc["entries"] = entries
	return harnessStep{verb, say, func() error {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(doc); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		// Written in place, so a link the user keeps it behind and its mode stay.
		return os.WriteFile(path, b.Bytes(), 0o644)
	}}, nil
}
