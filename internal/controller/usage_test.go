package controller_test

import (
	"context"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/damnedmaker/any-agents-session-operator/api/v1alpha1"
	"github.com/damnedmaker/any-agents-session-operator/internal/controller"
)

func TestTheLimitOfAPool(t *testing.T) {
	w := newWorld(t)
	secret := &v1alpha1.AuthSecret{SecretKeyRef: v1alpha1.SecretKeyRef{Name: "claude", Key: "token"}}
	pool := func(name string, limit v1alpha1.UsageThreshold) *v1alpha1.SessionPool {
		limit.Enabled = true
		return &v1alpha1.SessionPool{ObjectMeta: w.meta(name),
			Spec: v1alpha1.SessionPoolSpec{AgentRef: "f", MaxSessions: 1, MaxUsageThreshold: &limit}}
	}
	notice := func(text string, every time.Duration) *v1alpha1.SessionPool {
		soft := &v1alpha1.SoftPace{Message: text, Every: &metav1.Duration{Duration: every}}
		return pool("q", v1alpha1.UsageThreshold{Weekly: ptr.To[int32](80), Pace: &v1alpha1.Pace{Soft: soft}})
	}
	// closing sets selfClose beside soft and hard; 0 leaves one of them out.
	closing := func(soft, asks, hard int32, message string) *v1alpha1.SessionPool {
		pace := &v1alpha1.Pace{SelfClose: &v1alpha1.SelfClosePace{Percent: asks, Message: message}}
		if soft > 0 {
			pace.Soft = &v1alpha1.SoftPace{Percent: soft}
		}
		if hard > 0 {
			pace.Hard = &v1alpha1.HardPace{Percent: hard}
		}
		return pool("q", v1alpha1.UsageThreshold{Weekly: ptr.To[int32](80), Pace: pace})
	}
	for name, o := range map[string]client.Object{
		"selfClose without soft":      closing(0, 100, 110, ""),
		"selfClose without hard":      closing(90, 100, 0, ""),
		"selfClose under soft":        closing(100, 90, 110, ""),
		"selfClose above hard":        closing(90, 120, 110, ""),
		"an asking that is a command": closing(90, 100, 110, "/exit"),
		"monitorUsage with an endpoint": &v1alpha1.AgentAuth{ObjectMeta: w.meta("e"), Spec: v1alpha1.AgentAuthSpec{
			MonitorUsage: true, Endpoint: &v1alpha1.AuthEndpoint{URL: "https://llm.example.com"}}},
		"5h above 100": pool("q", v1alpha1.UsageThreshold{FiveHour: ptr.To[int32](101)}),
		"cost of 0":    pool("q", v1alpha1.UsageThreshold{Cost: ptr.To(0.0)}),
		"pace above 200": pool("q", v1alpha1.UsageThreshold{Weekly: ptr.To[int32](80),
			Pace: &v1alpha1.Pace{Hard: &v1alpha1.HardPace{Percent: 201}}}),
		"a notice that is a command": notice(" /compact", time.Hour),
		"a notice of too many bytes": notice(strings.Repeat("\u00e9", 2049), time.Hour),
		"a notice every 0":           notice("slow down", 0),
		"back above the notice": pool("q", v1alpha1.UsageThreshold{Weekly: ptr.To[int32](80),
			Pace: &v1alpha1.Pace{Soft: &v1alpha1.SoftPace{Percent: 80, Back: v1alpha1.SoftBack{Percent: 81}}}}),
		"an all-clear that is a command": pool("q", v1alpha1.UsageThreshold{Weekly: ptr.To[int32](80),
			Pace: &v1alpha1.Pace{Soft: &v1alpha1.SoftPace{Back: v1alpha1.SoftBack{Message: "!ls"}}}}),
	} {
		if err := k8s.Create(context.Background(), o, client.DryRunAll); !apierrors.IsInvalid(err) {
			t.Errorf("%s: %v", name, err)
		}
	}

	if err := k8s.Create(context.Background(), closing(90, 100, 110, ""), client.DryRunAll); err != nil {
		t.Errorf("selfClose between soft and hard: %v", err)
	}
	// A pool stored with the close of 0.28.0 loses it.
	old := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": v1alpha1.GroupVersion.String(), "kind": "SessionPool",
		"metadata": map[string]any{"name": "old", "namespace": w.ns},
		"spec": map[string]any{"agentRef": "f", "maxSessions": int64(1), "maxUsageThreshold": map[string]any{
			"enabled": true, "weekly": int64(80), "pace": map[string]any{
				"soft": map[string]any{}, "hard": map[string]any{}, "close": map[string]any{"percent": int64(140)}}}},
	}}
	must(t, k8s.Create(context.Background(), old))
	must(t, k8s.Get(context.Background(), client.ObjectKeyFromObject(old), old))
	pace, _, _ := unstructured.NestedMap(old.Object, "spec", "maxUsageThreshold", "pace")
	if _, kept := pace["close"]; kept || pace["hard"] == nil {
		t.Errorf("a pool with close reads back as %v", pace)
	}
	must(t, k8s.Delete(context.Background(), old))

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:     scheme,
		Metrics:    metricsserver.Options{BindAddress: "0"},
		Cache:      cache.Options{DefaultNamespaces: map[string]cache.Config{w.ns: {}}},
		Controller: config.Controller{SkipNameValidation: ptr.To(true)},
	})
	must(t, err)
	must(t, controller.SetupConditions(mgr, map[string]string{"app": "operator"}, false))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	defer func() {
		cancel()
		must(t, <-done)
	}()

	w.create(&v1alpha1.AgentAuth{ObjectMeta: w.meta("login"), Spec: v1alpha1.AgentAuthSpec{MonitorUsage: true, Subscription: secret}})
	w.create(&v1alpha1.Agent{ObjectMeta: w.meta("f"), Spec: v1alpha1.AgentSpec{AuthRef: "login", Harness: v1alpha1.Harness{Image: "img:1"}}})
	w.create(pool("p", v1alpha1.UsageThreshold{Cost: ptr.To(25.5)}))
	accepted := func(status metav1.ConditionStatus, message string) {
		t.Helper()
		eventually(t, "the pool "+string(status)+" "+message, func() bool {
			p := &v1alpha1.SessionPool{}
			if w.get("p", p) != nil {
				return false
			}
			c := meta.FindStatusCondition(p.Status.Conditions, v1alpha1.ConditionAccepted)
			return c != nil && c.Status == status && c.Message == message
		})
	}
	accepted(metav1.ConditionFalse, `maxUsageThreshold.cost: AgentAuth "login" is a subscription, it has 5h and weekly`)

	auth := &v1alpha1.AgentAuth{}
	must(t, w.get("login", auth))
	// A patch: the conditions of the AgentAuth are written meanwhile.
	before := client.MergeFrom(auth.DeepCopy())
	auth.Spec = v1alpha1.AgentAuthSpec{MonitorUsage: true, APIKey: secret}
	must(t, k8s.Patch(context.Background(), auth, before))
	accepted(metav1.ConditionTrue, "")

	// The Agent stays accepted and says which nudge its login cannot serve, as the login is now.
	noted := func(message string) {
		t.Helper()
		eventually(t, "the note "+message, func() bool {
			a := &v1alpha1.Agent{}
			if w.get("n", a) != nil {
				return false
			}
			c := meta.FindStatusCondition(a.Status.Conditions, v1alpha1.ConditionAccepted)
			return c != nil && c.Status == metav1.ConditionTrue && c.Message == message
		})
	}
	w.create(&v1alpha1.Agent{ObjectMeta: w.meta("n"), Spec: v1alpha1.AgentSpec{AuthRef: "login", Harness: v1alpha1.Harness{Image: "img:1"},
		Nudges: []v1alpha1.Nudge{{Name: "bill", Text: "t", AuthMonthlyCost: ptr.To(5.0)}}}})
	noted("")
	must(t, w.get("login", auth))
	before = client.MergeFrom(auth.DeepCopy())
	auth.Spec.MonitorUsage = false
	must(t, k8s.Patch(context.Background(), auth, before))
	noted(`nudge "bill" cannot fire: monitorUsage of AgentAuth "login" is off`)
}
