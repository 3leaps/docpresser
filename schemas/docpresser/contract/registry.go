package contract

import (
	"bytes"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v5"
)

// SchemaBaseURL is the prefix of every contract schema's $id:
// SchemaBaseURL + "<component>/<revision>/<asset name>".
const SchemaBaseURL = "https://schemas.3leaps.dev/docpresser/"

// Entry declares one supported contract revision.
type Entry struct {
	ID ID
	// SHA256 is the pinned contract digest. Registry construction recomputes it
	// from the embedded assets and refuses any difference.
	SHA256 string
	// Assets is the embedded tree and Dir the directory holding exactly this
	// contract's assets: every regular file under Dir is an asset, named by its
	// path relative to Dir. Embedded files cannot be symbolic links. A
	// behavior-only contract has no Dir and no Roots.
	Assets embed.FS
	Dir    string
	// Roots are the root schemas, relative to Dir.
	Roots []string
	// Reads lists the contracts an artifact of this contract may bind as
	// inputs. Anything else is incompatible.
	Reads []ID
	// VectorsSHA256 is the digest of the contract's normative semantic vector
	// file, for a contract whose behavior is encoded in Go. It is bound into
	// the contract digest as a manifest line under VectorsName; the vectors
	// themselves are not built in.
	VectorsSHA256 string
}

// Contract is a resolved, supported contract revision. Its identity and
// assets cannot be changed after registry construction.
type Contract struct {
	id            ID
	sha256        string
	vectorsSHA256 string
	assets        []Asset
	reads         map[ID]bool
	validators    map[string]*jsonschema.Schema
}

// ID returns the contract id.
func (c *Contract) ID() ID { return c.id }

// SHA256 returns the contract digest.
func (c *Contract) SHA256() string { return c.sha256 }

// VectorsSHA256 returns the digest of the contract's normative semantic
// vectors bound into its digest, or "" if it binds none.
func (c *Contract) VectorsSHA256() string { return c.vectorsSHA256 }

// Ref returns the identity an artifact written under this contract records.
func (c *Contract) Ref() Ref { return Ref{ID: c.id.String(), SHA256: c.sha256} }

// Assets returns a copy of the contract's assets.
func (c *Contract) Assets() []Asset {
	out := make([]Asset, len(c.assets))
	for i, a := range c.assets {
		out[i] = Asset{Name: a.Name, Data: append([]byte(nil), a.Data...)}
	}
	return out
}

// Validate checks a decoded JSON document (json.Number for numbers) against
// one of the contract's root schemas.
func (c *Contract) Validate(root string, doc any) error {
	v, ok := c.validators[root]
	if !ok {
		return fmt.Errorf("%s has no root schema %q", c.id, root)
	}
	return validate(v, doc)
}

// validate runs the schema validator and turns a panic inside it into an
// error, so no document can crash the coordinator through validation.
func validate(v *jsonschema.Schema, doc any) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("schema validator failed: %v", p)
		}
	}()
	return v.Validate(doc)
}

// Registry is the fixed list of supported contract revisions.
type Registry struct {
	byID map[string]*Contract
}

// NewRegistry builds a registry. For each entry it reads the asset
// directory, checks every asset against the closed schema subset, recomputes
// the digest and compares it with the pinned one, compiles the roots with all
// schema loading disabled, and requires the compiled schemas to reach exactly
// the contract's own assets.
func NewRegistry(entries ...Entry) (*Registry, error) {
	r := &Registry{byID: map[string]*Contract{}}
	for _, e := range entries {
		if !e.ID.valid() {
			return nil, refuse(CodeMalformed, "invalid contract id %+v", e.ID)
		}
		key := e.ID.String()
		if _, dup := r.byID[key]; dup {
			return nil, refuse(CodeMalformed, "contract %s is registered twice", key)
		}
		c, err := build(e)
		if err != nil {
			return nil, err
		}
		r.byID[key] = c
	}
	for key, c := range r.byID {
		for in := range c.reads {
			if _, ok := r.byID[in.String()]; !ok {
				return nil, refuse(CodeMalformed, "contract %s reads unregistered %s", key, in)
			}
		}
	}
	return r, nil
}

func build(e Entry) (*Contract, error) {
	assets, err := readAssets(e)
	if err != nil {
		return nil, err
	}
	digest, err := DigestWithVectors(e.ID, assets, e.VectorsSHA256)
	if err != nil {
		return nil, err
	}
	if digest != e.SHA256 {
		return nil, refuse(CodeDigestMismatch, "contract %s assets digest to %s, registry pins %s", e.ID, digest, e.SHA256)
	}
	c := &Contract{id: e.ID, sha256: digest, vectorsSHA256: e.VectorsSHA256, assets: assets, reads: map[ID]bool{}, validators: map[string]*jsonschema.Schema{}}
	for _, in := range e.Reads {
		c.reads[in] = true
	}
	if err := c.compile(e.Roots); err != nil {
		return nil, err
	}
	return c, nil
}

