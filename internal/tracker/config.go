// Copyright Contributors to the kubeadp project

package tracker

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"sigs.k8s.io/yaml"
)

// Config holds the tracker bridge configuration loaded from a YAML file.
type Config struct {
	Tracker           TrackerConfig `json:"tracker"`
	AllowedAuthors    []string      `json:"allowedAuthors"`
	Agents            []AgentConfig `json:"agents"`
	Labels            LabelsConfig  `json:"labels,omitempty"`
	WebhookSecretFile string        `json:"webhookSecretFile"`

	webhookSecret string
}

// TrackerConfig describes the external task tracker connection.
type TrackerConfig struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// AgentConfig maps a tracker bot user to a kubeadp Agent.
type AgentConfig struct {
	User      string `json:"user"`
	Namespace string `json:"namespace"`
	Agent     string `json:"agent"`
	Project   string `json:"project,omitempty"`
	Model     string `json:"model"`
	TokenFile string `json:"tokenFile"`

	token string
}

// LabelsConfig defines optional tracker label names written back on phase transitions.
type LabelsConfig struct {
	InProgress string `json:"inProgress,omitempty"`
	Review     string `json:"review,omitempty"`
	Failed     string `json:"failed,omitempty"`
}

// WebhookSecret returns the loaded webhook signing secret. It must never be logged.
func (c *Config) WebhookSecret() string {
	return c.webhookSecret
}

// Token returns the loaded API token for this agent's tracker user. It must never be logged.
func (a *AgentConfig) Token() string {
	return a.token
}

// LoadConfig strictly decodes, validates, and loads secret/token files for a Config file.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	return ParseConfig(data, true)
}

// ParseConfig strictly decodes YAML bytes into Config and validates it.
// When loadSecrets is true, webhookSecretFile and each agent's tokenFile are read.
func ParseConfig(data []byte, loadSecrets bool) (*Config, error) {
	var cfg Config
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if loadSecrets {
		if err := cfg.LoadSecrets(); err != nil {
			return nil, err
		}
	}
	return &cfg, nil
}

// Validate checks configuration fields without reading secret files from disk.
func (c *Config) Validate() error {
	trackerType := strings.ToLower(strings.TrimSpace(c.Tracker.Type))
	if trackerType != "vikunja" {
		return fmt.Errorf("tracker.type must be %q (got %q)", "vikunja", c.Tracker.Type)
	}
	c.Tracker.Type = trackerType

	rawURL := strings.TrimSpace(c.Tracker.URL)
	if rawURL == "" {
		return fmt.Errorf("tracker.url is required")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("tracker.url must be an absolute http or https URL (got %q)", c.Tracker.URL)
	}
	c.Tracker.URL = strings.TrimRight(rawURL, "/")

	if len(c.AllowedAuthors) == 0 {
		return fmt.Errorf("allowedAuthors must contain at least one username")
	}
	for i, author := range c.AllowedAuthors {
		trimmed := strings.TrimSpace(author)
		if trimmed == "" {
			return fmt.Errorf("allowedAuthors[%d] must not be empty", i)
		}
		c.AllowedAuthors[i] = trimmed
	}

	if len(c.Agents) == 0 {
		return fmt.Errorf("agents must contain at least one entry")
	}
	seenUsers := make(map[string]struct{}, len(c.Agents))
	for i := range c.Agents {
		a := &c.Agents[i]
		a.User = strings.TrimSpace(a.User)
		a.Namespace = strings.TrimSpace(a.Namespace)
		a.Agent = strings.TrimSpace(a.Agent)
		a.Project = strings.TrimSpace(a.Project)
		a.Model = strings.TrimSpace(a.Model)
		a.TokenFile = strings.TrimSpace(a.TokenFile)
		if a.Model == "" {
			return fmt.Errorf("agents[%d].model is required", i)
		}
		if a.User == "" {
			return fmt.Errorf("agents[%d].user is required", i)
		}
		if _, dup := seenUsers[a.User]; dup {
			return fmt.Errorf("agents[%d].user %q is duplicated", i, a.User)
		}
		seenUsers[a.User] = struct{}{}
		if a.Namespace == "" {
			return fmt.Errorf("agents[%d].namespace is required", i)
		}
		if a.Agent == "" {
			return fmt.Errorf("agents[%d].agent is required", i)
		}
		if a.TokenFile == "" {
			return fmt.Errorf("agents[%d].tokenFile is required", i)
		}
	}

	c.WebhookSecretFile = strings.TrimSpace(c.WebhookSecretFile)
	if c.WebhookSecretFile == "" {
		return fmt.Errorf("webhookSecretFile is required")
	}

	c.Labels.InProgress = strings.TrimSpace(c.Labels.InProgress)
	c.Labels.Review = strings.TrimSpace(c.Labels.Review)
	c.Labels.Failed = strings.TrimSpace(c.Labels.Failed)
	return nil
}

