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

// Computers have all kinds of names. Whatever the system says, an agent without a chosen name must start.
func TestAnyHostNameGivesAValidName(t *testing.T) {
	long := strings.Repeat("sat12-bq145_0c8f-", 6) + "ABCDEF.local"
	for host, want := range map[string]string{
		"":                             "computer",
		"...":                          "computer",
		"\U0001F4BB":                   "computer",
		"\xff\xfe":                     "computer",
		"office-pc":                    "office-pc",
		"Office PC.example.com":        "Office PC.example.com",
		"-mac_mini-":                   "mac_mini",
		"Aino’s MacBook Pro.local":     "Aino-s MacBook Pro.local",
		"työhuone":                     "työhuone",
		"a/b\\c\nd":                    "a-b-c-d",
		long:                           long[:62], // no line at the end
		strings.Repeat("ä", 80):        strings.Repeat("ä", 63),
		strings.Repeat("a", 62) + "-b": strings.Repeat("a", 62),
	} {
		if got := defaultName(host); got != want || !nameRe.MatchString(got) {
			t.Errorf("%q gave %q, not %q", host, got, want)
		}
	}
	// This computer's own name, through the whole file.
	c, err := load(t, "controller: controller.example.com:8521\n")
	if err != nil || !nameRe.MatchString(c.Name) {
		t.Fatal(c, err)
	}
	// What the owner has written is not changed silently.
	for _, name := range []string{"-mac", "a/b", strings.Repeat("a", 64)} {
		if _, err := load(t, "controller: controller.example.com:8521\nname: "+name+"\n"); err == nil || !strings.Contains(err.Error(), "name can have") {
			t.Errorf("%q: %v", name, err)
		}
	}
}

// Somebody may write a key where it does not belong. The error must not show it: it goes to the terminal and the log.
func TestMistakesDoNotShowKeys(t *testing.T) {
	const key = "hidden-hidden-hidden"
	provider := func(more string) string { return good + "providers: [{id: a, type: openai, " + more + "}]\n" }
	for name, text := range map[string]string{
		"key as a file":      provider(`url: "https://api.example.com", external: true, apiKeyFile: ` + key),
		"key as a variable":  provider(`url: "https://api.example.com", external: true, apiKeyEnv: ` + key),
		"key as a field":     provider(`apiKey: ` + key),
		"key as a name":      provider(key + `: x`),
		"key twice":          provider(key + `: x, ` + key + `: y`),
		"key in the address": provider(`url: "https://` + key + `@api.example.com"`),
		"key in the query":   provider(`url: "https://api.example.com/?key=` + key + `"`),
		"key in a bad url":   provider(`url: "https://api.example.com:` + key + `"`),
		"key as a number":    good + "limits: {maxCpuPercent: " + key + "}\n",
		"key as a list":      good + "limits: " + key + "\n",
		"key with quotes":    good + "limits: {maxCpuPercent: \"" + key + "` into x\\n" + key + "\"}\n",
		"key as an anchor":   good + "labels: *" + key + "\n",
		"key as the mode":    good + "mode: " + key + "\n",
		"broken file":        good + "labels: {a: " + key + "\n",
	} {
		_, err := load(t, text)
		if err == nil {
			t.Errorf("%s: no error", name)
		} else if strings.Contains(err.Error(), "hidden") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := load(t, good+"limits:\n  maxCpuPercent: many\n"); err == nil || !strings.Contains(err.Error(), "line 5: !!str cannot be used as int") {
		t.Errorf("the place of the mistake is needed: %v", err)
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
