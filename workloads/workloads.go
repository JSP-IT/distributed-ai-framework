// Package workloads has the definitions of the work that nodes may do. A definition is data: it names a handler that is
// compiled into the agent and fixes its inputs, defaults and limits. It can never contain code or a command.
//
// The controller signs each approved definition with Ed25519. An agent runs a task only when the signature is valid and
// the handler is one of its own.
package workloads

import (
	"bytes"
	"crypto/ed25519"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed definitions/*.json
var files embed.FS

// Text is a text in the two languages of the console.
type Text struct {
	EN string `json:"en"`
	FI string `json:"fi"`
}

// Definition describes one version of a workload.
type Definition struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Title       Text   `json:"title"`
	Description Text   `json:"description"`
	// Handler is the name and interface version of the code in the agent, for example text.summarize@1.
	Handler  string `json:"handler"`
	Category string `json:"category"`
	// Capability is what the work needs from an AI provider: generate, embed or nothing.
	Capability string `json:"capability,omitempty"`
	// CapabilityParam: the capability is needed only when this parameter is true.
	CapabilityParam string          `json:"capabilityParam,omitempty"`
	InputSchema     json.RawMessage `json:"inputSchema"`
	ParamsSchema    json.RawMessage `json:"paramsSchema"`
	OutputSchema    json.RawMessage `json:"outputSchema"`
	Defaults        map[string]any  `json:"defaults,omitempty"`
	// Locked parameters keep their default; a job cannot change them.
	Locked         []string `json:"locked,omitempty"`
	MemoryMB       int      `json:"memoryMb"`
	TimeoutSeconds int      `json:"timeoutSeconds"`
	MaxAttempts    int      `json:"maxAttempts"`
	Example        *Example `json:"example,omitempty"`
}

// Example shows how to use a definition.
type Example struct {
	Input  map[string]any `json:"input"`
	Params map[string]any `json:"params,omitempty"`
}

// Categories group the workloads; owners allow or refuse whole categories on a node.
var Categories = []string{"language", "documents", "embeddings", "combine"}

// ID is name@version.
func (d *Definition) ID() string { return d.Name + "@" + d.Version }

// NeededCapability returns what a task with these parameters needs from a provider.
func (d *Definition) NeededCapability(params map[string]any) string {
	if d.CapabilityParam != "" {
		if on, _ := params[d.CapabilityParam].(bool); !on {
			return ""
		}
	}
	return d.Capability
}

var builtin = sync.OnceValue(func() []*Definition {
	names, err := fs.Glob(files, "definitions/*.json")
	if err != nil {
		panic(err)
	}
	var out []*Definition
	for _, n := range names {
		raw, err := files.ReadFile(n)
		if err != nil {
			panic(err)
		}
		d, err := Parse(raw)
		if err != nil {
			panic(fmt.Sprintf("%s: %v", n, err))
		}
		out = append(out, d)
	}
	return out
})

// Builtin returns the definitions that come with this version. Do not change them.
func Builtin() []*Definition { return builtin() }

// ByHandler returns the built-in definition that shows how a handler is used, or nil.
func ByHandler(handler string) *Definition {
	for _, d := range Builtin() {
		if d.Handler == handler {
			return d
		}
	}
	return nil
}

// Handlers lists the handlers that this version knows, as handler -> category.
func Handlers() map[string]string {
	out := map[string]string{}
	for _, d := range Builtin() {
		out[d.Handler] = d.Category
	}
	return out
}

var (
	nameRe    = regexp.MustCompile(`^[a-z][a-z0-9]*([.-][a-z0-9]+){1,5}$`)
	versionRe = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$`)
)

// Parse reads and checks a definition. Unknown fields are refused.
func Parse(raw []byte) (*Definition, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var d Definition
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("definition: %w", err)
	}
	if dec.More() {
		return nil, errors.New("definition: more than one JSON document")
	}
	return &d, d.Check()
}

// Check tells whether the definition is complete and within bounds.
func (d *Definition) Check() error {
	switch {
	case len(d.Name) > 80 || !nameRe.MatchString(d.Name):
		return errors.New("name must look like area.action, in lower case")
	case !versionRe.MatchString(d.Version):
		return errors.New("version must look like 1.0.0")
	case d.Title.EN == "" || d.Title.FI == "" || len(d.Title.EN) > 200 || len(d.Title.FI) > 200:
		return errors.New("title needs a text in English and in Finnish")
	case d.Handler == "":
		return errors.New("handler is missing")
	case !slices.Contains(Categories, d.Category):
		return fmt.Errorf("category must be one of %s", strings.Join(Categories, ", "))
	case !slices.Contains([]string{"", "generate", "embed"}, d.Capability):
		return errors.New("capability must be generate, embed or empty")
	case d.MemoryMB < 16 || d.MemoryMB > 1<<20:
		return errors.New("memoryMb must be from 16 to 1048576")
	case d.TimeoutSeconds < 1 || d.TimeoutSeconds > 86400:
		return errors.New("timeoutSeconds must be from 1 to 86400")
	case d.MaxAttempts < 1 || d.MaxAttempts > 10:
		return errors.New("maxAttempts must be from 1 to 10")
	}
	for name, s := range map[string]json.RawMessage{"inputSchema": d.InputSchema, "paramsSchema": d.ParamsSchema, "outputSchema": d.OutputSchema} {
		if _, err := compile(s); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	for _, l := range d.Locked {
		if _, ok := d.Defaults[l]; !ok {
			return fmt.Errorf("locked parameter %q has no default", l)
		}
	}
	return nil
}

// MergeParams puts the job's parameters over the defaults and checks the result.
func (d *Definition) MergeParams(params map[string]any) (map[string]any, error) {
	out := maps.Clone(d.Defaults)
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range params {
		if slices.Contains(d.Locked, k) {
			return nil, fmt.Errorf("the parameter %q cannot be changed in %s", k, d.ID())
		}
		out[k] = v
	}
	// Go numbers and the like become plain JSON values before the check.
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return out, ValidateJSON(d.ParamsSchema, raw)
}

// The compiled schemas of the definitions are used for every task. The limit keeps schemas that come with single tasks
// from filling the memory.
var (
	compiled      sync.Map // schema text -> *jsonschema.Schema
	compiledCount atomic.Int32
)

const maxCompiled = 500

type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("references to other documents are not allowed: %s", url)
}

func compile(schema []byte) (*jsonschema.Schema, error) {
	if s, ok := compiled.Load(string(schema)); ok {
		return s.(*jsonschema.Schema), nil
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	if err := c.AddResource("mem:schema", doc); err != nil {
		return nil, err
	}
	s, err := c.Compile("mem:schema")
	if err != nil {
		return nil, err
	}
	if compiledCount.Add(1) <= maxCompiled {
		compiled.Store(string(schema), s)
	}
	return s, nil
}

// CheckSchema tells whether a JSON Schema can be used. References to other documents are refused.
func CheckSchema(schema []byte) error { _, err := compile(schema); return err }

// ValidateJSON checks a JSON document against a JSON Schema.
func ValidateJSON(schema, document []byte) error {
	s, err := compile(schema)
	if err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(document))
	if err != nil {
		return err
	}
	if err := s.Validate(doc); err != nil {
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			return errors.New(firstCause(ve))
		}
		return err
	}
	return nil
}

func firstCause(e *jsonschema.ValidationError) string {
	for len(e.Causes) > 0 {
		e = e.Causes[0]
	}
	msg := e.Error()
	// The first line names our in-memory schema, which tells the reader nothing.
	if i := strings.LastIndex(msg, "\n- "); i >= 0 {
		msg = msg[i+3:]
	}
	return msg
}

// --- Signatures ---------------------------------------------------------------------------------------------------

// The prefix keeps a signature for a definition from being valid for anything else.
const signaturePrefix = "daf-workload-definition-v1\n"

// Signed is a definition with its signature over the exact bytes.
type Signed struct {
	Definition []byte
	Signature  []byte
}

// Sign signs the definition.
func Sign(key ed25519.PrivateKey, d *Definition) (Signed, error) {
	if err := d.Check(); err != nil {
		return Signed{}, err
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return Signed{}, err
	}
	return Signed{raw, ed25519.Sign(key, append([]byte(signaturePrefix), raw...))}, nil
}

// Verify checks the signature first and reads the definition only after that.
func Verify(key ed25519.PublicKey, s Signed) (*Definition, error) {
	if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, append([]byte(signaturePrefix), s.Definition...), s.Signature) {
		return nil, errors.New("the signature of the workload definition is not valid")
	}
	return Parse(s.Definition)
}
