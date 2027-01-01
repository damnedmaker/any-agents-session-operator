package v1alpha1

import (
	"crypto/sha256"
	"encoding/hex"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// VolumeClaimTemplate is a PersistentVolumeClaim the operator makes for one Session.
// +kubebuilder:validation:XValidation:rule="has(self.spec.accessModes) && size(self.spec.accessModes) > 0",message="spec.accessModes is required"
// +kubebuilder:validation:XValidation:rule="has(self.spec.resources) && has(self.spec.resources.requests) && 'storage' in self.spec.resources.requests",message="spec.resources.requests.storage is required"
type VolumeClaimTemplate struct {
	Metadata VolumeClaimMetadata              `json:"metadata"`
	Spec     corev1.PersistentVolumeClaimSpec `json:"spec"`
}

// VolumeClaimMetadata is what a VolumeClaimTemplate says about its claim.
type VolumeClaimMetadata struct {
	// Name is the name of the volume in the pod.
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name        string            `json:"name"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// ObjectName is the name of another object of the namespace.
// +kubebuilder:validation:MinLength=1
// +kubebuilder:validation:MaxLength=253
type ObjectName string

// SessionSpec is immutable except stop and description; prompt is set once, with labels and priority.
// +kubebuilder:validation:XValidation:rule="self.agentRef == oldSelf.agentRef",message="agentRef is immutable"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.prompt) || (has(self.prompt) && self.prompt == oldSelf.prompt)",message="prompt is immutable once set"
// +kubebuilder:validation:XValidation:rule="has(self.volumeClaimTemplates) == has(oldSelf.volumeClaimTemplates) && (!has(self.volumeClaimTemplates) || self.volumeClaimTemplates == oldSelf.volumeClaimTemplates)",message="volumeClaimTemplates is immutable"
// +kubebuilder:validation:XValidation:rule="has(self.volumeMounts) == has(oldSelf.volumeMounts) && (!has(self.volumeMounts) || self.volumeMounts == oldSelf.volumeMounts)",message="volumeMounts is immutable"
// +kubebuilder:validation:XValidation:rule="(has(self.priority) == has(oldSelf.priority) && (!has(self.priority) || self.priority == oldSelf.priority)) || (!has(oldSelf.prompt) && has(self.prompt))",message="priority is immutable"
// +kubebuilder:validation:XValidation:rule="(has(self.labels) == has(oldSelf.labels) && (!has(self.labels) || self.labels == oldSelf.labels)) || (!has(oldSelf.prompt) && has(self.prompt))",message="labels is immutable"
// +kubebuilder:validation:XValidation:rule="has(self.poolRef) == has(oldSelf.poolRef) && (!has(self.poolRef) || self.poolRef == oldSelf.poolRef)",message="poolRef is immutable"
// +kubebuilder:validation:XValidation:rule="has(self.chatRefs) == has(oldSelf.chatRefs) && (!has(self.chatRefs) || self.chatRefs == oldSelf.chatRefs)",message="chatRefs is immutable"
type SessionSpec struct {
	// AgentRef is the Agent of the Session.
	AgentRef ObjectName `json:"agentRef"`
	// Prompt is the first message.
	// +kubebuilder:validation:MaxLength=262144
	Prompt string `json:"prompt,omitempty"`
	// VolumeClaimTemplates are the volumes of this Session alone.
	// +kubebuilder:validation:MaxItems=16
	VolumeClaimTemplates []VolumeClaimTemplate `json:"volumeClaimTemplates,omitempty"`
	// VolumeMounts are where the agent container has them.
	// +kubebuilder:validation:MaxItems=16
	VolumeMounts []corev1.VolumeMount `json:"volumeMounts,omitempty"`
	// Priority orders the new Sessions that wait: higher goes first; resumed ones go before them.
	Priority int32 `json:"priority,omitempty"`
	// +kubebuilder:validation:MaxProperties=64
	Labels map[string]LabelValue `json:"labels,omitempty"`
	// PoolRef is the SessionPool of the Session.
	PoolRef ObjectName `json:"poolRef,omitempty"`
	// Stop ends the Session.
	Stop bool `json:"stop,omitempty"`
	// ChatRefs are the rooms the Session is in.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=16
	ChatRefs []ChatRef `json:"chatRefs,omitempty"`
	// Description is what the list of the members of a room says about the Session.
	Description string `json:"description,omitempty"`
}

// +kubebuilder:validation:MaxLength=256
type LabelValue string

// +kubebuilder:validation:Enum=Queued;Warm;Starting;Running;Finished;Failed
type SessionPhase string

const (
	PhaseQueued   SessionPhase = "Queued"
	PhaseWarm     SessionPhase = "Warm"
	PhaseStarting SessionPhase = "Starting"
	PhaseRunning  SessionPhase = "Running"
	PhaseFinished SessionPhase = "Finished"
	PhaseFailed   SessionPhase = "Failed"
)

type SessionStatus struct {
	Phase SessionPhase `json:"phase,omitempty"`
	// Run counts the pods the Session has had.
	Run int32 `json:"run,omitempty"`
	// JobName is the Job of the current run.
	JobName         string `json:"jobName,omitempty"`
	PodIP           string `json:"podIP,omitempty"`
	ClaudeSessionID string `json:"claudeSessionID,omitempty"`
	// QueuePosition is the place in the queue while the Session waits.
	QueuePosition int32        `json:"queuePosition,omitempty"`
	Unread        int32        `json:"unread,omitempty"`
	LastActivity  *metav1.Time `json:"lastActivity,omitempty"`
	Message       string       `json:"message,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions         []metav1.Condition `json:"conditions,omitempty"`
	ObservedGeneration int64              `json:"observedGeneration,omitempty"`
	// StartFailures counts the runs in a row that ended before claude was ready.
	StartFailures int32 `json:"startFailures,omitempty"`
	// Restarts counts the times in a row the operator continued the Session after a crash.
	Restarts int32 `json:"restarts,omitempty"`
	// RunningSince is when claude of the current run was ready.
	RunningSince *metav1.Time `json:"runningSince,omitempty"`
	// RunTime is what the runs before this one count for runMax of the Agent: those a crash cut.
	RunTime *metav1.Duration `json:"runTime,omitempty"`
}

// Session is one conversation.
// The name is at most 52 characters: it prefixes Job names, which end up in pod labels.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 52",message="name must be at most 52 characters"
// +kubebuilder:resource:shortName=ses,categories=any-agents
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Run",type=integer,JSONPath=`.status.run`
// +kubebuilder:printcolumn:name="Pool",type=string,JSONPath=`.spec.poolRef`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Session struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              SessionSpec   `json:"spec"`
	Status            SessionStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type SessionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Session `json:"items"`
}