// LoadSecrets reads the webhook secret and each agent's API token from disk.
// Errors never include secret contents.
func (c *Config) LoadSecrets() error {
	secretBytes, err := os.ReadFile(c.WebhookSecretFile)
	if err != nil {
		return fmt.Errorf("read webhookSecretFile %q: %w", c.WebhookSecretFile, err)
	}
	secret := strings.TrimSpace(string(secretBytes))
	if secret == "" {
		return fmt.Errorf("webhookSecretFile %q is empty", c.WebhookSecretFile)
	}
	c.webhookSecret = secret

	for i := range c.Agents {
		tokBytes, err := os.ReadFile(c.Agents[i].TokenFile)
		if err != nil {
			return fmt.Errorf("read agents[%d].tokenFile %q: %w", i, c.Agents[i].TokenFile, err)
		}
		tok := strings.TrimSpace(string(tokBytes))
		if tok == "" {
			return fmt.Errorf("agents[%d].tokenFile %q is empty", i, c.Agents[i].TokenFile)
		}
		c.Agents[i].token = tok
	}
	return nil
}

// Namespaces returns the deduplicated list of configured agent namespaces.
func (c *Config) Namespaces() []string {
	seen := make(map[string]struct{}, len(c.Agents))
	out := make([]string, 0, len(c.Agents))
	for _, a := range c.Agents {
		if _, ok := seen[a.Namespace]; ok {
			continue
		}
		seen[a.Namespace] = struct{}{}
		out = append(out, a.Namespace)
	}
	return out
}

func (c *Config) isAllowedAuthor(user string) bool {
	for _, a := range c.AllowedAuthors {
		if a == user {
			return true
		}
	}
	return false
}

func (c *Config) isBotUser(user string) bool {
	for _, a := range c.Agents {
		if a.User == user {
			return true
		}
	}
	return false
}

func (c *Config) agentByUser(user string) (*AgentConfig, bool) {
	for i := range c.Agents {
		if c.Agents[i].User == user {
			return &c.Agents[i], true
		}
	}
	return nil, false
}

func (c *Config) agentByRef(namespace, agent string) (*AgentConfig, bool) {
	for i := range c.Agents {
		if c.Agents[i].Namespace == namespace && c.Agents[i].Agent == agent {
			return &c.Agents[i], true
		}
	}
	return nil, false
}

func (l LabelsConfig) all() []string {
	var out []string
	for _, v := range []string{l.InProgress, l.Review, l.Failed} {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (l LabelsConfig) forState(state string) (add string, remove []string) {
	switch state {
	case "Running":
		add = l.InProgress
	case "Completed":
		add = l.Review
	case "Failed", "Stalled":
		add = l.Failed
	}
	if add == "" {
		return "", nil
	}
	for _, other := range l.all() {
		if other != add {
			remove = append(remove, other)
		}
	}
	return add, remove
}
