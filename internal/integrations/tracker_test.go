package integrations_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jameynakama/whatnow/internal/domain"
	"github.com/jameynakama/whatnow/internal/integrations"
)

// tracker is a ticket integration that follows its tickets: states says which are closed at the
// source, or err, and asked receives the links it was asked about.
type tracker struct {
	board
	states map[string]bool
	err    error
	asked  chan []domain.Ref
}

func (*tracker) ID() string   { return "tracker" }
func (*tracker) Name() string { return "Tracker" }
func (t *tracker) States(_ context.Context, _ integrations.Config, refs []domain.Ref) (map[string]bool, error) {
	t.asked <- refs
	return t.states, t.err
}

// setUpTracker saves the tracker's search and turns it on.
func (e env) setUpTracker(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if _, err := e.runner.Save(ctx, "tracker", integrations.Update{Values: map[string]string{"jql": "is:open"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runner.SetEnabled(ctx, "tracker", true); err != nil {
		t.Fatal(err)
	}
}

func TestAPullMarksATaskDoneWhenItsTicketClosesAtTheSource(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.setUpTracker(t)
	closed := e.task(t, "closed at the source", false, "acme/app#26")
	open := e.task(t, "still open", false, "acme/app#27")
	typed := e.task(t, "typed in a dump", false)
	e.tracker.states = map[string]bool{"acme/app#26": true, "acme/app#27": false}
	e.tracker.tickets = []integrations.Ticket{ticket("acme/app#27"), ticket("acme/app#28")}

	res := e.pullFrom(t, "tracker")

	if res.Closed != 1 || res.BatchID == 0 || e.lastBatch(t) != res.BatchID {
		t.Fatalf("result = %+v, want one task marked done in the pull's batch", res)
	}
	for _, c := range []struct {
		task domain.Task
		want domain.Status
	}{{closed, domain.StatusDone}, {open, domain.StatusOpen}, {typed, domain.StatusOpen}} {
		if got, err := e.svc.GetTask(ctx, c.task.ID); err != nil || got.Status != c.want {
			t.Errorf("task %q is %s, %v, want %s", c.task.Title, got.Status, err, c.want)
		}
	}
	// A ticket an open task already holds stays off the list; a new one is offered.
	if diff := cmp.Diff([]string{"acme/app#28"}, offered(res)); diff != "" {
		t.Errorf("offered (-want +got):\n%s", diff)
	}
	// The source is asked about every open task's links.
	if diff := cmp.Diff([]domain.Ref{{Label: "acme/app#26"}, {Label: "acme/app#27"}}, <-e.tracker.asked); diff != "" {
		t.Errorf("asked (-want +got):\n%s", diff)
	}

	// One undo opens the task again.
	if err := e.svc.Undo(ctx, res.BatchID); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.GetTask(ctx, closed.ID); err != nil || got.Status != domain.StatusOpen {
		t.Errorf("after undo the task is %s, %v, want open", got.Status, err)
	}
}

func TestAPullChangesNothingWhenTheSourceCantSay(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.setUpTracker(t)
	closed := e.task(t, "closed at the source", false, "acme/app#26")
	e.tracker.states = map[string]bool{"acme/app#26": true}
	e.tracker.err = errors.New("Can't reach GitHub")
	e.tracker.tickets = []integrations.Ticket{ticket("acme/app#28")}
	before := e.lastBatch(t)

	res := e.pullFrom(t, "tracker")

	if res.Closed != 0 || res.BatchID != 0 || e.lastBatch(t) != before {
		t.Errorf("result = %+v, want nothing written", res)
	}
	if s := res.Sources[0]; s.Error != "Can't reach GitHub" || len(s.Tickets) != 0 {
		t.Errorf("source = %+v, want the error and no tickets", s)
	}
	if got, err := e.svc.GetTask(ctx, closed.ID); err != nil || got.Status != domain.StatusOpen {
		t.Errorf("task is %s, %v, want open", got.Status, err)
	}
}

func TestAReopenedTicketIsOfferedAgain(t *testing.T) {
	e := newEnv(t)
	e.setUpTracker(t)
	e.task(t, "closed at the source", false, "acme/app#26")
	e.tracker.tickets = []integrations.Ticket{ticket("acme/app#26")}
	e.tracker.states = map[string]bool{"acme/app#26": true}
	if got := offered(e.pullFrom(t, "tracker")); got != nil {
		t.Errorf("a closed ticket is offered: %v", got)
	}
	<-e.tracker.asked

	// The source opens the ticket again. It's offered on this pull and the next, past its done task.
	e.tracker.states = map[string]bool{"acme/app#26": false}
	for pull := 1; pull <= 2; pull++ {
		if diff := cmp.Diff([]string{"acme/app#26"}, offered(e.pullFrom(t, "tracker"))); diff != "" {
			t.Errorf("pull %d after the reopen, offered (-want +got):\n%s", pull, diff)
		}
	}
	// The source is asked about the done task's ticket, with the link it was given.
	if diff := cmp.Diff([]domain.Ref{{Label: "acme/app#26"}}, <-e.tracker.asked); diff != "" {
		t.Errorf("asked (-want +got):\n%s", diff)
	}
}

func TestTheSourceIsntAskedWhenNothingIsFollowed(t *testing.T) {
	e := newEnv(t)
	e.setUpTracker(t)
	e.tracker.tickets = []integrations.Ticket{ticket("acme/app#26")}

	if diff := cmp.Diff([]string{"acme/app#26"}, offered(e.pullFrom(t, "tracker"))); diff != "" {
		t.Errorf("offered (-want +got):\n%s", diff)
	}
	if len(e.tracker.asked) != 0 {
		t.Errorf("the source was asked %v", <-e.tracker.asked)
	}
}

func TestATicketDoneByHandStaysHidden(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.setUpTracker(t)
	e.task(t, "ticked off by hand", true, "acme/app#26")
	// Closed at the source, then opened again: the pull marks its task done, then offers it again.
	settled := e.task(t, "closed at the source", false, "acme/app#27")
	e.tracker.tickets = []integrations.Ticket{ticket("acme/app#26"), ticket("acme/app#27")}
	e.tracker.states = map[string]bool{"acme/app#27": true}
	if got := offered(e.pullFrom(t, "tracker")); got != nil {
		t.Errorf("offered %v, want nothing", got)
	}
	e.tracker.states = map[string]bool{"acme/app#27": false}
	if diff := cmp.Diff([]string{"acme/app#27"}, offered(e.pullFrom(t, "tracker"))); diff != "" {
		t.Errorf("after the reopen, offered (-want +got):\n%s", diff)
	}

	// The task is opened again by hand, then ticked off by hand. Its ticket stays hidden from then on.
	batch, err := e.svc.NewBatch(ctx, domain.ActorUser)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetTaskStatus(ctx, batch, settled.ID, domain.StatusOpen); err != nil {
		t.Fatal(err)
	}
	if got := offered(e.pullFrom(t, "tracker")); got != nil {
		t.Errorf("while the task is open, offered %v, want nothing", got)
	}
	if _, err := e.svc.SetTaskStatus(ctx, batch, settled.ID, domain.StatusDone); err != nil {
		t.Fatal(err)
	}
	if got := offered(e.pullFrom(t, "tracker")); got != nil {
		t.Errorf("ticked off by hand, offered %v, want nothing", got)
	}
}
