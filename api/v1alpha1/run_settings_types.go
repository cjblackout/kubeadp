// Copyright Contributors to the kubeadp project

package v1alpha1

// RunSettingOrigin identifies the layer that supplied an effective run setting.
// Precedence order everywhere: job/session > project > agent > config.
type RunSettingOrigin string

const (
	RunSettingOriginJob     RunSettingOrigin = "job"
	RunSettingOriginSession RunSettingOrigin = "session"
	RunSettingOriginProject RunSettingOrigin = "project"
	RunSettingOriginAgent   RunSettingOrigin = "agent"
	RunSettingOriginConfig  RunSettingOrigin = "config"
)

// RunSettingEntry records the name and winning origin of one merged list entry.
type RunSettingEntry struct {
	// Name is the entry identifier (credential, context, skill, or MCP server name).
	Name string `json:"name"`
	// Origin is the layer that supplied the winning entry.
	Origin RunSettingOrigin `json:"origin"`
}

// RunEffectiveSettings reports the effective resolved settings and their origins
// for a single Job or AgentSession. Secret values are never stored here.
type RunEffectiveSettings struct {
	// GrantsOrigin reports which layer supplied the effective sandbox grants, if any.
	// +optional
	GrantsOrigin RunSettingOrigin `json:"grantsOrigin,omitempty"`
	// Grants lists the effective sandbox grants (names/paths only, never values).
	// +optional
	Grants *SessionGrants `json:"grants,omitempty"`
	// Credentials lists effective credential names and their origins.
	// +optional
	// +listType=atomic
	Credentials []RunSettingEntry `json:"credentials,omitempty"`
	// Contexts lists effective context names and their origins.
	// +optional
	// +listType=atomic
	Contexts []RunSettingEntry `json:"contexts,omitempty"`
	// Skills lists effective skill names and their origins.
	// +optional
	// +listType=atomic
	Skills []RunSettingEntry `json:"skills,omitempty"`
	// MCPServers lists effective MCP server names and their origins.
	// +optional
	// +listType=atomic
	MCPServers []RunSettingEntry `json:"mcpServers,omitempty"`
	// InstructionsOrigins lists the instruction layers joined in order (agent, project, run).
	// +optional
	// +listType=atomic
	InstructionsOrigins []RunSettingOrigin `json:"instructionsOrigins,omitempty"`
}
