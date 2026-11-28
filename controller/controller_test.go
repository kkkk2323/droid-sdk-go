package controller_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	droid "github.com/kkkk2323/droid-sdk-go"
	"github.com/kkkk2323/droid-sdk-go/controller"
	"github.com/kkkk2323/droid-sdk-go/fakedaemon"
	"github.com/kkkk2323/droid-sdk-go/protocol"
	"github.com/kkkk2323/droid-sdk-go/session"
)

// recorder keeps a Controller's events for a test to wait on.
type recorder struct {
	mu     sync.Mutex
	events []controller.Event
	ch     chan struct{}
}

func record(c *controller.Controller) *recorder {
	r := &recorder{ch: make(chan struct{}, 1)}
	c.Subscribe(func(e controller.Event) {
		r.mu.Lock()
		r.events = append(r.events, e)
		r.mu.Unlock()
		select {
		case r.ch <- struct{}{}:
		default:
		}
	})
	return r
}

// wait returns the first event since index from on that ok accepts, and the
// index after it.
func (r *recorder) wait(t *testing.T, from int, what string, ok func(controller.Event) bool) (controller.Event, int) {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		r.mu.Lock()
		for i := from; i < len(r.events); i++ {
			if ok(r.events[i]) {
				e := r.events[i]
				r.mu.Unlock()
				return e, i + 1
			}
		}
		r.mu.Unlock()
		select {
		case <-r.ch:
		case <-deadline:
			t.Fatalf("no event: %s", what)
		}
	}
}

func start(t *testing.T, d *fakedaemon.Daemon, cfg controller.Config) (*controller.Controller, *recorder) {
	t.Helper()
	cfg.URL = d.URL
	if cfg.Credential == nil {
		cfg.Credential = func(context.Context) (*droid.Credential, error) { return &droid.Credential{APIKey: "fk-test"}, nil }
	}
	c := controller.New(cfg)
	t.Cleanup(func() { c.Close() })
	r := record(c)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	return c, r
}

func turnEnded(e controller.Event) bool {
	n, ok := e.(controller.SessionNotification)
	if !ok {
		return false
	}
	_, ok = n.Value.(*protocol.AgentTurnCompletedNotification)
	return ok
}

func streamedText(r *recorder) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, e := range r.events {
		if n, ok := e.(controller.SessionNotification); ok {
			if d, ok := n.Value.(*protocol.AssistantTextDeltaNotification); ok {
				b.WriteString(d.TextDelta)
			}
		}
	}
	return b.String()
}

func TestPermissionTurn(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn:     &fakedaemon.Turn{Kind: "permission", Command: "npm test", Reply: "All tests pass."},
	})
	c, r := start(t, d, controller.Config{})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	if _, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AddUserMessage(ctx, protocol.AddUserMessageParams{SessionID: id, Text: "Run the tests"}); err != nil {
		t.Fatal(err)
	}
	e, next := r.wait(t, 0, "permission requested", func(e controller.Event) bool { _, ok := e.(controller.PermissionRequested); return ok })
	p := e.(controller.PermissionRequested).Permission
	if ws := c.Store().Session(id).WorkingState(); ws != protocol.DroidWorkingStateWaitingForToolConfirmation {
		t.Fatalf("working state while asked: %s", ws)
	}
	if p.SessionID != id || len(p.ToolUses) != 1 || p.ToolUses[0].ToolUse.Name != "Execute" {
		t.Fatalf("permission: %+v", p)
	}
	if got := c.PendingPermissions(id); len(got) != 1 {
		t.Fatalf("pending: %d", len(got))
	}
	if err := c.RespondToPermission(ctx, p.RequestID, controller.PermissionAnswer{SelectedOption: "not-an-option"}); err == nil {
		t.Fatal("an option the permission does not offer was taken")
	}
	if err := c.RespondToPermission(ctx, p.RequestID, controller.PermissionAnswer{SelectedOption: protocol.ToolConfirmationOutcomeProceedOnce}); err != nil {
		t.Fatal(err)
	}
	r.wait(t, next, "turn end", turnEnded)
	if got := c.PendingPermissions(""); len(got) != 0 {
		t.Fatalf("still pending: %+v", got)
	}
	if got := streamedText(r); !strings.Contains(got, "All tests pass.") {
		t.Fatalf("streamed %q", got)
	}
	if err := c.RespondToPermission(ctx, p.RequestID, controller.PermissionAnswer{SelectedOption: protocol.ToolConfirmationOutcomeProceedOnce}); err != controller.ErrPromptNotFound {
		t.Fatalf("second answer: %v", err)
	}
}

