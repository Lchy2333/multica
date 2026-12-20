package service

import (
	"errors"
	"github.com/jackc/pgx/v5/pgtype"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func callerAutomationRuntime(t *testing.T, f *testutil.Fixture, owner string) string {
	t.Helper()
	return f.Runtime(t, "Caller Codex", testutil.Cols{
		"owner_id": owner, "provider": "codex", "runtime_mode": "local",
	})
}

func callerAutomationAgent(t *testing.T, f principalFixture) string {
	t.Helper()
	id := f.Agent(t, "Caller automation", "", testutil.Cols{
		"runtime_binding_mode": "caller", "runtime_provider": "codex", "runtime_mode": "local",
		"permission_mode": "public_to", "visibility": "workspace",
	})
	f.Insert(t, "agent_invocation_target", testutil.Cols{
		"agent_id": id, "target_type": "workspace", "target_id": f.WorkspaceID,
	})
	return id
}

func assertCallerAutomationRoute(t *testing.T, task db.AgentTaskQueue, member, runtime string) {
	t.Helper()
	if task.OriginatorUserID != parseTestUUID(t, member) || task.RuntimeID != parseTestUUID(t, runtime) {
		t.Fatalf("task %v route = (%v, %v), want member %s and runtime %s", task.ID, task.OriginatorUserID, task.RuntimeID, member, runtime)
	}
}

func TestCallerRuntimeAutopilotTriggers(t *testing.T) {
	for _, tc := range []struct {
		name, mode, source string
	}{
		{"schedule", "run_only", "schedule"},
		{"webhook", "run_only", "webhook"},
		{"issue", "create_issue", "schedule"},
		{"manual", "run_only", "manual"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f, owner := newPrincipalFixture(t)
			caller := f.member(t, "automation-caller")
			callerAutomationRuntime(t, f.Fixture, owner)
			runtime := callerAutomationRuntime(t, f.Fixture, caller)
			agent := callerAutomationAgent(t, f)
			triggerOwner := caller
			if tc.source == "manual" {
				triggerOwner = owner
			}
			autopilotID, triggerID := f.autopilotWithTrigger(t, agent, owner, triggerOwner)
			autopilotUUID, triggerUUID := parseTestUUID(t, autopilotID), parseTestUUID(t, triggerID)
			if tc.mode == "create_issue" {
				f.Exec(t, "UPDATE autopilot SET execution_mode = 'create_issue' WHERE id = $1", autopilotID)
				if err := f.q.SeedIssueStatusEntries(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
					t.Fatal(err)
				}
			}
			ap, err := f.q.GetAutopilot(ctx, autopilotUUID)
			if err != nil {
				t.Fatal(err)
			}
			var run *db.AutopilotRun
			switch tc.source {
			case "webhook":
				f.Exec(t, "UPDATE autopilot_trigger SET kind = 'webhook', cron_expression = NULL WHERE id = $1", triggerID)
				delivery := f.Insert(t, "webhook_delivery", testutil.Cols{
					"workspace_id": f.WorkspaceID, "autopilot_id": autopilotID, "trigger_id": triggerID, "provider": "generic",
				})
				run, err = f.svc.DispatchAutopilotForWebhookDelivery(ctx, ap, triggerUUID, []byte(`{"user_id":"ignored"}`), parseTestUUID(t, delivery))
			case "manual":
				run, _, err = f.svc.DispatchAutopilotManual(ctx, ap, triggerUUID, nil, parseTestUUID(t, caller))
			default:
				run, err = f.svc.DispatchAutopilot(ctx, ap, triggerUUID, tc.source, nil)
			}
			if err != nil || run == nil || !run.TaskID.Valid {
				t.Fatalf("dispatch = %+v, %v", run, err)
			}
			task, err := f.svc.TaskSvc.ClaimTaskForRuntime(ctx, parseTestUUID(t, runtime))
			if err != nil || task == nil || task.ID != run.TaskID {
				t.Fatalf("claim on caller runtime = %+v, %v", task, err)
			}
			assertCallerAutomationRoute(t, *task, caller, runtime)
		})
	}
}

