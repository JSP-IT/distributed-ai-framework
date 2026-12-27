// Package config reads the agent's configuration file. The file belongs to the owner of the device.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/JSP-IT/distributed-ai-framework/adapters"
	"github.com/JSP-IT/distributed-ai-framework/agent/internal/limits"
	"github.com/JSP-IT/distributed-ai-framework/scheduler"
)

// Consent is the owner's permission. Without it the agent does nothing.
type Consent struct {
	Accepted bool   `yaml:"accepted"`
	By       string `yaml:"by"`
}

// Config is the whole file.
type Config struct {
	Controller string `yaml:"controller"` // host:port
	// ServerName is the name in the controller's certificate when it differs from the address.
	ServerName string            `yaml:"serverName"`
	Name       string            `yaml:"name"`
	Mode       string            `yaml:"mode"` // standard, lightweight, monitor
	DataDir    string            `yaml:"dataDir"`
	Labels     map[string]string `yaml:"labels"`
	Consent    Consent           `yaml:"consent"`
	Limits     limits.Limits     `yaml:"limits"`
	Providers  []adapters.Config `yaml:"providers"`
	// BatteryFile has the output of another program that measures the battery, as JSON: {"percent": 80, "status": "Discharging"}.
	BatteryFile string `yaml:"batteryFile"`
	// RequireNetworkIsolation refuses all tasks when the system cannot cut them off from the network.
	RequireNetworkIsolation bool `yaml:"requireNetworkIsolation"`
}

// DefaultPath is where the file is on this operating system.
func DefaultPath() string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(programData(), "daf-agent", "agent.yaml")
	case "darwin":
		return "/usr/local/etc/daf-agent/agent.yaml"
	}
	return "/etc/daf-agent/agent.yaml"
}

func programData() string {
	if d := os.Getenv("ProgramData"); d != "" {
		return d
	}
	return `C:\ProgramData`
}

func defaultData() string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(programData(), "daf-agent", "data")
	case "darwin":
		return "/usr/local/var/daf-agent"
	}
	return "/var/lib/daf-agent"
}

var nameRe = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,62}$`)

// defaultName makes a valid name from any host name, for an owner who has not chosen one.
func defaultName(host string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || strings.ContainsRune(" ._-", r) {
			return r
		}
		return '-'
	}, host)
	clean = strings.TrimLeft(clean, " ._-")
	if r := []rune(clean); len(r) > 63 {
		clean = string(r[:63])
	}
	if clean = strings.TrimRight(clean, " ._-"); clean == "" {
		return "computer"
	}
	return clean
}

var (
	wrongKind  = regexp.MustCompile(`(?s)^line (\d+): cannot unmarshal (!!\w+)\b.* into (\S+)$`)
	wrongField = regexp.MustCompile(`(?s)^line (\d+): field (.*) (not found|already set) in type \S+$`)
	lineNumber = regexp.MustCompile(`line (\d+)`)
	plainWord  = regexp.MustCompile(`^[A-Za-z]{1,40}$`)
)

// withoutValues tells where a mistake is without repeating what the file says there: it could be a key in a wrong place.
func withoutValues(err error) error {
	somewhere := func(text string) string {
		if m := lineNumber.FindStringSubmatch(text); m != nil {
			return "line " + m[1] + ": this cannot be used here"
		}
		return "the file is not valid YAML"
	}
	var wrong *yaml.TypeError
	if !errors.As(err, &wrong) {
		if strings.Contains(err.Error(), "anchor") { // the only syntax errors that repeat a part of the file
			return errors.New(somewhere(err.Error()))
		}
		return err
	}
	var all []string
	for _, text := range wrong.Errors {
		if m := wrongKind.FindStringSubmatch(text); m != nil {
			text = fmt.Sprintf("line %s: %s cannot be used as %s", m[1], m[2], m[3])
		} else if m := wrongField.FindStringSubmatch(text); m != nil && plainWord.MatchString(m[2]) {
			text = fmt.Sprintf("line %s: the field %s is %s", m[1], m[2], map[string]string{"not found": "unknown", "already set": "there twice"}[m[3]])
		} else {
			text = somewhere(text)
		}
		all = append(all, text)
	}
	return errors.New(strings.Join(all, "; "))
}

// Load reads and checks the file. A few environment variables replace values, for containers.
func Load(path string, env func(string) string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if err := d.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", path, withoutValues(err))
	}
	for name, field := range map[string]*string{"DAF_CONTROLLER": &c.Controller, "DAF_NODE_NAME": &c.Name, "DAF_DATA_DIR": &c.DataDir} {
		if v := env(name); v != "" {
			*field = v
		}
	}
	if c.Name == "" {
		host, _ := os.Hostname()
		c.Name = defaultName(host)
	}
	if c.DataDir == "" {
		c.DataDir = defaultData()
	}
	if c.Mode == "" {
		c.Mode = "standard"
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func (c *Config) check() error {
	host, _, ok := strings.Cut(c.Controller, ":")
	switch {
	case !ok || host == "":
		return errors.New("controller must be an address such as controller.example.com:8521")
	case !nameRe.MatchString(c.Name):
		return errors.New("name can have letters, numbers, spaces, dots and lines")
	case c.Mode != "standard" && c.Mode != "lightweight" && c.Mode != "monitor":
		return errors.New("mode must be standard, lightweight or monitor")
	}
	if err := c.Limits.Check(); err != nil {
		return err
	}
	ids := map[string]bool{}
	for i := range c.Providers {
		p := &c.Providers[i]
		if ids[p.ID] {
			return fmt.Errorf("two providers have the id %q", p.ID)
		}
		ids[p.ID] = true
		if p.MaxClassification == "" {
			p.MaxClassification = "restricted" // the node's own limit still counts
			if p.External {
				p.MaxClassification = "public"
			}
		}
		if !scheduler.ValidClassification(p.MaxClassification) {
			return fmt.Errorf("provider %s: unknown classification %q", p.ID, p.MaxClassification)
		}
		if _, err := adapters.New(*p, nil); err != nil {
			return err
		}
	}
	return nil
}

// CheckConsent tells whether the owner has agreed.
func (c *Config) CheckConsent() error {
	if !c.Consent.Accepted || strings.TrimSpace(c.Consent.By) == "" {
		return errors.New("the owner of this device has not agreed yet: set consent.accepted to true and consent.by to a name in the configuration file")
	}
	return nil
}