// The Daemon hands a Client that loads a Session the permission requests no
// Client answered yet (pendingPermissions), and stops once one is answered.
func TestALoadReportsAPermissionNoClientAnswered(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn:     &fakedaemon.Turn{Kind: "permission", Command: "npm test", Reply: "All tests pass."},
	})
	asker, r := start(t, d, controller.Config{})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	if _, err := asker.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := asker.AddUserMessage(ctx, protocol.AddUserMessageParams{SessionID: id, Text: "Run the tests"}); err != nil {
		t.Fatal(err)
	}
	e, next := r.wait(t, 0, "permission requested", func(e controller.Event) bool { _, ok := e.(controller.PermissionRequested); return ok })
	asked := e.(controller.PermissionRequested).Permission

	late, _ := start(t, d, controller.Config{})
	if _, err := late.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	got := late.PendingPermissions(id)
	if len(got) != 1 || got[0].RequestID != asked.RequestID || !got[0].Restored ||
		len(got[0].ToolUses) != 1 || got[0].ToolUses[0].ToolUse.Name != "Execute" || len(got[0].Options) != len(asked.Options) {
		t.Fatalf("pending after a load: %+v", got)
	}
	if err := late.RespondToPermission(ctx, asked.RequestID, controller.PermissionAnswer{SelectedOption: protocol.ToolConfirmationOutcomeProceedOnce}); err != nil {
		t.Fatal(err)
	}
	r.wait(t, next, "turn end", turnEnded)
	again, _ := start(t, d, controller.Config{})
	if _, err := again.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if got := again.PendingPermissions(id); len(got) != 0 {
		t.Fatalf("pending after the answer: %+v", got)
	}
}
func TestAskUserTurn(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn:     &fakedaemon.Turn{Kind: "askUser", Question: "Which database?", Options: []string{"Postgres", "SQLite"}},
	})
	c, r := start(t, d, controller.Config{})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	if _, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AddUserMessage(ctx, protocol.AddUserMessageParams{SessionID: id, Text: "Set up storage"}); err != nil {
		t.Fatal(err)
	}
	e, next := r.wait(t, 0, "AskUser requested", func(e controller.Event) bool { _, ok := e.(controller.AskUserRequested); return ok })
	a := e.(controller.AskUserRequested).AskUser
	if len(a.Questions) != 1 || a.Questions[0].Question != "Which database?" {
		t.Fatalf("questions: %+v", a.Questions)
	}
	if err := c.RespondToAskUser(ctx, a.RequestID, protocol.AskUserResult{}); err == nil {
		t.Fatal("an answer missing a question was taken")
	}
	q := a.Questions[0]
	if err := c.RespondToAskUser(ctx, a.RequestID, protocol.AskUserResult{Answers: []protocol.AskUserCollectedAnswer{{Index: q.Index, Question: q.Question, Answer: "SQLite"}}}); err != nil {
		t.Fatal(err)
	}
	r.wait(t, next, "turn end", turnEnded)
	if got := streamedText(r); !strings.Contains(got, "You chose SQLite.") {
		t.Fatalf("streamed %q", got)
	}
}

// droid 1.2 asks an Anthropic model's questions with a description per option.
func TestAskUserTurnWithOptionDescriptions(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn: &fakedaemon.Turn{Kind: "askUser", Question: "Which database?", Options: []string{"Postgres", "SQLite"},
			OptionDescriptions: []string{"A server, for many writers.", "One file, no server."}},
	})
	c, r := start(t, d, controller.Config{})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	if _, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AddUserMessage(ctx, protocol.AddUserMessageParams{SessionID: id, Text: "Set up storage"}); err != nil {
		t.Fatal(err)
	}
	e, _ := r.wait(t, 0, "AskUser requested", func(e controller.Event) bool { _, ok := e.(controller.AskUserRequested); return ok })
	a := e.(controller.AskUserRequested).AskUser
	if len(a.Questions) != 1 || strings.Join(a.Questions[0].OptionDescriptions, "|") != "A server, for many writers.|One file, no server." {
		t.Fatalf("questions: %+v", a.Questions)
	}
}