func readAssets(e Entry) ([]Asset, error) {
	if e.Dir == "" {
		if len(e.Roots) > 0 {
			return nil, refuse(CodeMalformed, "contract %s has roots but no asset directory", e.ID)
		}
		return nil, nil
	}
	var assets []Asset
	err := fs.WalkDir(e.Assets, e.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", p)
		}
		data, err := fs.ReadFile(e.Assets, p)
		if err != nil {
			return err
		}
		assets = append(assets, Asset{Name: strings.TrimPrefix(p, e.Dir+"/"), Data: data})
		return nil
	})
	if err != nil {
		return nil, refuse(CodeMalformed, "contract %s assets: %v", e.ID, err)
	}
	if len(assets) == 0 {
		return nil, refuse(CodeMalformed, "contract %s asset directory %s is empty", e.ID, e.Dir)
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Name < assets[j].Name })
	return assets, nil
}

func (c *Contract) base() string {
	return SchemaBaseURL + c.id.Component + "/" + strconv.Itoa(c.id.Revision) + "/"
}

func (c *Contract) compile(roots []string) error {
	if len(c.assets) > 0 && len(roots) == 0 {
		return refuse(CodeMalformed, "contract %s has assets but no root schema", c.id)
	}
	base := c.base()
	compiler := jsonschema.NewCompiler()
	compiler.Draft = jsonschema.Draft2020
	compiler.LoadURL = func(s string) (io.ReadCloser, error) {
		return nil, fmt.Errorf("contract %s: schema loading is disabled (%s)", c.id, s)
	}
	assetURL := map[string]string{}
	checked := map[string]map[string]bool{}
	policies := map[string]*assetPolicy{}
	for _, a := range c.assets {
		assetLoc := base + a.Name
		ap, err := checkAssetPolicy(a.Name, a.Data, assetLoc)
		if err != nil {
			return err
		}
		checked[assetLoc] = ap.checked
		policies[assetLoc] = ap
		if err := compiler.AddResource(assetLoc, bytes.NewReader(a.Data)); err != nil {
			return refuse(CodeMalformed, "contract %s asset %s: %v", c.id, a.Name, err)
		}
		assetURL[assetLoc] = a.Name
	}
	if err := checkRefs(c.id, policies, assetURL); err != nil {
		return err
	}
	reached := map[string]bool{}
	for _, root := range roots {
		if path.Clean(root) != root || assetURL[base+root] == "" {
			return refuse(CodeMalformed, "contract %s root %q is not one of its assets", c.id, root)
		}
		v, err := compiler.Compile(base + root)
		if err != nil {
			return refuse(CodeMalformed, "contract %s root %s: %v", c.id, root, err)
		}
		if err := walkCompiled(c.id, v, checked, reached); err != nil {
			return err
		}
		c.validators[root] = v
	}
	for loc, name := range assetURL {
		if !reached[loc] {
			return refuse(CodeMalformed, "contract %s asset %s is not reached from any root", c.id, name)
		}
	}
	return nil
}

var schemaPtrType = reflect.TypeOf((*jsonschema.Schema)(nil))

