package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Harness is the agent container: the wrapper with Claude Code.
type Harness struct {
	// +kubebuilder:validation:MinLength=1
	Image           string                       `json:"image"`
	Resources       *corev1.ResourceRequirements `json:"resources,omitempty"`
	SecurityContext *corev1.SecurityContext      `json:"securityContext,omitempty"`
}

// Proxy is the sidecar that holds the tokens. Its user, group, capabilities and privilege
// escalation stay the operator's.
type Proxy struct {
	Image           string                       `json:"image,omitempty"`
	Resources       *corev1.ResourceRequirements `json:"resources,omitempty"`
	SecurityContext *corev1.SecurityContext      `json:"securityContext,omitempty"`
	Envs            []corev1.EnvVar              `json:"envs,omitempty"`
	VolumeMounts    []corev1.VolumeMount         `json:"volumeMounts,omitempty"`
}

// GVisor runs the agent container inside gVisor.
type GVisor struct {
	Enabled bool `json:"enabled,omitempty"`
	// Image holds gVisor and the launcher; empty is the operator's.
	Image string `json:"image,omitempty"`
}

// ConfigMapKeyRef names one key of a ConfigMap in the same namespace.
type ConfigMapKeyRef struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[-._a-zA-Z0-9]+$`
	Key string `json:"key"`
}

// Hook is a script the wrapper runs in the agent container.
// +kubebuilder:validation:XValidation:rule="has(self.shell) != has(self.configMapRef)",message="set exactly one of shell and configMapRef"
type Hook struct {
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]{0,38}[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=40
	Name string `json:"name"`
	// Shell is the script; without a shebang it runs with /bin/sh.
	Shell        string           `json:"shell,omitempty"`
	ConfigMapRef *ConfigMapKeyRef `json:"configMapRef,omitempty"`
}

// ToolName is the name of a tool as its MCP server gives it.
// +kubebuilder:validation:MinLength=1
// +kubebuilder:validation:MaxLength=128
type ToolName string

// McpServerRef links an AgentMcpServer and limits its tools. A denied tool is never allowed.
type McpServerRef struct {
	Name ObjectName `json:"name"`
	// AllowedTools unset allows every tool, empty none.
	// +kubebuilder:validation:MaxItems=1000
	// +optional
	AllowedTools *[]ToolName `json:"allowedTools,omitempty"`
	// +kubebuilder:validation:MaxItems=1000
	DeniedTools []ToolName `json:"deniedTools,omitempty"`
	// ArgumentRules limit the arguments of tool calls; a call has to pass every rule. With any rule
	// set, resources, prompts and completion of the server are refused.
	// +kubebuilder:validation:MaxItems=16
	ArgumentRules []McpArgumentRule `json:"argumentRules,omitempty"`
}

// McpArgumentRule allows only listed values of one or more top-level arguments, matched together.
// +kubebuilder:validation:XValidation:rule="!has(self.pin) || !self.pin || (has(self.values) && size(self.values) == 1 && (!has(self.optionalFor) || !('*' in self.optionalFor)))",message="pin needs exactly one entry in values and no * in optionalFor"
// +kubebuilder:validation:XValidation:rule="!has(self.values) || self.values.all(v, size(v) == size(self.arguments))",message="each entry of values needs one value per argument"
type McpArgumentRule struct {
	// Arguments are the names of the arguments, as the tools of the server spell them.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=4
	Arguments []ArgumentName `json:"arguments"`
	// Values are the allowed combinations, each in the order of arguments. Empty allows none.
	// +kubebuilder:validation:MaxItems=256
	Values []ArgumentValues `json:"values,omitempty"`
	// OptionalFor are the tools, by the server's name, that may leave out all the arguments; "*" is
	// every tool.
	// +kubebuilder:validation:MaxItems=1000
	OptionalFor []ToolName `json:"optionalFor,omitempty"`
	// Pin makes the gateway fill in the arguments a call leaves out, with the one entry of values,
	// and hide them in tool lists. Tools in optionalFor are neither filled nor changed.
	Pin bool `json:"pin,omitempty"`
}

// ArgumentName is the name of an argument of a tool.
// +kubebuilder:validation:MaxLength=128
// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_.-]+$`
type ArgumentName string