func TestQueuedAskUserTurn(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn: &fakedaemon.Turn{
			Kind: "queuedAskUser", Question: "Which database?", Options: []string{"Postgres", "SQLite"},
			Context: "The models look the same either way; I write them meanwhile.", Reply: "Writing the models meanwhile.",
		},
	})
	c, r := start(t, d, controller.Config{})
	other, ro := start(t, d, controller.Config{})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	for _, cl := range []*controller.Controller{c, other} {
		if _, err := cl.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var states []protocol.DroidWorkingState
	c.Store().Subscribe(func(e session.Event) {
		if e.Kind == session.EventWorkingStateChanged && e.SessionID == id {
			mu.Lock()
			states = append(states, c.Store().Session(id).WorkingState())
			mu.Unlock()
		}
	})
	if _, err := c.AddUserMessage(ctx, protocol.AddUserMessageParams{SessionID: id, Text: "Set up storage"}); err != nil {
		t.Fatal(err)
	}
	e, next := r.wait(t, 0, "AskUser requested", func(e controller.Event) bool { _, ok := e.(controller.AskUserRequested); return ok })
	a := e.(controller.AskUserRequested).AskUser
	if !a.Queued || len(a.Questions) != 1 || a.Questions[0].Context != "The models look the same either way; I write them meanwhile." {
		t.Fatalf("asked %+v", a)
	}
	_, onext := ro.wait(t, 0, "the other Client asked too", func(e controller.Event) bool { _, ok := e.(controller.AskUserRequested); return ok })

	// The agent goes on and its turn ends; the question stays.
	_, next = r.wait(t, next, "turn end", turnEnded)
	r.wait(t, next-1, "idle", func(controller.Event) bool {
		return c.Store().Session(id).WorkingState() == protocol.DroidWorkingStateIdle
	})
	mu.Lock()
	for _, ws := range states {
		if ws == protocol.DroidWorkingStateWaitingForToolConfirmation {
			t.Fatalf("the Session waited on a queued set: %v", states)
		}
	}
	mu.Unlock()
	if got := c.PendingAskUsers(id); len(got) != 1 || got[0].RequestID != a.RequestID {
		t.Fatalf("pending after the turn: %+v", got)
	}
	// Stopping the agent neither answers the set nor drops it.
	if err := c.InterruptSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(c.PendingAskUsers(id)) != 1 {
		t.Fatal("Esc dropped a queued set")
	}

	q := a.Questions[0]
	if err := c.RespondToAskUser(ctx, a.RequestID, protocol.AskUserResult{Answers: []protocol.AskUserCollectedAnswer{{Index: q.Index, Question: q.Question, Answer: "SQLite"}}}); err != nil {
		t.Fatal(err)
	}
	if len(c.PendingAskUsers(id)) != 0 {
		t.Fatal("answered set still pending")
	}
	// The other Client hears it was resolved.
	ro.wait(t, onext, "resolved on the other Client", func(e controller.Event) bool {
		res, ok := e.(controller.AskUserResolved)
		return ok && res.RequestID == a.RequestID
	})
	if len(other.PendingAskUsers(id)) != 0 {
		t.Fatal("the other Client still shows the set")
	}
	// The record starts a turn that reads the answer.
	r.wait(t, next, "the record's turn", turnEnded)
	if got := streamedText(r); !strings.Contains(got, "Noted: SQLite.") {
		t.Fatalf("streamed %q", got)
	}
}

// addUserMessages counts the add_user_message requests the Fake Daemon got.
func addUserMessages(t *testing.T, d *fakedaemon.Daemon) int {
	t.Helper()
	reqs, err := d.Requests()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range reqs {
		if r.Method == protocol.MethodAddUserMessage {
			n++
		}
	}
	return n
}

// queuedWhileBusy sends one message to start a long turn and a second one
// while it runs, which the Daemon holds and the store shows queued; it
// returns the second one's request id.
func queuedWhileBusy(t *testing.T, c *controller.Controller, id string) string {
	t.Helper()
	ctx := context.Background()
	if _, err := c.AddUserMessage(ctx, protocol.AddUserMessageParams{SessionID: id, Text: "Start"}); err != nil {
		t.Fatal(err)
	}
	const held = "held-message"
	if _, err := c.AddUserMessage(droid.WithRequestID(ctx, held), protocol.AddUserMessageParams{SessionID: id, Text: "And then this"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Store().Session(id).QueuedMessage(held); !ok {
		t.Fatal("the second message is not queued")
	}
	return held
}

// A message the Daemon held when the connection dropped stays queued and is
// not sent again: the reload finds it in the Daemon's queue, and it goes
// when the Daemon runs it.
func TestAQueuedMessageIsNotSentAgainAfterADrop(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn:     &fakedaemon.Turn{Kind: "reply", Deltas: []string{"a", "b", "c", "d", "e", "f"}, DelayMs: 300},
	})
	c, r := start(t, d, controller.Config{ReconnectDelay: 100 * time.Millisecond, MaxReconnectAttempts: 10})
	id := d.Sessions[0].SessionID
	if _, err := c.LoadSession(context.Background(), protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	held := queuedWhileBusy(t, c, id)
	if err := d.GoDown(); err != nil {
		t.Fatal(err)
	}
	_, next := r.wait(t, 0, "reconnecting", func(e controller.Event) bool {
		s, ok := e.(controller.StatusChanged)
		return ok && s.Status.Reconnecting
	})
	if _, ok := c.Store().Session(id).QueuedMessage(held); !ok {
		t.Fatal("the dropped connection took the queued message off")
	}
	if err := d.ComeBack(); err != nil {
		t.Fatal(err)
	}
	_, next = r.wait(t, next, "loaded again", func(e controller.Event) bool {
		l, ok := e.(controller.SessionLoaded)
		return ok && l.SessionID == id
	})
	if _, ok := c.Store().Session(id).QueuedMessage(held); !ok {
		t.Fatal("the message the Daemon holds is not queued after the reload")
	}
	r.wait(t, next, "the held message's turn", func(e controller.Event) bool {
		n, ok := e.(controller.SessionNotification)
		if !ok {
			return false
		}
		cm, ok := n.Value.(*protocol.CreateMessageNotification)
		return ok && cm.RequestID == held
	})
	if _, ok := c.Store().Session(id).QueuedMessage(held); ok {
		t.Fatal("still queued after its create_message")
	}
	if n := addUserMessages(t, d); n != 2 {
		t.Fatalf("%d add_user_message requests, want 2", n)
	}
}

// A message the Daemon took into a turn while the connection was down is
// not in its queue at the reload, but it is admitted: it stays queued and is
// not sent again.
func TestAMessageTheDaemonTookDuringADropIsNotSentAgain(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn:     &fakedaemon.Turn{Kind: "reply", Deltas: []string{"a", "b", "c", "d", "e", "f"}, DelayMs: 300},
	})
	c, r := start(t, d, controller.Config{ReconnectDelay: 100 * time.Millisecond, ReconnectBackoff: 1, MaxReconnectAttempts: 100})
	id := d.Sessions[0].SessionID
	if _, err := c.LoadSession(context.Background(), protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	held := queuedWhileBusy(t, c, id)
	if err := d.GoDown(); err != nil {
		t.Fatal(err)
	}
	_, next := r.wait(t, 0, "reconnecting", func(e controller.Event) bool {
		s, ok := e.(controller.StatusChanged)
		return ok && s.Status.Reconnecting
	})
	// The first turn (1.8s) ends while the Daemon is unreachable, and the
	// held message's turn starts.
	time.Sleep(2 * time.Second)
	if err := d.ComeBack(); err != nil {
		t.Fatal(err)
	}
	r.wait(t, next, "loaded again", func(e controller.Event) bool {
		l, ok := e.(controller.SessionLoaded)
		if !ok || l.SessionID != id {
			return false
		}
		if l.Result.IsAgentLoopInProgress == nil || !*l.Result.IsAgentLoopInProgress || len(l.Result.QueuedMessages) != 0 {
			t.Fatalf("the held message's turn is not running at the reload: %+v", l.Result)
		}
		return true
	})
	if _, ok := c.Store().Session(id).QueuedMessage(held); !ok {
		t.Fatal("the message the Daemon took is not queued after the reload")
	}
	time.Sleep(300 * time.Millisecond)
	if n := addUserMessages(t, d); n != 2 {
		t.Fatalf("%d add_user_message requests, want 2", n)
	}
}

