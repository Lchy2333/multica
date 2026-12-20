package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const RuntimeBindingCaller = "caller"

var (
	ErrCallerNoOriginator = errors.New("caller-bound tasks require a workspace member as the trigger")
	ErrCallerNoRuntime    = errors.New("you have no matching online runtime for this agent")
)

// AgentHasRuntimeBinding reports whether an agent has a configured routing rule.
func AgentHasRuntimeBinding(agent db.Agent) bool {
	return agent.RuntimeID.Valid || agent.RuntimeBindingMode == RuntimeBindingCaller
}

func resolveTaskRuntime(ctx context.Context, q *db.Queries, agent db.Agent, originator pgtype.UUID) (pgtype.UUID, error) {
	if agent.RuntimeBindingMode != RuntimeBindingCaller {
		return agent.RuntimeID, nil
	}
	if !originator.Valid {
		return pgtype.UUID{}, ErrCallerNoOriginator
	}
	if _, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID: originator, WorkspaceID: agent.WorkspaceID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, ErrCallerNoOriginator
		}
		return pgtype.UUID{}, fmt.Errorf("check caller workspace membership: %w", err)
	}
	runtimeID, err := q.SelectCallerRuntime(ctx, db.SelectCallerRuntimeParams{
		WorkspaceID: agent.WorkspaceID, OwnerID: originator, Provider: agent.RuntimeProvider.String,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, ErrCallerNoRuntime
	}
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("select caller runtime: %w", err)
	}
	return runtimeID, nil
}

// TaskMatchesRuntimeBinding checks a claimed route against the current agent
// and runtime. Delivery calls it again under its authorization locks.
func TaskMatchesRuntimeBinding(agent db.Agent, task db.AgentTaskQueue, runtime db.AgentRuntime) bool {
	if agent.RuntimeBindingMode != RuntimeBindingCaller {
		return agent.RuntimeID == task.RuntimeID
	}
	return !agent.ArchivedAt.Valid && (task.ChatSessionID.Valid || task.IssueID.Valid || task.AutopilotRunID.Valid) &&
		task.OriginatorUserID.Valid && runtime.ID == task.RuntimeID &&
		runtime.OwnerID == task.OriginatorUserID && runtime.WorkspaceID == agent.WorkspaceID &&
		runtime.RuntimeMode == "local" && runtime.Provider == agent.RuntimeProvider.String
}