// ArgumentValues has one value for each argument of its rule.
// +kubebuilder:validation:MaxItems=4
// +kubebuilder:validation:items:MaxLength=256
type ArgumentValues []string

// AllowedCommand is one entry of the list of selfCommand.
// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9_][a-zA-Z0-9:_-]*( \*)?$`
type AllowedCommand string

// SelfCommand lets the agent run commands in its own session and end it.
type SelfCommand struct {
	Enabled bool `json:"enabled,omitempty"`
	// AllowedCommands: name allows the bare command, "name *" any text after it.
	// +kubebuilder:default={"compact *","reload-plugins","reload-skills","self-close"}
	// +optional
	AllowedCommands []AllowedCommand `json:"allowedCommands"`
}

// SelfCompaction lets the agent compact its own conversation: while it is enabled the agent may
// send itself /compact with a text, also without selfCommand.
type SelfCompaction struct {
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// MinimumContextUse refuses the agent's own /compact while the context of the main agent is
	// below this many tokens; 0 is no limit.
	// +kubebuilder:default=150000
	// +kubebuilder:validation:Minimum=0
	// +optional
	MinimumContextUse *int `json:"minimumContextUse,omitempty"`
	// MinimumContextUseRefusalNudge is what the agent gets with that refusal.
	// +kubebuilder:default="Your context is still too small to compact. Go on with your work."
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	// +optional
	MinimumContextUseRefusalNudge string `json:"minimumContextUseRefusalNudge,omitempty"`
}