func backgroundChangedEvent(e controller.Event) bool {
	n, ok := e.(controller.SessionNotification)
	return ok && n.Raw.Type == "background_processes_changed"
}

// A background process a turn leaves running shows on its Session, from the
// live notification and from a load, until daemon.kill_background_process
// stops it.
func TestBackgroundProcessesFollowTheDaemon(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn:     &fakedaemon.Turn{Kind: "backgroundProcess", Command: "npm run dev", Reply: "The dev server runs.", Pid: 4242},
	})
	c, r := start(t, d, controller.Config{})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	if _, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AddUserMessage(ctx, protocol.AddUserMessageParams{SessionID: id, Text: "Start the dev server"}); err != nil {
		t.Fatal(err)
	}
	_, next := r.wait(t, 0, "the process started", backgroundChangedEvent)
	_, next = r.wait(t, next, "turn ended", turnEnded)
	s := c.Store().Session(id)
	procs := s.BackgroundProcesses()
	if len(procs) != 1 || procs[0].Pid != 4242 || procs[0].Command != "npm run dev" || procs[0].ToolUseID != procs[0].ID || procs[0].OutputFile == "" {
		t.Fatalf("processes %+v", procs)
	}
	// The call's answer is droid's launch text, which Clients also read.
	launch := false
	for _, m := range s.Messages() {
		for _, b := range m.Content {
			if b.Type == protocol.ContentBlockTypeToolResult && strings.Contains(string(b.Raw), "Background process started (PID: 4242)\\nCommand: npm run dev\\nOutput: "+procs[0].OutputFile) {
				launch = true
			}
		}
	}
	if !launch {
		t.Fatalf("no launch text in %+v", s.Messages())
	}

	// A load brings them as well.
	c.Forget(id)
	res, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id})
	if err != nil {
		t.Fatal(err)
	}
	if res.BackgroundProcesses == nil || len(c.Store().Session(id).BackgroundProcesses()) != 1 {
		t.Fatalf("after a load %+v", res.BackgroundProcesses)
	}

	cl, err := c.Client()
	if err != nil {
		t.Fatal(err)
	}
	killed, err := cl.KillBackgroundProcess(ctx, protocol.KillBackgroundProcessParams{SessionID: id, ProcessID: procs[0].ID})
	if err != nil || !killed.Killed {
		t.Fatalf("kill: %+v, %v", killed, err)
	}
	r.wait(t, next, "the process gone", backgroundChangedEvent)
	if got := c.Store().Session(id).BackgroundProcesses(); got != nil {
		t.Fatalf("after the kill %+v", got)
	}
	again, err := cl.KillBackgroundProcess(ctx, protocol.KillBackgroundProcessParams{SessionID: id, ProcessID: procs[0].ID})
	if err != nil || again.Killed {
		t.Fatalf("killed twice: %+v, %v", again, err)
	}
	r.wait(t, next, "the turn on the command's end", func(e controller.Event) bool {
		n, ok := e.(controller.SessionNotification)
		if !ok {
			return false
		}
		cm, ok := n.Value.(*protocol.AgentTurnCompletedNotification)
		return ok && cm.TurnID == "execute-completion:"+procs[0].ToolUseID
	})
}