// +kubebuilder:validation:XValidation:rule="!has(self.warmSessions) || self.warmSessions <= self.maxSessions",message="warmSessions must not be above maxSessions"
type SessionPoolSpec struct {
	// AgentRef is the Agent of the Sessions of the pool.
	AgentRef ObjectName `json:"agentRef"`
	// VolumeClaimTemplates and VolumeMounts are copied into the new Sessions of the pool.
	// +kubebuilder:validation:MaxItems=16
	VolumeClaimTemplates []VolumeClaimTemplate `json:"volumeClaimTemplates,omitempty"`
	// +kubebuilder:validation:MaxItems=16
	VolumeMounts []corev1.VolumeMount `json:"volumeMounts,omitempty"`
	// MaxSessions is how many Sessions of the pool run at once.
	// +kubebuilder:validation:Minimum=1
	MaxSessions int32 `json:"maxSessions"`
	// WarmSessions is how many empty Sessions the pool keeps ready for its next events.
	// +kubebuilder:validation:Minimum=0
	WarmSessions int32 `json:"warmSessions,omitempty"`
	// HistoryHours is how long a finished run stays readable; 0: no history.
	// A pointer: a 0 written by a Go client would turn into the default otherwise.
	// +kubebuilder:default=72
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=87600
	HistoryHours *int32 `json:"historyHours,omitempty"`
	// ChatRefs are the rooms of the pool, copied into its new Sessions.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=16
	ChatRefs []ChatRef `json:"chatRefs,omitempty"`
	// Description is copied into the new Sessions of the pool.
	Description string `json:"description,omitempty"`
	// TriggerKinds are the trigger kinds a message to the pool may name; none without it. The
	// operator's own (webhook, schedule, chat, resource, api) are refused also when listed.
	// +listType=set
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9-]{1,63}$`
	TriggerKinds []string `json:"triggerKinds,omitempty"`
	// MaxUsageThreshold holds new Sessions back while the login of the Agent has used this much.
	MaxUsageThreshold *UsageThreshold `json:"maxUsageThreshold,omitempty"`
}

// UsageThreshold is the limit of a pool: percentages for a subscription, dollars for an API key.
type UsageThreshold struct {
	// Enabled switches the check on.
	Enabled bool `json:"enabled,omitempty"`
	// FiveHour is percent of the 5 hour window.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	FiveHour *int32 `json:"5h,omitempty"`
	// Weekly is percent of the weekly window.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	Weekly *int32 `json:"weekly,omitempty"`
	// Cost is dollars per calendar month.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:ExclusiveMinimum=true
	Cost *float64 `json:"cost,omitempty"`
	// Pace holds the limit of each window against the part of the window that has passed.
	Pace *Pace `json:"pace,omitempty"`
}

// Pace acts while a window has used more than its line: the limit, times the part of the window
// that has passed, times percent. The windows are 5h, weekly and, for cost, the calendar month (UTC).
// +kubebuilder:validation:XValidation:rule="!has(self.close) || has(self.hard) && self.hard.percent <= self.close.percent",message="close needs hard, with hard.percent not above close.percent"
type Pace struct {
	// Soft tells the running Sessions.
	Soft *SoftPace `json:"soft,omitempty"`
	// Hard starts no new Session, as at the limit.
	Hard *HardPace `json:"hard,omitempty"`
	// Close asks the running Sessions to hand over, then stops them until the pool no longer holds.
	// It also acts at the limit.
	Close *ClosePace `json:"close,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="!has(self.back) || !has(self.back.percent) || self.back.percent <= self.percent",message="back.percent must not be above percent"
