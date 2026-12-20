ALTER TABLE agent
    ADD COLUMN runtime_binding_mode TEXT NOT NULL DEFAULT 'fixed',
    ADD COLUMN runtime_provider TEXT,
    ADD CONSTRAINT agent_runtime_binding_mode_check CHECK (
        (runtime_binding_mode = 'fixed' AND runtime_provider IS NULL)
        OR (runtime_binding_mode = 'caller' AND runtime_id IS NULL
            AND runtime_provider IS NOT NULL AND btrim(runtime_provider) <> '')
    );
