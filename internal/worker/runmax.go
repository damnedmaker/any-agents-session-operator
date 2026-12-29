package worker

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/szymonrychu/any-agents-session-operator/api/v1alpha1"
	"github.com/szymonrychu/any-agents-session-operator/internal/controller"
	"github.com/szymonrychu/any-agents-session-operator/internal/queue"
	"github.com/szymonrychu/any-agents-session-operator/internal/wrapperclient"
)

const runMaxText = "This session has run for %s of the %s it may run without a pause. It is stopped in about %s. " +
	"Save your work now and note what is left. The next message continues this conversation."

// watchRunMax warns the agent at 80 percent of runMax and marks the run at the limit; its
// reconciler stops the pod. The count is in the status of the Session and the pod knows the
// warning by its id, so an operator that takes over repeats neither. The id names the run: a
// resumed conversation knows those of the runs before and would not be told again.
func (f *follower) watchRunMax(ctx context.Context, ref controller.SessionRef, to wrapperclient.Target) {
	name := types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}
	failed := func(what string, err error) {
		slog.Warn(what, "namespace", ref.Namespace, "session", ref.Name, "run", ref.Run, "err", err)
	}
	var (
		wait   time.Duration
		warned time.Duration // the limit the agent knows of
		try    int
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = idleSoon
		var (
			s     v1alpha1.Session
			agent v1alpha1.Agent
		)
		if err := f.client.Get(ctx, name, &s); err != nil || s.UID != ref.UID || s.Status.Run != ref.Run ||
			s.Status.Phase != v1alpha1.PhaseRunning {
			continue // the cache is behind, or the run ends
		}
		if err := f.client.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: string(s.Spec.AgentRef)}, &agent); err != nil {
			continue
		}
		limit := agent.Spec.RunMax.Duration
		if limit <= 0 {
			wait = idleLook
			continue
		}
		if s.Status.RunningSince == nil {
			// A run of the version before: it counts from now.
			err := f.condition(ctx, ref, func(s *v1alpha1.Session) bool {
				if s.Status.Phase != v1alpha1.PhaseRunning || s.Status.RunningSince != nil {
					return false
				}
				s.Status.RunningSince = &metav1.Time{Time: time.Now()}
				return true
			})
			if err != nil {
				failed("starting the count of runMax failed", err)
			}
			continue
		}
		ran := controller.Ran(&s)
		left := limit - ran
		if left <= 0 {
			err := f.condition(ctx, ref, func(s *v1alpha1.Session) bool {
				return s.Status.Phase == v1alpha1.PhaseRunning && meta.SetStatusCondition(&s.Status.Conditions, metav1.Condition{
					Type: controller.ConditionRunMax, Status: metav1.ConditionTrue, Reason: "Stopped",
					Message: fmt.Sprintf("stopped after %s, runMax of the Agent; the next message continues it", limit),
				})
			})
			if err == nil {
				return
			}
			failed("stopping a run at runMax failed", err)
			continue
		}
		until := left
		if warned != limit {
			until = left - limit/5
		}
		if until > 0 {
			wait = min(max(until, idleSoon), idleLook)
			continue
		}
		call, cancel := context.WithTimeout(ctx, min(messageTimeout, left))
		delivery, err := f.Wrapper.Messages(call, to, wrapperclient.Message{
			ID: fmt.Sprintf("%s%d:%s:%d", runMaxID, ref.Run, limit, try), Lane: string(queue.LaneRegular),
			Text: fmt.Sprintf(runMaxText, ran.Round(time.Second), limit, left.Round(time.Second)),
		})
		cancel()
		switch {
		case err != nil:
			failed("the warning before runMax was not typed", err)
		case delivery.State == wrapperclient.MessageDropped:
			try++ // an interrupt took it: say it again
		case delivery.Confirmed:
			warned = limit
		}
		wait = min(max(left, idleSoon), 5*time.Second)
	}
}