type SoftPace struct {
	// Percent scales the line of Soft.
	// +kubebuilder:default=100
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=200
	Percent int32 `json:"percent,omitempty"`
	// Every is the period in which a run is told of a window once; after an all-clear a new crossing
	// is told at once.
	// +kubebuilder:default="24h"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="duration(self) > duration('0s')",message="must be above zero"
	Every *metav1.Duration `json:"every,omitempty"`
	// Message is typed to Claude. {window}, {used}, {line} and {until} are filled in. It cannot
	// start like a slash or a shell command.
	// +kubebuilder:default="Usage notice: the {window} usage of your login is {used}, above the {line} allowed by now. It is back under at {until}. Lower your use as your rules say."
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	// +kubebuilder:validation:XValidation:rule="size(bytes(self)) <= 4096",message="at most 4096 bytes"
	// +kubebuilder:validation:XValidation:rule="!self.matches(r'^[\\s\\p{Z}\\p{Cc}\\p{Cf}]*[/!]')",message="cannot start with / or !"
	Message string `json:"message,omitempty"`
	// NotBelow is the percent of the limit under which nothing is told, as the line starts at 0.
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	NotBelow *int32 `json:"notBelow,omitempty"`
	// Back is the all-clear of a Session that was told of Soft.
	// +kubebuilder:default={}
	Back SoftBack `json:"back,omitzero"`
}

type SoftBack struct {
	// Percent scales the line to be at or under for the all-clear; without it nine tenths of the
	// line of Soft.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=200
	Percent int32 `json:"percent,omitempty"`
	// Message is typed to Claude. {window}, {used} and {line} are filled in. It cannot start like a
	// slash or a shell command.
	// +kubebuilder:default="Usage notice: the {window} usage of your login is {used}, back under the {line} allowed by now. The earlier usage notice no longer holds: work at your normal pace again."
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	// +kubebuilder:validation:XValidation:rule="size(bytes(self)) <= 4096",message="at most 4096 bytes"
	// +kubebuilder:validation:XValidation:rule="!self.matches(r'^[\\s\\p{Z}\\p{Cc}\\p{Cf}]*[/!]')",message="cannot start with / or !"
	Message string `json:"message,omitempty"`
}

