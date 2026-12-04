package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"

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
	// FS holds the contract's assets; Roots are its root schemas. A
	// behavior-only contract has no roots.
	FS    fs.FS
	Roots []string
	// Reads lists the contracts an artifact of this contract may bind as
	// inputs. Anything else is incompatible.
	Reads []ID
}

// Contract is a resolved, supported contract revision.
type Contract struct {
	ID         ID
	SHA256     string
	Assets     []Asset
	reads      map[ID]bool
	validators map[string]*jsonschema.Schema
}

// Ref returns the identity an artifact written under this contract records.
func (c *Contract) Ref() Ref { return Ref{ID: c.ID.String(), SHA256: c.SHA256} }

// Validate checks a document against one of the contract's root schemas.
func (c *Contract) Validate(root string, doc any) error {
	v, ok := c.validators[root]
	if !ok {
		return fmt.Errorf("%s has no root schema %q", c.ID, root)
	}
	return v.Validate(doc)
}

// Registry is the fixed list of supported contract revisions.
type Registry struct {
	byID map[string]*Contract
}

// NewRegistry builds a registry, recomputing every digest from the embedded
// assets and compiling every root schema with remote and file loading
// disabled.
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
		var assets []Asset
		if len(e.Roots) > 0 {
			if e.FS == nil {
				return nil, refuse(CodeMalformed, "contract %s has roots but no assets", key)
			}
			var err error
			if assets, err = RefClosure(e.FS, e.Roots); err != nil {
				return nil, err
			}
		}
		digest, err := Digest(e.ID, assets)
		if err != nil {
			return nil, err
		}
		if digest != e.SHA256 {
			return nil, refuse(CodeDigestMismatch, "contract %s assets digest to %s, registry pins %s", key, digest, e.SHA256)
		}
		c := &Contract{ID: e.ID, SHA256: digest, Assets: assets, reads: map[ID]bool{}, validators: map[string]*jsonschema.Schema{}}
		if err := c.compile(e.Roots); err != nil {
			return nil, err
		}
		for _, in := range e.Reads {
			c.reads[in] = true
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

func (c *Contract) compile(roots []string) error {
	base := SchemaBaseURL + c.ID.Component + "/" + fmt.Sprint(c.ID.Revision) + "/"
	compiler := jsonschema.NewCompiler()
	compiler.Draft = jsonschema.Draft2020
	compiler.LoadURL = func(s string) (io.ReadCloser, error) {
		return nil, fmt.Errorf("contract %s: schema loading is disabled (%s)", c.ID, s)
	}
	for _, a := range c.Assets {
		var head struct {
			ID string `json:"$id"`
		}
		if err := json.Unmarshal(a.Data, &head); err != nil {
			return refuse(CodeMalformed, "contract %s asset %s: %v", c.ID, a.Name, err)
		}
		if head.ID != base+a.Name {
			return refuse(CodeMalformed, "contract %s asset %s has $id %q, want %q", c.ID, a.Name, head.ID, base+a.Name)
		}
		if err := compiler.AddResource(base+a.Name, bytes.NewReader(a.Data)); err != nil {
			return refuse(CodeMalformed, "contract %s asset %s: %v", c.ID, a.Name, err)
		}
	}
	for _, root := range roots {
		v, err := compiler.Compile(base + root)
		if err != nil {
			return refuse(CodeMalformed, "contract %s root %s: %v", c.ID, root, err)
		}
		c.validators[root] = v
	}
	return nil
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
	if c.SHA256 != ref.SHA256 {
		return nil, refuse(CodeDigestMismatch, "contract %s digest %s does not match the supported %s", ref.ID, ref.SHA256, c.SHA256)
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

// CheckReads refuses an input contract the reader contract does not declare.
func (r *Registry) CheckReads(reader, input *Contract) error {
	if !reader.reads[input.ID] {
		return refuse(CodeIncompatible, "contract %s does not read %s", reader.ID, input.ID)
	}
	return nil
}