// A Script a turn leaves running in the background counts as background
// work until it ends; its notify() and its end come as model-only messages
// that each start a turn.
func TestABackgroundScriptCountsAsBackgroundWork(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn: &fakedaemon.Turn{Kind: "backgroundScript", Command: "ocr-status", ToolOutput: "2 pages/s", Reply: "I will report.",
			Notification: "2 pages/s", NotificationReply: "The OCR runs at 2 pages a second.", DelayMs: 300},
	})
	c, r := start(t, d, controller.Config{})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	if _, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	s := c.Store().Session(id)
	if n, known := s.BackgroundWork(); n != 0 || !known {
		t.Fatalf("on load %d %v", n, known)
	}
	if _, err := c.AddUserMessage(ctx, protocol.AddUserMessageParams{SessionID: id, Text: "Check on the OCR"}); err != nil {
		t.Fatal(err)
	}
	turnOf := func(prefix string) func(controller.Event) bool {
		return func(e controller.Event) bool {
			n, ok := e.(controller.SessionNotification)
			if !ok {
				return false
			}
			cm, ok := n.Value.(*protocol.AgentTurnCompletedNotification)
			return ok && strings.HasPrefix(cm.TurnID, prefix)
		}
	}
	idle := func(e controller.Event) bool {
		n, ok := e.(controller.SessionNotification)
		if !ok {
			return false
		}
		w, ok := n.Value.(*protocol.DroidWorkingStateChangedNotification)
		return ok && w.NewState == protocol.DroidWorkingStateIdle
	}
	_, next := r.wait(t, 0, "idle after the turn", idle)
	if n, _ := s.BackgroundWork(); n != 1 {
		t.Fatalf("with the Script running %d", n)
	}
	// A load reports it too.
	c.Forget(id)
	res, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id})
	if err != nil {
		t.Fatal(err)
	}
	s = c.Store().Session(id)
	if res.BackgroundWork == nil || *res.BackgroundWork != 1 {
		t.Fatalf("load result %v", res.BackgroundWork)
	}
	if n, _ := s.BackgroundWork(); n != 1 {
		t.Fatalf("after a load %d", n)
	}
	_, next = r.wait(t, next, "the turn on the notification", turnOf("script:notify:"+id+":"))
	_, next = r.wait(t, next, "the turn on the Script's end", turnOf("script-completion:"+id+":"))
	r.wait(t, next, "idle after the Script ended", idle)
	if n, _ := s.BackgroundWork(); n != 0 {
		t.Fatalf("after the Script ended %d", n)
	}
	var notified, nested, ended bool
	for _, m := range s.Messages() {
		switch {
		case strings.HasPrefix(m.ID, "script:notify:"):
			notified = m.Visibility == protocol.MessageVisibilityLLMOnly && strings.Contains(string(m.Content[0].Raw), `Script notification:\n2 pages/s`)
		case strings.HasPrefix(m.ID, "repl-tool-call:"):
			nested = strings.Contains(string(m.Content[0].Raw), `"scriptExecution"`)
		case strings.HasPrefix(m.ID, "script-completion:"):
			ended = strings.Contains(string(m.Content[0].Raw), `\"status\":\"completed\"`)
		}
	}
	if !notified || !nested || !ended {
		t.Fatalf("notified %v, nested %v, ended %v: %+v", notified, nested, ended, s.Messages())
	}
}
func TestReconnectLoadsSessionsAgain(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn:     &fakedaemon.Turn{Kind: "reply", Deltas: []string{"back ", "again"}},
	})
	c, r := start(t, d, controller.Config{ReconnectDelay: 200 * time.Millisecond, MaxReconnectAttempts: 10})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	if _, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if err := d.GoDown(); err != nil {
		t.Fatal(err)
	}
	_, next := r.wait(t, 0, "reconnecting", func(e controller.Event) bool {
		s, ok := e.(controller.StatusChanged)
		return ok && s.Status.Reconnecting && !s.Status.Connected
	})
	if _, err := c.Client(); err != controller.ErrNotConnected {
		t.Fatalf("client while down: %v", err)
	}
	if err := d.ComeBack(); err != nil {
		t.Fatal(err)
	}
	_, next = r.wait(t, next, "session loaded again", func(e controller.Event) bool {
		l, ok := e.(controller.SessionLoaded)
		return ok && l.SessionID == id
	})
	if !c.Status().Connected {
		t.Fatal("not connected after reload")
	}
	if _, err := c.AddUserMessage(ctx, protocol.AddUserMessageParams{SessionID: id, Text: "Still there?"}); err != nil {
		t.Fatal(err)
	}
	r.wait(t, next, "idle after the turn", func(e controller.Event) bool {
		n, ok := e.(controller.SessionNotification)
		if !ok {
			return false
		}
		s, ok := n.Value.(*protocol.DroidWorkingStateChangedNotification)
		return ok && s.NewState == protocol.DroidWorkingStateIdle
	})
	if got := streamedText(r); got != "back again" {
		t.Fatalf("streamed %q", got)
	}
	s := c.Store().Session(id)
	if s == nil {
		t.Fatal("session not in the store")
	}
	msgs := s.Messages()
	last := msgs[len(msgs)-1]
	if last.Role != "assistant" || len(last.Content) == 0 {
		t.Fatalf("last message %+v", last)
	}
	if ws := s.WorkingState(); ws != protocol.DroidWorkingStateIdle {
		t.Fatalf("working state %s", ws)
	}
	if q := s.QueuedMessages(); len(q) != 0 {
		t.Fatalf("queued %+v", q)
	}
}

