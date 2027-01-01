package worker

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"

	"github.com/damnedmaker/any-agents-session-operator/api/v1alpha1"
	"github.com/damnedmaker/any-agents-session-operator/internal/controller"
	"github.com/damnedmaker/any-agents-session-operator/internal/queue"
	"github.com/damnedmaker/any-agents-session-operator/internal/wrapperclient"
)

const (
	// idleLook is the longest wait before the pod is asked again, idleSoon the shortest.
	idleLook = 30 * time.Second
	idleSoon = time.Second
)

// watchIdle ends the run of a pod whose claude was idle for the idleTimeout of its Agent, or
// asked for the end and finished its reply, or is idle while due says that the wait of close of
// its pool is over: it marks the Session ended, unless a message waits, and then asks
// the pod to close. A run that was asked to close at the usage limit is marked as closing instead,
// as its Session goes on later. A pod that refuses takes the mark back. asked ends a wait.
func (f *follower) watchIdle(ctx context.Context, ref controller.SessionRef, to wrapperclient.Target, asked <-chan struct{}, due *atomic.Bool) {
	s := queueRef(ref)
	// What an Agent has by default, for one that is gone before it was read.
	timeout := time.Hour
	// An operator that stopped after the mark is made good here.
	by, _, ended, err := slots{queue: f.Queue}.Ended(ctx, ref)
	marked := err == nil && ended && (by == queue.ReasonIdle || by == queue.ReasonSelfClosed || by == queue.ReasonUsageLimit)
	var (
		wait    time.Duration
		closing bool // the mark is in the status, for the usage limit
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-asked:
		case <-time.After(wait):
		}
		wait = idleSoon
		if !marked {
			timeout = f.idleTimeout(ctx, ref, timeout)
			state, err := f.Wrapper.State(ctx, to)
			if err != nil {
				continue
			}
			reason, message := queue.ReasonIdle, ""
			switch left := timeout - time.Duration(state.IdleMS)*time.Millisecond; {
			case state.SelfClose != nil:
				if state.IdleMS == 0 {
					continue // the reply goes on
				}
				reason, message = queue.ReasonSelfClosed, state.SelfClose.Explanation
			case due.Load():
				if state.IdleMS == 0 {
					continue // a turn or a background task runs
				}
				reason = queue.ReasonUsageLimit
			case timeout <= 0:
				wait = idleLook
				continue
			case left > 0:
				wait = min(max(left, idleSoon), idleLook)
				continue
			}
			// An idle end of a run that was asked to close pauses it too.
			closing, err = false, nil
			if reason != queue.ReasonSelfClosed {
				closing, err = f.closing(ctx, ref)
			}
			switch {
			case closing:
				marked = true
			// Without closing, a close that was due is gone meanwhile.
			case err == nil && reason != queue.ReasonUsageLimit:
				marked, err = f.Queue.EndIdle(ctx, s, string(ref.UID), reason, message)
			}
			if err != nil {
				slog.Warn("ending a session failed", "namespace", ref.Namespace, "session", ref.Name, "run", ref.Run, "err", err)
			}
			if !marked {
				continue // a message waits
			}
		}
		err := f.Wrapper.Close(ctx, to)
		var refused *wrapperclient.Error
		switch {
		case err == nil:
			return // the events tell the rest
		case errors.As(err, &refused) && refused.Status == http.StatusConflict:
			// Also when the run is given up meanwhile: a mark that stays ends the Session.
			revive, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
			var err error
			if closing {
				_, err = f.closeReason(revive, ref, controller.StoppedByUsage)
			} else {
				err = f.Queue.Revive(revive, s, string(ref.UID))
			}
			cancel()
			if err != nil {
				slog.Warn("taking back the agreed end failed", "namespace", ref.Namespace, "session", ref.Name, "run", ref.Run, "err", err)
				continue
			}
			marked = false
		}
	}
}

// closing marks a run that was asked to close at the usage limit as closing, unless a message
// waits, and reports that it did.
func (f *follower) closing(ctx context.Context, ref controller.SessionRef) (bool, error) {
	unread, err := f.Queue.Unread(ctx, queueRef(ref))
	if err != nil || unread > 0 {
		return false, err
	}
	return f.closeReason(ctx, ref, controller.ReasonClosing)
}

// closeReason sets the reason of CloseAsked and reports whether the run has that condition.
func (f *follower) closeReason(ctx context.Context, ref controller.SessionRef, reason string) (found bool, err error) {
	err = f.condition(ctx, ref, func(s *v1alpha1.Session) bool {
		c := meta.FindStatusCondition(s.Status.Conditions, controller.ConditionCloseAsked)
		if found = c != nil; !found || c.Reason == reason {
			return false
		}
		c.Reason = reason
		return true
	})
	return found && err == nil, err
}

// idleTimeout is that of the Agent now, last while the Agent cannot be read. 0 never ends an
// idle run.
func (f *follower) idleTimeout(ctx context.Context, ref controller.SessionRef, last time.Duration) time.Duration {
	var s v1alpha1.Session
	if err := f.client.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}, &s); err != nil {
		return last
	}
	var agent v1alpha1.Agent
	if err := f.client.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: string(s.Spec.AgentRef)}, &agent); err != nil {
		return last
	}
	return agent.Spec.IdleTimeout.Duration
}