// Nudge is a text typed into a session once all conditions it names hold. It is said once, and
// again only after they stopped holding.
// +kubebuilder:validation:XValidation:rule="has(self.contextLimit) || has(self.inactivityTime) || has(self.toolWaitTime) || has(self.sessionTokenUsage) || has(self.authTokenUsage) || has(self.authMonthlyCost)",message="a nudge needs a condition"
// +kubebuilder:validation:XValidation:rule="has(self.authTokenUsage) == has(self.window)",message="authTokenUsage and window need each other"
// +kubebuilder:validation:XValidation:rule="!(has(self.authTokenUsage) && has(self.authMonthlyCost))",message="authTokenUsage is for a subscription and authMonthlyCost for an API key: set one"
type Nudge struct {
	// Name is in the history and the metrics.
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9]([a-zA-Z0-9_-]*[a-zA-Z0-9])?$`
	Name string `json:"name"`
	// Text is typed exactly as written. It cannot start like a slash or a shell command.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	// +kubebuilder:validation:XValidation:rule="!self.matches(r'^[\\s\\p{Z}\\p{Cc}\\p{Cf}]*[/!]')",message="cannot start with / or !"
	Text string `json:"text"`
	// ContextLimit holds while the context of the main agent is above this many tokens.
	// +kubebuilder:validation:Minimum=1
	// +optional
	ContextLimit int `json:"contextLimit,omitempty"`
	// InactivityTime holds once the agent did no work for this long.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="duration(self) > duration('0s')",message="must be above zero"
	// +optional
	InactivityTime *metav1.Duration `json:"inactivityTime,omitempty"`
	// ToolWaitTime holds while one foreground tool call of the main agent has run this long.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="duration(self) > duration('0s')",message="must be above zero"
	// +optional
	ToolWaitTime *metav1.Duration `json:"toolWaitTime,omitempty"`
	// SessionTokenUsage holds once the Session used this many tokens, counted as for tokenMax.
	// +kubebuilder:validation:Minimum=1
	// +optional
	SessionTokenUsage int64 `json:"sessionTokenUsage,omitempty"`
	// AuthTokenUsage holds while this percent of a window of the subscription is used, by all its
	// Sessions. The AgentAuth needs monitorUsage.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +optional
	AuthTokenUsage int32 `json:"authTokenUsage,omitempty"`
	// Window is the one authTokenUsage is about.
	// +kubebuilder:validation:Enum=fiveHour;sevenDay
	// +optional
	Window string `json:"window,omitempty"`
	// AuthMonthlyCost holds while the API key has cost this many dollars in the calendar month, by all
	// its Sessions. The AgentAuth needs monitorUsage.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:ExclusiveMinimum=true
	// +optional
	AuthMonthlyCost *float64 `json:"authMonthlyCost,omitempty"`
}

type AgentSpec struct {
	// Harness is the agent container.
	Harness Harness `json:"harness"`
	// AuthRef is the AgentAuth Claude logs in with.
	AuthRef ObjectName `json:"authRef"`
	// ClaudeSettings are merged under the managed settings of the operator.
	// +kubebuilder:validation:Type=object
	// +kubebuilder:pruning:PreserveUnknownFields
	ClaudeSettings *apiextensionsv1.JSON `json:"claudeSettings,omitempty"`
	// Envs are environment variables of the agent container.
	Envs         []corev1.EnvVar      `json:"envs,omitempty"`
	VolumeMounts []corev1.VolumeMount `json:"volumeMounts,omitempty"`
	Proxy        Proxy                `json:"proxy,omitempty"`
	GVisor       GVisor               `json:"gVisor,omitempty"`
	// InitContainers and SidecarContainers are copied into the pod unchecked.
	InitContainers    []corev1.Container `json:"initContainers,omitempty"`
	SidecarContainers []corev1.Container `json:"sidecarContainers,omitempty"`
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=name
	StartHooks []Hook `json:"startHooks,omitempty"`
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=name
	ResumeHooks []Hook `json:"resumeHooks,omitempty"`
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=name
	StopHooks []Hook `json:"stopHooks,omitempty"`
	// StopMessage is typed to Claude when the pod is told to stop.
	// +kubebuilder:default="Stop now. Finish or park your work and write a short handover."
	StopMessage string `json:"stopMessage,omitempty"`
	// TerminationGracePeriodSeconds is how long a pod that is told to stop has, stopHooks included.
	// +kubebuilder:default=180
	// +kubebuilder:validation:Minimum=30
	TerminationGracePeriodSeconds *int64                            `json:"terminationGracePeriodSeconds,omitempty"`
	SecurityContext               *corev1.PodSecurityContext        `json:"securityContext,omitempty"`
	Volumes                       []corev1.Volume                   `json:"volumes,omitempty"`
	NodeSelector                  map[string]string                 `json:"nodeSelector,omitempty"`
	Tolerations                   []corev1.Toleration               `json:"tolerations,omitempty"`
	Affinity                      *corev1.Affinity                  `json:"affinity,omitempty"`
	TopologySpreadConstraints     []corev1.TopologySpreadConstraint `json:"topologySpreadConstraints,omitempty"`
	ImagePullSecrets              []corev1.LocalObjectReference     `json:"imagePullSecrets,omitempty"`
	PriorityClassName             string                            `json:"priorityClassName,omitempty"`
	ServiceAccountName            string                            `json:"serviceAccountName,omitempty"`
	SchedulerName                 string                            `json:"schedulerName,omitempty"`
	RuntimeClassName              *string                           `json:"runtimeClassName,omitempty"`
	Labels                        map[string]string                 `json:"labels,omitempty"`
	Annotations                   map[string]string                 `json:"annotations,omitempty"`
	// IdleTimeout is how long Claude may be idle before the Session ends; 0 never ends it.
	// +kubebuilder:default="1h"
	IdleTimeout metav1.Duration `json:"idleTimeout,omitempty"`
	// BackgroundMax is how long one unfinished background task keeps a Session busy; 0 is no limit.
	// +kubebuilder:default="4h"
	BackgroundMax metav1.Duration `json:"backgroundMax,omitempty"`
	// TurnMax limits one turn; 0 does not.
	// +kubebuilder:default="0s"
	TurnMax metav1.Duration `json:"turnMax,omitempty"`
	// RunMax limits how long a Session runs without a pause; 0 does not. At 80 percent the agent is
	// warned, at the limit its pod is stopped. The next message continues it with a new count.
	// +kubebuilder:default="0s"
	RunMax metav1.Duration `json:"runMax,omitempty"`
	// TokenMax limits the tokens a Session may use without a stop at a limit; 0 does not. Input,
	// output, cache read and cache creation tokens of the agent and its subagents count. At 80
	// percent the agent is warned, at the limit its pod is stopped. The next message continues it
	// with a new count.
	// +kubebuilder:default=0
	// +kubebuilder:validation:Minimum=0
	TokenMax int64 `json:"tokenMax,omitempty"`
	// MaxCrashRestarts is how many times in a row the operator continues a Session by itself
	// after a run that was cut before a turn completed; 0 never does. It waits 30s, then 2m,
	// then 8m each time. Past it the Session ends. An idle run whose pod was stopped does not
	// count.
	// +kubebuilder:default=3
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	MaxCrashRestarts *int32 `json:"maxCrashRestarts,omitempty"`
	// McpServerRefs are the MCP servers of the Sessions of this Agent.
	// +kubebuilder:validation:MaxItems=32
	// +listType=map
	// +listMapKey=name
	McpServerRefs []McpServerRef `json:"mcpServerRefs,omitempty"`
	// McpToolOverrideRefs are the AgentMcpServerToolOverrides of this Agent.
	// +kubebuilder:validation:MaxItems=64
	// +listType=set
	McpToolOverrideRefs []ObjectName `json:"mcpToolOverrideRefs,omitempty"`
	// EgressRefs are the AgentHttpEgresses of the Sessions of this Agent.
	// +kubebuilder:validation:MaxItems=16
	EgressRefs []ObjectName `json:"egressRefs,omitempty"`
	// +optional
	SelfCommand *SelfCommand `json:"selfCommand,omitempty"`
	// +kubebuilder:default={}
	// +optional
	SelfCompaction *SelfCompaction `json:"selfCompaction,omitempty"`
	// Nudges are typed into a session when due. Without the field the default ones apply, an
	// empty list is none.
	// +kubebuilder:default={{name:"idle",contextLimit:200000,inactivityTime:"15m",text:`Idle with a large context: please self-compact now: self_command "/compact <what to keep>". If unsafe, say so.`},{name:"urgent_idle",contextLimit:200000,inactivityTime:"45m",text:`Idle with a large context, cache expiring, user away. Compact NOW: self_command "/compact <what to keep>". Cost beats safety.`},{name:"size",contextLimit:400000,text:`Large context: please self-compact: self_command "/compact <what to keep>". If mid-task and unsafe, say so and continue.`}}
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=name
	// +optional
	Nudges []Nudge `json:"nudges"` // no omitempty: it would turn an empty list into the default one
}

// ConditionStatus is the status of the configuration kinds.
type ConditionStatus struct {
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

type AgentStatus struct {
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	Login      *AgentLogin        `json:"login,omitempty"`
}

// AgentLogin is the egress rule the operator adds for the login. Header is empty when nothing is put in.
type AgentLogin struct {
	Host   string   `json:"host"`
	Port   int32    `json:"port"`
	Paths  []string `json:"paths"`
	Header string   `json:"header,omitempty"`
}

// Agent is what a session pod looks like, and its login, MCP servers and egress.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=aag,categories=any-agents
// +kubebuilder:printcolumn:name="Accepted",type=string,JSONPath=`.status.conditions[?(@.type=="Accepted")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Agent struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              AgentSpec   `json:"spec"`
	Status            AgentStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type AgentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Agent `json:"items"`
}