// The Daemon cleans up a Session's worker after a while idle; the next
// session-scoped call loads it again first, as the TS SDK's
// ensureSessionLoaded does.
func TestACallLoadsASessionTheDaemonCleanedUp(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn:     &fakedaemon.Turn{Kind: "reply", Deltas: []string{"awake"}},
	})
	c, r := start(t, d, controller.Config{})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	if _, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if err := d.Notify(id, map[string]any{"type": "session_inactivity", "message": "Session cleaned up after inactivity", "timestamp": 1, "timeoutSeconds": 1800}); err != nil {
		t.Fatal(err)
	}
	_, next := r.wait(t, 0, "the inactivity", func(e controller.Event) bool {
		n, ok := e.(controller.SessionNotification)
		if !ok {
			return false
		}
		_, ok = n.Value.(*protocol.SessionInactivityNotification)
		return ok
	})
	if _, err := c.AddUserMessage(ctx, protocol.AddUserMessageParams{SessionID: id, Text: "Still there?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.WaitForRequest(protocol.MethodLoadSession, 2); err != nil {
		t.Fatalf("the Session was not loaded again: %v", err)
	}
	r.wait(t, next, "turn end", turnEnded)
}

// The load before a call to a Session the Daemon cleaned up is a request
// of its own: the call's request id and response hook stay with the call.
// Its hook used to run on the load's result, so an idle Session showed a
// turn that started and ended before the message went out.
func TestTheLoadBeforeACallKeepsNoneOfTheCallsRequest(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn:     &fakedaemon.Turn{Kind: "reply", Deltas: []string{"awake"}},
	})
	var mu sync.Mutex
	ids := map[string][]string{}
	c, r := start(t, d, controller.Config{Record: func(dir droid.Direction, frame []byte) {
		var f struct {
			ID     string `json:"id"`
			Method string `json:"method"`
		}
		if dir == droid.Sent && json.Unmarshal(frame, &f) == nil && f.Method != "" {
			mu.Lock()
			ids[f.Method] = append(ids[f.Method], f.ID)
			mu.Unlock()
		}
	}})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	if _, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if err := d.Notify(id, map[string]any{"type": "session_inactivity", "message": "Session cleaned up after inactivity", "timestamp": 1, "timeoutSeconds": 1800}); err != nil {
		t.Fatal(err)
	}
	_, next := r.wait(t, 0, "the inactivity", func(e controller.Event) bool {
		n, ok := e.(controller.SessionNotification)
		if !ok {
			return false
		}
		_, ok = n.Value.(*protocol.SessionInactivityNotification)
		return ok
	})
	store := c.Store()
	var whileLoading []protocol.DroidWorkingState
	store.Subscribe(func(e session.Event) {
		if e.Kind == session.EventWorkingStateChanged && e.SessionID == id && store.LoadState(id) != session.Loaded {
			mu.Lock()
			whileLoading = append(whileLoading, store.Session(id).WorkingState())
			mu.Unlock()
		}
	})
	if _, err := c.AddUserMessage(droid.WithRequestID(ctx, "the-message"), protocol.AddUserMessageParams{SessionID: id, Text: "Still there?"}); err != nil {
		t.Fatal(err)
	}
	r.wait(t, next, "turn end", turnEnded)
	mu.Lock()
	defer mu.Unlock()
	if len(whileLoading) > 0 {
		t.Errorf("working states while the Session loaded again: %v", whileLoading)
	}
	if loads := ids[protocol.MethodLoadSession]; len(loads) != 2 || loads[1] == "the-message" {
		t.Errorf("load_session ids %v", loads)
	}
	if sent := ids[protocol.MethodAddUserMessage]; len(sent) != 1 || sent[0] != "the-message" {
		t.Errorf("add_user_message ids %v", sent)
	}
}