type HardPace struct {
	// Percent scales the line of Hard.
	// +kubebuilder:default=110
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=200
	Percent int32 `json:"percent,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="!has(self.latest) || duration(self.latest) >= duration(self.wait)",message="latest must not be below wait"
type ClosePace struct {
	// Percent scales the line of Close.
	// +kubebuilder:default=140
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=200
	Percent int32 `json:"percent,omitempty"`
	// Wait is how long after a Session was asked it is not ended; after it, it ends once idle.
	// +kubebuilder:default="15m"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="duration(self) > duration('0s')",message="must be above zero"
	Wait *metav1.Duration `json:"wait,omitempty"`
	// Latest is how long after a Session was asked it is ended even while busy; never without it.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="duration(self) > duration('0s')",message="must be above zero"
	Latest *metav1.Duration `json:"latest,omitempty"`
	// NotBelow is the percent of the limit under which nothing is closed, as the line starts at 0.
	// +kubebuilder:default=50
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	NotBelow *int32 `json:"notBelow,omitempty"`
	// Message is typed to Claude. {window}, {used}, {line}, {until} and {wait} are filled in. It
	// cannot start like a slash or a shell command.
	// +kubebuilder:default="Usage limit: the {window} usage of your login is {used}, above {line}. Stop now: finish or park your work and write a short handover. This session is closed in {wait} and continued once usage is back under: do not end it yourself."
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	// +kubebuilder:validation:XValidation:rule="size(bytes(self)) <= 4096",message="at most 4096 bytes"
	// +kubebuilder:validation:XValidation:rule="!self.matches(r'^[\\s\\p{Z}\\p{Cc}\\p{Cf}]*[/!]')",message="cannot start with / or !"
	Message string `json:"message,omitempty"`
	// Resume continues a closed Session once the pool no longer holds new ones.
	// +kubebuilder:default={}
	Resume CloseResume `json:"resume,omitzero"`
}

type CloseResume struct {
	// Message is typed to Claude when its Session is continued. It cannot start like a slash or a
	// shell command.
	// +kubebuilder:default="Usage is back under its pace. You were closed at the usage limit: read your handover and continue the unfinished work. If nothing is left, say so and end."
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	// +kubebuilder:validation:XValidation:rule="size(bytes(self)) <= 4096",message="at most 4096 bytes"
	// +kubebuilder:validation:XValidation:rule="!self.matches(r'^[\\s\\p{Z}\\p{Cc}\\p{Cf}]*[/!]')",message="cannot start with / or !"
	Message string `json:"message,omitempty"`
	// Keep is how long a closed Session waits for that at most; then it ends.
	// +kubebuilder:default="168h"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="duration(self) > duration('0s')",message="must be above zero"
	Keep *metav1.Duration `json:"keep,omitempty"`
}

type SessionPoolStatus struct {
	// Queued counts what waits for a slot of the pool.
	Queued int32 `json:"queued"`
	// Running counts the running Sessions, without the warm ones.
	Running int32 `json:"running"`
	// Warm counts the empty Sessions whose pod is up.
	Warm int32 `json:"warm,omitempty"`
	// TokenHash is the SHA-256 of the pool's token in hex; empty: the pool is closed.
	TokenHash string `json:"tokenHash,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// ConditionTokenReady tells whether a pool has the token its TokenHash names.
const ConditionTokenReady = "TokenReady"

// ConditionWithinUsageLimit tells whether the login of a pool is below its maxUsageThreshold.
const ConditionWithinUsageLimit = "WithinUsageLimit"

// HashToken is what TokenHash holds of a token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// SessionPool is an Agent, volumes and a limit of running sessions.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=spool,categories=any-agents
// +kubebuilder:printcolumn:name="Queued",type=integer,JSONPath=`.status.queued`
// +kubebuilder:printcolumn:name="Running",type=integer,JSONPath=`.status.running`
// +kubebuilder:printcolumn:name="Warm",type=integer,JSONPath=`.status.warm`
// +kubebuilder:printcolumn:name="Max",type=integer,JSONPath=`.spec.maxSessions`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type SessionPool struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              SessionPoolSpec   `json:"spec"`
	Status            SessionPoolStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type SessionPoolList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SessionPool `json:"items"`
}