func TestCallerRuntimeIssueWakeupWaitsForCreator(t *testing.T) {
	f, s, issue, _ := wakeFixture(t)
	agent := callerAutomationAgent(t, f)
	creator := f.member(t, "wakeup-creator")
	callerAutomationRuntime(t, f.Fixture, f.UserID)
	runtime := callerAutomationRuntime(t, f.Fixture, creator)
	w, err := s.Create(t.Context(), issue, parseTestUUID(t, creator), pgtype.UUID{}, WakeupInput{
		AgentID: agent, Kind: "at", AfterSeconds: 600, Instruction: "check the result",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE issue_wakeup SET next_fire_at = now() - interval '1 second' WHERE id = $1", w.ID)
	f.Exec(t, "UPDATE agent_runtime SET status = 'offline' WHERE id = $1", runtime)
	if err := s.dispatch(t.Context(), w); !errors.Is(err, ErrCallerNoRuntime) {
		t.Fatalf("dispatch with only the agent owner's runtime online = %v", err)
	}
	f.Exec(t, "UPDATE agent_runtime SET status = 'online' WHERE id = $1", runtime)
	wakeDispatch(t, s, w)
	task, err := s.Tasks.ClaimTaskForRuntime(t.Context(), parseTestUUID(t, runtime))
	if err != nil || task == nil || task.IssueID != issue {
		t.Fatalf("claim wakeup = %+v, %v", task, err)
	}
	assertCallerAutomationRoute(t, *task, creator, runtime)
}

func TestCallerRuntimeChatWakeupUsesRequester(t *testing.T) {
	f := newChatWakeupFixture(t)
	runtime := callerAutomationRuntime(t, f.fx, f.fx.UserID)
	f.fx.Exec(t, `UPDATE agent SET runtime_id = NULL, runtime_binding_mode = 'caller', runtime_provider = 'codex'
		WHERE id = $1`, f.source.AgentID)
	f.at(time.Now().Add(-time.Hour))
	w := f.create(t, ChatWakeupInput{AfterSeconds: 60})
	f.at(time.Now())
	task, _ := f.turn(t, f.process(t, w.ID))
	assertCallerAutomationRoute(t, task, f.fx.UserID, runtime)
}

func TestCallerRuntimeChannelChatUsesSender(t *testing.T) {
	ctx := t.Context()
	f, installer := newPrincipalFixture(t)
	sender := f.member(t, "channel-sender")
	callerAutomationRuntime(t, f.Fixture, installer)
	runtime := callerAutomationRuntime(t, f.Fixture, sender)
	agent := callerAutomationAgent(t, f)
	sessionID := seedChannelChatSession(t, ctx, f.Pool, f.WorkspaceID, agent, installer)
	appendChannelUserMessage(t, ctx, f.Pool, sessionID, "channel input")
	session, err := f.q.GetChatSession(ctx, parseTestUUID(t, sessionID))
	if err != nil {
		t.Fatal(err)
	}
	var binding string
	var revision int64
	f.QueryRow(t, "SELECT id, route_revision FROM channel_chat_session_binding WHERE chat_session_id = $1", session.ID).Scan(&binding, &revision)
	task, err := f.svc.TaskSvc.EnqueueChannelChatTask(ctx, session, parseTestUUID(t, sender), false, 1, parseTestUUID(t, binding), revision)
	if err != nil {
		t.Fatal(err)
	}
	assertCallerAutomationRoute(t, task, sender, runtime)
}

func TestCallerRuntimeChildDoneUsesParentOriginator(t *testing.T) {
	ctx := t.Context()
	f, s, issue, _ := wakeFixture(t)
	agent := callerAutomationAgent(t, f)
	creator := f.member(t, "parent-creator")
	callerAutomationRuntime(t, f.Fixture, f.UserID)
	runtime := callerAutomationRuntime(t, f.Fixture, creator)
	f.Exec(t, "UPDATE issue SET status = 'in_progress', assignee_type = 'agent', assignee_id = $2, creator_id = $3 WHERE id = $1",
		issue, agent, creator)
	child := f.Issue(t, "Child", testutil.Cols{"parent_issue_id": issue, "status": "in_progress"})
	f.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id = $1", issue)
	if err := s.ProcessChildEvents(ctx, issue); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE issue SET status = 'done' WHERE id = $1", child)
	if err := s.ProcessChildEvents(ctx, issue); err != nil {
		t.Fatal(err)
	}
	task, err := s.Tasks.ClaimTaskForRuntime(ctx, parseTestUUID(t, runtime))
	if err != nil || task == nil || task.IssueID != issue {
		t.Fatalf("claim child completion wakeup = %+v, %v", task, err)
	}
	var systemRule string
	f.QueryRow(t, "SELECT context->>'wakeup_system' FROM agent_task_queue WHERE id = $1", task.ID).Scan(&systemRule)
	if systemRule != SystemRuleChildDone {
		t.Fatalf("task system rule = %q, want %q", systemRule, SystemRuleChildDone)
	}
	assertCallerAutomationRoute(t, *task, creator, runtime)
}
