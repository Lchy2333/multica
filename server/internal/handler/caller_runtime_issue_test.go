package handler

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestCallerRuntimeIssueAssignmentAndMention(t *testing.T) {
	memberB := createPlainMember(t, "caller-issue-member@example.test")
	runtime := func(owner, provider string) string {
		t.Helper()
		return dbfx.Runtime(t, "Caller issue "+provider, testutil.Cols{
			"owner_id": owner, "provider": provider, "runtime_mode": "local",
		})
	}
	ownerCodex, ownerOpenCode := runtime(testUserID, "codex"), runtime(testUserID, "opencode")
	bCodex, bOpenCode := runtime(memberB, "codex"), runtime(memberB, "opencode")
	callerAgent := func(name, provider string) string {
		t.Helper()
		return dbfx.Agent(t, name, "", testutil.Cols{
			"runtime_binding_mode": "caller", "runtime_provider": provider, "runtime_mode": "local",
			"permission_mode": "public_to", "visibility": "workspace",
		})
	}
	lead := callerAgent("Caller issue lead", "codex")
	designer := callerAgent("Caller issue designer", "opencode")
	for _, id := range []string{lead, designer} {
		dbfx.Insert(t, "agent_invocation_target", testutil.Cols{
			"agent_id": id, "target_type": "workspace", "target_id": testWorkspaceID, "created_by": testUserID,
		})
	}
	issue := dbfx.Issue(t, "Caller issue delegation", testutil.Cols{"status": "todo"})

	assign := newRequestAsUser(memberB, http.MethodPut, "/api/issues/"+issue, map[string]string{
		"assignee_type": "agent", "assignee_id": lead,
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(assign, "id", issue)).Want(http.StatusOK)

	queued := func(agent, wantRuntime string) string {
		t.Helper()
		var taskID, runtimeID, originator string
		dbfx.QueryRow(t, `SELECT id, runtime_id, originator_user_id FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, issue, agent).Scan(&taskID, &runtimeID, &originator)
		if runtimeID != wantRuntime || originator != memberB {
			t.Fatalf("task route = (%s, %s), want (%s, %s)", runtimeID, originator, wantRuntime, memberB)
		}
		return taskID
	}
	claim := func(owner, runtimeID, wantTaskID string) {
		t.Helper()
		req := newRequestAsUser(owner, http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/claim", nil)
		var reply struct {
			Task *AgentTaskResponse `json:"task"`
		}
		testutil.Call(t, testHandler.ClaimTaskByRuntime, withURLParam(req, "runtimeId", runtimeID)).Want(http.StatusOK).JSON(&reply)
		if wantTaskID == "" {
			if reply.Task != nil {
				t.Fatalf("runtime %s unexpectedly claimed %s", runtimeID, reply.Task.ID)
			}
		} else if reply.Task == nil || reply.Task.ID != wantTaskID || reply.Task.RuntimeID != runtimeID {
			t.Fatalf("runtime %s did not claim expected task %s", runtimeID, wantTaskID)
		}
	}
	leadTask := queued(lead, bCodex)
	claim(testUserID, ownerCodex, "")
	claim(memberB, bOpenCode, "")
	claim(memberB, bCodex, leadTask)
	if _, err := testHandler.TaskService.StartTask(t.Context(), parseUUID(leadTask)); err != nil {
		t.Fatal(err)
	}

	mention := newRequestAsUser(memberB, http.MethodPost, "/api/issues/"+issue+"/comments", map[string]string{
		"content": fmt.Sprintf("[@Design](mention://agent/%s) write a design", designer),
	})
	// These headers represent the identity stamped by task-token middleware.
	mention.Header.Set("X-Actor-Source", "task_token")
	mention.Header.Set("X-Agent-ID", lead)
	mention.Header.Set("X-Task-ID", leadTask)
	var comment CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(mention, "id", issue)).Want(http.StatusCreated).JSON(&comment)
	if comment.AuthorType != "agent" || comment.SourceTaskID == nil || *comment.SourceTaskID != leadTask {
		t.Fatalf("comment does not reference the lead's task: %+v", comment)
	}
	designTask := queued(designer, bOpenCode)
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(designTask))
	if err != nil {
		t.Fatal(err)
	}
	if task.DelegatedFromTaskID != parseUUID(leadTask) || task.TriggerCommentID != parseUUID(comment.ID) {
		t.Fatal("design task lost delegation provenance")
	}
	// A new mention in the same thread must not restamp B's queued task
	// while leaving its route pinned to B's machine.
	reply := newRequestAsUser(testUserID, http.MethodPost, "/api/issues/"+issue+"/comments", map[string]string{
		"parent_id": comment.ID,
		"content":   fmt.Sprintf("[@Design](mention://agent/%s) add a second proposal", designer),
	})
	testutil.Call(t, testHandler.CreateComment, withURLParam(reply, "id", issue)).Want(http.StatusCreated)
	if got := queued(designer, bOpenCode); got != designTask {
		t.Fatalf("pending task was replaced: %s", got)
	}
	claim(testUserID, ownerOpenCode, "")
	claim(memberB, bCodex, "")
	claim(memberB, bOpenCode, designTask)
}
