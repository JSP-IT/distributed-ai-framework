package workloads

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
)

func TestSignatures(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	d := Builtin()[0]
	s, err := Sign(key, d)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Verify(pub, s); err != nil || got.ID() != d.ID() {
		t.Fatal(got, err)
	}
	changed := s
	changed.Definition = []byte(strings.Replace(string(s.Definition), `"maxAttempts":3`, `"maxAttempts":9`, 1))
	if string(changed.Definition) == string(s.Definition) {
		t.Fatal("the test did not change anything")
	}
	if _, err := Verify(pub, changed); err == nil {
		t.Fatal("a changed definition must be refused")
	}
	other, _, _ := ed25519.GenerateKey(nil)
	if _, err := Verify(other, s); err == nil {
		t.Fatal("another key must be refused")
	}
	if _, err := Verify(nil, s); err == nil {
		t.Fatal("no key must be refused")
	}
	// A signature over the bare JSON, without our prefix, is for something else.
	bare := Signed{s.Definition, ed25519.Sign(key, s.Definition)}
	if _, err := Verify(pub, bare); err == nil {
		t.Fatal("the prefix must count")
	}
}

func TestDefinitionsAreChecked(t *testing.T) {
	raw, _ := json.Marshal(Builtin()[0])
	bad := map[string][2]string{
		"unknown field":     {`"name":`, `"command":"sh","name":`},
		"bad version":       {`"version":"1.0.0"`, `"version":"1.0"`},
		"bad category":      {`"category":"`, `"category":"x`},
		"schema is broken":  {`"inputSchema":{"type":"object"`, `"inputSchema":{"type":"nonsense"`},
		"remote schema ref": {`"inputSchema":{"type":"object"`, `"inputSchema":{"$ref":"http://example.com/x","type":"object"`},
		"no memory":         {`"memoryMb":`, `"memoryMb":0,"x":`},
	}
	for name, r := range bad {
		t.Run(name, func(t *testing.T) {
			// Schemas keep the order of the file, so look for the opening only.
			text := strings.Join(strings.Fields(string(raw)), " ")
			changed := strings.Replace(text, r[0], r[1], 1)
			if changed == text {
				t.Fatalf("nothing to replace in %s", text[:300])
			}
			if _, err := Parse([]byte(changed)); err == nil {
				t.Fatal("must be refused")
			}
		})
	}
}

func TestParams(t *testing.T) {
	d := *ByHandler("text.summarize@1")
	got, err := d.MergeParams(map[string]any{"language": "Finnish"})
	if err != nil || got["maxSentences"] == nil || got["language"] != "Finnish" {
		t.Fatal(got, err)
	}
	if _, err := d.MergeParams(map[string]any{"maxSentences": 1000}); err == nil || !strings.Contains(err.Error(), "maxSentences") {
		t.Fatalf("the message must name the parameter: %v", err)
	}
	d.Locked = []string{"maxSentences"}
	if _, err := d.MergeParams(map[string]any{"maxSentences": 2}); err == nil {
		t.Fatal("a locked parameter must be refused")
	}
}

func TestCapabilityFollowsTheParameter(t *testing.T) {
	d := ByHandler("rag.prepare@1")
	if d.NeededCapability(map[string]any{"embed": false}) != "" || d.NeededCapability(map[string]any{"embed": true}) != "embed" {
		t.Fatal("rag.prepare needs a model only for embeddings")
	}
}