// walkCompiled visits every schema reachable from root through exported
// schema fields. Each must sit at a location the policy check validated as a
// schema in one of the contract's assets (so a $ref cannot turn data or an
// unchecked container into a schema), use draft 2020-12, and use no dynamic
// or recursive reference.
func walkCompiled(id ID, root *jsonschema.Schema, checked map[string]map[string]bool, reached map[string]bool) error {
	seen := map[*jsonschema.Schema]bool{}
	var visit func(s *jsonschema.Schema) error
	var visitValue func(v reflect.Value) error
	visit = func(s *jsonschema.Schema) error {
		if s == nil || seen[s] {
			return nil
		}
		seen[s] = true
		resource, fragment, _ := strings.Cut(s.Location, "#")
		locations, ok := checked[resource]
		if !ok {
			return refuse(CodeMalformed, "contract %s reaches schema %s outside its assets", id, s.Location)
		}
		pointer, err := compilerPointer(fragment)
		if err != nil || !locations[pointer] {
			return refuse(CodeMalformed, "contract %s uses %s as a schema, but that location was not checked as one", id, s.Location)
		}
		reached[resource] = true
		if s.Draft != jsonschema.Draft2020 {
			return refuse(CodeMalformed, "contract %s schema %s is not draft 2020-12", id, s.Location)
		}
		if s.DynamicRef != nil || s.RecursiveRef != nil || s.DynamicAnchor != "" || s.RecursiveAnchor {
			return refuse(CodeMalformed, "contract %s schema %s uses a dynamic or recursive reference", id, s.Location)
		}
		if len(s.Extensions) > 0 {
			return refuse(CodeMalformed, "contract %s schema %s uses extension keywords", id, s.Location)
		}
		return visitValue(reflect.ValueOf(s).Elem())
	}
	visitValue = func(v reflect.Value) error {
		switch v.Kind() {
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				if !v.Type().Field(i).IsExported() {
					continue
				}
				if err := visitValue(v.Field(i)); err != nil {
					return err
				}
			}
		case reflect.Pointer:
			if v.IsNil() {
				return nil
			}
			if v.Type() == schemaPtrType {
				return visit(v.Interface().(*jsonschema.Schema))
			}
		case reflect.Interface:
			if !v.IsNil() {
				return visitValue(v.Elem())
			}
		case reflect.Slice:
			for i := 0; i < v.Len(); i++ {
				if err := visitValue(v.Index(i)); err != nil {
					return err
				}
			}
		case reflect.Map:
			iter := v.MapRange()
			for iter.Next() {
				if err := visitValue(iter.Value()); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return visit(root)
}

// Resolve returns the supported contract a reference names. It fails closed:
// a malformed reference, an unknown id, or a known id with any other digest
// is refused.
func (r *Registry) Resolve(ref Ref) (*Contract, error) {
	if _, err := ref.Check(); err != nil {
		return nil, err
	}
	c, ok := r.byID[ref.ID]
	if !ok {
		return nil, refuse(CodeUnsupported, "contract %s is not supported by this build", ref.ID)
	}
	if c.sha256 != ref.SHA256 {
		return nil, refuse(CodeDigestMismatch, "contract %s digest %s does not match the supported %s", ref.ID, ref.SHA256, c.sha256)
	}
	return c, nil
}

// Lookup returns a registered contract by id, for writers stamping artifacts.
func (r *Registry) Lookup(id ID) (*Contract, error) {
	c, ok := r.byID[id.String()]
	if !ok {
		return nil, refuse(CodeUnsupported, "contract %s is not supported by this build", id)
	}
	return c, nil
}

// CheckReads refuses unless both contracts belong to this registry and the
// reader declares the input contract.
func (r *Registry) CheckReads(reader, input *Contract) error {
	if !r.owns(reader) || !r.owns(input) {
		return refuse(CodeUnsupported, "contract is not one of this registry's contracts")
	}
	if !reader.reads[input.id] {
		return refuse(CodeIncompatible, "contract %s does not read %s", reader.id, input.id)
	}
	return nil
}

func (r *Registry) owns(c *Contract) bool {
	return c != nil && r.byID[c.id.String()] == c
}

// compilerPointer converts a compiled schema's location fragment to the
// escaped JSON pointer the policy check records, decoding each token the way
// jsonschema v5 resolves pointers: split on '/', unescape "~1" and "~0", then
// percent-decode the token.
func compilerPointer(fragment string) (string, error) {
	if fragment == "" {
		return "", nil
	}
	if !strings.HasPrefix(fragment, "/") {
		return "", fmt.Errorf("fragment %q is not a JSON pointer", fragment)
	}
	var b strings.Builder
	for _, token := range strings.Split(fragment[1:], "/") {
		token = strings.ReplaceAll(token, "~1", "/")
		token = strings.ReplaceAll(token, "~0", "~")
		key, err := url.PathUnescape(token)
		if err != nil {
			return "", err
		}
		b.WriteString("/" + pointerToken(key))
	}
	return b.String(), nil
}

// Open identifies the contract a document records, resolves it, and requires
// it to be a revision of the given component, so a reader never accepts
// another kind of artifact that happens to carry a supported identity.
func (r *Registry) Open(doc []byte, component string) (*Contract, error) {
	ref, err := Identify(doc)
	if err != nil {
		return nil, err
	}
	c, err := r.Resolve(ref)
	if err != nil {
		return nil, err
	}
	if c.id.Component != component {
		return nil, refuse(CodeIncompatible, "artifact records %s; expected a docpresser.%s contract", c.id, component)
	}
	return c, nil
}

// ResolveInput resolves a contract reference that an artifact written under
// reader records for one of its inputs. The reference must be supported,
// name a revision of the given component, and be one reader may read.
func (r *Registry) ResolveInput(reader *Contract, ref Ref, component string) (*Contract, error) {
	c, err := r.Resolve(ref)
	if err != nil {
		return nil, err
	}
	if c.id.Component != component {
		return nil, refuse(CodeIncompatible, "%s records %s where a docpresser.%s contract belongs", reader.id, c.id, component)
	}
	if err := r.CheckReads(reader, c); err != nil {
		return nil, err
	}
	return c, nil
}
