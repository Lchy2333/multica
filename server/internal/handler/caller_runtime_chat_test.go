package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func TestCallerRuntimeDirectChat(t *testing.T) {
	ctx := t.Context()
	memberB := createPlainMember(t, fmt.Sprintf("caller-%s@example.test", t.Name()))
	flags := featureflag.NewStaticProvider()
	flags.Set(featureflags.CallerRuntimeBinding, featureflag.Rule{Default: true})
	handler := *testHandler
	handler.FeatureFlags = featureflag.NewService(flags)

	create := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/agents", map[string]any{
		"name": "Caller Runtime Chat", "visibility": "workspace",
		"runtime_binding_mode": "caller", "runtime_provider": "codex", "max_concurrent_tasks": 4,
	}))
	w := httptest.NewRecorder()
	handler.CreateAgent(w, create)
	if w.Code != http.StatusCreated {
		t.Fatalf("create caller agent: %d %s", w.Code, w.Body)
	}
	var agent AgentResponse
	if err := json.Unmarshal(w.Body.Bytes(), &agent); err != nil {
		t.Fatal(err)
	}
	if agent.RuntimeBindingMode != "caller" || agent.RuntimeProvider != "codex" || agent.RuntimeID != "" {
		t.Fatalf("unexpected binding: mode=%s provider=%s runtime=%s", agent.RuntimeBindingMode, agent.RuntimeProvider, agent.RuntimeID)
	}
	t.Cleanup(func() {
		dbfx.Exec(t, "DELETE FROM agent WHERE id = $1", agent.ID)
	})

	type caller struct {
		user, runtime, session string
	}
	newCaller := func(user string) caller {
		return caller{
			user: user,
			runtime: dbfx.Runtime(t, "Caller Codex", testutil.Cols{
				"owner_id": user, "provider": "codex", "runtime_mode": "local", "daemon_id": "caller-chat-" + user,
			}),
			session: dbfx.ChatSession(t, agent.ID, testutil.Cols{
				"creator_id": user, "explicitly_created_at": testutil.Raw("now()"),
			}),
		}
	}
	a, b := newCaller(testUserID), newCaller(memberB)
	send := func(c caller, wantStatus int) string {
		t.Helper()
		member, err := handler.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
			UserID: parseUUID(c.user), WorkspaceID: parseUUID(testWorkspaceID),
		})
		if err != nil {
			t.Fatal(err)
		}
		req := newRequestAsUser(c.user, http.MethodPost, "/api/chat-sessions/"+c.session+"/messages", map[string]string{"content": "hello"})
		req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, member))
		w := httptest.NewRecorder()
		handler.SendChatMessage(w, withURLParam(req, "sessionId", c.session))
		if w.Code != wantStatus {
			t.Fatalf("send chat: %d %s", w.Code, w.Body)
		}
		if wantStatus != http.StatusCreated {
			return ""
		}
		var sent SendChatMessageResponse
		if err := json.Unmarshal(w.Body.Bytes(), &sent); err != nil {
			t.Fatal(err)
		}
		task, err := handler.Queries.GetAgentTask(ctx, parseUUID(sent.TaskID))
		if err != nil {
			t.Fatal(err)
		}
		if uuidToString(task.AgentID) != agent.ID || uuidToString(task.RuntimeID) != c.runtime || uuidToString(task.OriginatorUserID) != c.user {
			t.Fatalf("unexpected task route: agent=%v runtime=%v caller=%v", task.AgentID, task.RuntimeID, task.OriginatorUserID)
		}
		return sent.TaskID
	}
	claim := func(user, runtime string, wantStatus int, wantTask string) {
		t.Helper()
		req := newRequestAsUser(user, http.MethodPost, "/api/daemon/runtimes/"+runtime+"/claim", nil)
		w := httptest.NewRecorder()
		handler.ClaimTaskByRuntime(w, withURLParam(req, "runtimeId", runtime))
		if w.Code != wantStatus {
			t.Fatalf("claim: %d %s", w.Code, w.Body)
		}
		if wantStatus != http.StatusOK {
			return
		}
		var res struct {
			Task *AgentTaskResponse `json:"task"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if wantTask == "" {
			if res.Task != nil {
				t.Fatalf("runtime %s received unexpected task %s", runtime, res.Task.ID)
			}
			return
		}
		if res.Task == nil || res.Task.ID != wantTask || res.Task.RuntimeID != runtime {
			t.Fatalf("runtime %s did not receive task %s: %s", runtime, wantTask, w.Body)
		}
	}

	taskB := send(b, http.StatusCreated)
	claim(a.user, a.runtime, http.StatusOK, "")
	claim(a.user, b.runtime, http.StatusNotFound, "")
	// A bad persisted route still cannot authorize delivery to another owner.
	dbfx.Exec(t, "UPDATE agent_task_queue SET runtime_id = $1 WHERE id = $2", a.runtime, taskB)
	claim(a.user, a.runtime, http.StatusOK, "")
	dbfx.Exec(t, "UPDATE agent_task_queue SET runtime_id = $1 WHERE id = $2", b.runtime, taskB)
	taskA := send(a, http.StatusCreated)
	// Current daemons use the batch endpoint. Ask B's daemon for both
	// runtimes so the same test also pins machine-level isolation.
	batch := httptest.NewRecorder()
	handler.ClaimTasksByRuntime(batch, newRequestAsUser(b.user, http.MethodPost, "/api/daemon/tasks/claim", map[string]any{
		"daemon_id": "caller-chat-" + b.user, "runtime_ids": []string{a.runtime, b.runtime}, "max_tasks": 2,
	}))
	var batchResponse struct {
		Tasks []AgentTaskResponse `json:"tasks"`
	}
	if batch.Code != http.StatusOK {
		t.Fatalf("batch claim: %d %s", batch.Code, batch.Body)
	}
	if err := json.Unmarshal(batch.Body.Bytes(), &batchResponse); err != nil {
		t.Fatal(err)
	}
	if len(batchResponse.Tasks) != 1 || batchResponse.Tasks[0].ID != taskB || batchResponse.Tasks[0].RuntimeID != b.runtime {
		t.Fatalf("batch claim returned the wrong tasks: %s", batch.Body)
	}
	claim(b.user, b.runtime, http.StatusOK, "")
	claim(a.user, a.runtime, http.StatusOK, taskA)
	claim(a.user, a.runtime, http.StatusOK, "")

	// Change ownership after leasing a task, when the candidate scan and
	// claim predicate have both already accepted its original owner.
	later := b
	later.session = dbfx.ChatSession(t, agent.ID, testutil.Cols{"creator_id": b.user, "explicitly_created_at": testutil.Raw("now()")})
	laterTask := send(later, http.StatusCreated)
	leased, err := handler.TaskService.ClaimTaskForRuntime(ctx, parseUUID(b.runtime))
	if err != nil || leased == nil || uuidToString(leased.ID) != laterTask {
		t.Fatalf("lease second caller task: task=%v err=%v", leased, err)
	}
	snapshot, err := handler.Queries.GetAgentRuntime(ctx, parseUUID(b.runtime))
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "UPDATE agent_runtime SET owner_id = $1 WHERE id = $2", a.user, b.runtime)
	req := newRequestAsUser(b.user, http.MethodPost, "/api/daemon/runtimes/"+b.runtime+"/claim", nil)
	_, _, _, _, failure, err := handler.finalizeClaimDeliveryForTestWithRuntime(req, leased, snapshot, b.runtime, testWorkspaceID)
	if err != nil || failure == nil || failure.outcome != "error_caller_runtime_ineligible" {
		t.Fatalf("delivery after owner change: failure=%+v err=%v", failure, err)
	}
	dbfx.Exec(t, "UPDATE agent_runtime SET owner_id = $1 WHERE id = $2", b.user, b.runtime)

	dbfx.Exec(t, "UPDATE agent_runtime SET status = 'offline' WHERE id = $1", b.runtime)
	send(b, http.StatusConflict)
	if got := dbfx.Count(t, "SELECT count(*) FROM chat_message WHERE chat_session_id = $1 AND role = 'user'", b.session); got != 1 {
		t.Fatalf("offline caller left an extra chat message: %d", got)
	}
}
