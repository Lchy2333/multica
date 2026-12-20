-- Cancel pending caller work before the agent becomes unbound on rollback.
UPDATE agent_task_queue t
SET status = 'cancelled', completed_at = now(), prepare_lease_expires_at = NULL,
    cancelled_by_type = 'system', cancelled_by_id = NULL, cancelled_by_name = NULL
FROM agent a
WHERE a.id = t.agent_id AND a.runtime_binding_mode = 'caller'
  AND t.status IN ('queued', 'deferred', 'dispatched');

ALTER TABLE agent
    DROP CONSTRAINT agent_runtime_binding_mode_check,
    DROP COLUMN runtime_provider,
    DROP COLUMN runtime_binding_mode;
