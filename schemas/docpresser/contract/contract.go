// Package contract identifies docpresser artifact contracts by id and exact
// digest, and resolves them against a fixed registry that fails closed.
//
// A contract is a named, revisioned unit: a set of embedded schema assets plus
// a semantic revision for behavior implemented in Go. Its id has the form
// docpresser.<component>/<revision>. Its digest is the SHA-256 of a manifest
// text that lists every asset in the contract's transitive $ref closure.
package contract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ManifestFormat is the fixed format and domain identifier on the first line
// of every contract manifest.
const ManifestFormat = "docpresser-contract-manifest/1"

// Error codes returned by identity checks and registry lookups.
const (
	CodeMalformed      = "contract_malformed"
	CodeMissing        = "contract_missing"
	CodeContradictory  = "contract_contradictory"
	CodeLegacyV0       = "contract_legacy_v0"
	CodeUnsupported    = "contract_unsupported"
	CodeDigestMismatch = "contract_digest_mismatch"
	CodeIncompatible   = "contract_incompatible"
)

// Error is a contract refusal with a stable code.
type Error struct {
	Code   string
	Detail string
}

func (e *Error) Error() string { return e.Code + ": " + e.Detail }

func refuse(code, format string, args ...any) error {
	return &Error{Code: code, Detail: fmt.Sprintf(format, args...)}
}

// ID names one revision of one contract component.
type ID struct {
	Component string
	Revision  int
}

var idPattern = regexp.MustCompile(`^docpresser\.([a-z][a-z0-9-]{0,62})/([1-9][0-9]{0,8})$`)

// ParseID parses docpresser.<component>/<revision>. The revision is a positive
// decimal integer without leading zeros.
func ParseID(s string) (ID, error) {
	m := idPattern.FindStringSubmatch(s)
	if m == nil {
		return ID{}, refuse(CodeMalformed, "contract id %q is not docpresser.<component>/<revision>", s)
	}
	rev, err := strconv.Atoi(m[2])
	if err != nil {
		return ID{}, refuse(CodeMalformed, "contract id %q has an invalid revision", s)
	}
	return ID{Component: m[1], Revision: rev}, nil
}

func (id ID) String() string {
	return "docpresser." + id.Component + "/" + strconv.Itoa(id.Revision)
}

func (id ID) valid() bool {
	parsed, err := ParseID(id.String())
	return err == nil && parsed == id
}

// Asset is one embedded file in a contract's asset set.
type Asset struct {
	Name string
	Data []byte
}

var assetComponent = regexp.MustCompile(`^[a-z0-9._-]+$`)

// validAssetName accepts relative ASCII paths of safe components: lowercase
// letters, digits, '.', '_' and '-', separated by '/', none of them '.' or '..'.
func validAssetName(name string) bool {
	if name == "" || len(name) > 255 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "." || part == ".." || !assetComponent.MatchString(part) {
			return false
		}
	}
	return true
}

// VectorsName is the manifest name under which a contract binds its
// normative semantic vectors.
const VectorsName = "semantics/normative.json"

// Manifest returns the exact manifest text for a contract:
//
//	docpresser-contract-manifest/1
//	component <component>/<revision>
//	<sha256 lowercase hex>  <asset name>   (one line per asset, sorted bytewise)
//
// Every line ends in LF, including the last. Asset names must be unique safe
// relative paths. A behavior-only contract has no asset lines.
func Manifest(id ID, assets []Asset) ([]byte, error) {
	return ManifestWithVectors(id, assets, "")
}

// ManifestWithVectors is Manifest with one more line when vectorsSHA256 is
// set: the digest of the contract's normative semantic vector file, under
// VectorsName, sorted with the asset lines. The vector file itself is not an
// asset; only its digest is bound.
func ManifestWithVectors(id ID, assets []Asset, vectorsSHA256 string) ([]byte, error) {
	if !id.valid() {
		return nil, refuse(CodeMalformed, "invalid contract id %+v", id)
	}
	type line struct{ name, sha string }
	lines := make([]line, 0, len(assets)+1)
	for _, a := range assets {
		if !validAssetName(a.Name) {
			return nil, refuse(CodeMalformed, "asset name %q is not a safe relative path", a.Name)
		}
		sum := sha256.Sum256(a.Data)
		lines = append(lines, line{a.Name, hex.EncodeToString(sum[:])})
	}
	if vectorsSHA256 != "" {
		if !digestPattern.MatchString(vectorsSHA256) {
			return nil, refuse(CodeMalformed, "semantic vectors digest %q is not lowercase hex SHA-256", vectorsSHA256)
		}
		lines = append(lines, line{VectorsName, vectorsSHA256})
	}
	sort.Slice(lines, func(i, j int) bool { return lines[i].name < lines[j].name })
	var buf bytes.Buffer
	buf.WriteString(ManifestFormat + "\n")
	buf.WriteString("component " + id.Component + "/" + strconv.Itoa(id.Revision) + "\n")
	for i, l := range lines {
		if i > 0 && lines[i-1].name == l.name {
			return nil, refuse(CodeMalformed, "asset name %q is repeated", l.name)
		}
		buf.WriteString(l.sha + "  " + l.name + "\n")
	}
	return buf.Bytes(), nil
}

// Digest returns the lowercase hex SHA-256 of the contract manifest.
func Digest(id ID, assets []Asset) (string, error) {
	return DigestWithVectors(id, assets, "")
}

// DigestWithVectors returns the lowercase hex SHA-256 of the contract
// manifest including its normative semantic vectors line, if any.
func DigestWithVectors(id ID, assets []Asset, vectorsSHA256 string) (string, error) {
	manifest, err := ManifestWithVectors(id, assets, vectorsSHA256)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(manifest)
	return hex.EncodeToString(sum[:]), nil
}

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Ref is the identity an artifact records for a contract it was written under.
type Ref struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}

// Check reports whether the reference is well formed (it does not consult a
// registry).
func (r Ref) Check() (ID, error) {
	id, err := ParseID(r.ID)
	if err != nil {
		return ID{}, err
	}
	if !digestPattern.MatchString(r.SHA256) {
		return ID{}, refuse(CodeMalformed, "contract %s digest is not 64 lowercase hex characters", r.ID)
	}
	return id, nil
}
