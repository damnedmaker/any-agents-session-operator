package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// WebhookSecret is where the sender puts its proof and the Secret it is checked against.
type WebhookSecret struct {
	// Header empty means the default of the login way.
	Header       string       `json:"header,omitempty"`
	SecretKeyRef SecretKeyRef `json:"secretKeyRef"`
}

// WebhookNoAuth says that a sender needs no login.
type WebhookNoAuth struct{}

// WebhookAuth is the login of a sender.
// +kubebuilder:validation:XValidation:rule="(has(self.hmac) ? 1 : 0) + (has(self.token) ? 1 : 0) + (has(self.none) ? 1 : 0) == 1",message="set exactly one of hmac, token and none"
type WebhookAuth struct {
	// HMAC is SHA-256 of the body in hex, with or without "sha256="; default header X-Hub-Signature-256.
	HMAC *WebhookSecret `json:"hmac,omitempty"`
	// Token is the secret itself; default header Authorization, with "Bearer ".
	Token *WebhookSecret `json:"token,omitempty"`
	// None, written "none: {}", takes events from anyone who knows the address.
	None *WebhookNoAuth `json:"none,omitempty"`
}

// WebhookRateLimit bounds the events of one key.
type WebhookRateLimit struct {
	// Key is a Go template over body and header; events with the same result count together.
	// Empty: all events of the Webhook.
	// +kubebuilder:validation:MaxLength=1024
	Key string `json:"key,omitempty"`
	// PerHour is how many events of one key are taken in any hour; more are dropped.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1000
	PerHour int32 `json:"perHour"`
}

// +kubebuilder:validation:XValidation:rule="!(has(self.key) && has(self.reuse) && self.reuse)",message="set key or reuse, not both"
// +kubebuilder:validation:XValidation:rule="has(self.poolRef) != has(self.session)",message="set exactly one of poolRef and session"
// +kubebuilder:validation:XValidation:rule="!has(self.session) || has(self.auth) && !has(self.auth.none)",message="session needs auth"
// +kubebuilder:validation:XValidation:rule="!has(self.session) || !has(self.key) && !(has(self.reuse) && self.reuse)",message="key and reuse go with poolRef"
type WebhookSpec struct {
	// PoolRef is a SessionPool of the same namespace; not with session.
	PoolRef ObjectName `json:"poolRef,omitempty"`
	// Session is a Go template over body and header that names a living Session of the namespace.
	// It gets the event; none is ever started. {{ find "pattern" value }} takes the name out of a
	// value; an event in which it finds none is ignored.
	// +kubebuilder:validation:MaxLength=1024
	Session string `json:"session,omitempty"`
	// ID is a Go template over body and header: an event with an id that was taken before is not
	// taken again.
	// +kubebuilder:validation:MaxLength=1024
	ID string `json:"id,omitempty"`
	// Path is the last part of the address; empty: the uid of the Webhook.
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9]([A-Za-z0-9._-]{0,126}[A-Za-z0-9])?$`
	Path string `json:"path,omitempty"`
	// Auth is how the sender logs in. A Webhook without it takes no event.
	Auth *WebhookAuth `json:"auth,omitempty"`
	// Filter is one CEL expression over body and header.
	// +kubebuilder:validation:MaxLength=16384
	Filter string `json:"filter,omitempty"`
	// Reuse sends later events to the session of this Webhook while it is alive.
	Reuse bool `json:"reuse,omitempty"`
	// Key is static text, not with reuse.
	Key SessionKey `json:"key,omitempty"`
	// StartPrompt is a Go template over body and header.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=262144
	StartPrompt string `json:"startPrompt"`
	// FollowupPrompt goes to a living session; empty: StartPrompt.
	// +kubebuilder:validation:MaxLength=262144
	FollowupPrompt string `json:"followupPrompt,omitempty"`
	// HistoryHours is how long an entry of the trigger log stays; 0: none.
	// +kubebuilder:default=72
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=87600
	HistoryHours *int32 `json:"historyHours,omitempty"`
	// RateLimit drops the events of a key beyond a number per hour.
	RateLimit *WebhookRateLimit `json:"rateLimit,omitempty"`
}

type WebhookStatus struct {
	// URL is the address events are sent to.
	URL string `json:"url,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Webhook is an address for events of a sender, which start Sessions or go to a living one.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=wh,categories=any-agents
// +kubebuilder:printcolumn:name="Accepted",type=string,JSONPath=`.status.conditions[?(@.type=="Accepted")].status`
// +kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.status.url`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Webhook struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              WebhookSpec   `json:"spec"`
	Status            WebhookStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type WebhookList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Webhook `json:"items"`
}
