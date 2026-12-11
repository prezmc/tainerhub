package wire

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// RestrictedIncludes checks the files a power user's compose file pulls in
// with include: and extends: file:. Compose reads those while it loads the
// project, so they leave no trace in the resolved file CheckRestricted
// reads: the check sees their contents only as they were when it ran. If a
// container could change one between the check and `up` (or any later
// start), the stack would run something unchecked. So each must be one of
// the stack's own files, which CheckRestricted keeps out of every folder a
// container can write (pass reads on in RestrictedOptions.Reads for that).
//
// compose is the compose file; files are the stack's extra files by path
// (relative to its folder, with '/'). A relative include or extends path is
// resolved against the stack's folder in the compose file, and against the
// including file's folder in an included or extended file (what Compose
// v2/v5 does). reads are the other paths compose reads, relative to the
// stack's folder: the .env in an included file's folder, which compose
// loads for that file's variables.
func RestrictedIncludes(compose []byte, files map[string][]byte) (reads, problems []string) {
	w := includeWalk{files: files, seen: map[string]bool{}}
	w.file("compose.yaml", compose)
	sort.Strings(w.reads)
	return slices.Compact(w.reads), w.problems
}

type includeWalk struct {
	files    map[string][]byte
	seen     map[string]bool
	reads    []string
	problems []string
}

func (w *includeWalk) bad(format string, args ...any) {
	w.problems = append(w.problems, fmt.Sprintf(format, args...))
}

// file walks one compose file (rel is its path in the stack's folder).
func (w *includeWalk) file(rel string, content []byte) {
	if w.seen[rel] {
		return
	}
	w.seen[rel] = true
	base := path.Dir(rel)
	dec := yaml.NewDecoder(bytes.NewReader(content))
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			w.bad("%s isn't readable YAML: %v", rel, err)
			return
		}
		top := deref(&doc)
		if top.Kind == yaml.DocumentNode && len(top.Content) > 0 {
			top = deref(top.Content[0])
		}
		if top.Kind != yaml.MappingNode {
			continue // compose reports it
		}
		if inc := mapValue(top, "include"); inc != nil {
			w.include(rel, base, inc)
		}
		if svcs := mapValue(top, "services"); svcs != nil && svcs.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(svcs.Content); i += 2 {
				svc := deref(svcs.Content[i+1])
				ext := mapValue(svc, "extends")
				if ext == nil || ext.Kind != yaml.MappingNode {
					continue // `extends: name` is a service in the same file
				}
				if f := mapValue(ext, "file"); f != nil {
					where := fmt.Sprintf("%s: service %s: extends file", rel, svcs.Content[i].Value)
					if target, ok := w.target(where, base, f, false); ok {
						w.follow(target)
					}
				}
			}
		}
	}
}

func (w *includeWalk) include(rel, base string, inc *yaml.Node) {
	if inc.Kind != yaml.SequenceNode {
		w.bad("%s: include must be a list", rel)
		return
	}
	for _, item := range inc.Content {
		item = deref(item)
		where := rel + ": include"
		var paths, envs []*yaml.Node
		switch item.Kind {
		case yaml.ScalarNode:
			paths = []*yaml.Node{item}
		case yaml.MappingNode:
			for i := 0; i+1 < len(item.Content); i += 2 {
				k, v := item.Content[i].Value, deref(item.Content[i+1])
				switch k {
				case "path":
					paths = append(paths, listOf(v)...)
				case "env_file":
					envs = append(envs, listOf(v)...)
				case "project_directory":
					// It moves where the included file's relative paths
					// and .env are read from.
					w.bad("%s: project_directory isn't allowed", where)
				default:
					w.bad("%s: %s isn't allowed", where, k)
				}
			}
		default:
			w.bad("%s: an entry isn't readable", where)
			continue
		}
		for _, p := range paths {
			target, ok := w.target(where, base, p, false)
			if !ok {
				continue
			}
			if d := path.Dir(target); d != "." {
				w.reads = append(w.reads, d+"/.env")
			}
			w.follow(target)
		}
		for _, e := range envs {
			w.target(where+" env_file", base, e, true)
		}
	}
}

// target resolves a path a compose file names and checks it is one of the
// stack's own files (or the compose file or, with env, .env).
func (w *includeWalk) target(where, base string, n *yaml.Node, env bool) (string, bool) {
	n = deref(n)
	p := n.Value
	switch {
	case n.Kind != yaml.ScalarNode || p == "":
		w.bad("%s isn't a file name", where)
		return "", false
	case strings.Contains(p, "$"):
		w.bad("%s %s can't use variables", where, p)
		return "", false
	case path.IsAbs(p) || strings.Contains(p, "\\") || strings.Contains(p, "://"):
		w.bad("%s %s must be one of the stack's own files, by a path relative to its folder", where, p)
		return "", false
	}
	target := path.Clean(path.Join(base, p))
	if target == ".." || strings.HasPrefix(target, "../") {
		w.bad("%s %s is outside the stack's folder", where, p)
		return "", false
	}
	if _, ok := w.files[target]; ok || target == "compose.yaml" || (env && target == ".env") {
		return target, true
	}
	w.bad("%s %s isn't one of the stack's own files. Add it to the stack's files", where, p)
	return "", false
}

// follow walks an included or extended file.
func (w *includeWalk) follow(target string) {
	if target == "compose.yaml" {
		return // the compose file itself: already walked
	}
	w.file(target, w.files[target])
}

// deref follows YAML aliases.
func deref(n *yaml.Node) *yaml.Node {
	for i := 0; n != nil && n.Kind == yaml.AliasNode && i < 100; i++ {
		n = n.Alias
	}
	return n
}

// listOf is a scalar as a one-item list, or a sequence's items.
func listOf(n *yaml.Node) []*yaml.Node {
	if n.Kind == yaml.SequenceNode {
		return n.Content
	}
	return []*yaml.Node{n}
}

// mapValue is key's value in mapping m, following YAML merge keys (<<).
func mapValue(m *yaml.Node, key string) *yaml.Node {
	return mapValueDepth(deref(m), key, 0)
}

func mapValueDepth(m *yaml.Node, key string, depth int) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode || depth > 20 {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key && m.Content[i].Tag != "!!merge" {
			return deref(m.Content[i+1])
		}
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Tag != "!!merge" && m.Content[i].Value != "<<" {
			continue
		}
		v := deref(m.Content[i+1])
		merged := []*yaml.Node{v}
		if v.Kind == yaml.SequenceNode {
			merged = v.Content
		}
		for _, mm := range merged {
			if found := mapValueDepth(deref(mm), key, depth+1); found != nil {
				return found
			}
		}
	}
	return nil
}
