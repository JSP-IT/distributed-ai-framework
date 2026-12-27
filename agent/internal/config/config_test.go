package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func load(t *testing.T, text string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path, func(string) string { return "" })
}

const good = "controller: controller.example.com:8521\nname: test\nconsent: {accepted: true, by: Owner}\n"

func TestTheDefaultsAreCareful(t *testing.T) {
	c, err := load(t, good+`providers:
  - {id: near, type: ollama, url: "http://127.0.0.1:11434"}
  - {id: far, type: openai, url: "https://api.example.com/v1", external: true}
`)
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != "standard" || c.DataDir == "" || c.Limits.AllowGPU || c.Limits.AllowOnBattery {
		t.Fatalf("%+v", c)
	}
	if c.Providers[0].MaxClassification != "restricted" || c.Providers[1].MaxClassification != "public" {
		t.Fatalf("only public data may go outside by default: %+v", c.Providers)
	}
}

func TestMistakesAreRefused(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"misspelled limit":   {good + "limits: {maxCpuPercnt: 10}\n", "maxCpuPercnt"},
		"no port":            {"controller: controller.example.com\nname: a\n", "address"},
		"unknown mode":       {good + "mode: turbo\n", "mode"},
		"limit too high":     {good + "limits: {maxCpuPercent: 300}\n", "maxCpuPercent"},
		"same provider":      {good + "providers: [{id: a, type: mock}, {id: a, type: mock}]\n", "two providers"},
		"unknown provider":   {good + "providers: [{id: a, type: magic, url: \"http://127.0.0.1:1\"}]\n", "magic"},
		"unknown data class": {good + "providers: [{id: a, type: mock, maxClassification: secret}]\n", "secret"},
	} {
		if _, err := load(t, tc.text); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNothingHappensWithoutTheOwnersConsent(t *testing.T) {
	for _, consent := range []string{"", "consent: {accepted: false, by: Owner}\n", "consent: {accepted: true, by: \" \"}\n"} {
		c, err := load(t, "controller: controller.example.com:8521\nname: test\n"+consent)
		if err != nil {
			t.Fatal(err)
		}
		if c.CheckConsent() == nil {
			t.Errorf("%q was taken as consent", consent)
		}
	}
	if c, err := load(t, good); err != nil || c.CheckConsent() != nil {
		t.Fatal(err)
	}
}

// The files that the documentation tells people to copy must stay valid.
func TestTheExamplesAreValid(t *testing.T) {
	files, _ := filepath.Glob("../../../deployment/raspberry-pi/*.yaml")
	files = append(files, "../../cmd/daf-agent/agent.example.yaml", "../../../deployment/demo/worker.yaml")
	if len(files) < 6 {
		t.Fatal(files)
	}
	for _, f := range files {
		c, err := Load(f, func(string) string { return "" })
		if err != nil {
			t.Error(err)
		} else if c.CheckConsent() == nil && !strings.Contains(f, "demo") {
			t.Errorf("%s accepts the consent in the owner's place", f)
		}
	}
}