// A Session's own MCP servers, such as a loopback one serving in-process
// tools, are part of its spawn options: a load after the Daemon cleaned up
// its worker passes them again.
func TestALoadAgainKeepsTheSessionsMCPServers(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Turn:             &fakedaemon.Turn{Kind: "reply", Deltas: []string{"awake"}},
		ValidDirectories: []string{"/Users/dev/acme-web"},
	})
	c, r := start(t, d, controller.Config{})
	ctx := context.Background()
	server := json.RawMessage(`{"type":"http","name":"tools","url":"http://127.0.0.1:1/mcp"}`)
	init, err := c.InitializeSession(ctx, protocol.InitializeSessionParams{Cwd: "/Users/dev/acme-web", MCPServers: []json.RawMessage{server}})
	if err != nil {
		t.Fatal(err)
	}
	id := init.SessionID
	if err := d.Notify(id, map[string]any{"type": "session_inactivity", "message": "Session cleaned up after inactivity", "timestamp": 1, "timeoutSeconds": 1800}); err != nil {
		t.Fatal(err)
	}
	_, next := r.wait(t, 0, "the inactivity", func(e controller.Event) bool {
		n, ok := e.(controller.SessionNotification)
		if !ok {
			return false
		}
		_, ok = n.Value.(*protocol.SessionInactivityNotification)
		return ok
	})
	if _, err := c.AddUserMessage(ctx, protocol.AddUserMessageParams{SessionID: id, Text: "Still there?"}); err != nil {
		t.Fatal(err)
	}
	load, err := d.WaitForRequest(protocol.MethodLoadSession, 1)
	if err != nil {
		t.Fatalf("the Session was not loaded again: %v", err)
	}
	var p struct {
		MCPServers []json.RawMessage `json:"mcpServers"`
	}
	_ = json.Unmarshal(load.Params, &p)
	if len(p.MCPServers) != 1 || string(p.MCPServers[0]) != string(server) {
		t.Errorf("load_session %s", load.Params)
	}
	r.wait(t, next, "turn end", turnEnded)
}

func TestConnectWaitsForTheDaemon(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{})
	if err := d.GoDown(); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(1500 * time.Millisecond)
		d.ComeBack()
	}()
	// Attempts against a Daemon that is not up do not count, so one is enough.
	start(t, d, controller.Config{MaxConnectAttempts: 1})
}

func TestRefusedCredentialStopsConnect(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{})
	c := controller.New(controller.Config{URL: strings.Replace(d.URL, "token=", "token=wrong", 1)})
	defer c.Close()
	begin := time.Now()
	err := c.Connect(context.Background())
	ce, ok := err.(*controller.ConnectionError)
	if !ok || ce.Reason != controller.ReasonAuthRejected || ce.Retryable {
		t.Fatalf("want a refused credential, got %v", err)
	}
	if time.Since(begin) > 3*time.Second {
		t.Fatal("kept trying a refused credential")
	}
}

func TestResolveURLIsAskedOnEveryConnect(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{})
	var mu sync.Mutex
	asked := 0
	c := controller.New(controller.Config{
		URL: "ws://127.0.0.1:1/unused",
		ResolveURL: func(context.Context) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			asked++
			if asked == 1 {
				return "", errors.New("not started yet")
			}
			return d.URL, nil
		},
		Credential:         func(context.Context) (*droid.Credential, error) { return &droid.Credential{APIKey: "fk-test"}, nil },
		MaxConnectAttempts: 1,
	})
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// A URL not known yet counts as a Daemon not spawned, so one attempt waits for it.
	if err := c.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if asked != 2 {
		t.Fatalf("asked %d times", asked)
	}
}

