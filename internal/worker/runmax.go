package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/damnedmaker/any-agents-session-operator/api/v1alpha1"
	"github.com/damnedmaker/any-agents-session-operator/internal/controller"
	"github.com/damnedmaker/any-agents-session-operator/internal/metrics"
	"github.com/damnedmaker/any-agents-session-operator/internal/queue"
	"github.com/damnedmaker/any-agents-session-operator/internal/wrapperclient"
)

const runMaxText = "This session has run for %s of the %s it may run without a pause. It is stopped in about %s. " +
	"Save your work now and note what is left. The next message continues this conversation."

const tokenMaxText = "This session has used %d of the %d tokens it may use. It is stopped at the limit. " +
	"Save your work now and note what is left. The next message continues this conversation."

// running returns the Session and its Agent while ref is its running run.
func (f *follower) running(ctx context.Context, ref controller.SessionRef) (s v1alpha1.Session, agent v1alpha1.Agent, ok bool) {
	if err := f.client.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}, &s); err != nil ||
		s.UID != ref.UID || s.Status.Run != ref.Run || s.Status.Phase != v1alpha1.PhaseRunning {
		return s, agent, false // the cache is behind, or the run ends
	}
	err := f.client.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: string(s.Spec.AgentRef)}, &agent)
	return s, agent, err == nil
}

// stopped says whether a limit has marked the run already: nothing is left to watch or to warn of.
func stopped(s *v1alpha1.Session) bool {
	return meta.IsStatusConditionTrue(s.Status.Conditions, controller.ConditionRunMax)
}

// continued ends the status message of a run that a limit of the Agent stopped.
const continued = "; the next message continues it"

// stopAtLimit marks the run for its reconciler to stop the pod. The first limit keeps the reason.
func (f *follower) stopAtLimit(ctx context.Context, ref controller.SessionRef, reason, message string) error {
	return f.condition(ctx, ref, func(s *v1alpha1.Session) bool {
		return s.Status.Phase == v1alpha1.PhaseRunning && !stopped(s) && meta.SetStatusCondition(&s.Status.Conditions, metav1.Condition{
			Type: controller.ConditionRunMax, Status: metav1.ConditionTrue, Reason: reason,
			Message: message,
		})
	})
}

// warn types the warning of a limit into the pod, past the queue, and says whether the agent has
// it. The pod knows it by id and try, which goes up once an interrupt has taken it.
func (f *follower) warn(ctx context.Context, to wrapperclient.Target, within time.Duration, id string, try *int, text string) (bool, error) {
	call, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	delivery, err := f.Wrapper.Messages(call, to, wrapperclient.Message{
		ID: fmt.Sprintf("%s%s:%d", runMaxID, id, *try), Lane: string(queue.LaneRegular), Text: text,
	})
	switch {
	case err != nil:
		return false, err
	case delivery.State == wrapperclient.MessageDropped:
		*try++ // an interrupt took it: say it again
		return false, nil
	}
	return delivery.Confirmed, nil
}

