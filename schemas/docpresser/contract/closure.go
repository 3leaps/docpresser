package contract

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// RefClosure returns the roots and every asset they reference through $ref,
// transitively, read from fsys. Only relative file references within fsys are
// followed; a fragment-only reference ("#/...") stays in its file. A
// reference with a scheme, an absolute path, or a path that leaves fsys is an
// error: contract assets are never fetched or read from outside the embedded
// set.
func RefClosure(fsys fs.FS, roots []string) ([]Asset, error) {
	seen := map[string][]byte{}
	queue := append([]string(nil), roots...)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if _, ok := seen[name]; ok {
			continue
		}
		if !validAssetName(name) {
			return nil, refuse(CodeMalformed, "asset name %q is not a safe relative path", name)
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, refuse(CodeMalformed, "read asset %q: %v", name, err)
		}
		seen[name] = data
		refs, err := collectRefs(data)
		if err != nil {
			return nil, refuse(CodeMalformed, "asset %q: %v", name, err)
		}
		for _, ref := range refs {
			target, err := resolveRef(name, ref)
			if err != nil {
				return nil, err
			}
			if target != "" {
				queue = append(queue, target)
			}
		}
	}
	assets := make([]Asset, 0, len(seen))
	for name, data := range seen {
		assets = append(assets, Asset{Name: name, Data: data})
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Name < assets[j].Name })
	return assets, nil
}

// resolveRef maps a $ref in file `from` to the asset it names, or "" for a
// fragment-only reference.
func resolveRef(from, ref string) (string, error) {
	file, _, _ := strings.Cut(ref, "#")
	if file == "" {
		return "", nil
	}
	if strings.Contains(file, ":") || strings.HasPrefix(file, "/") || strings.Contains(file, "\\") {
		return "", refuse(CodeMalformed, "asset %q: $ref %q is not a relative file reference", from, ref)
	}
	target := path.Clean(path.Join(path.Dir(from), file))
	if target == "." || strings.HasPrefix(target, "../") || target == ".." || !validAssetName(target) {
		return "", refuse(CodeMalformed, "asset %q: $ref %q leaves the contract assets", from, ref)
	}
	return target, nil
}

// collectRefs returns every "$ref" string value in a JSON document.
func collectRefs(data []byte) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	var refs []string
	var walk func(v any) error
	walk = func(v any) error {
		switch t := v.(type) {
		case map[string]any:
			for k, child := range t {
				if k == "$ref" {
					s, ok := child.(string)
					if !ok {
						return refuse(CodeMalformed, "$ref is not a string")
					}
					refs = append(refs, s)
					continue
				}
				if err := walk(child); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range t {
				if err := walk(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(doc); err != nil {
		return nil, err
	}
	sort.Strings(refs)
	return refs, nil
}