func TestAddUserMessageKeepsTheCallersRequestID(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
		Turn:     &fakedaemon.Turn{Kind: "reply", Deltas: []string{"ok"}},
	})
	c, r := start(t, d, controller.Config{})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	if _, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AddUserMessage(droid.WithRequestID(ctx, "req-1"), protocol.AddUserMessageParams{SessionID: id, Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	r.wait(t, 0, "create_message echoing req-1", func(e controller.Event) bool {
		n, ok := e.(controller.SessionNotification)
		if !ok {
			return false
		}
		m, ok := n.Value.(*protocol.CreateMessageNotification)
		return ok && m.RequestID == "req-1"
	})
}

// A subagent resumed for another Task is announced again; its Session is
// loaded again, so that the notifications of the new run reach the Client
// and its run ends when the subagent's turn does.
func TestAResumedSubagentIsLoadedAgain(t *testing.T) {
	const main, child = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	d := fakedaemon.Start(t, fakedaemon.Scenario{Sessions: []fakedaemon.SessionSpec{
		{Title: "Main", Cwd: "/Users/dev/acme-web", Extra: map[string]any{"sessionId": main}},
		{Title: "Worker: Fix it", Cwd: "/Users/dev/acme-web", Extra: map[string]any{"sessionId": child}},
	}})
	c, _ := start(t, d, controller.Config{})
	if _, err := c.LoadSession(context.Background(), protocol.LoadSessionParams{SessionID: main}); err != nil {
		t.Fatal(err)
	}
	loadsOfChild := func(n int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			reqs, err := d.Requests()
			if err != nil {
				t.Fatal(err)
			}
			got := 0
			for _, r := range reqs {
				if r.Method == protocol.MethodLoadSession && strings.Contains(string(r.Params), child) {
					got++
				}
			}
			if got >= n {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the subagent was loaded %d times, want %d", got, n)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	status := func(want protocol.TaskInvocationStatus) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			sum, _ := c.Store().SubagentInvocationSummary(child)
			if sum.Status == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("subagent status %q, want %q", sum.Status, want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	announce := func(toolUse string) {
		t.Helper()
		if err := d.Notify(main, map[string]any{"type": "child_session_available", "childSessionId": child, "toolUseId": toolUse,
			"subagentType": "worker", "description": "Fix it", "timestamp": 1}); err != nil {
			t.Fatal(err)
		}
	}
	finish := func() {
		t.Helper()
		if err := d.Notify(child, map[string]any{"type": "agent_turn_completed", "reason": "completed", "tokenUsage": map[string]any{
			"inputTokens": 0, "outputTokens": 0, "cacheCreationTokens": 0, "cacheReadTokens": 0, "thinkingTokens": 0, "factoryCredits": 0,
		}}); err != nil {
			t.Fatal(err)
		}
	}

	announce("toolu_first")
	loadsOfChild(1)
	status(protocol.TaskInvocationStatusRunning)
	finish()
	status(protocol.TaskInvocationStatusCompleted)

	announce("toolu_second")
	status(protocol.TaskInvocationStatusRunning)
	loadsOfChild(2)
	finish()
	status(protocol.TaskInvocationStatusCompleted)
}

// Closing a Session broadcasts session_closed, so every attached Client
// drops it from its Store; a written Session stays on the Daemon to be
// loaded again, while an unwritten draft is deleted and loading it answers
// ErrSessionNotFound (-32004) without crashing the Fake Daemon.
func TestClosingASessionNotifiesSessionClosedAndDropsItFromTheStore(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web", Messages: []fakedaemon.Message{{Role: "user", Text: "hi"}}}},
	})
	c1, r1 := start(t, d, controller.Config{})
	c2, _ := start(t, d, controller.Config{})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	if _, err := c1.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := c2.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	if err := c2.CloseSession(ctx, protocol.CloseSessionParams{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	r1.wait(t, 0, "session_closed on c1", func(e controller.Event) bool {
		n, ok := e.(controller.SessionNotification)
		if !ok || n.SessionID != id {
			return false
		}
		_, ok = n.Value.(*protocol.SessionClosedNotification)
		return ok
	})
	if c1.Store().Session(id) != nil {
		t.Fatal("c1's Store still holds the closed Session")
	}
	if _, err := c1.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id}); err != nil {
		t.Fatalf("reload closed Session: %v", err)
	}

	draft, err := c2.InitializeSession(ctx, protocol.InitializeSessionParams{Cwd: "/Users/dev/acme-web"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c2.CloseSession(ctx, protocol.CloseSessionParams{SessionID: draft.SessionID}); err != nil {
		t.Fatal(err)
	}
	if _, err := c1.LoadSession(ctx, protocol.LoadSessionParams{SessionID: draft.SessionID}); !errors.Is(err, controller.ErrSessionNotFound) {
		t.Fatalf("load closed draft: %v, want ErrSessionNotFound", err)
	}
	r1.wait(t, 0, "SessionNotFound for the deleted draft", func(e controller.Event) bool {
		nf, ok := e.(controller.SessionNotFound)
		return ok && nf.SessionID == draft.SessionID
	})
}

// daemon.load_session reports the working state the Daemon holds for a
// Session, as droid 1.4.1 does: a Session it told nothing of is idle, and one
// working when another Client loads it stays working, so that Client's
// sidebar does not show it idle until its next notification.
func TestALoadReportsTheSessionsWorkingState(t *testing.T) {
	d := fakedaemon.Start(t, fakedaemon.Scenario{
		Sessions: []fakedaemon.SessionSpec{{Title: "Chat", Cwd: "/Users/dev/acme-web"}},
	})
	c, _ := start(t, d, controller.Config{})
	ctx := context.Background()
	id := d.Sessions[0].SessionID
	loaded, err := c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.WorkingState != protocol.DroidWorkingStateIdle {
		t.Fatalf("a Session nobody told of is %q", loaded.WorkingState)
	}
	if err := d.Notify(id, map[string]any{"type": "droid_working_state_changed", "newState": "thinking"}); err != nil {
		t.Fatal(err)
	}
	loaded, err = c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.WorkingState != protocol.DroidWorkingStateThinking || loaded.IsAgentLoopInProgress == nil || !*loaded.IsAgentLoopInProgress {
		t.Fatalf("a working Session loads as %q, loop %v", loaded.WorkingState, loaded.IsAgentLoopInProgress)
	}
	if got := c.Store().Session(id).WorkingState(); got != protocol.DroidWorkingStateThinking {
		t.Fatalf("the Store's state after the load is %q", got)
	}
	if err := d.Notify(id, map[string]any{"type": "droid_working_state_changed", "newState": "idle"}); err != nil {
		t.Fatal(err)
	}
	loaded, err = c.LoadSession(ctx, protocol.LoadSessionParams{SessionID: id})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.WorkingState != protocol.DroidWorkingStateIdle {
		t.Fatalf("an idle Session loads as %q", loaded.WorkingState)
	}
}