// watchTokenMax does with tokenMax what watchRunMax does with runMax. What a run used is what
// the database has counted of its events, so an operator that takes over goes on with it. The pod
// is told the same count, and what its login has used, while a nudge of the Agent goes by them.
func (f *follower) watchTokenMax(ctx context.Context, ref controller.SessionRef, to wrapperclient.Target) {
	failed := func(what string, err error) {
		slog.Warn(what, "namespace", ref.Namespace, "session", ref.Name, "run", ref.Run, "err", err)
	}
	var (
		wait   time.Duration
		warned int64 // the limit the agent knows of
		try    int
		told   *wrapperclient.Usage // what the pod knows; nil before the first time
		old    bool                 // a wrapper from before the upgrade: it takes no usage
		// What the nudges go by. It stays: the pod keeps the nudges it was made with.
		bySession, byLogin bool
		login              *metrics.Login // of the run, once read; empty for one that is not monitored
		of                 loginFigures
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = idleSoon
		s, agent, ok := f.running(ctx, ref)
		if !ok {
			continue
		}
		if stopped(&s) {
			return
		}
		limit := agent.Spec.TokenMax
		for _, n := range agent.Spec.Nudges {
			bySession = bySession || n.SessionTokenUsage > 0
			byLogin = byLogin || n.AuthTokenUsage > 0 || n.AuthMonthlyCost != nil
		}
		tell := !old && (bySession || byLogin)
		if limit <= 0 && !tell {
			wait = idleLook
			continue
		}
		wait = 5 * time.Second // the count is written about that often
		used, err := f.Queue.TokensUsed(ctx, string(ref.UID), ref.Run)
		if err != nil {
			failed("reading the tokens of a run failed", err)
			continue
		}
		// Before the limits: a warning may take long, and a run at tokenMax still tells its pod.
		if tell {
			if byLogin {
				if login == nil {
					if login, err = f.loginOf(ctx, ref); err == nil && login == nil {
						login = &metrics.Login{}
					}
				}
				if err == nil && login.Auth != "" {
					err = f.loginUsage(ctx, ref.Namespace, *login, &of)
				}
				if err != nil {
					failed("reading the usage of the login of a run failed", err)
				} else {
					of.read = true
				}
			}
			next := of.told
			next.SessionTokens = used
			// A count of 0 alone says nothing and is not sent; once the login is read, its zeros
			// are. The count does not wait for the login: before the first read it goes with zero
			// login figures.
			if (bySession && used > 0 || of.read) && (told == nil || *told != next) {
				// Short: the look at the limit waits for it.
				call, cancel := context.WithTimeout(ctx, wait)
				err := f.Wrapper.Usage(call, to, next)
				cancel()
				var refused *wrapperclient.Error
				switch {
				case err == nil:
					told = &next
				case errors.As(err, &refused) && refused.Status == http.StatusNotFound:
					old = true // its nudges do not ask for the usage
				default:
					failed("telling the pod its usage failed", err)
				}
			}
		}
		switch {
		case limit <= 0:
		case used >= limit:
			err := f.stopAtLimit(ctx, ref, controller.StoppedByTokens,
				fmt.Sprintf("stopped after %d tokens, tokenMax of the Agent is %d", used, limit)+continued)
			if err == nil {
				return
			}
			failed("stopping a run at tokenMax failed", err)
		case warned != limit && used >= limit-limit/5:
			confirmed, err := f.warn(ctx, to, messageTimeout, fmt.Sprintf("%d:tokens:%d", ref.Run, limit), &try,
				fmt.Sprintf(tokenMaxText, used, limit))
			switch {
			case err != nil:
				failed("the warning before tokenMax was not typed", err)
			case confirmed:
				warned = limit
			}
		}
	}
}

// loginFigures is what the pod is told of its login, as last read.
type loginFigures struct {
	told    wrapperclient.Usage // without the token count
	windows map[string]metrics.Window
	read    bool
}

// loginUsage takes the newest figures any session of the login reported. An older answer can
// report less than another before it, so a window never goes down before it resets. A window that
// has reset and a new month are 0.
func (f *follower) loginUsage(ctx context.Context, namespace string, login metrics.Login, of *loginFigures) error {
	windows, cost, err := f.Queue.LoginUsage(ctx, namespace, login)
	if err != nil {
		return err
	}
	for name, w := range windows {
		if before := of.windows[name]; before.ResetsAt.Equal(w.ResetsAt) {
			w.Percent = max(w.Percent, before.Percent)
			windows[name] = w
		}
	}
	of.windows = windows
	of.told = wrapperclient.Usage{FiveHourPercent: windows[metrics.WindowFiveHour].Percent,
		SevenDayPercent: windows[metrics.WindowWeekly].Percent, MonthlyCostUSD: cost}
	return nil
}

// watchRunMax warns the agent at 80 percent of runMax and marks the run at the limit; its
// reconciler stops the pod. The count is in the status of the Session and the pod knows the
// warning by its id, so an operator that takes over repeats neither. The id names the run: a
// resumed conversation knows those of the runs before and would not be told again.
func (f *follower) watchRunMax(ctx context.Context, ref controller.SessionRef, to wrapperclient.Target) {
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
		s, agent, ok := f.running(ctx, ref)
		if !ok {
			continue
		}
		if stopped(&s) {
			return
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
			err := f.stopAtLimit(ctx, ref, "Stopped", fmt.Sprintf("stopped after %s, runMax of the Agent", limit)+continued)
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
		confirmed, err := f.warn(ctx, to, min(messageTimeout, left), fmt.Sprintf("%d:%s", ref.Run, limit), &try,
			fmt.Sprintf(runMaxText, ran.Round(time.Second), limit, left.Round(time.Second)))
		switch {
		case err != nil:
			failed("the warning before runMax was not typed", err)
		case confirmed:
			warned = limit
		}
		wait = min(max(left, idleSoon), 5*time.Second)
	}
}
